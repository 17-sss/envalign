package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/17-sss/envalign/internal/resolve"
)

const backupFileMode os.FileMode = 0o600

// Optional test-only hooks invoked during verification and reading to assert
// ordering and deterministically simulate concurrent filesystem changes.
var (
	verifyEntryHook      func(kind string)
	readAfterContentHook func(base string)
)

type entrySnapshot struct {
	existed  bool
	raw      string
	fileInfo os.FileInfo
	fileMode os.FileMode
	fileACL  fileACL
}

type pathResolution struct {
	anchor   string
	steps    []string
	expected string
}

func absFromAnchor(anchor, p string) string {
	if p == "" {
		return ""
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if anchor != "" {
		return filepath.Clean(filepath.Join(anchor, p))
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

func (r pathResolution) displayPath() string {
	for i := len(r.steps) - 1; i >= 0; i-- {
		if r.steps[i] != "" {
			return r.steps[i]
		}
	}
	return r.expected
}

func (r pathResolution) verify(kind string) error {
	if len(r.steps) == 0 || r.expected == "" {
		return nil
	}
	cur := r.anchor
	for _, step := range r.steps {
		if step == "" {
			continue
		}
		next, err := resolve.ResolvePath(cur, step)
		if err != nil {
			return fmt.Errorf("%s path %s can no longer be resolved: %w", kind, r.displayPath(), err)
		}
		cur = next
	}
	if absFromAnchor(r.anchor, cur) != r.expected {
		return fmt.Errorf("%s path %s changed destination while envalign was running (now resolves to %s instead of %s); aborting (rerun envalign)", kind, r.displayPath(), cur, r.expected)
	}
	return nil
}

type inputFileSnapshot struct {
	kind      string
	path      string
	canonPath string
	fileInfo  os.FileInfo
	raw       string
	pathRes   pathResolution
}

type targetSnapshot struct {
	path          string
	dh            *dirHandle
	parentCanon   string
	targetPathRes pathResolution
	target        entrySnapshot
	trackBackup   bool
	backup        entrySnapshot
	hasTemplate   bool
	template      inputFileSnapshot
	hasConfig     bool
	config        inputFileSnapshot
}

// captureInputSnapshot reads a read-only input file (template or config, which
// may be a symlink to a regular file) from a single open descriptor and checks
// that its canonical path, identity, and metadata stayed stable across the read.
func captureInputSnapshot(kind, path string) (inputFileSnapshot, error) {
	statInfo, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return inputFileSnapshot{}, fmt.Errorf("%s %s was removed while envalign was running; aborting (rerun envalign): %w", kind, path, err)
		}
		return inputFileSnapshot{}, fmt.Errorf("stat %s %s: %w", kind, path, err)
	}
	if statInfo.IsDir() {
		return inputFileSnapshot{}, fmt.Errorf("%s %s is a directory; aborting", kind, path)
	}
	if !statInfo.Mode().IsRegular() {
		return inputFileSnapshot{}, fmt.Errorf("%s %s is not a regular file; aborting", kind, path)
	}
	canonPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return inputFileSnapshot{}, fmt.Errorf("resolve %s %s: %w", kind, path, err)
	}

	f, err := openInputReadOnly(path)
	if err != nil {
		return inputFileSnapshot{}, fmt.Errorf("read %s %s: %w", kind, path, err)
	}
	defer func() {
		_ = f.Close()
	}()

	finfo, err := f.Stat()
	if err != nil {
		return inputFileSnapshot{}, fmt.Errorf("stat %s %s: %w", kind, path, err)
	}
	if !finfo.Mode().IsRegular() {
		return inputFileSnapshot{}, fmt.Errorf("%s %s is not a regular file; aborting", kind, path)
	}
	if !os.SameFile(statInfo, finfo) {
		return inputFileSnapshot{}, fmt.Errorf("%s %s changed while reading; aborting (rerun envalign)", kind, path)
	}

	data, err := io.ReadAll(f)
	if err != nil {
		return inputFileSnapshot{}, fmt.Errorf("read %s %s: %w", kind, path, err)
	}

	afterFD, err := f.Stat()
	if err != nil {
		return inputFileSnapshot{}, fmt.Errorf("stat %s %s after reading: %w", kind, path, err)
	}
	if !os.SameFile(finfo, afterFD) || afterFD.Size() != int64(len(data)) || !afterFD.ModTime().Equal(finfo.ModTime()) {
		return inputFileSnapshot{}, fmt.Errorf("%s %s changed while reading; aborting (rerun envalign)", kind, path)
	}

	curCanon, err := filepath.EvalSymlinks(path)
	if err != nil {
		return inputFileSnapshot{}, fmt.Errorf("%s %s changed while reading; aborting (rerun envalign): %w", kind, path, err)
	}
	if curCanon != canonPath {
		return inputFileSnapshot{}, fmt.Errorf("%s %s changed while reading; aborting (rerun envalign)", kind, path)
	}
	curStat, err := os.Stat(path)
	if err != nil {
		return inputFileSnapshot{}, fmt.Errorf("%s %s changed while reading; aborting (rerun envalign): %w", kind, path, err)
	}
	if !curStat.Mode().IsRegular() || !os.SameFile(finfo, curStat) || curStat.Size() != int64(len(data)) || !curStat.ModTime().Equal(finfo.ModTime()) {
		return inputFileSnapshot{}, fmt.Errorf("%s %s changed while reading; aborting (rerun envalign)", kind, path)
	}

	return inputFileSnapshot{
		kind:      kind,
		path:      path,
		canonPath: canonPath,
		fileInfo:  finfo,
		raw:       string(data),
	}, nil
}

