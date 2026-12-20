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

func linuxOPathFlag() int {
	// O_PATH is 0x200000 across Go-supported Linux architectures (0x1000000 on sparc64).
	if runtime.GOARCH == "sparc64" {
		return 0x1000000
	}
	return 0x200000
}

func ignoringEINTR(fn func() error) error {
	for {
		err := fn()
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

func openDirHandle(dir string) (*dirHandle, error) {
	oPath := linuxOPathFlag()
	var fd int
	err := ignoringEINTR(func() error {
		var openErr error
		fd, openErr = syscall.Open(dir, oPath|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
		return openErr
	})
	if err != nil && errors.Is(err, syscall.EINVAL) {
		err = ignoringEINTR(func() error {
			var openErr error
			fd, openErr = syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
			return openErr
		})
	}
	if err != nil {
		return nil, fmt.Errorf("open directory %s: %w", dir, err)
	}
	var st syscall.Stat_t
	if err := ignoringEINTR(func() error { return syscall.Fstat(fd, &st) }); err != nil {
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
	if err := ignoringEINTR(func() error { return syscall.Stat(dir, &cur) }); err != nil {
		return false, err
	}
	if cur.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return false, fmt.Errorf("target parent path %s is not a directory", dir)
	}
	return uint64(cur.Dev) == h.dev && uint64(cur.Ino) == h.ino, nil
}

func (h *dirHandle) lstatEntry(base string) (os.FileInfo, error) {
	var fd int
	err := ignoringEINTR(func() error {
		var openErr error
		fd, openErr = syscall.Openat(h.fd, base, linuxOPathFlag()|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		return openErr
	})
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), base)
	defer func() {
		_ = f.Close()
	}()
	return f.Stat()
}

// readAndStatEntry opens base directly through h.fd without following symlinks,
// returning the file's content, FileInfo, and POSIX ACL from the exact same
// open descriptor, then re-verifying stability after reading.
func (h *dirHandle) readAndStatEntry(base string) (string, os.FileInfo, fileACL, bool, error) {
	var fd int
	err := ignoringEINTR(func() error {
		var openErr error
		fd, openErr = syscall.Openat(h.fd, base, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		return openErr
	})
	if err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return "", nil, fileACL{}, false, nil
		}
		if errors.Is(err, syscall.ELOOP) {
			return "", nil, fileACL{}, false, fmt.Errorf("%s is a symlink; refusing to follow symlinks", base)
		}
		return "", nil, fileACL{}, false, err
	}
	f := os.NewFile(uintptr(fd), base)
	defer func() {
		_ = f.Close()
	}()

	info, err := f.Stat()
	if err != nil {
		return "", nil, fileACL{}, false, err
	}
	if info.IsDir() {
		return "", nil, fileACL{}, false, fmt.Errorf("%s is a directory", base)
	}
	if !info.Mode().IsRegular() {
		return "", nil, fileACL{}, false, fmt.Errorf("%s is not a regular file", base)
	}
	acl, err := readFDACL(f)
	if err != nil {
		return "", nil, fileACL{}, false, fmt.Errorf("read POSIX ACL for %s: %w", base, err)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", nil, fileACL{}, false, err
	}
	if readAfterContentHook != nil {
		readAfterContentHook(base)
	}
	if err := verifyReadStable(h, base, f, info, acl, int64(len(data))); err != nil {
		return "", nil, fileACL{}, false, err
	}
	return string(data), info, acl, true, nil
}

func (h *dirHandle) close() {
	if h != nil && h.fd >= 0 {
		_ = syscall.Close(h.fd)
		h.fd = -1
	}
}

// createSyncedTemp creates a 0600 temporary file inside h.fd (stripping any
// inherited default POSIX ACL), writes and syncs content, and returns it open
// at 0600 along with its FileInfo and ACL state so callers keep permissions
// restricted until verification succeeds and perform identity-checked cleanup.
func (h *dirHandle) createSyncedTemp(content string) (string, *os.File, os.FileInfo, fileACL, error) {
	var name string
	var fd int
	var openErr error
	for attempt := 0; attempt < 16; attempt++ {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", nil, nil, fileACL{}, fmt.Errorf("generate temp filename: %w", err)
		}
		name = ".envalign-" + hex.EncodeToString(buf[:]) + ".tmp"
		openErr = ignoringEINTR(func() error {
			var e error
			fd, e = syscall.Openat(
				h.fd,
				name,
				syscall.O_RDWR|syscall.O_CREAT|syscall.O_EXCL|syscall.O_CLOEXEC,
				0o600,
			)
			return e
		})
		if openErr == nil {
			break
		}
		if !errors.Is(openErr, syscall.EEXIST) {
			return "", nil, nil, fileACL{}, fmt.Errorf("create temp file %s: %w", name, openErr)
		}
	}
	if openErr != nil {
		return "", nil, nil, fileACL{}, fmt.Errorf("create temp file: %w", openErr)
	}

	tmp := os.NewFile(uintptr(fd), name)
	tmpInfo, err := tmp.Stat()
	if err != nil {
		// Identity could not be established; truncate and close our FD without
		// unlinking by name in case another process replaced it.
		_ = tmp.Truncate(0)
		_ = tmp.Close()
		return "", nil, nil, fileACL{}, fmt.Errorf("stat temp file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Truncate(0)
			_ = tmp.Close()
			removeTempIfSame(h, name, tmpInfo)
		}
	}()

	// Strip any ACL inherited from a parent default ACL before writing secrets,
	// and explicitly enforce 0600 even under restrictive process umasks.
	if err := stripExtendedACL(tmp, name); err != nil {
		return "", nil, nil, fileACL{}, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		return "", nil, nil, fileACL{}, fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.WriteString(content); err != nil {
		return "", nil, nil, fileACL{}, fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return "", nil, nil, fileACL{}, fmt.Errorf("sync temp file: %w", err)
	}
	finalInfo, err := tmp.Stat()
	if err != nil {
		return "", nil, nil, fileACL{}, fmt.Errorf("stat synced temp file: %w", err)
	}
	finalACL, err := readFDACL(tmp)
	if err != nil {
		return "", nil, nil, fileACL{}, fmt.Errorf("read temp file POSIX ACL: %w", err)
	}
	if finalACL.extended {
		return "", nil, nil, fileACL{}, fmt.Errorf("unexpected extended POSIX ACL on temp file %s", name)
	}
	cleanup = false
	return name, tmp, finalInfo, finalACL, nil
}

func (h *dirHandle) removeTemp(tmpBase string) {
	if h != nil && h.fd >= 0 && tmpBase != "" {
		_ = ignoringEINTR(func() error { return syscall.Unlinkat(h.fd, tmpBase) })
	}
}

func (h *dirHandle) renameTemp(tmpBase, targetBase string) error {
	return ignoringEINTR(func() error { return syscall.Renameat(h.fd, tmpBase, h.fd, targetBase) })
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
	err = ignoringEINTR(func() error {
		_, _, errno := syscall.Syscall6(
			syscall.SYS_LINKAT,
			uintptr(h.fd),
			uintptr(unsafe.Pointer(oldPtr)),
			uintptr(h.fd),
			uintptr(unsafe.Pointer(newPtr)),
			0,
			0,
		)
		if errno != 0 {
			return errno
		}
		return nil
	})
	runtime.KeepAlive(oldPtr)
	runtime.KeepAlive(newPtr)
	return err
}

func (h *dirHandle) openExclusiveFallback(targetBase string) (*os.File, error) {
	var fd int
	err := ignoringEINTR(func() error {
		var openErr error
		fd, openErr = syscall.Openat(
			h.fd,
			targetBase,
			syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_CLOEXEC,
			0o600,
		)
		return openErr
	})
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), targetBase), nil
}
