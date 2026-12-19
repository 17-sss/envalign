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
	dh          *dirHandle
	parentCanon string
	fileInfo    os.FileInfo
	fileMode    os.FileMode
}

func captureTargetSnapshot(path string, existed bool, raw string) (targetSnapshot, error) {
	parent := filepath.Dir(path)
	dh, err := openDirHandle(parent)
	if err != nil {
		return targetSnapshot{}, err
	}
	parentCanon, err := filepath.EvalSymlinks(parent)
	if err != nil {
		dh.close()
		return targetSnapshot{}, fmt.Errorf("resolve target parent directory %s: %w", parent, err)
	}

	snap := targetSnapshot{
		path:        path,
		existed:     existed,
		raw:         raw,
		dh:          dh,
		parentCanon: parentCanon,
		fileMode:    0o600,
	}
	if existed {
		info, err := dh.lstatEntry(filepath.Base(path), path)
		if err != nil {
			dh.close()
			return targetSnapshot{}, fmt.Errorf("stat target %s: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			dh.close()
			return targetSnapshot{}, fmt.Errorf("target path %s is a symlink; refusing to overwrite symlinks", path)
		}
		if !info.Mode().IsRegular() {
			dh.close()
			return targetSnapshot{}, fmt.Errorf("target path is not a regular file: %s", path)
		}
		snap.fileInfo = info
		snap.fileMode = info.Mode().Perm()
	}
	return snap, nil
}

func (s targetSnapshot) targetMode() os.FileMode {
	if !s.existed {
		return 0o600
	}
	return s.fileMode
}

func (s *targetSnapshot) close() {
	if s != nil && s.dh != nil {
		s.dh.close()
		s.dh = nil
	}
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
	if snap.dh != nil {
		same, err := snap.dh.sameAsPath(parent)
		if err != nil {
			return fmt.Errorf("target parent directory %s is no longer accessible: %w", parent, err)
		}
		if !same {
			return fmt.Errorf("target parent directory %s changed while envalign was running; aborting", parent)
		}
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

	var info os.FileInfo
	var err error
	if snap.dh != nil {
		info, err = snap.dh.lstatEntry(filepath.Base(snap.path), snap.path)
	} else {
		info, err = os.Lstat(snap.path)
	}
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
	if snap.fileInfo != nil && !os.SameFile(snap.fileInfo, info) {
		return fmt.Errorf("target %s was replaced while envalign was running; aborting to avoid overwriting concurrent changes", snap.path)
	}
	if info.Mode().Perm() != snap.fileMode {
		return fmt.Errorf("target %s permissions changed while envalign was running; aborting", snap.path)
	}
	var currentBytes []byte
	if snap.dh != nil {
		currentBytes, err = snap.dh.readEntry(filepath.Base(snap.path))
	} else {
		currentBytes, err = os.ReadFile(snap.path)
	}
	if err != nil {
		return fmt.Errorf("re-read target %s before write: %w", snap.path, err)
	}
	if string(currentBytes) != snap.raw {
		return fmt.Errorf("target %s changed while envalign was running; aborting to avoid overwriting concurrent changes", snap.path)
	}
	return nil
}

func writeNewFileAtomic(dh *dirHandle, path string, content string, mode os.FileMode, beforePublish func() error) (retErr error) {
	if err := ensureWritableRegularOrAbsent(path); err != nil {
		return err
	}

	dir := filepath.Dir(path)
	targetBase := filepath.Base(path)
	if dh == nil {
		var err error
		dh, err = openDirHandle(dir)
		if err != nil {
			return err
		}
		defer dh.close()
	}

	tmpBase, err := dh.createSyncedTemp(content, mode)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer dh.removeTemp(tmpBase)

	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return err
		}
	}

	// Link atomically publishes the complete synced temp file inside the anchored
	// directory without overwriting if another process created path concurrently.
	if err := dh.linkTemp(tmpBase, targetBase); err == nil {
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
	f, err := dh.openExclusiveFallback(targetBase)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("target %s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
		}
		return fmt.Errorf("create %s: %w", path, err)
	}
	failed := true
	defer func() {
		if failed {
			retErr = errors.Join(
				retErr,
				wrapCleanupErr("truncate cleanup", f.Truncate(0)),
				wrapCleanupErr("close", f.Close()),
			)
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

func writeFileAtomic(dh *dirHandle, path string, content string, mode os.FileMode, beforeReplace func() error) error {
	if err := ensureWritableRegularOrAbsent(path); err != nil {
		return err
	}

	dir := filepath.Dir(path)
	targetBase := filepath.Base(path)
	if dh == nil {
		var err error
		dh, err = openDirHandle(dir)
		if err != nil {
			return err
		}
		defer dh.close()
	}

	tmpBase, err := dh.createSyncedTemp(content, mode)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			dh.removeTemp(tmpBase)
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
	if err := dh.renameTemp(tmpBase, targetBase); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	cleanup = false
	return nil
}

func wrapCleanupErr(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", op, err)
}