func verifyInputSnapshot(snap inputFileSnapshot) error {
	if err := snap.pathRes.verify(snap.kind); err != nil {
		return err
	}
	cur, err := captureInputSnapshot(snap.kind, snap.path)
	if err != nil {
		return err
	}
	if cur.canonPath != snap.canonPath || !os.SameFile(snap.fileInfo, cur.fileInfo) || cur.raw != snap.raw {
		return fmt.Errorf("%s %s changed while envalign was running; aborting (rerun envalign)", snap.kind, snap.path)
	}
	return nil
}

func verifyInputSnapshotFast(snap inputFileSnapshot) error {
	if err := snap.pathRes.verify(snap.kind); err != nil {
		return err
	}
	curInfo, err := os.Stat(snap.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s %s was removed while envalign was running; aborting (rerun envalign)", snap.kind, snap.path)
		}
		return fmt.Errorf("stat %s %s before write: %w", snap.kind, snap.path, err)
	}
	if !curInfo.Mode().IsRegular() {
		return fmt.Errorf("%s %s is not a regular file; aborting", snap.kind, snap.path)
	}
	curCanon, err := filepath.EvalSymlinks(snap.path)
	if err != nil {
		return fmt.Errorf("resolve %s %s before write: %w", snap.kind, snap.path, err)
	}
	if curCanon != snap.canonPath || !os.SameFile(snap.fileInfo, curInfo) || curInfo.Size() != snap.fileInfo.Size() || !curInfo.ModTime().Equal(snap.fileInfo.ModTime()) {
		return fmt.Errorf("%s %s changed while envalign was running; aborting (rerun envalign)", snap.kind, snap.path)
	}
	return nil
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
	raw, info, acl, existed, err := dh.readAndStatEntry(targetBase)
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
		fileACL:  acl,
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
		bakRaw, bakInfo, bakACL, bakExisted, err := dh.readAndStatEntry(backupBase)
		if err != nil {
			dh.close()
			return targetSnapshot{}, fmt.Errorf("inspect backup %s: %w", path+".bak", err)
		}
		bakSnap := entrySnapshot{
			existed:  bakExisted,
			raw:      bakRaw,
			fileInfo: bakInfo,
			fileMode: backupFileMode,
			fileACL:  bakACL,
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

func (s targetSnapshot) targetOwner() fileOwner {
	if !s.target.existed {
		return fileOwner{}
	}
	return extractFileOwner(s.target.fileInfo)
}

func (s targetSnapshot) targetACL() fileACL {
	if !s.target.existed {
		return fileACL{}
	}
	return s.target.fileACL
}

func (s *targetSnapshot) recordPublishedBackup(raw string, info os.FileInfo, acl fileACL) {
	s.trackBackup = true
	s.backup = entrySnapshot{
		existed:  true,
		raw:      raw,
		fileInfo: info,
		fileMode: info.Mode().Perm(),
		fileACL:  acl,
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
	if err := snap.targetPathRes.verify("target"); err != nil {
		return err
	}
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
				if verifyEntryHook != nil {
					verifyEntryHook(kind)
				}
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

	raw, info, acl, existed, err := dh.readAndStatEntry(base)
	if err != nil {
		return fmt.Errorf("verify %s %s before write: %w", kind, fullPath, err)
	}
	if !existed {
		return fmt.Errorf("%s %s was removed while envalign was running; aborting", kind, fullPath)
	}
	if entry.fileInfo != nil && !os.SameFile(entry.fileInfo, info) {
		return fmt.Errorf("%s %s was replaced while envalign was running; aborting to avoid overwriting concurrent changes", kind, fullPath)
	}
	if entry.fileInfo != nil && !sameFileOwner(entry.fileInfo, info) {
		return fmt.Errorf("%s %s ownership changed while envalign was running; aborting", kind, fullPath)
	}
	if info.Mode().Perm() != entry.fileMode {
		return fmt.Errorf("%s %s permissions changed while envalign was running; aborting", kind, fullPath)
	}
	if !sameFileACL(entry.fileACL, acl) {
		return fmt.Errorf("%s %s ACL changed while envalign was running; aborting", kind, fullPath)
	}
	if raw != entry.raw {
		return fmt.Errorf("%s %s changed while envalign was running; aborting to avoid overwriting concurrent changes", kind, fullPath)
	}
	if verifyEntryHook != nil {
		verifyEntryHook(kind)
	}
	return nil
}

func verifyTargetSnapshot(snap targetSnapshot) error {
	if err := verifyParentDir(snap); err != nil {
		return err
	}
	return verifyEntrySnapshot(snap.dh, filepath.Base(snap.path), "target", snap.path, snap.target)
}

// verifyBeforeBackupWrite checks parent directory, input files (config and
// template), target, and backup snapshots in that order so the backup entry is
// verified last, closest to backup publication.
func verifyBeforeBackupWrite(snap targetSnapshot) error {
	if err := verifyParentDir(snap); err != nil {
		return err
	}
	if snap.hasConfig {
		if err := verifyInputSnapshot(snap.config); err != nil {
			return err
		}
	}
	if snap.hasTemplate {
		if err := verifyInputSnapshot(snap.template); err != nil {
			return err
		}
	}
	if err := verifyEntrySnapshot(snap.dh, filepath.Base(snap.path), "target", snap.path, snap.target); err != nil {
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

// verifyBeforeTargetWrite checks parent directory, input files (config and
// template), published backup, and target snapshots in that order so the target
// entry is verified last, closest to the final atomic rename/link.
//
// Note: snapshot checks detect concurrent edits before publication, while
// uncoordinated writes racing inside the final filesystem rename window cannot
// be eliminated without external file locking.
func verifyBeforeTargetWrite(snap targetSnapshot) error {
	if err := verifyParentDir(snap); err != nil {
		return err
	}
	if snap.hasConfig {
		if err := verifyInputSnapshot(snap.config); err != nil {
			return err
		}
	}
	if snap.hasTemplate {
		if err := verifyInputSnapshot(snap.template); err != nil {
			return err
		}
	}
	if snap.trackBackup {
		backupPath := snap.path + ".bak"
		if err := verifyEntrySnapshot(snap.dh, filepath.Base(backupPath), "backup", backupPath, snap.backup); err != nil {
			return err
		}
	}
	return verifyEntrySnapshot(snap.dh, filepath.Base(snap.path), "target", snap.path, snap.target)
}

func verifyReadStable(dh *dirHandle, base string, f *os.File, before os.FileInfo, beforeACL fileACL, readBytes int64) error {
	afterFD, err := f.Stat()
	if err != nil {
		return fmt.Errorf("%s stat failed after reading: %w", base, err)
	}
	if !afterFD.Mode().IsRegular() || !os.SameFile(before, afterFD) {
		return fmt.Errorf("%s was replaced while reading; aborting", base)
	}
	if !sameFileOwner(before, afterFD) {
		return fmt.Errorf("%s ownership changed while reading; aborting", base)
	}
	if afterFD.Mode().Perm() != before.Mode().Perm() {
		return fmt.Errorf("%s permissions changed while reading; aborting", base)
	}
	if afterFD.Size() != readBytes || !afterFD.ModTime().Equal(before.ModTime()) {
		return fmt.Errorf("%s changed while reading; aborting", base)
	}
	afterACL, err := readFDACL(f)
	if err != nil {
		return fmt.Errorf("%s ACL check failed after reading: %w", base, err)
	}
	if !sameFileACL(beforeACL, afterACL) {
		return fmt.Errorf("%s ACL changed while reading; aborting", base)
	}

	afterEntry, err := dh.lstatEntry(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s was removed while reading; aborting", base)
		}
		return fmt.Errorf("%s lstat failed after reading: %w", base, err)
	}
	if afterEntry.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s became a symlink while reading; aborting", base)
	}
	if afterEntry.IsDir() {
		return fmt.Errorf("%s became a directory while reading; aborting", base)
	}
	if !afterEntry.Mode().IsRegular() {
		return fmt.Errorf("%s is no longer a regular file; aborting", base)
	}
	if !os.SameFile(before, afterEntry) {
		return fmt.Errorf("%s was replaced while reading; aborting", base)
	}
	if !sameFileOwner(before, afterEntry) {
		return fmt.Errorf("%s ownership changed while reading; aborting", base)
	}
	if afterEntry.Mode().Perm() != before.Mode().Perm() {
		return fmt.Errorf("%s permissions changed while reading; aborting", base)
	}
	if afterEntry.Size() != readBytes || !afterEntry.ModTime().Equal(before.ModTime()) {
		return fmt.Errorf("%s changed while reading; aborting", base)
	}
	return nil
}

func verifyEntryMetadata(dh *dirHandle, base, kind, fullPath string, entry entrySnapshot) error {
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

	info, err := dh.lstatEntry(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s %s was removed while envalign was running; aborting", kind, fullPath)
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
	if entry.fileInfo != nil && !os.SameFile(entry.fileInfo, info) {
		return fmt.Errorf("%s %s was replaced while envalign was running; aborting to avoid overwriting concurrent changes", kind, fullPath)
	}
	if entry.fileInfo != nil && !sameFileOwner(entry.fileInfo, info) {
		return fmt.Errorf("%s %s ownership changed while envalign was running; aborting", kind, fullPath)
	}
	if info.Mode().Perm() != entry.fileMode {
		return fmt.Errorf("%s %s permissions changed while envalign was running; aborting", kind, fullPath)
	}
	if entry.fileInfo != nil {
		if info.Size() != entry.fileInfo.Size() || !info.ModTime().Equal(entry.fileInfo.ModTime()) {
			return fmt.Errorf("%s %s changed while envalign was running; aborting to avoid overwriting concurrent changes", kind, fullPath)
		}
	}
	curACL, err := dh.readEntryACLIfSame(base, entry.fileInfo)
	if err != nil {
		return fmt.Errorf("verify %s %s ACL before write: %w", kind, fullPath, err)
	}
	if !sameFileACL(entry.fileACL, curACL) {
		return fmt.Errorf("%s %s ACL changed while envalign was running; aborting", kind, fullPath)
	}
	return nil
}

func verifyBeforeBackupWriteFast(snap targetSnapshot) error {
	if err := verifyParentDir(snap); err != nil {
		return err
	}
	if snap.hasConfig {
		if err := verifyInputSnapshotFast(snap.config); err != nil {
			return err
		}
	}
	if snap.hasTemplate {
		if err := verifyInputSnapshotFast(snap.template); err != nil {
			return err
		}
	}
	if err := verifyEntryMetadata(snap.dh, filepath.Base(snap.path), "target", snap.path, snap.target); err != nil {
		return err
	}
	if snap.trackBackup {
		backupPath := snap.path + ".bak"
		if err := verifyEntryMetadata(snap.dh, filepath.Base(backupPath), "backup", backupPath, snap.backup); err != nil {
			return err
		}
	}
	return nil
}

func verifyBeforeTargetWriteFast(snap targetSnapshot) error {
	if err := verifyParentDir(snap); err != nil {
		return err
	}
	if snap.hasConfig {
		if err := verifyInputSnapshotFast(snap.config); err != nil {
			return err
		}
	}
	if snap.hasTemplate {
		if err := verifyInputSnapshotFast(snap.template); err != nil {
			return err
		}
	}
	if snap.trackBackup {
		backupPath := snap.path + ".bak"
		if err := verifyEntryMetadata(snap.dh, filepath.Base(backupPath), "backup", backupPath, snap.backup); err != nil {
			return err
		}
	}
	return verifyEntryMetadata(snap.dh, filepath.Base(snap.path), "target", snap.path, snap.target)
}

func verifyTempBeforePublish(dh *dirHandle, tmpBase string, tmpFile *os.File, tmpInfo os.FileInfo, tmpACL fileACL, expectedContent string, targetPath string) error {
	expectedSize := int64(len(expectedContent))
	curInfo, err := dh.lstatEntry(tmpBase)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("temporary file for %s was removed before publish; aborting", targetPath)
		}
		return fmt.Errorf("stat temporary file for %s before publish: %w", targetPath, err)
	}
	if curInfo.Mode()&os.ModeSymlink != 0 || !curInfo.Mode().IsRegular() || !os.SameFile(tmpInfo, curInfo) {
		return fmt.Errorf("temporary file for %s was replaced before publish; aborting", targetPath)
	}
	if !sameFileOwner(tmpInfo, curInfo) {
		return fmt.Errorf("temporary file for %s ownership changed before publish; aborting", targetPath)
	}
	if curInfo.Mode().Perm() != tmpInfo.Mode().Perm() {
		return fmt.Errorf("temporary file for %s permissions changed before publish; aborting", targetPath)
	}
	if curInfo.Size() != expectedSize {
		return fmt.Errorf("temporary file for %s was modified before publish; aborting", targetPath)
	}
	curACL, err := readFDACL(tmpFile)
	if err != nil {
		return fmt.Errorf("read temporary file ACL for %s before publish: %w", targetPath, err)
	}
	if !sameFileACL(tmpACL, curACL) {
		return fmt.Errorf("temporary file for %s ACL changed before publish; aborting", targetPath)
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("seek temporary file for %s before publish: %w", targetPath, err)
	}
	data, err := io.ReadAll(tmpFile)
	if err != nil {
		return fmt.Errorf("read temporary file for %s before publish: %w", targetPath, err)
	}
	if string(data) != expectedContent {
		return fmt.Errorf("temporary file for %s content was modified before publish; aborting", targetPath)
	}

	// Re-check both the open descriptor and directory entry after reading so a
	// replacement, chmod, ACL change, or edit during verification cannot slip through.
	if err := verifyReadStable(dh, tmpBase, tmpFile, tmpInfo, tmpACL, expectedSize); err != nil {
		return fmt.Errorf("temporary file for %s: %w", targetPath, err)
	}
	return nil
}

func verifyTempLinkMatches(dh *dirHandle, tmpBase string, expected os.FileInfo, targetPath string) error {
	curInfo, err := dh.lstatEntry(tmpBase)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("temporary file for %s was removed before publish; aborting", targetPath)
		}
		return fmt.Errorf("stat temporary file for %s before publish: %w", targetPath, err)
	}
	if curInfo.Mode()&os.ModeSymlink != 0 || !curInfo.Mode().IsRegular() || !os.SameFile(expected, curInfo) {
		return fmt.Errorf("temporary file for %s was replaced before publish; aborting", targetPath)
	}
	if !sameFileOwner(expected, curInfo) {
		return fmt.Errorf("temporary file for %s ownership changed before publish; aborting", targetPath)
	}
	if curInfo.Mode().Perm() != expected.Mode().Perm() {
		return fmt.Errorf("temporary file for %s permissions changed before publish; aborting", targetPath)
	}
	return nil
}

