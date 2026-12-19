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
