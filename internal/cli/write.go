package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const backupFileMode os.FileMode = 0o600

type entrySnapshot struct {
	existed  bool
	raw      string
	fileInfo os.FileInfo
	fileMode os.FileMode
}

type targetSnapshot struct {
	path        string
	dh          *dirHandle
	parentCanon string
	target      entrySnapshot
	trackBackup bool
	backup      entrySnapshot
}

// openTargetSnapshot anchors the parent directory handle, reads the target's
// content and identity from the same open file descriptor, and optionally
// captures the backup file's initial snapshot as well.
func openTargetSnapshot(path string, expectedExists bool, trackBackup bool) (targetSnapshot, error) {
	parent := filepath.Dir(path)
	parentCanon, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return targetSnapshot{}, fmt.Errorf("resolve target parent directory %s: %w", parent, err)
	}
	dh, err := openDirHandle(parent)
	if err != nil {
		return targetSnapshot{}, err
	}
	same, err := dh.sameAsPath(parentCanon)
	if err != nil {
		dh.close()
		return targetSnapshot{}, fmt.Errorf("verify target parent directory %s: %w", parent, err)
	}
	if !same {
		dh.close()
		return targetSnapshot{}, fmt.Errorf("target parent directory %s changed while envalign was running; aborting", parent)
	}

	targetBase := filepath.Base(path)
	raw, info, existed, err := dh.readAndStatEntry(targetBase)
	if err != nil {
		dh.close()
		return targetSnapshot{}, fmt.Errorf("read target %s: %w", path, err)
	}
	if expectedExists && !existed {
		dh.close()
		return targetSnapshot{}, fmt.Errorf("target %s was removed while envalign was running; aborting", path)
	}
	if !expectedExists && existed {
		dh.close()
		return targetSnapshot{}, fmt.Errorf("target %s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
	}

	targetSnap := entrySnapshot{
		existed:  existed,
		raw:      raw,
		fileInfo: info,
		fileMode: 0o600,
	}
	if existed {
		targetSnap.fileMode = info.Mode().Perm()
	}

	snap := targetSnapshot{
		path:        path,
		dh:          dh,
		parentCanon: parentCanon,
		target:      targetSnap,
	}

	if trackBackup && existed {
		backupBase := targetBase + ".bak"
		bakRaw, bakInfo, bakExisted, err := dh.readAndStatEntry(backupBase)
		if err != nil {
			dh.close()
			return targetSnapshot{}, fmt.Errorf("inspect backup %s: %w", path+".bak", err)
		}
		bakSnap := entrySnapshot{
			existed:  bakExisted,
			raw:      bakRaw,
			fileInfo: bakInfo,
			fileMode: backupFileMode,
		}
		if bakExisted {
			bakSnap.fileMode = bakInfo.Mode().Perm()
		}
		snap.trackBackup = true
		snap.backup = bakSnap
	}

	return snap, nil
}

func (s targetSnapshot) targetMode() os.FileMode {
	if !s.target.existed {
		return 0o600
	}
	return s.target.fileMode
}

func (s *targetSnapshot) recordPublishedBackup(raw string, info os.FileInfo) {
	s.trackBackup = true
	s.backup = entrySnapshot{
		existed:  true,
		raw:      raw,
		fileInfo: info,
		fileMode: info.Mode().Perm(),
	}
}

func (s *targetSnapshot) close() {
	if s != nil && s.dh != nil {
		s.dh.close()
		s.dh = nil
	}
}

func ensureWritableEntry(dh *dirHandle, base, fullPath string) error {
	info, err := dh.lstatEntry(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", fullPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to overwrite symlink: %s", fullPath)
	}
	if info.IsDir() {
		return fmt.Errorf("cannot overwrite directory: %s", fullPath)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to overwrite non-regular file: %s", fullPath)
	}
	return nil
}

func verifyParentDir(snap targetSnapshot) error {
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
	return nil
}

func verifyEntrySnapshot(dh *dirHandle, base, kind, fullPath string, entry entrySnapshot) error {
	if !entry.existed {
		info, err := dh.lstatEntry(base)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("stat %s %s before write: %w", kind, fullPath, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s %s became a symlink while envalign was running; aborting", kind, fullPath)
		}
		if info.IsDir() {
			return fmt.Errorf("%s %s is a directory; aborting", kind, fullPath)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s %s is not a regular file; aborting", kind, fullPath)
		}
		return fmt.Errorf("%s %s was created while envalign was running; aborting to avoid overwriting concurrent changes", kind, fullPath)
	}

	raw, info, existed, err := dh.readAndStatEntry(base)
	if err != nil {
		return fmt.Errorf("verify %s %s before write: %w", kind, fullPath, err)
	}
	if !existed {
		return fmt.Errorf("%s %s was removed while envalign was running; aborting", kind, fullPath)
	}
	if entry.fileInfo != nil && !os.SameFile(entry.fileInfo, info) {
		return fmt.Errorf("%s %s was replaced while envalign was running; aborting to avoid overwriting concurrent changes", kind, fullPath)
	}
	if info.Mode().Perm() != entry.fileMode {
		return fmt.Errorf("%s %s permissions changed while envalign was running; aborting", kind, fullPath)
	}
	if raw != entry.raw {
		return fmt.Errorf("%s %s changed while envalign was running; aborting to avoid overwriting concurrent changes", kind, fullPath)
	}
	return nil
}

