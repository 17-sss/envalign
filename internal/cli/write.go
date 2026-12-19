package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const backupFileMode os.FileMode = 0o600

type targetSnapshot struct {
	path        string
	existed     bool
	raw         string
	parentInfo  os.FileInfo
	parentCanon string
}

func captureTargetSnapshot(path string, existed bool, raw string) (targetSnapshot, error) {
	parent := filepath.Dir(path)
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return targetSnapshot{}, fmt.Errorf("stat target parent directory %s: %w", parent, err)
	}
	if !parentInfo.IsDir() {
		return targetSnapshot{}, fmt.Errorf("target parent path is not a directory: %s", parent)
	}
	parentCanon, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return targetSnapshot{}, fmt.Errorf("resolve target parent directory %s: %w", parent, err)
	}
	return targetSnapshot{
		path:        path,
		existed:     existed,
		raw:         raw,
		parentInfo:  parentInfo,
		parentCanon: parentCanon,
	}, nil
}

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

func verifyTargetSnapshot(snap targetSnapshot) error {
	parent := filepath.Dir(snap.path)
	curParentInfo, err := os.Stat(parent)
	if err != nil {
		return fmt.Errorf("target parent directory %s is no longer accessible: %w", parent, err)
	}
	if !curParentInfo.IsDir() {
		return fmt.Errorf("target parent path %s is not a directory", parent)
	}
	if snap.parentInfo != nil && !os.SameFile(snap.parentInfo, curParentInfo) {
		return fmt.Errorf("target parent directory %s changed while envalign was running; aborting", parent)
	}
	if snap.parentCanon != "" {
		curCanon, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return fmt.Errorf("resolve target parent directory %s: %w", parent, err)
		}
		if curCanon != snap.parentCanon {
			return fmt.Errorf("target parent directory %s changed while envalign was running; aborting", parent)
		}
	}

	info, err := os.Lstat(snap.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if snap.existed {
				return fmt.Errorf("target %s was removed while envalign was running; aborting", snap.path)
			}
			return nil
		}
		return fmt.Errorf("stat target %s before write: %w", snap.path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("target %s became a symlink while envalign was running; aborting", snap.path)
	}
	if info.IsDir() {
		return fmt.Errorf("target %s is a directory; aborting", snap.path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("target %s is not a regular file; aborting", snap.path)
	}
	if !snap.existed {
		return fmt.Errorf("target %s was created while envalign was running; aborting to avoid overwriting concurrent changes", snap.path)
	}
	currentBytes, err := os.ReadFile(snap.path)
	if err != nil {
		return fmt.Errorf("re-read target %s before write: %w", snap.path, err)
	}
	if string(currentBytes) != snap.raw {
		return fmt.Errorf("target %s changed while envalign was running; aborting to avoid overwriting concurrent changes", snap.path)
	}
	return nil
}

func writeNewFileAtomic(path string, content string, mode os.FileMode, beforePublish func() error) (retErr error) {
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

	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return err
		}
	}

	// os.Link atomically publishes the complete synced temp file without
	// overwriting if another process created path concurrently.
	if err := os.Link(tmpName, path); err == nil {
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("target %s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
	} else if !isHardLinkUnsupported(err) {
		return fmt.Errorf("publish %s: %w", path, err)
	}

	// Fallback only for filesystems that do not support hard links: re-verify
	// snapshot immediately before exclusive creation with O_CREATE|O_EXCL at 0600.
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("target %s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
		}
		return fmt.Errorf("create %s: %w", path, err)
	}
	failed := true
	defer func() {
		if failed {
			truncErr := f.Truncate(0)
			closeErr := f.Close()
			if truncErr != nil && retErr != nil {
				retErr = fmt.Errorf("%w (truncate cleanup failed: %v)", retErr, truncErr)
			} else if closeErr != nil && retErr != nil {
				retErr = fmt.Errorf("%w (close failed: %v)", retErr, closeErr)
			}
		}
	}()
	if _, err := f.WriteString(content); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync %s: %w", path, err)
	}
	if mode != 0o600 {
		if err := f.Chmod(mode); err != nil {
			return fmt.Errorf("chmod %s: %w", path, err)
		}
	}
	failed = false
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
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
