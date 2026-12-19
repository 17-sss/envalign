package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const backupFileMode os.FileMode = 0o600

func ensureWritableRegularOrAbsent(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to overwrite symlink: %s", path)
	}
	if info.IsDir() {
		return fmt.Errorf("cannot overwrite directory: %s", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to overwrite non-regular file: %s", path)
	}
	return nil
}

func verifyTargetSnapshot(path string, existed bool, expectedRaw string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if existed {
				return fmt.Errorf("target %s was removed while envalign was running; aborting", path)
			}
			parent := filepath.Dir(path)
			parentInfo, pErr := os.Stat(parent)
			if pErr != nil {
				return fmt.Errorf("target parent directory %s is no longer accessible: %w", parent, pErr)
			}
			if !parentInfo.IsDir() {
				return fmt.Errorf("target parent path %s is not a directory", parent)
			}
			return nil
		}
		return fmt.Errorf("stat target %s before write: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("target %s became a symlink while envalign was running; aborting", path)
	}
	if info.IsDir() {
		return fmt.Errorf("target %s is a directory; aborting", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("target %s is not a regular file; aborting", path)
	}
	if !existed {
		return fmt.Errorf("target %s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
	}
	currentBytes, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("re-read target %s before write: %w", path, err)
	}
	if string(currentBytes) != expectedRaw {
		return fmt.Errorf("target %s changed while envalign was running; aborting to avoid overwriting concurrent changes", path)
	}
	return nil
}

func writeNewFileAtomic(path string, content string, mode os.FileMode) error {
	if err := ensureWritableRegularOrAbsent(path); err != nil {
		return err
	}

	tmpName, err := createSyncedTempFile(path, content, mode)
	if err != nil {
		return err
	}
	defer func() {
		_ = os.Remove(tmpName)
	}()

	// os.Link atomically publishes the complete synced temp file without
	// overwriting if another process created path concurrently.
	if err := os.Link(tmpName, path); err == nil {
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("target %s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
	}

	// Fallback for filesystems that do not support hard links: use O_CREATE|O_EXCL
	// with restrictive 0600 permissions while writing, and verify file identity
	// before removing on error so a concurrent replacement is never deleted.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("target %s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
		}
		return fmt.Errorf("create %s: %w", path, err)
	}
	createdInfo, statErr := f.Stat()
	cleanup := true
	defer func() {
		if !cleanup || statErr != nil {
			return
		}
		if curInfo, curErr := os.Lstat(path); curErr == nil && os.SameFile(createdInfo, curInfo) {
			_ = os.Remove(path)
		}
	}()
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync %s: %w", path, err)
	}
	if mode != 0o600 {
		if err := f.Chmod(mode); err != nil {
			_ = f.Close()
			return fmt.Errorf("chmod %s: %w", path, err)
		}
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	cleanup = false
	return nil
}

func writeFileAtomic(path string, content string, mode os.FileMode, beforeReplace func() error) error {
	if err := ensureWritableRegularOrAbsent(path); err != nil {
		return err
	}

	tmpName, err := createSyncedTempFile(path, content, mode)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := ensureWritableRegularOrAbsent(path); err != nil {
		return err
	}
	if beforeReplace != nil {
		if err := beforeReplace(); err != nil {
			return err
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	cleanup = false
	return nil
}

func createSyncedTempFile(path string, content string, mode os.FileMode) (string, error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".envalign-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write temp file for %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("sync temp file for %s: %w", path, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("chmod temp file for %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp file for %s: %w", path, err)
	}
	cleanup = false
	return tmpName, nil
}

func targetFileMode(path string, exists bool) os.FileMode {
	if !exists {
		return 0o600
	}
	info, err := os.Lstat(path)
	if err != nil {
		return 0o600
	}
	return info.Mode().Perm()
}