func verifyPublishedEntry(dh *dirHandle, base, fullPath, expectedContent string, publishedInfo os.FileInfo, publishedACL fileACL) error {
	raw, info, acl, existed, err := dh.readAndStatEntry(base)
	if err != nil {
		return fmt.Errorf("post-publish verification failed for %s: %w", fullPath, err)
	}
	if !existed {
		return fmt.Errorf("post-publish verification failed for %s: file is missing after publish", fullPath)
	}
	if publishedInfo != nil && !os.SameFile(publishedInfo, info) {
		return fmt.Errorf("post-publish verification failed for %s: published file identity does not match written temp file", fullPath)
	}
	if publishedInfo != nil && !sameFileOwner(publishedInfo, info) {
		return fmt.Errorf("post-publish verification failed for %s: published ownership does not match expected ownership", fullPath)
	}
	if publishedInfo != nil && info.Mode().Perm() != publishedInfo.Mode().Perm() {
		return fmt.Errorf("post-publish verification failed for %s: published permissions %#o do not match expected %#o", fullPath, info.Mode().Perm(), publishedInfo.Mode().Perm())
	}
	if !sameFileACL(publishedACL, acl) {
		return fmt.Errorf("post-publish verification failed for %s: published POSIX ACL does not match expected ACL", fullPath)
	}
	if raw != expectedContent {
		return fmt.Errorf("post-publish verification failed for %s: published content does not match written content", fullPath)
	}
	return nil
}

