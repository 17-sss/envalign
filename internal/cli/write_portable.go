//go:build !linux

package cli

import (
	"fmt"
	"os"
	"path/filepath"
)

type dirHandle struct {
	dir      string
	dirInfo  os.FileInfo
	tmpInfos map[string]os.FileInfo
}

func openDirHandle(dir string) (*dirHandle, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("stat directory %s: %w", dir, err)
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
	curDirInfo, err := os.Stat(h.dir)
	if err != nil || !os.SameFile(h.dirInfo, curDirInfo) {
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
