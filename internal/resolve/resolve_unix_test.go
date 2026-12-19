//go:build unix

package resolve

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestResolveRejectsNonRegularSpecialFiles(t *testing.T) {
	// FIFO as auto-detected target must be rejected (never opened by os.ReadFile).
	dir := t.TempDir()
	touch(t, dir, ".env.example")
	fifoTarget := filepath.Join(dir, ".env")
	if err := syscall.Mkfifo(fifoTarget, 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}
	if _, err := Resolve(Options{Dir: dir}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected non-regular error for auto-detected FIFO target, got: %v", err)
	}
	if _, err := Resolve(Options{Dir: dir, Target: ".env"}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected non-regular error for explicit FIFO target, got: %v", err)
	}

	// FIFO as template must also be rejected.
	dir2 := t.TempDir()
	fifoTemplate := filepath.Join(dir2, ".env.example")
	if err := syscall.Mkfifo(fifoTemplate, 0o600); err != nil {
		t.Skipf("mkfifo unsupported: %v", err)
	}
	if _, err := Resolve(Options{Dir: dir2}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected non-regular error for FIFO template, got: %v", err)
	}
}
