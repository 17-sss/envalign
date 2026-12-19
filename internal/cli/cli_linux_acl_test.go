//go:build linux

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func requireACLTools(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("setfacl"); err != nil {
		t.Skip("setfacl not available")
	}
	if _, err := exec.LookPath("getfacl"); err != nil {
		t.Skip("getfacl not available")
	}
}

func runSetfacl(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("setfacl", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.ToLower(string(out))
		if strings.Contains(msg, "operation not supported") {
			t.Skipf("POSIX ACLs unsupported on temp filesystem: %s", strings.TrimSpace(string(out)))
		}
		t.Fatalf("setfacl %v failed: %v (%s)", args, err, strings.TrimSpace(string(out)))
	}
}

func runGetfacl(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("getfacl", "--numeric", "-p", path).CombinedOutput()
	if err != nil {
		t.Fatalf("getfacl %s failed: %v (%s)", path, err, strings.TrimSpace(string(out)))
	}
	return string(out)
}

func readPathACL(t *testing.T, path string) fileACL {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	acl, err := readFDACL(f)
	if err != nil {
		t.Fatal(err)
	}
	return acl
}

func TestCLISyncInDefaultACLDirectoryDoesNotLeakAccess(t *testing.T) {
	requireACLTools(t)

	dir := t.TempDir()
	runSetfacl(t, "-d", "-m", "u:65534:r--", dir)

	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tplPath, []byte("A=1\nB=2\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgtPath, []byte("A=secret\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	// Ensure existing target has 0640 and NO extended ACL.
	runSetfacl(t, "-b", tgtPath)
	if err := os.Chmod(tgtPath, 0o640); err != nil {
		t.Fatal(err)
	}
	if acl := readPathACL(t, tgtPath); acl.extended {
		t.Fatalf("precondition failed: expected no extended ACL on %s", tgtPath)
	}

	code, _, errOut := runCLI([]string{"sync", "--dir", dir, "--backup"}, "")
	if code != ExitOK {
		t.Fatalf("sync in default-ACL dir failed: code=%d stderr=%q", code, errOut)
	}

	info, err := os.Lstat(tgtPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o640 {
		t.Fatalf("target mode changed: got %#o, want 0640", perm)
	}
	if acl := readPathACL(t, tgtPath); acl.extended {
		t.Fatalf("target inherited extended ACL from parent default ACL:\n%s", runGetfacl(t, tgtPath))
	}
	if gotACL := runGetfacl(t, tgtPath); strings.Contains(gotACL, "user:65534:") {
		t.Fatalf("target leaked read access to UID 65534:\n%s", gotACL)
	}

	// Backup file must remain 0600 with no inherited extended ACL either.
	bakPath := tgtPath + ".bak"
	bakInfo, err := os.Lstat(bakPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := bakInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("backup mode got %#o, want 0600", perm)
	}
	if acl := readPathACL(t, bakPath); acl.extended {
		t.Fatalf("backup inherited extended ACL from parent default ACL:\n%s", runGetfacl(t, bakPath))
	}

	// Creating a brand-new target inside a default-ACL dir must also strip inherited ACLs.
	newTarget := filepath.Join(dir, ".env.new")
	code, _, errOut = runCLI([]string{"sync", tplPath, newTarget}, "")
	if code != ExitOK {
		t.Fatalf("create new target in default-ACL dir failed: code=%d stderr=%q", code, errOut)
	}
	if acl := readPathACL(t, newTarget); acl.extended {
		t.Fatalf("new target inherited extended ACL from parent default ACL:\n%s", runGetfacl(t, newTarget))
	}
}

func TestCLISyncPreservesCustomExtendedACLWithoutExposingGroup(t *testing.T) {
	requireACLTools(t)

	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tplPath, []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgtPath, []byte("A=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tgtPath, 0o600); err != nil {
		t.Fatal(err)
	}
	// Grant named reader UID 65534 r-- while keeping owning group::--- (st_mode becomes 0640 due to mask::r--).
	runSetfacl(t, "-m", "g::---,u:65534:r--", tgtPath)

	beforeACL := readPathACL(t, tgtPath)
	if !beforeACL.extended {
		t.Fatal("precondition failed: expected extended ACL on target")
	}
	beforeInfo, err := os.Lstat(tgtPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := beforeInfo.Mode().Perm(); perm != 0o640 {
		t.Fatalf("precondition failed: expected masked mode 0640, got %#o", perm)
	}

	code, _, errOut := runCLI([]string{"sync", "--dir", dir}, "")
	if code != ExitOK {
		t.Fatalf("sync with custom extended ACL failed: code=%d stderr=%q", code, errOut)
	}

	afterInfo, err := os.Lstat(tgtPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := afterInfo.Mode().Perm(); perm != 0o640 {
		t.Fatalf("target mode changed: got %#o, want 0640", perm)
	}
	afterACL := readPathACL(t, tgtPath)
	if !sameFileACL(beforeACL, afterACL) {
		t.Fatalf("extended ACL was not preserved:\n%s", runGetfacl(t, tgtPath))
	}
	aclText := runGetfacl(t, tgtPath)
	if !strings.Contains(aclText, "group::---") || !strings.Contains(aclText, "user:65534:r--") {
		t.Fatalf("expected group::--- and user:65534:r-- to remain intact:\n%s", aclText)
	}
}

func TestVerifySnapshotDetectsConcurrentACLChange(t *testing.T) {
	requireACLTools(t)

	dir := t.TempDir()
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tgtPath, []byte("A=1\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	runSetfacl(t, "-b", tgtPath)
	if err := os.Chmod(tgtPath, 0o640); err != nil {
		t.Fatal(err)
	}

	snap, err := openTargetSnapshot(tgtPath, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.close()

	// Add an extended ACL while keeping st_mode at 0640 and mtime unchanged.
	runSetfacl(t, "-m", "u:65534:r--", tgtPath)

	if err := verifyTargetSnapshot(snap); err == nil || !strings.Contains(err.Error(), "ACL changed") {
		t.Fatalf("expected ACL changed abort from verifyTargetSnapshot, got: %v", err)
	}
	if err := verifyBeforeTargetWriteFast(snap); err == nil || !strings.Contains(err.Error(), "ACL changed") {
		t.Fatalf("expected ACL changed abort from verifyBeforeTargetWriteFast, got: %v", err)
	}
}

func TestWriteFileAtomicAbortsWhenACLUnrestorable(t *testing.T) {
	dir := t.TempDir()
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tgtPath, []byte("ORIGINAL=1\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	snap, err := openTargetSnapshot(tgtPath, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.close()

	// Malformed POSIX ACL blob must cause fsetxattr to fail and abort replacement cleanly.
	invalidACL := fileACL{
		supported: true,
		extended:  true,
		raw:       []byte{0xff, 0xff, 0xff, 0xff},
	}
	_, _, err = writeFileAtomic(snap.dh, tgtPath, "UPDATED=2\n", 0o640, snap.targetOwner(), invalidACL, func() error {
		return verifyTargetSnapshot(snap)
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "restore POSIX ACL") {
		t.Fatalf("expected restore POSIX ACL error, got: %v", err)
	}
	got, err := os.ReadFile(tgtPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "ORIGINAL=1\n" {
		t.Fatalf("target was overwritten despite ACL restore failure: %q", string(got))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != ".env" {
		t.Fatalf("expected no leftover temp files after ACL restore abort, found: %v", entries)
	}
}
