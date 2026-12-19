//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func TestCLIRefusesNonRegularBackupFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env.example"), []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("A=keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fifoBak := filepath.Join(dir, ".env.bak")
	if err := syscall.Mkfifo(fifoBak, 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}

	code, _, errOut := runCLI([]string{"sync", "--dir", dir, "--backup"}, "")
	if code != ExitError || !strings.Contains(errOut, "not a regular file") {
		t.Fatalf("expected non-regular backup refusal, got code=%d stderr=%q", code, errOut)
	}
	info, err := os.Lstat(fifoBak)
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("FIFO backup path was altered or removed: info=%v err=%v", info, err)
	}
}

func TestIsHardLinkUnsupportedClassifiesErrorsProperly(t *testing.T) {
	if isHardLinkUnsupported(syscall.ENOENT) {
		t.Fatal("ENOENT must not trigger hard-link fallback")
	}
	if isHardLinkUnsupported(syscall.EEXIST) {
		t.Fatal("EEXIST must not trigger hard-link fallback")
	}
	if !isHardLinkUnsupported(syscall.EOPNOTSUPP) || !isHardLinkUnsupported(syscall.EXDEV) || !isHardLinkUnsupported(syscall.EPERM) {
		t.Fatal("expected EOPNOTSUPP, EXDEV, and EPERM to be recognized as hard-link capability errors")
	}
}