func removeTempIfSame(dh *dirHandle, tmpBase string, expected os.FileInfo) {
	if dh == nil || tmpBase == "" || expected == nil {
		return
	}
	cur, err := dh.lstatEntry(tmpBase)
	if err != nil {
		return
	}
	if cur.Mode()&os.ModeSymlink != 0 || !cur.Mode().IsRegular() || !os.SameFile(expected, cur) {
		return
	}
	dh.removeTemp(tmpBase)
}

func writeNewFileAtomic(dh *dirHandle, path string, content string, mode os.FileMode, beforePublish func() error, afterTempVerify func() error) (publishedInfo os.FileInfo, publishedACL fileACL, retErr error) {
	dir := filepath.Dir(path)
	targetBase := filepath.Base(path)
	if dh == nil {
		var err error
		dh, err = openDirHandle(dir)
		if err != nil {
			return nil, fileACL{}, err
		}
		defer dh.close()
	}

	if err := ensureWritableEntry(dh, targetBase, path); err != nil {
		return nil, fileACL{}, err
	}

	tmpBase, tmpFile, tmpInfo, tmpACL, err := dh.createSyncedTemp(content)
	if err != nil {
		return nil, fileACL{}, fmt.Errorf("%s: %w", path, err)
	}
	tmpOpen := true
	tmpRemoved := false
	defer func() {
		if tmpOpen {
			_ = tmpFile.Truncate(0)
			_ = tmpFile.Close()
		}
		if !tmpRemoved {
			removeTempIfSame(dh, tmpBase, tmpInfo)
		}
	}()

	// Keep temp file at 0600 (with no inherited extended ACL) until verification passes.
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return nil, fileACL{}, err
		}
	}
	if err := verifyTempBeforePublish(dh, tmpBase, tmpFile, tmpInfo, tmpACL, content, path); err != nil {
		return nil, fileACL{}, err
	}
	if afterTempVerify != nil {
		if err := afterTempVerify(); err != nil {
			return nil, fileACL{}, err
		}
	}
	// Strip any inherited extended ACL and explicitly apply target mode even for
	// 0600 so restrictive Unix umasks (e.g. 0777) or parent default ACLs cannot
	// leave unexpected permissions.
	publishedACL, err = preserveTempModeAndACL(tmpFile, mode, fileACL{}, path)
	if err != nil {
		return nil, fileACL{}, err
	}
	publishedInfo, err = tmpFile.Stat()
	if err != nil {
		return nil, fileACL{}, fmt.Errorf("stat temp file for %s: %w", path, err)
	}
	if err := verifyTempLinkMatches(dh, tmpBase, publishedInfo, path); err != nil {
		return nil, fileACL{}, err
	}
	if err := tmpFile.Close(); err != nil {
		tmpOpen = false
		return nil, fileACL{}, fmt.Errorf("close temp file for %s: %w", path, err)
	}
	tmpOpen = false

	// Link atomically publishes the complete synced temp file inside the anchored
	// directory without overwriting if another process created path concurrently.
	if err := dh.linkTemp(tmpBase, targetBase); err == nil {
		if err := verifyPublishedEntry(dh, targetBase, path, content, publishedInfo, publishedACL); err != nil {
			return nil, fileACL{}, err
		}
		// Defer removes the temporary link name while leaving targetBase intact.
		return publishedInfo, publishedACL, nil
	} else if errors.Is(err, os.ErrExist) {
		return nil, fileACL{}, fmt.Errorf("%s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
	} else if !isHardLinkUnsupported(err) {
		return nil, fileACL{}, fmt.Errorf("publish %s: %w", path, err)
	}

	removeTempIfSame(dh, tmpBase, tmpInfo)
	tmpRemoved = true

	// Fallback only for filesystems that do not support hard links: re-verify
	// snapshot immediately before exclusive creation with O_CREATE|O_EXCL at 0600.
	if beforePublish != nil {
		if err := beforePublish(); err != nil {
			return nil, fileACL{}, err
		}
	}
	f, err := dh.openExclusiveFallback(targetBase)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, fileACL{}, fmt.Errorf("%s was created while envalign was running; aborting to avoid overwriting concurrent changes", path)
		}
		return nil, fileACL{}, fmt.Errorf("create %s: %w", path, err)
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
	if err := stripExtendedACL(f, path); err != nil {
		return nil, fileACL{}, err
	}
	if _, err := f.WriteString(content); err != nil {
		return nil, fileACL{}, fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		return nil, fileACL{}, fmt.Errorf("sync %s: %w", path, err)
	}
	publishedACL, err = preserveTempModeAndACL(f, mode, fileACL{}, path)
	if err != nil {
		return nil, fileACL{}, err
	}
	publishedInfo, err = f.Stat()
	if err != nil {
		return nil, fileACL{}, fmt.Errorf("stat %s: %w", path, err)
	}
	failed = false
	if err := f.Close(); err != nil {
		return nil, fileACL{}, fmt.Errorf("close %s: %w", path, err)
	}
	if err := verifyPublishedEntry(dh, targetBase, path, content, publishedInfo, publishedACL); err != nil {
		return nil, fileACL{}, err
	}
	return publishedInfo, publishedACL, nil
}

