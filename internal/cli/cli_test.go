package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runCLI(args []string, stdin string) (int, string, string) {
	var out, errBuf bytes.Buffer
	code := Run(args, IO{
		Stdin:  strings.NewReader(stdin),
		Stdout: &out,
		Stderr: &errBuf,
	})
	return code, out.String(), errBuf.String()
}

func TestCLISyncDryRunBackupCheckAndIdempotency(t *testing.T) {
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.template")
	tgtPath := filepath.Join(dir, ".env.local")

	tpl := "# App\nPORT=3000 # dev port\nNEW_KEY=default\n# OPT_KEY=opt-default\n"
	tgt := "PORT=9000\nOPT_KEY=opt-live\nSUPER_SECRET_OLD=do-not-leak-me\n"
	if err := os.WriteFile(tplPath, []byte(tpl), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgtPath, []byte(tgt), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Check fails with exit 1 when missing keys exist and never echoes secret values.
	code, out, errOut := runCLI([]string{"check", "--dir", dir}, "")
	if code != ExitOutOfSync {
		t.Fatalf("check exit=%d, want %d (stdout=%q stderr=%q)", code, ExitOutOfSync, out, errOut)
	}
	if !strings.Contains(out, "+ NEW_KEY (missing)") {
		t.Fatalf("expected missing NEW_KEY in output, got: %q", out)
	}
	if strings.Contains(out, "do-not-leak-me") || strings.Contains(errOut, "do-not-leak-me") {
		t.Fatalf("secret value leaked in output: stdout=%q stderr=%q", out, errOut)
	}

	// 2. Dry-run previews changes without modifying target file.
	code, out, errOut = runCLI([]string{"--dir", dir, "--dry-run"}, "")
	if code != ExitOK {
		t.Fatalf("dry-run exit=%d, want 0 (stderr=%q)", code, errOut)
	}
	if !strings.Contains(out, "dry-run: would update") {
		t.Fatalf("unexpected dry-run output: %q", out)
	}
	afterDry, _ := os.ReadFile(tgtPath)
	if string(afterDry) != tgt {
		t.Fatalf("dry-run modified target file")
	}

	// 3. Real sync with --backup updates target safely and preserves secrets.
	code, out, errOut = runCLI([]string{"sync", "--dir", dir, "--backup"}, "")
	if code != ExitOK {
		t.Fatalf("sync exit=%d, want 0 (stderr=%q)", code, errOut)
	}
	if strings.Contains(out, "do-not-leak-me") || strings.Contains(errOut, "do-not-leak-me") {
		t.Fatalf("secret value leaked on sync: stdout=%q stderr=%q", out, errOut)
	}
	bak, err := os.ReadFile(tgtPath + ".bak")
	if err != nil {
		t.Fatalf("expected backup file: %v", err)
	}
	if string(bak) != tgt {
		t.Fatalf("backup content mismatch: got %q want %q", string(bak), tgt)
	}
	synced, _ := os.ReadFile(tgtPath)
	wantSynced := "# App\nPORT=9000 # dev port\nNEW_KEY=default\nOPT_KEY=opt-live\n\n# --- Extra / Deprecated (not in template) ---\nSUPER_SECRET_OLD=do-not-leak-me\n"
	if string(synced) != wantSynced {
		t.Fatalf("synced content mismatch:\n--- got ---\n%s--- want ---\n%s", string(synced), wantSynced)
	}

	// 4. Non-strict check now passes (exit 0); --strict fails (exit 1) due to extra key.
	code, _, errOut = runCLI([]string{"check", "--dir", dir}, "")
	if code != ExitOK {
		t.Fatalf("check after sync exit=%d, want 0 (stderr=%q)", code, errOut)
	}
	code, out, _ = runCLI([]string{"check", "--strict", "--dir", dir}, "")
	if code != ExitOutOfSync || !strings.Contains(out, "SUPER_SECRET_OLD") {
		t.Fatalf("strict check exit=%d out=%q", code, out)
	}

	// 5. Second sync is a no-op ("already up to date").
	code, out, _ = runCLI([]string{"--dir", dir}, "")
	if code != ExitOK || !strings.Contains(out, "already up to date") {
		t.Fatalf("second sync exit=%d out=%q", code, out)
	}

	// 6. --prune removes extra keys cleanly, then --strict check passes.
	code, _, errOut = runCLI([]string{"--dir", dir, "--prune"}, "")
	if code != ExitOK {
		t.Fatalf("prune sync exit=%d stderr=%q", code, errOut)
	}
	code, _, errOut = runCLI([]string{"check", "--strict", "--dir", dir}, "")
	if code != ExitOK {
		t.Fatalf("strict check after prune exit=%d stderr=%q", code, errOut)
	}
}

func TestCLIInteractivePromptsForAddedKeys(t *testing.T) {
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")

	if err := os.WriteFile(tplPath, []byte("KEEP=default\nFIRST=def1\nSECOND=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgtPath, []byte("KEEP=mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Press Enter on FIRST (keeps def1), enter custom value with # on SECOND.
	code, _, errOut := runCLI([]string{"-i", tplPath, tgtPath}, "\nmy value # literal\n")
	if code != ExitOK {
		t.Fatalf("interactive sync exit=%d stderr=%q", code, errOut)
	}
	got, _ := os.ReadFile(tgtPath)
	want := "KEEP=mine\nFIRST=def1\nSECOND=\"my value # literal\"\n"
	if string(got) != want {
		t.Fatalf("got:\n%q\nwant:\n%q", string(got), want)
	}
}

func TestCLIFlagsAfterPositionalsAndValidationErrors(t *testing.T) {
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tplPath, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Flags after positional args should work seamlessly.
	code, out, errOut := runCLI([]string{tplPath, tgtPath, "--dry-run"}, "")
	if code != ExitOK || !strings.Contains(out, "would create") {
		t.Fatalf("flags after positionals failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// Invalid combinations return ExitError (2).
	badInvocations := [][]string{
		{"--unknown-flag"},
		{"only-one-positional"},
		{"--strict"},
		{"check", "--prune"},
		{"check", "--backup"},
		{"check", "--interactive"},
		{"--template", tplPath, tplPath, tgtPath},
	}
	for _, args := range badInvocations {
		code, _, _ := runCLI(args, "")
		if code != ExitError {
			t.Errorf("args %v: got exit %d, want %d", args, code, ExitError)
		}
	}
}

func TestCLIVersionAndHelp(t *testing.T) {
	code, out, _ := runCLI([]string{"version"}, "")
	if code != ExitOK || !strings.HasPrefix(out, "envalign v") {
		t.Fatalf("version failed: code=%d out=%q", code, out)
	}
	code, out, _ = runCLI([]string{"--help"}, "")
	if code != ExitOK || !strings.Contains(out, "Usage:") {
		t.Fatalf("help failed: code=%d out=%q", code, out)
	}
}