func TestCLISyncWorksInWriteExecuteOnlyDirectory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("O_PATH non-readable directory handle test is Linux-specific")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses 0300 directory permissions")
	}
	root := t.TempDir()
	tplPath := filepath.Join(root, ".env.example")
	if err := os.WriteFile(tplPath, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wxDir := filepath.Join(root, "wx-only")
	if err := os.Mkdir(wxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(wxDir, 0o700)
	})
	if err := os.Chmod(wxDir, 0o300); err != nil {
		t.Fatal(err)
	}

	tgtPath := filepath.Join(wxDir, ".env")
	// 1. Create a new file inside a 0300 (non-readable) directory.
	code, _, errOut := runCLI([]string{"sync", tplPath, tgtPath}, "")
	if code != ExitOK {
		t.Fatalf("create in 0300 dir failed: code=%d stderr=%q", code, errOut)
	}

	// 2. Update the existing file with --backup inside the same 0300 directory.
	if err := os.WriteFile(tplPath, []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCLI([]string{"sync", "--backup", tplPath, tgtPath}, "")
	if code != ExitOK {
		t.Fatalf("update with --backup in 0300 dir failed: code=%d stderr=%q", code, errOut)
	}
	got, err := os.ReadFile(tgtPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "A=1\nB=2\n" {
		t.Fatalf("unexpected target content in 0300 dir: %q", string(got))
	}
	bak, err := os.ReadFile(tgtPath + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if string(bak) != "A=1\n" {
		t.Fatalf("unexpected backup content in 0300 dir: %q", string(bak))
	}
}

func TestCLISyncUnderRestrictiveUmask0777(t *testing.T) {
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tplPath, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	oldMask := syscall.Umask(0o777)
	t.Cleanup(func() {
		syscall.Umask(oldMask)
	})

	// 1. Creating a missing target under umask 0777 must still produce a readable 0600 file.
	code, _, errOut := runCLI([]string{"sync", "--dir", dir}, "")
	if code != ExitOK {
		t.Fatalf("create under umask 0777 failed: code=%d stderr=%q", code, errOut)
	}
	info, err := os.Lstat(tgtPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("new target under umask 0777 got mode %#o, want 0600", perm)
	}

	// 2. Updating with --backup under umask 0777 must preserve 0600 on both target and backup.
	if err := os.WriteFile(tplPath, []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCLI([]string{"sync", "--dir", dir, "--backup"}, "")
	if code != ExitOK {
		t.Fatalf("update with --backup under umask 0777 failed: code=%d stderr=%q", code, errOut)
	}
	tgtInfo, err := os.Lstat(tgtPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := tgtInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("updated target under umask 0777 got mode %#o, want 0600", perm)
	}
	bakInfo, err := os.Lstat(tgtPath + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if perm := bakInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("backup under umask 0777 got mode %#o, want 0600", perm)
	}
}

func distinctUserGroups(t *testing.T) (int, int) {
	t.Helper()
	groups, err := os.Getgroups()
	if err != nil {
		t.Skipf("os.Getgroups unsupported: %v", err)
	}
	seen := make(map[int]bool, len(groups)+1)
	unique := make([]int, 0, len(groups)+1)
	for _, g := range append([]int{os.Getegid()}, groups...) {
		if !seen[g] {
			seen[g] = true
			unique = append(unique, g)
		}
	}
	if len(unique) < 2 {
		t.Skipf("need at least 2 distinct groups to test setgid group preservation (have %v)", unique)
	}
	return unique[0], unique[1]
}

func TestCLISyncPreservesGroupOwnershipInSetgidDirectory(t *testing.T) {
	gFile, gDir := distinctUserGroups(t)

	root := t.TempDir()
	sharedDir := filepath.Join(root, "shared")
	if err := os.Mkdir(sharedDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(sharedDir, -1, gDir); err != nil {
		t.Skipf("chown directory to gid %d unsupported: %v", gDir, err)
	}
	if err := os.Chmod(sharedDir, os.ModeSetgid|0o750); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Lstat(sharedDir)
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode()&os.ModeSetgid == 0 || extractFileOwner(dirInfo).gid != gDir {
		t.Skipf("filesystem did not retain setgid/gid on directory: mode=%v owner=%+v", dirInfo.Mode(), extractFileOwner(dirInfo))
	}

	tplPath := filepath.Join(sharedDir, ".env.example")
	tgtPath := filepath.Join(sharedDir, ".env")
	if err := os.WriteFile(tplPath, []byte("A=1\nB=2\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgtPath, []byte("A=secret\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(tgtPath, -1, gFile); err != nil {
		t.Skipf("chown target to gid %d unsupported: %v", gFile, err)
	}
	if err := os.Chmod(tgtPath, 0o640); err != nil {
		t.Fatal(err)
	}

	beforeInfo, err := os.Lstat(tgtPath)
	if err != nil {
		t.Fatal(err)
	}
	if gotGID := extractFileOwner(beforeInfo).gid; gotGID != gFile {
		t.Fatalf("precondition failed: target gid=%d, want %d", gotGID, gFile)
	}

	code, _, errOut := runCLI([]string{"sync", "--dir", sharedDir, "--backup"}, "")
	if code != ExitOK {
		t.Fatalf("sync in setgid directory failed: code=%d stderr=%q", code, errOut)
	}

	afterInfo, err := os.Lstat(tgtPath)
	if err != nil {
		t.Fatal(err)
	}
	afterOwner := extractFileOwner(afterInfo)
	if !afterOwner.known || afterOwner.gid != gFile {
		t.Fatalf("target group changed from %d to %d inside setgid dir (dir gid=%d)", gFile, afterOwner.gid, gDir)
	}
	if perm := afterInfo.Mode().Perm(); perm != 0o640 {
		t.Fatalf("target permissions changed: got %#o, want 0640", perm)
	}

	bakInfo, err := os.Lstat(tgtPath + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if perm := bakInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("backup permissions in setgid dir got %#o, want 0600", perm)
	}
}

func TestWriteFileAtomicAbortsWhenOwnershipCannotBePreserved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can assign any UID/GID; unassignable ownership abort test requires non-root")
	}
	dir := t.TempDir()
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tgtPath, []byte("ORIGINAL=1\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tgtPath, 0o640); err != nil {
		t.Fatal(err)
	}
	snap, err := openTargetSnapshot(tgtPath, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.close()

	// Request an ownership (uid=0) that a non-root process cannot assign via fchown.
	unassignable := fileOwner{known: true, uid: 0, gid: 0}
	_, _, err = writeFileAtomic(snap.dh, tgtPath, "UPDATED=2\n", 0o640, unassignable, snap.targetACL(), func() error {
		return verifyTargetSnapshot(snap)
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "preserve ownership") {
		t.Fatalf("expected preserve ownership error, got: %v", err)
	}
	got, err := os.ReadFile(tgtPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "ORIGINAL=1\n" {
		t.Fatalf("target was overwritten despite unpreservable ownership: %q", string(got))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != ".env" {
		t.Fatalf("expected no leftover temp files after ownership abort, found: %v", entries)
	}
}

func TestVerifySnapshotDetectsConcurrentOwnershipChange(t *testing.T) {
	g1, g2 := distinctUserGroups(t)
	dir := t.TempDir()
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tgtPath, []byte("A=1\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(tgtPath, -1, g1); err != nil {
		t.Skipf("chown to gid %d unsupported: %v", g1, err)
	}
	snap, err := openTargetSnapshot(tgtPath, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.close()

	if err := os.Chown(tgtPath, -1, g2); err != nil {
		t.Skipf("chown to gid %d unsupported: %v", g2, err)
	}
	if err := verifyTargetSnapshot(snap); err == nil || !strings.Contains(err.Error(), "ownership changed") {
		t.Fatalf("expected ownership changed abort from verifyTargetSnapshot, got: %v", err)
	}
	if err := verifyBeforeTargetWriteFast(snap); err == nil || !strings.Contains(err.Error(), "ownership changed") {
		t.Fatalf("expected ownership changed abort from verifyBeforeTargetWriteFast, got: %v", err)
	}
}
