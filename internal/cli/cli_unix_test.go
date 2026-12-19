//go:build unix

package cli

import (
	"os"
	"path/filepath"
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
	if code != ExitError || !strings.Contains(errOut, "non-regular file") {
		t.Fatalf("expected non-regular backup refusal, got code=%d stderr=%q", code, errOut)
	}
	info, err := os.Lstat(fifoBak)
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("FIFO backup path was altered or removed: info=%v err=%v", info, err)
	}
}
