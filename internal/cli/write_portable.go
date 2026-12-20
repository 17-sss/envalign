//go:build !linux

package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

type dirHandle struct {
	root    *os.Root
	dirInfo os.FileInfo
}

func openDirHandle(dir string) (*dirHandle, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open directory %s: %w", dir, err)
	}
	info, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return nil, fmt.Errorf("stat directory %s: %w", dir, err)
	}
	if !info.IsDir() {
		_ = root.Close()
		return nil, fmt.Errorf("path is not a directory: %s", dir)
	}
	return &dirHandle{
		root:    root,
		dirInfo: info,
	}, nil
}

func (h *dirHandle) sameAsPath(dir string) (bool, error) {
	curRoot, err := os.OpenRoot(dir)
	if err != nil {
		return false, err
	}
	defer func() {
		_ = curRoot.Close()
	}()
	curInfo, err := curRoot.Stat(".")
	if err != nil {
		return false, err
	}
	if !curInfo.IsDir() {
		return false, fmt.Errorf("target parent path %s is not a directory", dir)
	}
	return os.SameFile(h.dirInfo, curInfo), nil
}

func (h *dirHandle) lstatEntry(base string) (os.FileInfo, error) {
	return h.root.Lstat(base)
}

// readAndStatEntry verifies base is a regular non-symlink entry inside h.root
// and reads both its FileInfo and contents from the same opened file handle.
func (h *dirHandle) readAndStatEntry(base string) (string, os.FileInfo, fileACL, bool, error) {
	linfo, err := h.root.Lstat(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil, fileACL{}, false, nil
		}
		return "", nil, fileACL{}, false, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		return "", nil, fileACL{}, false, fmt.Errorf("%s is a symlink; refusing to follow symlinks", base)
	}
	if linfo.IsDir() {
		return "", nil, fileACL{}, false, fmt.Errorf("%s is a directory", base)
	}
	if !linfo.Mode().IsRegular() {
		return "", nil, fileACL{}, false, fmt.Errorf("%s is not a regular file", base)
	}

	f, err := h.root.Open(base)
	if err != nil {
		return "", nil, fileACL{}, false, err
	}
	defer func() {
		_ = f.Close()
	}()

	finfo, err := f.Stat()
	if err != nil {
		return "", nil, fileACL{}, false, err
	}
	if !os.SameFile(linfo, finfo) {
		return "", nil, fileACL{}, false, fmt.Errorf("%s was replaced while reading; aborting", base)
	}
	if !finfo.Mode().IsRegular() {
		return "", nil, fileACL{}, false, fmt.Errorf("%s is not a regular file", base)
	}
	acl, err := readFDACL(f)
	if err != nil {
		return "", nil, fileACL{}, false, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", nil, fileACL{}, false, err
	}
	if readAfterContentHook != nil {
		readAfterContentHook(base)
	}
	if err := verifyReadStable(h, base, f, finfo, acl, int64(len(data))); err != nil {
		return "", nil, fileACL{}, false, err
	}
	return string(data), finfo, acl, true, nil
}

func (h *dirHandle) close() {
	if h != nil && h.root != nil {
		_ = h.root.Close()
		h.root = nil
	}
}

// createSyncedTemp creates a temporary file inside h.root (mode 0600 on Unix;
// Windows inherits parent directory ACLs), writes and syncs content, and
// returns it open along with its FileInfo so callers keep POSIX permissions
// restricted until verification succeeds and perform identity-checked cleanup.
func (h *dirHandle) createSyncedTemp(content string) (string, *os.File, os.FileInfo, fileACL, error) {
	var name string
	var tmp *os.File
	var openErr error
	for attempt := 0; attempt < 16; attempt++ {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", nil, nil, fileACL{}, fmt.Errorf("generate temp filename: %w", err)
		}
		name = ".envalign-" + hex.EncodeToString(buf[:]) + ".tmp"
		tmp, openErr = h.root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if openErr == nil {
			break
		}
		if !errors.Is(openErr, os.ErrExist) {
			return "", nil, nil, fileACL{}, fmt.Errorf("create temp file %s: %w", name, openErr)
		}
	}
	if openErr != nil {
		return "", nil, nil, fileACL{}, fmt.Errorf("create temp file: %w", openErr)
	}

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

	// Explicitly enforce 0600 on Unix even under restrictive process umasks.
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
	cleanup = false
	return name, tmp, finalInfo, fileACL{}, nil
}

func (h *dirHandle) removeTemp(tmpBase string) {
	if h != nil && h.root != nil && tmpBase != "" {
		_ = h.root.Remove(tmpBase)
	}
}

func (h *dirHandle) renameTemp(tmpBase, targetBase string) error {
	return h.root.Rename(tmpBase, targetBase)
}

func (h *dirHandle) linkTemp(tmpBase, targetBase string) error {
	return h.root.Link(tmpBase, targetBase)
}

func (h *dirHandle) openExclusiveFallback(targetBase string) (*os.File, error) {
	return h.root.OpenFile(targetBase, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}