func verifyTargetSnapshot(snap targetSnapshot) error {
	if err := verifyParentDir(snap); err != nil {
		return err
	}
	return verifyEntrySnapshot(snap.dh, filepath.Base(snap.path), "target", snap.path, snap.target)
}

func verifyTargetAndBackupSnapshot(snap targetSnapshot) error {
	if err := verifyTargetSnapshot(snap); err != nil {
		return err
	}
	if snap.trackBackup {
		backupPath := snap.path + ".bak"
		if err := verifyEntrySnapshot(snap.dh, filepath.Base(backupPath), "backup", backupPath, snap.backup); err != nil {
			return err
		}
	}
	return nil
}

func writeNewFileAtomic(dh *dirHandle, path string, content string, mode os.FileMode, beforePublish func() error) (publishedInfo os.FileInfo, retErr error) {
	dir := filepath.Dir(path)
	targetBase := filepath.Base(path)
	if dh == nil {
		var err error
		dh, err = openDirHandle(dir)
		if err != nil {
			return nil, err
		}
		defer dh.close()
	}

	if err := ensureWritableEntry(dh, targetBase, path); err != nil {
		return nil, err
	}

	tmpBase, tmpFile, err := dh.createSyncedTemp(content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	tmpOpen := true
	tmpRemoved := false
	defer func() {
		if tmpOpen {
			_ = tmpFile.Truncate(0)
			_ = tmpFile.Close()
		}
		if !tmpRemoved {
			dh.removeTemp(tmpBase)
		}
	}()

	// Keep temp file at 0600 until verification passes.
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return nil, err
		}
	}
	if mode != 0o600 {
		if err := tmpFile.Chmod(mode); err != nil {
			return nil, fmt.Errorf("chmod temp file for %s: %w", path, err)
		}
	}
	publishedInfo, err = tmpFile.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat temp file for %s: %w", path, err)
	}
	if err := tmpFile.Close(); err != nil {
		tmpOpen = false
		return nil, fmt.Errorf("close temp file for %s: %w", path, err)
	}
	tmpOpen = false

	// Link atomically publishes the complete synced temp file inside the anchored
	// directory without overwriting if another process created path concurrently.
	if err := dh.linkTemp(tmpBase, targetBase); err == nil {
		// Defer removes the temporary link name while leaving targetBase intact.
		return publishedInfo, nil
	} else if errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("%s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
	} else if !isHardLinkUnsupported(err) {
		return nil, fmt.Errorf("publish %s: %w", path, err)
	}

	dh.removeTemp(tmpBase)
	tmpRemoved = true

	// Fallback only for filesystems that do not support hard links: re-verify
	// snapshot immediately before exclusive creation with O_CREATE|O_EXCL at 0600.
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return nil, err
		}
	}
	f, err := dh.openExclusiveFallback(targetBase)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("%s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
		}
		return nil, fmt.Errorf("create %s: %w", path, err)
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
		return nil, fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		return nil, fmt.Errorf("sync %s: %w", path, err)
	}
	if mode != 0o600 {
		if err := f.Chmod(mode); err != nil {
			return nil, fmt.Errorf("chmod %s: %w", path, err)
		}
	}
	publishedInfo, err = f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	failed = false
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("close %s: %w", path, err)
	}
	return publishedInfo, nil
}

func writeFileAtomic(dh *dirHandle, path string, content string, mode os.FileMode, beforeReplace func() error) (os.FileInfo, error) {
	dir := filepath.Dir(path)
	targetBase := filepath.Base(path)
	if dh == nil {
		var err error
		dh, err = openDirHandle(dir)
		if err != nil {
			return nil, err
		}
		defer dh.close()
	}

	if err := ensureWritableEntry(dh, targetBase, path); err != nil {
		return nil, err
	}

	tmpBase, tmpFile, err := dh.createSyncedTemp(content)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	tmpOpen := true
	cleanup := true
	defer func() {
		if tmpOpen {
			_ = tmpFile.Truncate(0)
			_ = tmpFile.Close()
		}
		if cleanup {
			dh.removeTemp(tmpBase)
		}
	}()

	if err := ensureWritableEntry(dh, targetBase, path); err != nil {
		return nil, err
	}
	// Keep temp file at 0600 until snapshot verification succeeds so a concurrent
	// permission tightening never sees a wider-permission temp file exposed.
	if beforeReplace != nil {
		if err := beforeReplace(); err != nil {
			return nil, err
		}
	}
	if mode != 0o600 {
		if err := tmpFile.Chmod(mode); err != nil {
			return nil, fmt.Errorf("chmod temp file for %s: %w", path, err)
		}
	}
	publishedInfo, err := tmpFile.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat temp file for %s: %w", path, err)
	}
	if err := tmpFile.Close(); err != nil {
		tmpOpen = false
		return nil, fmt.Errorf("close temp file for %s: %w", path, err)
	}
	tmpOpen = false

	if err := dh.renameTemp(tmpBase, targetBase); err != nil {
		return nil, fmt.Errorf("replace %s: %w", path, err)
	}
	cleanup = false
	return publishedInfo, nil
}

func wrapCleanupErr(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", op, err)
}