func writeFileAtomic(dh *dirHandle, path string, content string, mode os.FileMode, wantOwner fileOwner, wantACL fileACL, beforeReplace func() error, afterTempVerify func() error) (os.FileInfo, fileACL, error) {
	dir := filepath.Dir(path)
	targetBase := filepath.Base(path)
	if dh == nil {
		var err error
		dh, err = openDirHandle(dir)
		if err != nil {
			return nil, fileACL{}, err
		}
		defer dh.close()
	}

	if err := ensureWritableEntry(dh, targetBase, path); err != nil {
		return nil, fileACL{}, err
	}

	tmpBase, tmpFile, tmpInfo, tmpACL, err := dh.createSyncedTemp(content)
	if err != nil {
		return nil, fileACL{}, fmt.Errorf("%s: %w", path, err)
	}
	tmpOpen := true
	cleanup := true
	defer func() {
		if tmpOpen {
			_ = tmpFile.Truncate(0)
			_ = tmpFile.Close()
		}
		if cleanup {
			removeTempIfSame(dh, tmpBase, tmpInfo)
		}
	}()

	if err := ensureWritableEntry(dh, targetBase, path); err != nil {
		return nil, fileACL{}, err
	}
	// Keep temp file at 0600 (with no inherited extended ACL) until snapshot
	// verification succeeds so a concurrent permission tightening never sees a
	// wider-permission temp file exposed.
	if beforeReplace != nil {
		if err := beforeReplace(); err != nil {
			return nil, fileACL{}, err
		}
	}
	if err := verifyTempBeforePublish(dh, tmpBase, tmpFile, tmpInfo, tmpACL, content, path); err != nil {
		return nil, fileACL{}, err
	}
	if afterTempVerify != nil {
		if err := afterTempVerify(); err != nil {
			return nil, fileACL{}, err
		}
	}
	// Restore existing target UID/GID while the temp file is still 0600 with no
	// extended ACL, before restoring POSIX access ACL and permission bits.
	if err := preserveTempOwnership(tmpFile, wantOwner, path); err != nil {
		return nil, fileACL{}, err
	}
	publishedACL, err := preserveTempModeAndACL(tmpFile, mode, wantACL, path)
	if err != nil {
		return nil, fileACL{}, err
	}
	publishedInfo, err := tmpFile.Stat()
	if err != nil {
		return nil, fileACL{}, fmt.Errorf("stat temp file for %s: %w", path, err)
	}
	if err := verifyTempLinkMatches(dh, tmpBase, publishedInfo, path); err != nil {
		return nil, fileACL{}, err
	}
	if err := tmpFile.Close(); err != nil {
		tmpOpen = false
		return nil, fileACL{}, fmt.Errorf("close temp file for %s: %w", path, err)
	}
	tmpOpen = false

	if err := dh.renameTemp(tmpBase, targetBase); err != nil {
		return nil, fileACL{}, fmt.Errorf("replace %s: %w", path, err)
	}
	cleanup = false
	if err := verifyPublishedEntry(dh, targetBase, path, content, publishedInfo, publishedACL); err != nil {
		return nil, fileACL{}, err
	}
	return publishedInfo, publishedACL, nil
}

func wrapCleanupErr(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", op, err)
}
