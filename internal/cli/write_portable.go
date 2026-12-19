//go:build !linux

package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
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

func (h *dirHandle) lstatEntry(base string, _ string) (os.FileInfo, error) {
	return h.root.Lstat(base)
}

func (h *dirHandle) readEntry(base string) ([]byte, error) {
	return h.root.ReadFile(base)
}

func (h *dirHandle) close() {
	if h != nil && h.root != nil {
		_ = h.root.Close()
		h.root = nil
	}
}

func (h *dirHandle) createSyncedTemp(content string, mode os.FileMode) (string, error) {
	var name string
	var tmp *os.File
	var openErr error
	for attempt := 0; attempt < 16; attempt++ {
		var buf [8]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", fmt.Errorf("generate temp filename: %w", err)
		}
		name = ".envalign-" + hex.EncodeToString(buf[:]) + ".tmp"
		tmp, openErr = h.root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if openErr == nil {
			break
		}
		if !errors.Is(openErr, os.ErrExist) {
			return "", fmt.Errorf("create temp file %s: %w", name, openErr)
		}
	}
	if openErr != nil {
		return "", fmt.Errorf("create temp file: %w", openErr)
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Truncate(0)
			_ = tmp.Close()
			_ = h.root.Remove(name)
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
