package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const backupFileMode os.FileMode = 0o600

func rejectSymlink(path string) error {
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
	return nil
}

func verifyTargetSnapshot(path string, existed bool, expectedRaw string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if existed {
				return fmt.Errorf("target %s was removed while envalign was running; aborting", path)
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

func writeFileAtomic(path string, content string, mode os.FileMode) error {
	if err := rejectSymlink(path); err != nil {
		return err
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".envalign-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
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
		return fmt.Errorf("write temp file for %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file for %s: %w", path, err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file for %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file for %s: %w", path, err)
	}
	if err := rejectSymlink(path); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	cleanup = false
	return nil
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
