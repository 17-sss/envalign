//go:build linux

package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

type dirHandle struct {
	fd  int
	dev uint64
	ino uint64
}

func linuxDirOpenFlags() int {
	// O_PATH is 0x200000 across Go-supported Linux architectures (0x1000000 on sparc64),
	// letting us anchor openat/linkat/renameat/unlinkat/fstat to the directory inode
	// even on execute+write-only (0300) directories without requiring read permission.
	oPath := 0x200000
	if runtime.GOARCH == "sparc64" {
		oPath = 0x1000000
	}
	return oPath | syscall.O_DIRECTORY | syscall.O_CLOEXEC
}

func openDirHandle(dir string) (*dirHandle, error) {
	flags := linuxDirOpenFlags()
	fd, err := syscall.Open(dir, flags, 0)
	if err != nil && errors.Is(err, syscall.EINVAL) && flags != (syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC) {
		fd, err = syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	}
	if err != nil {
		return nil, fmt.Errorf("open directory %s: %w", dir, err)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("fstat directory %s: %w", dir, err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("path is not a directory: %s", dir)
	}
	return &dirHandle{
		fd:  fd,
		dev: uint64(st.Dev),
		ino: uint64(st.Ino),
	}, nil
}

func (h *dirHandle) sameAsPath(dir string) (bool, error) {
	var cur syscall.Stat_t
	if err := syscall.Stat(dir, &cur); err != nil {
		return false, err
	}
	if cur.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return false, fmt.Errorf("target parent path %s is not a directory", dir)
	}
	return uint64(cur.Dev) == h.dev && uint64(cur.Ino) == h.ino, nil
}

func (h *dirHandle) lstatEntry(_ string, fullPath string) (os.FileInfo, error) {
	return os.Lstat(fullPath)
}

func (h *dirHandle) readEntry(base string) ([]byte, error) {
	fd, err := syscall.Openat(h.fd, base, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), base)
	defer func() {
		_ = f.Close()
	}()
	return io.ReadAll(f)
}

func (h *dirHandle) close() {
	if h != nil && h.fd >= 0 {
		_ = syscall.Close(h.fd)
		h.fd = -1
	}
}

func (h *dirHandle) createSyncedTemp(content string, mode os.FileMode) (string, error) {
	var name string
	var fd int
	var openErr error
	for attempt := 0; attempt < 16; attempt++ {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", fmt.Errorf("generate temp filename: %w", err)
		}
		name = ".envalign-" + hex.EncodeToString(buf[:]) + ".tmp"
		fd, openErr = syscall.Openat(
			h.fd,
			name,
			syscall.O_RDWR|syscall.O_CREAT|syscall.O_EXCL|syscall.O_CLOEXEC,
			0o600,
		)
		if openErr == nil {
			break
		}
		if !errors.Is(openErr, syscall.EEXIST) {
			return "", fmt.Errorf("create temp file %s: %w", name, openErr)
		}
	}
	if openErr != nil {
		return "", fmt.Errorf("create temp file: %w", openErr)
	}

	tmp := os.NewFile(uintptr(fd), name)
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Truncate(0)
			_ = tmp.Close()
			_ = syscall.Unlinkat(h.fd, name)
		}
	}()

	if _, err := tmp.WriteString(content); err != nil {
		return "", fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		return "", fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp file: %w", err)
	}
	cleanup = false
	return name, nil
}

func (h *dirHandle) removeTemp(tmpBase string) {
	if h != nil && h.fd >= 0 && tmpBase != "" {
		_ = syscall.Unlinkat(h.fd, tmpBase)
	}
}

func (h *dirHandle) renameTemp(tmpBase, targetBase string) error {
	return syscall.Renameat(h.fd, tmpBase, h.fd, targetBase)
}

func (h *dirHandle) linkTemp(tmpBase, targetBase string) error {
	oldPtr, err := syscall.BytePtrFromString(tmpBase)
	if err != nil {
		return err
	}
	newPtr, err := syscall.BytePtrFromString(targetBase)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall6(
		syscall.SYS_LINKAT,
		uintptr(h.fd),
		uintptr(unsafe.Pointer(oldPtr)),
		uintptr(h.fd),
		uintptr(unsafe.Pointer(newPtr)),
		0,
		0,
	)
	runtime.KeepAlive(oldPtr)
	runtime.KeepAlive(newPtr)
	if errno != 0 {
		return errno
	}
	return nil
}

func (h *dirHandle) openExclusiveFallback(targetBase string) (*os.File, error) {
	fd, err := syscall.Openat(
		h.fd,
		targetBase,
		syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_CLOEXEC,
		0o600,
	)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), targetBase), nil
}
