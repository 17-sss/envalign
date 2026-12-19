//go:build !linux

package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

type dirHandle struct {
	dir      string
	dirInfo  os.FileInfo
	tmpInfos map[string]os.FileInfo
}

// statDirEager obtains a FileInfo with eagerly populated file identity (critical
// on Windows where os.Stat defers file-ID lookup until os.SameFile is called).
func statDirEager(dir string) (os.FileInfo, error) {
	f, err := os.Open(dir)
	if err == nil {
		info, statErr := f.Stat()
		_ = f.Close()
		if statErr != nil {
			return nil, fmt.Errorf("stat directory %s: %w", dir, statErr)
		}
		return info, nil
	}
	if runtime.GOOS != "windows" && errors.Is(err, os.ErrPermission) {
		info, statErr := os.Stat(dir)
		if statErr != nil {
			return nil, fmt.Errorf("stat directory %s: %w", dir, statErr)
		}
		return info, nil
	}
	return nil, fmt.Errorf("open directory %s: %w", dir, err)
}

func openDirHandle(dir string) (*dirHandle, error) {
	info, err := statDirEager(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("path is not a directory: %s", dir)
	}
	return &dirHandle{
		dir:      dir,
		dirInfo:  info,
		tmpInfos: make(map[string]os.FileInfo),
	}, nil
}

func (h *dirHandle) sameAsPath(dir string) (bool, error) {
	cur, err := statDirEager(dir)
	if err != nil {
		return false, err
	}
	if !cur.IsDir() {
		return false, fmt.Errorf("target parent path %s is not a directory", dir)
	}
	return os.SameFile(h.dirInfo, cur), nil
}

func (h *dirHandle) close() {}

func (h *dirHandle) createSyncedTemp(content string, mode os.FileMode) (string, error) {
	tmp, err := os.CreateTemp(h.dir, ".envalign-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp file in %s: %w", h.dir, err)
	}
	tmpPath := tmp.Name()
	tmpBase := filepath.Base(tmpPath)
	tmpInfo, statErr := tmp.Stat()

	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Truncate(0)
			_ = tmp.Close()
			if statErr == nil {
				h.tmpInfos[tmpBase] = tmpInfo
			}
			h.removeTemp(tmpBase)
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
	if statErr == nil {
		h.tmpInfos[tmpBase] = tmpInfo
	}
	cleanup = false
	return tmpBase, nil
}

func (h *dirHandle) removeTemp(tmpBase string) {
	if h == nil || tmpBase == "" {
		return
	}
	same, err := h.sameAsPath(h.dir)
	if err != nil || !same {
		return
	}
	full := filepath.Join(h.dir, tmpBase)
	if expectedInfo, ok := h.tmpInfos[tmpBase]; ok {
		if curTmpInfo, err := os.Lstat(full); err != nil || !os.SameFile(expectedInfo, curTmpInfo) {
			return
		}
	}
	_ = os.Remove(full)
}

func (h *dirHandle) renameTemp(tmpBase, targetBase string) error {
	return os.Rename(filepath.Join(h.dir, tmpBase), filepath.Join(h.dir, targetBase))
}

func (h *dirHandle) linkTemp(tmpBase, targetBase string) error {
	return os.Link(filepath.Join(h.dir, tmpBase), filepath.Join(h.dir, targetBase))
}

func (h *dirHandle) openExclusiveFallback(targetBase string) (*os.File, error) {
	return os.OpenFile(filepath.Join(h.dir, targetBase), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}
