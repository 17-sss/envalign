package cli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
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
		{"--disallow-empty"},
		{"--diff"},
		{"sync", "--diff"},
		{"--config", ""},
		{"--template", ""},
		{"--target", ""},
		{"--dir", ""},
		{"--template="},
		{"--target="},
		{"--dir="},
		{"", tgtPath},
		{tplPath, ""},
		{"--target", "--dry-run"},
		{"--template", "--check"},
		{"--dir", "--diff"},
		{"--config", "cfg.json", "--template", tplPath},
		{"--config", "cfg.json", tplPath, tgtPath},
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

func TestCLICheckDisallowEmpty(t *testing.T) {
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")

	if err := os.WriteFile(tplPath, []byte("PORT=3000\nAPI_KEY=\n# OPT_TOKEN=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgtPath, []byte("PORT=8080\nAPI_KEY=\nOPT_TOKEN=\"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Regular check passes because all required keys exist.
	code, _, errOut := runCLI([]string{"check", "--dir", dir}, "")
	if code != ExitOK {
		t.Fatalf("regular check exit=%d, want 0 (stderr=%q)", code, errOut)
	}

	// --disallow-empty fails with exit 1 and names both empty keys.
	code, out, errOut := runCLI([]string{"check", "--disallow-empty", "--dir", dir}, "")
	if code != ExitOutOfSync {
		t.Fatalf("disallow-empty check exit=%d, want %d (stdout=%q stderr=%q)", code, ExitOutOfSync, out, errOut)
	}
	if !strings.Contains(out, "! API_KEY (empty value disallowed by --disallow-empty)") {
		t.Fatalf("expected API_KEY empty failure in output: %q", out)
	}
	if !strings.Contains(out, "! OPT_TOKEN (empty value disallowed by --disallow-empty)") {
		t.Fatalf("expected OPT_TOKEN empty failure in output: %q", out)
	}
	if !strings.Contains(out, "empty=2") {
		t.Fatalf("expected empty=2 in summary: %q", out)
	}

	// Once populated, check --disallow-empty passes.
	if err := os.WriteFile(tgtPath, []byte("PORT=8080\nAPI_KEY=live-secret\nOPT_TOKEN=opt-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runCLI([]string{"check", "--disallow-empty", "--dir", dir}, "")
	if code != ExitOK {
		t.Fatalf("populated check exit=%d, want 0 (stdout=%q stderr=%q)", code, out, errOut)
	}
	if strings.Contains(out, "live-secret") || strings.Contains(out, "opt-secret") {
		t.Fatalf("secret leaked in check output: %q", out)
	}
}

func TestCLIDryRunAndCheckMaskedDiff(t *testing.T) {
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")

	tpl := "# Server\nPORT=3000 # default\nNEW_FLAG=true\nSECRET_KEY=\n"
	tgt := "PORT=9999\nSECRET_KEY=super-secret-value\nOLD_KEY=old-secret-value\n"
	if err := os.WriteFile(tplPath, []byte(tpl), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgtPath, []byte(tgt), 0o600); err != nil {
		t.Fatal(err)
	}

	// --dry-run --diff previews masked diff without mutating target.
	code, out, errOut := runCLI([]string{"--dir", dir, "--dry-run", "--diff"}, "")
	if code != ExitOK {
		t.Fatalf("dry-run --diff exit=%d stderr=%q", code, errOut)
	}
	for _, secret := range []string{"9999", "super-secret-value", "old-secret-value"} {
		if strings.Contains(out, secret) || strings.Contains(errOut, secret) {
			t.Fatalf("secret %q leaked in --dry-run --diff: stdout=%q stderr=%q", secret, out, errOut)
		}
	}
	for _, want := range []string{"+# Server", "+PORT=<preserved> # default", "+NEW_FLAG=true", " SECRET_KEY=<preserved>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in --dry-run --diff output:\n%s", want, out)
		}
	}
	afterDry, _ := os.ReadFile(tgtPath)
	if string(afterDry) != tgt {
		t.Fatal("--dry-run --diff modified target file")
	}

	// check --diff exits 1 and also prints masked diff.
	code, out, errOut = runCLI([]string{"check", "--dir", dir, "--diff"}, "")
	if code != ExitOutOfSync {
		t.Fatalf("check --diff exit=%d, want %d (stderr=%q)", code, ExitOutOfSync, errOut)
	}
	if strings.Contains(out, "super-secret-value") || !strings.Contains(out, "+NEW_FLAG=true") {
		t.Fatalf("unexpected check --diff output:\n%s", out)
	}
}

func TestCLIMultiTargetConfigAutoDiscoveryAndExplicitConfig(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	mustWrite("apps/web/.env.example", "PUBLIC_URL=http://localhost:3000\nNEW_WEB_KEY=enabled\n")
	webTarget := mustWrite("apps/web/.env.local", "PUBLIC_URL=http://127.0.0.1:3000\n")
	mustWrite("apps/api/.env.template", "PORT=8080\nAPI_SECRET=\n")
	apiTarget := mustWrite("apps/api/.env", "PORT=9090\nAPI_SECRET=\nEXTRA_API=legacy-secret\n")

	mustWrite(".envalign.json", `{
  "targets": [
    {
      "name": "web",
      "template": "apps/web/.env.example",
      "target": "apps/web/.env.local",
      "backup": true
    },
    {
      "name": "api",
      "dir": "apps/api",
      "strict": true,
      "disallowEmpty": true
    }
  ]
}
`)

	// 1. Auto-discovered check reports BOTH targets (both fail: web missing NEW_WEB_KEY, api empty + extra).
	code, out, errOut := runCLI([]string{"check", "--dir", root}, "")
	if code != ExitOutOfSync {
		t.Fatalf("multi-target check exit=%d, want %d (stdout=%q stderr=%q)", code, ExitOutOfSync, out, errOut)
	}
	if strings.Contains(out, "legacy-secret") {
		t.Fatalf("secret leaked in multi-target check:\n%s", out)
	}
	for _, want := range []string{
		"envalign check [web]:",
		"+ NEW_WEB_KEY (missing)",
		"envalign check [api]:",
		"! API_SECRET (empty value disallowed by --disallow-empty)",
		"~ EXTRA_API (extra key disallowed by --strict)",
		"envalign check: 0/2 targets in sync (2 out of sync)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in multi-target check output:\n%s", want, out)
		}
	}

	// 2. Dry-run --diff previews both targets without writing files.
	code, out, errOut = runCLI([]string{"--dir", root, "--dry-run", "--diff"}, "")
	if code != ExitOK {
		t.Fatalf("multi-target dry-run --diff exit=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "envalign (dry-run): 2 of 2 targets would change") || !strings.Contains(out, "+NEW_WEB_KEY=enabled") {
		t.Fatalf("unexpected multi-target dry-run --diff output:\n%s", out)
	}

	// 3. Sync applies both targets (and respects web's backup:true from config).
	code, out, errOut = runCLI([]string{"sync", "--dir", root}, "")
	if code != ExitOK {
		t.Fatalf("multi-target sync exit=%d stderr=%q", code, errOut)
	}
	if !strings.Contains(out, "envalign: synced 2 of 2 targets (0 already up to date)") {
		t.Fatalf("unexpected multi-target sync output:\n%s", out)
	}
	if _, err := os.Stat(webTarget + ".bak"); err != nil {
		t.Fatalf("expected backup for web target: %v", err)
	}
	if _, err := os.Stat(apiTarget + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("did not expect backup for api target")
	}

	// 4. Populate API_SECRET and prune api extra key via explicit --config, then check passes 2/2.
	if err := os.WriteFile(apiTarget, []byte("PORT=9090\nAPI_SECRET=filled-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runCLI([]string{"check", "--config", filepath.Join(root, ".envalign.json")}, "")
	if code != ExitOK {
		t.Fatalf("multi-target check after fix exit=%d, want 0 (stdout=%q stderr=%q)", code, out, errOut)
	}
	if !strings.Contains(out, "envalign check: 2/2 targets in sync") {
		t.Fatalf("unexpected final check output:\n%s", out)
	}

	// 5. Explicit positional paths bypass auto-discovered .envalign.json.
	singleTpl := mustWrite("single/.env.example", "ONLY=1\n")
	singleTgt := filepath.Join(root, "single/.env")
	code, out, errOut = runCLI([]string{"--dir", root, singleTpl, singleTgt}, "")
	if code != ExitOK || !strings.Contains(out, "created") {
		t.Fatalf("explicit override failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if _, err := os.Stat(singleTgt); err != nil {
		t.Fatalf("expected single target created: %v", err)
	}
}

func TestCLIMultiTargetParseErrorPreventsPartialWrites(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	mustWrite("a/.env.example", "A=1\nNEW_A=2\n")
	targetA := mustWrite("a/.env", "A=keep\n")
	mustWrite("b/.env.example", "BROKEN=\"unterminated\n")
	mustWrite(".envalign.json", `{"targets": [{"dir": "a"}, {"dir": "b"}]}`)

	code, _, errOut := runCLI([]string{"sync", "--dir", root}, "")
	if code != ExitError {
		t.Fatalf("expected ExitError on second target parse failure, got %d (stderr=%q)", code, errOut)
	}
	afterA, _ := os.ReadFile(targetA)
	if string(afterA) != "A=keep\n" {
		t.Fatalf("first target was modified despite second target parse failure: %q", string(afterA))
	}
}

func TestCLIMultiTargetInteractiveSharesStdinAcrossTargets(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	mustWrite("a/.env.example", "A_KEY=\n")
	mustWrite("b/.env.example", "B_KEY=\n")
	mustWrite(".envalign.json", `{"targets": [{"name": "a", "dir": "a"}, {"name": "b", "dir": "b"}]}`)

	code, _, errOut := runCLI([]string{"sync", "--dir", root, "-i"}, "val-a\nval-b\n")
	if code != ExitOK {
		t.Fatalf("multi-target interactive sync failed: code=%d stderr=%q", code, errOut)
	}
	gotA, _ := os.ReadFile(filepath.Join(root, "a/.env"))
	gotB, _ := os.ReadFile(filepath.Join(root, "b/.env"))
	if string(gotA) != "A_KEY=val-a\n" || string(gotB) != "B_KEY=val-b\n" {
		t.Fatalf("interactive multi-target values mismatch: a=%q b=%q", string(gotA), string(gotB))
	}
}

func TestCLIRefusesUnrecognizedTargetSyntaxWithoutLeakingContent(t *testing.T) {
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")
	orig := "PORT=8080\nLOCAL.KEY=do-not-delete-or-leak\n"
	if err := os.WriteFile(tplPath, []byte("PORT=3000\nNEW=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgtPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"sync", "--dir", dir},
		{"--dir", dir, "--dry-run", "--diff"},
		{"check", "--dir", dir},
	} {
		code, out, errOut := runCLI(args, "")
		if code != ExitError {
			t.Fatalf("args %v: got exit %d, want %d (stdout=%q stderr=%q)", args, code, ExitError, out, errOut)
		}
		if !strings.Contains(errOut, "unrecognized syntax on line(s) 2") {
			t.Fatalf("args %v: unexpected stderr %q", args, errOut)
		}
		if strings.Contains(out, "do-not-delete-or-leak") || strings.Contains(errOut, "do-not-delete-or-leak") {
			t.Fatalf("args %v: leaked unknown line content", args)
		}
	}

	after, _ := os.ReadFile(tgtPath)
	if string(after) != orig {
		t.Fatalf("target was modified despite unrecognized syntax: %q", string(after))
	}
}

func TestCLIRefusesBackupCollisionsAndSymlinkBackup(t *testing.T) {
	dir := t.TempDir()
	bakTpl := filepath.Join(dir, ".env.bak")
	tgt := filepath.Join(dir, ".env")
	if err := os.WriteFile(bakTpl, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgt, []byte("A=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Single-target --backup must not overwrite template .env.bak.
	code, _, errOut := runCLI([]string{"sync", "--backup", bakTpl, tgt}, "")
	if code != ExitError || !strings.Contains(errOut, "backup path") {
		t.Fatalf("expected backup collision error, got code=%d stderr=%q", code, errOut)
	}

	// CLI --backup merged with config must also detect collision against second target.
	cfgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfgDir, "a.example"), []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "b.example"), []byte("B=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, ".envalign.json"), []byte(`{
  "targets": [
    {"template": "a.example", "target": ".env"},
    {"template": "b.example", "target": ".env.bak"}
  ]
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCLI([]string{"sync", "--dir", cfgDir, "--backup"}, "")
	if code != ExitError || !strings.Contains(errOut, "backup collides") {
		t.Fatalf("expected multi-target CLI backup collision error, got code=%d stderr=%q", code, errOut)
	}

	// Symlink backup target must be refused without replacing the symlink.
	symDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(symDir, ".env.example"), []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(symDir, ".env"), []byte("A=orig\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	decoy := filepath.Join(symDir, "decoy.txt")
	if err := os.WriteFile(decoy, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(decoy, filepath.Join(symDir, ".env.bak")); err == nil {
		code, _, errOut = runCLI([]string{"sync", "--dir", symDir, "--backup"}, "")
		if code != ExitError || !strings.Contains(errOut, "symlink") {
			t.Fatalf("expected symlink backup refusal, got code=%d stderr=%q", code, errOut)
		}
		gotDecoy, _ := os.ReadFile(decoy)
		if string(gotDecoy) != "keep" {
			t.Fatalf("symlink backup target was modified: %q", string(gotDecoy))
		}
	}
}

type hookReader struct {
	onRead func()
	r      io.Reader
	fired  bool
}

func (h *hookReader) Read(p []byte) (int, error) {
	if !h.fired && h.onRead != nil {
		h.fired = true
		h.onRead()
	}
	return h.r.Read(p)
}

func TestCLIInteractiveAbortsOnConcurrentTargetModificationAndCreation(t *testing.T) {
	// Case 1: existing target modified while waiting for interactive input.
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tplPath, []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgtPath, []byte("A=before\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	code := Run([]string{"sync", "--dir", dir, "-i", "--backup"}, IO{
		Stdin: &hookReader{
			onRead: func() {
				_ = os.WriteFile(tgtPath, []byte("A=edited-concurrently\n"), 0o600)
			},
			r: strings.NewReader("interactive-b\n"),
		},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if code != ExitError || !strings.Contains(errBuf.String(), "changed while envalign was running") {
		t.Fatalf("expected concurrent modification abort, got code=%d stderr=%q", code, errBuf.String())
	}
	got, _ := os.ReadFile(tgtPath)
	if string(got) != "A=edited-concurrently\n" {
		t.Fatalf("concurrent edit was overwritten: %q", string(got))
	}
	if _, err := os.Stat(tgtPath + ".bak"); !os.IsNotExist(err) {
		t.Fatal("stale backup file should not be written when aborting")
	}

	// Case 2: target created concurrently while missing initially.
	dir2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir2, ".env.example"), []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgt2 := filepath.Join(dir2, ".env")
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"sync", "--dir", dir2, "-i"}, IO{
		Stdin: &hookReader{
			onRead: func() {
				_ = os.WriteFile(tgt2, []byte("A=created-elsewhere\n"), 0o600)
			},
			r: strings.NewReader("interactive-a\n"),
		},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if code != ExitError || !strings.Contains(errBuf.String(), "was created while envalign was running") {
		t.Fatalf("expected concurrent creation abort, got code=%d stderr=%q", code, errBuf.String())
	}
	got2, _ := os.ReadFile(tgt2)
	if string(got2) != "A=created-elsewhere\n" {
		t.Fatalf("concurrently created target was overwritten: %q", string(got2))
	}
}

func TestCLIInteractiveAbortsOnPrematureEOF(t *testing.T) {
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tplPath, []byte("FIRST=def1\nSECOND=def2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Empty stdin must abort without creating .env.
	code, _, errOut := runCLI([]string{"sync", "--dir", dir, "-i"}, "")
	if code != ExitError || !strings.Contains(errOut, "unexpected EOF") {
		t.Fatalf("expected EOF error on empty stdin, got code=%d stderr=%q", code, errOut)
	}
	if _, err := os.Stat(tgtPath); !os.IsNotExist(err) {
		t.Fatal("target should not be created after empty-stdin EOF")
	}

	// Only 1 line provided for 2 keys must also abort without writing.
	code, _, errOut = runCLI([]string{"sync", "--dir", dir, "-i"}, "only-first\n")
	if code != ExitError || !strings.Contains(errOut, "unexpected EOF while prompting for SECOND") {
		t.Fatalf("expected EOF error for SECOND, got code=%d stderr=%q", code, errOut)
	}
	if _, err := os.Stat(tgtPath); !os.IsNotExist(err) {
		t.Fatal("target should not be created after partial-stdin EOF")
	}
}

func TestCLIBackupUsesRestrictivePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file mode check not applicable on Windows")
	}
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tplPath, []byte("A=1\nB=2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgtPath, []byte("A=secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tgtPath, 0o644); err != nil {
		t.Fatal(err)
	}

	code, _, errOut := runCLI([]string{"sync", "--dir", dir, "--backup"}, "")
	if code != ExitOK {
		t.Fatalf("sync --backup failed: code=%d stderr=%q", code, errOut)
	}
	bakInfo, err := os.Stat(tgtPath + ".bak")
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if perm := bakInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("backup mode=%#o, want 0600", perm)
	}
}

func TestCLIRefusesUnrecognizedTemplateSyntaxBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	tplPath := filepath.Join(dir, ".env.example")
	tgtPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(tplPath, []byte("PORT=3000\nFOO.BAR=secret-tpl\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"sync", "--dir", dir},
		{"--dir", dir, "--dry-run", "--diff"},
		{"check", "--dir", dir},
	} {
		code, out, errOut := runCLI(args, "")
		if code != ExitError {
			t.Fatalf("args %v: got exit %d, want %d (stdout=%q stderr=%q)", args, code, ExitError, out, errOut)
		}
		if !strings.Contains(errOut, "unrecognized syntax on line(s) 2") {
			t.Fatalf("args %v: unexpected stderr %q", args, errOut)
		}
		if strings.Contains(out, "secret-tpl") || strings.Contains(errOut, "secret-tpl") {
			t.Fatalf("args %v: leaked template unknown line content", args)
		}
	}

	if _, err := os.Stat(tgtPath); !os.IsNotExist(err) {
		t.Fatal("target file should not have been created from invalid template")
	}
}

func TestWriteNewFileAtomicRefusesPreexistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("EXISTING=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, err := writeNewFileAtomic(nil, path, "OVERWRITTEN=2\n", 0o600, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "was created while envalign was running") {
		t.Fatalf("expected atomic creation conflict error, got: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "EXISTING=1\n" {
		t.Fatalf("existing file was clobbered: %q", string(got))
	}
}

func TestWriteFileAtomicInvokesBeforeReplaceHookBeforeRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("ORIGINAL=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := openTargetSnapshot(path, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.close()

	_, _, err = writeFileAtomic(snap.dh, path, "UPDATED=2\n", 0o600, snap.targetOwner(), snap.targetACL(), func() error {
		// Simulate a concurrent edit happening after backup/temp-sync and right before rename.
		if wErr := os.WriteFile(path, []byte("CONCURRENT=3\n"), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		return verifyTargetSnapshot(snap)
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "changed while envalign was running") {
		t.Fatalf("expected pre-rename snapshot abort, got: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "CONCURRENT=3\n" {
		t.Fatalf("concurrent write was overwritten: %q", string(got))
	}
}

func TestCLIRefusesBareCRAndDuplicateTemplateKeysAndMissingParentDir(t *testing.T) {
	// 1. Bare CR in template or target returns ExitError (2).
	dirCR := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirCR, ".env.example"), []byte("A=one\rBAD LINE\rB=two\r"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runCLI([]string{"--dir", dirCR, "--dry-run"}, "")
	if code != ExitError || !strings.Contains(errOut, "bare carriage return") {
		t.Fatalf("expected bare CR error for template, got code=%d stderr=%q", code, errOut)
	}

	dirCRTarget := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirCRTarget, ".env.example"), []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirCRTarget, ".env"), []byte("A=secret\rB=2\r"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCLI([]string{"check", "--dir", dirCRTarget}, "")
	if code != ExitError || !strings.Contains(errOut, "bare carriage return") || strings.Contains(errOut, "secret") {
		t.Fatalf("expected bare CR error without secret leak for target, got code=%d stderr=%q", code, errOut)
	}

	// 2. Duplicate active key in template returns ExitError (2) before writing target.
	dirDup := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirDup, ".env.example"), []byte("A=one\nA=two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCLI([]string{"sync", "--dir", dirDup}, "")
	if code != ExitError || !strings.Contains(errOut, `duplicate active key "A"`) {
		t.Fatalf("expected duplicate active template key error, got code=%d stderr=%q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(dirDup, ".env")); !os.IsNotExist(err) {
		t.Fatal("target should not be created from duplicate-key template")
	}

	// 3. Missing parent dir on second multi-target prevents modifying first target.
	dirMulti := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirMulti, ".env.example"), []byte("A=1\nNEW=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstTarget := filepath.Join(dirMulti, ".env")
	if err := os.WriteFile(firstTarget, []byte("A=keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirMulti, ".envalign.json"), []byte(`{
  "targets": [
    {"template": ".env.example", "target": ".env"},
    {"template": ".env.example", "target": "missing/.env"}
  ]
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCLI([]string{"sync", "--dir", dirMulti}, "")
	if code != ExitError || !strings.Contains(errOut, "parent directory does not exist") {
		t.Fatalf("expected missing parent directory error, got code=%d stderr=%q", code, errOut)
	}
	afterFirst, _ := os.ReadFile(firstTarget)
	if string(afterFirst) != "A=keep\n" {
		t.Fatalf("first target was modified despite second target missing parent dir: %q", string(afterFirst))
	}
}

func TestCLIDotEnvDirectoryConsistentExitErrorAcrossAllModes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env.example"), []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".env"), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"check", "--dir", dir},
		{"--dir", dir, "--dry-run"},
		{"sync", "--dir", dir},
	} {
		code, _, errOut := runCLI(args, "")
		if code != ExitError || !strings.Contains(errOut, "is a directory") {
			t.Fatalf("args %v: expected directory error (exit 2), got code=%d stderr=%q", args, code, errOut)
		}
	}
}

func TestCLIInteractiveAbortsWhenTargetParentDirectoryIsReplaced(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	otherDir := filepath.Join(root, "other")
	movedDir := filepath.Join(root, "app-moved")
	if err := os.Mkdir(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(root, ".env.example")
	if err := os.WriteFile(tplPath, []byte("SECRET=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgtPath := filepath.Join(appDir, ".env")

	var out, errBuf bytes.Buffer
	var renameErr, symlinkErr error
	callbackRan := false
	renamed := false
	code := Run([]string{"sync", "-i", tplPath, tgtPath}, IO{
		Stdin: &hookReader{
			onRead: func() {
				callbackRan = true
				renameErr = os.Rename(appDir, movedDir)
				if renameErr == nil {
					renamed = true
					symlinkErr = os.Symlink(otherDir, appDir)
				}
			},
			r: strings.NewReader("super-secret\n"),
		},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if !callbackRan {
		t.Fatalf("expected interactive prompt callback to run (code=%d stderr=%q)", code, errBuf.String())
	}
	if !renamed {
		if isExpectedOpenDirRenameBlock(renameErr) {
			t.Skipf("Windows prevented renaming directory while directory handle is open: %v", renameErr)
		}
		t.Fatalf("expected parent directory rename to succeed, got: %v", renameErr)
	}
	if symlinkErr != nil {
		t.Skipf("symlink unsupported: %v", symlinkErr)
	}
	if code != ExitError || !strings.Contains(errBuf.String(), "parent directory") {
		t.Fatalf("expected parent directory replacement abort, got code=%d stderr=%q", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(otherDir, ".env")); !os.IsNotExist(err) {
		t.Fatal("secret was written into redirected parent directory")
	}
}

func TestCLIDanglingConfigSymlinkFailsAcrossAllModes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env.example"), []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("A=keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing-config.json"), filepath.Join(dir, ".envalign.json")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	for _, args := range [][]string{
		{"check", "--dir", dir},
		{"--dir", dir, "--dry-run"},
		{"sync", "--dir", dir},
	} {
		code, _, errOut := runCLI(args, "")
		if code != ExitError || !strings.Contains(errOut, "cannot be resolved") {
			t.Fatalf("args %v: expected dangling config symlink error, got code=%d stderr=%q", args, code, errOut)
		}
	}
	got, _ := os.ReadFile(filepath.Join(dir, ".env"))
	if string(got) != "A=keep\n" {
		t.Fatalf("root .env was modified despite dangling config symlink: %q", string(got))
	}
}

func TestBackupWriteAbortsWhenParentDirectoryReplacedBeforeRename(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	otherDir := filepath.Join(root, "other")
	movedDir := filepath.Join(root, "app-moved")
	for _, d := range []string{appDir, otherDir} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tgtPath := filepath.Join(appDir, ".env")
	if err := os.WriteFile(tgtPath, []byte("SECRET=top-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := openTargetSnapshot(tgtPath, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.close()

	backupPath := tgtPath + ".bak"
	var renameErr, symlinkErr error
	callbackRan := false
	renamed := false
	_, _, err = writeFileAtomic(snap.dh, backupPath, "SECRET=top-secret\n", backupFileMode, fileOwner{}, fileACL{}, func() error {
		callbackRan = true
		renameErr = os.Rename(appDir, movedDir)
		if renameErr == nil {
			renamed = true
			symlinkErr = os.Symlink(otherDir, appDir)
		}
		return verifyTargetSnapshot(snap)
	}, nil)
	if !callbackRan {
		t.Fatalf("expected beforeReplace callback to run (err=%v)", err)
	}
	if !renamed {
		if isExpectedOpenDirRenameBlock(renameErr) {
			t.Skipf("Windows prevented renaming directory while directory handle is open: %v", renameErr)
		}
		t.Fatalf("expected parent directory rename to succeed, got: %v", renameErr)
	}
	if symlinkErr != nil {
		t.Skipf("symlink unsupported: %v", symlinkErr)
	}
	if err == nil || !strings.Contains(err.Error(), "parent directory") {
		t.Fatalf("expected backup write to abort on parent replacement, got: %v", err)
	}
	otherEntries, err := os.ReadDir(otherDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(otherEntries) != 0 {
		t.Fatalf("redirected directory should remain untouched, found: %v", otherEntries)
	}
	movedEntries, err := os.ReadDir(movedDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(movedEntries) != 1 || movedEntries[0].Name() != ".env" {
		t.Fatalf("moved directory should have no leftover temp files, found: %v", movedEntries)
	}
}

func TestCLIInteractiveAbortsWhenParentReplacedWithPlainDirectory(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "app")
	movedDir := filepath.Join(root, "app-moved")
	if err := os.Mkdir(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tplPath := filepath.Join(root, ".env.example")
	if err := os.WriteFile(tplPath, []byte("SECRET=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgtPath := filepath.Join(appDir, ".env")

	var out, errBuf bytes.Buffer
	var renameErr, mkdirErr error
	callbackRan := false
	renamed := false
	code := Run([]string{"sync", "-i", tplPath, tgtPath}, IO{
		Stdin: &hookReader{
			onRead: func() {
				callbackRan = true
				renameErr = os.Rename(appDir, movedDir)
				if renameErr == nil {
					renamed = true
					mkdirErr = os.Mkdir(appDir, 0o755)
				}
			},
			r: strings.NewReader("plain-dir-secret\n"),
		},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if !callbackRan {
		t.Fatalf("expected interactive prompt callback to run (code=%d stderr=%q)", code, errBuf.String())
	}
	if !renamed {
		if isExpectedOpenDirRenameBlock(renameErr) {
			t.Skipf("Windows prevented renaming directory while directory handle is open: %v", renameErr)
		}
		t.Fatalf("expected parent directory rename to succeed, got: %v", renameErr)
	}
	if mkdirErr != nil {
		t.Fatalf("failed to create replacement directory: %v", mkdirErr)
	}
	if code != ExitError || !strings.Contains(errBuf.String(), "parent directory") {
		t.Fatalf("expected plain directory replacement abort, got code=%d stderr=%q", code, errBuf.String())
	}
	entries, err := os.ReadDir(appDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("replacement plain directory should remain empty, found: %v", entries)
	}
}

func TestWriteFileAtomicAbortsWhenTargetPermissionsTightenedConcurrently(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission tightening check not applicable on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := openTargetSnapshot(path, true, false)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.close()

	checkedTempPerm := false
	_, _, err = writeFileAtomic(snap.dh, path, "SECRET=1\nNEW=2\n", snap.targetMode(), snap.targetOwner(), snap.targetACL(), func() error {
		// Verify temp file stays strictly 0600 before snapshot verification completes.
		entries, rErr := os.ReadDir(dir)
		if rErr != nil {
			t.Fatal(rErr)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".envalign-") && strings.HasSuffix(entry.Name(), ".tmp") {
				info, sErr := entry.Info()
				if sErr != nil {
					t.Fatal(sErr)
				}
				if perm := info.Mode().Perm(); perm != 0o600 {
					t.Fatalf("temp file permissions widened before verification: got %#o, want 0600", perm)
				}
				checkedTempPerm = true
			}
		}
		// Simulate another process tightening permissions to 0600 before rename.
		if chErr := os.Chmod(path, 0o600); chErr != nil {
			t.Fatal(chErr)
		}
		return verifyTargetSnapshot(snap)
	}, nil)
	if !checkedTempPerm {
		t.Fatal("expected to observe temporary file during beforeReplace verification")
	}
	if err == nil || !strings.Contains(err.Error(), "permissions changed") {
		t.Fatalf("expected permissions-changed abort, got: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("tightened 0600 permissions were weakened to %#o", perm)
	}
}

func TestCLIInteractiveAbortsWhenBackupConcurrentlyCreatedOrModified(t *testing.T) {
	// Case 1: .env.bak created concurrently during -i --backup prompting.
	dir1 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir1, ".env.example"), []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgt1 := filepath.Join(dir1, ".env")
	bak1 := tgt1 + ".bak"
	if err := os.WriteFile(tgt1, []byte("A=keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	code := Run([]string{"sync", "--dir", dir1, "-i", "--backup"}, IO{
		Stdin: &hookReader{
			onRead: func() {
				_ = os.WriteFile(bak1, []byte("CONCURRENT_BACKUP=preserve\n"), 0o600)
			},
			r: strings.NewReader("val-b\n"),
		},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if code != ExitError || !strings.Contains(errBuf.String(), "backup") {
		t.Fatalf("expected concurrent backup creation abort, got code=%d stderr=%q", code, errBuf.String())
	}
	gotBak1, _ := os.ReadFile(bak1)
	if string(gotBak1) != "CONCURRENT_BACKUP=preserve\n" {
		t.Fatalf("concurrently created backup was overwritten: %q", string(gotBak1))
	}
	gotTgt1, _ := os.ReadFile(tgt1)
	if string(gotTgt1) != "A=keep\n" {
		t.Fatalf("target was modified despite concurrent backup creation: %q", string(gotTgt1))
	}

	// Case 2: existing .env.bak modified concurrently during -i --backup prompting.
	dir2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir2, ".env.example"), []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgt2 := filepath.Join(dir2, ".env")
	bak2 := tgt2 + ".bak"
	if err := os.WriteFile(tgt2, []byte("A=keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bak2, []byte("OLD_BAK=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	errBuf.Reset()
	code = Run([]string{"sync", "--dir", dir2, "-i", "--backup"}, IO{
		Stdin: &hookReader{
			onRead: func() {
				_ = os.WriteFile(bak2, []byte("EDITED_BAK=2\n"), 0o600)
			},
			r: strings.NewReader("val-b\n"),
		},
		Stdout: &out,
		Stderr: &errBuf,
	})
	if code != ExitError || !strings.Contains(errBuf.String(), "backup") {
		t.Fatalf("expected concurrent backup edit abort, got code=%d stderr=%q", code, errBuf.String())
	}
	gotBak2, _ := os.ReadFile(bak2)
	if string(gotBak2) != "EDITED_BAK=2\n" {
		t.Fatalf("concurrently edited backup was overwritten: %q", string(gotBak2))
	}
	gotTgt2, _ := os.ReadFile(tgt2)
	if string(gotTgt2) != "A=keep\n" {
		t.Fatalf("target was modified despite concurrent backup edit: %q", string(gotTgt2))
	}
}

func TestDirHandleLstatAndReadEntryTypes(t *testing.T) {
	dir := t.TempDir()
	regPath := filepath.Join(dir, "reg.env")
	if err := os.WriteFile(regPath, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(dir, "subdir")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	dh, err := openDirHandle(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer dh.close()

	// Regular file: lstatEntry and readAndStatEntry return matching SameFile info.
	linfo, err := dh.lstatEntry("reg.env")
	if err != nil || !linfo.Mode().IsRegular() {
		t.Fatalf("expected regular file from lstatEntry, got info=%v err=%v", linfo, err)
	}
	raw, finfo, _, existed, err := dh.readAndStatEntry("reg.env")
	if err != nil || !existed || raw != "A=1\n" || !os.SameFile(linfo, finfo) {
		t.Fatalf("readAndStatEntry mismatch: raw=%q existed=%v same=%v err=%v", raw, existed, os.SameFile(linfo, finfo), err)
	}

	// Nonexistent entry: lstatEntry returns ErrNotExist, readAndStatEntry returns existed=false.
	if _, err := dh.lstatEntry("missing.env"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist for missing.env, got %v", err)
	}
	if _, _, _, existed, err := dh.readAndStatEntry("missing.env"); err != nil || existed {
		t.Fatalf("expected existed=false err=nil for missing.env, got existed=%v err=%v", existed, err)
	}

	// Directory: lstatEntry identifies directory, readAndStatEntry refuses it.
	dinfo, err := dh.lstatEntry("subdir")
	if err != nil || !dinfo.IsDir() {
		t.Fatalf("expected directory from lstatEntry, got info=%v err=%v", dinfo, err)
	}
	if _, _, _, _, err := dh.readAndStatEntry("subdir"); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("expected directory refusal from readAndStatEntry, got %v", err)
	}

	// Symlinks (live and dangling): lstatEntry detects ModeSymlink without following; readAndStatEntry refuses.
	if err := os.Symlink(regPath, filepath.Join(dir, "live-link")); err == nil {
		sinfo, err := dh.lstatEntry("live-link")
		if err != nil || sinfo.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected symlink mode from lstatEntry for live-link, got info=%v err=%v", sinfo, err)
		}
		if _, _, _, _, err := dh.readAndStatEntry("live-link"); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected symlink refusal from readAndStatEntry for live-link, got %v", err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "does-not-exist"), filepath.Join(dir, "dangling-link")); err == nil {
		sinfo, err := dh.lstatEntry("dangling-link")
		if err != nil || sinfo.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected symlink mode from lstatEntry for dangling-link, got info=%v err=%v", sinfo, err)
		}
		if _, _, _, _, err := dh.readAndStatEntry("dangling-link"); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("expected symlink refusal from readAndStatEntry for dangling-link, got %v", err)
		}
	}
}

type hookWriter struct {
	buf     bytes.Buffer
	trigger string
	fired   bool
	onMatch func()
}

func (w *hookWriter) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if !w.fired && strings.Contains(w.buf.String(), w.trigger) {
		w.fired = true
		if w.onMatch != nil {
			w.onMatch()
		}
	}
	return n, err
}

func TestCLIBackupDeletedOrModifiedBeforeTargetWriteAborts(t *testing.T) {
	originalTarget := "A=keep\nOLD_KEY=must-not-be-pruned\n"

	// Case 1: backup deleted right after "backup written" before target replacement.
	dir1 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir1, ".env.example"), []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgt1 := filepath.Join(dir1, ".env")
	bak1 := tgt1 + ".bak"
	if err := os.WriteFile(tgt1, []byte(originalTarget), 0o600); err != nil {
		t.Fatal(err)
	}

	var errBuf1 bytes.Buffer
	out1 := &hookWriter{
		trigger: "backup written",
		onMatch: func() {
			_ = os.Remove(bak1)
		},
	}
	code := Run([]string{"sync", "--dir", dir1, "--backup", "--prune"}, IO{
		Stdin:  strings.NewReader(""),
		Stdout: out1,
		Stderr: &errBuf1,
	})
	if !out1.fired {
		t.Fatalf("expected backup-written hook to fire (code=%d stdout=%q stderr=%q)", code, out1.buf.String(), errBuf1.String())
	}
	if code != ExitError || !strings.Contains(errBuf1.String(), "backup") || !strings.Contains(errBuf1.String(), "removed") {
		t.Fatalf("expected abort when published backup is deleted, got code=%d stderr=%q", code, errBuf1.String())
	}
	got1, _ := os.ReadFile(tgt1)
	if string(got1) != originalTarget {
		t.Fatalf("target was pruned despite published backup deletion: %q", string(got1))
	}

	// Case 2: backup modified right after "backup written" before target replacement.
	dir2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir2, ".env.example"), []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgt2 := filepath.Join(dir2, ".env")
	bak2 := tgt2 + ".bak"
	if err := os.WriteFile(tgt2, []byte(originalTarget), 0o600); err != nil {
		t.Fatal(err)
	}

	var errBuf2 bytes.Buffer
	out2 := &hookWriter{
		trigger: "backup written",
		onMatch: func() {
			_ = os.WriteFile(bak2, []byte("TAMPERED=1\n"), 0o600)
		},
	}
	code = Run([]string{"sync", "--dir", dir2, "--backup", "--prune"}, IO{
		Stdin:  strings.NewReader(""),
		Stdout: out2,
		Stderr: &errBuf2,
	})
	if !out2.fired {
		t.Fatalf("expected backup-written hook to fire (code=%d stdout=%q stderr=%q)", code, out2.buf.String(), errBuf2.String())
	}
	if code != ExitError || !strings.Contains(errBuf2.String(), "backup") {
		t.Fatalf("expected abort when published backup is modified, got code=%d stderr=%q", code, errBuf2.String())
	}
	got2, _ := os.ReadFile(tgt2)
	if string(got2) != originalTarget {
		t.Fatalf("target was pruned despite published backup modification: %q", string(got2))
	}

	// Case 3 (Unix): published backup permissions widened right after "backup written".
	if runtime.GOOS != "windows" {
		dir3 := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir3, ".env.example"), []byte("A=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		tgt3 := filepath.Join(dir3, ".env")
		bak3 := tgt3 + ".bak"
		if err := os.WriteFile(tgt3, []byte(originalTarget), 0o600); err != nil {
			t.Fatal(err)
		}

		var errBuf3 bytes.Buffer
		out3 := &hookWriter{
			trigger: "backup written",
			onMatch: func() {
				_ = os.Chmod(bak3, 0o644)
			},
		}
		code = Run([]string{"sync", "--dir", dir3, "--backup", "--prune"}, IO{
			Stdin:  strings.NewReader(""),
			Stdout: out3,
			Stderr: &errBuf3,
		})
		if !out3.fired {
			t.Fatalf("expected backup-written hook to fire (code=%d stdout=%q stderr=%q)", code, out3.buf.String(), errBuf3.String())
		}
		if code != ExitError || !strings.Contains(errBuf3.String(), "backup") || !strings.Contains(errBuf3.String(), "permissions changed") {
			t.Fatalf("expected abort when published backup permissions change, got code=%d stderr=%q", code, errBuf3.String())
		}
		got3, _ := os.ReadFile(tgt3)
		if string(got3) != originalTarget {
			t.Fatalf("target was pruned despite published backup permission change: %q", string(got3))
		}
	}
}

func TestVerifyBeforeTargetWriteChecksBackupFirstAndDetectsConcurrentTargetEdit(t *testing.T) {
	// Part A: Verify exact check ordering for backup vs target publication.
	dirOrder := t.TempDir()
	tgtOrder := filepath.Join(dirOrder, ".env")
	bakOrder := tgtOrder + ".bak"
	if err := os.WriteFile(tgtOrder, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bakOrder, []byte("OLD=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := openTargetSnapshot(tgtOrder, true, true)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.close()

	var order []string
	t.Cleanup(func() { verifyEntryHook = nil })
	verifyEntryHook = func(kind string) {
		order = append(order, kind)
	}
	if err := verifyBeforeBackupWrite(snap); err != nil {
		t.Fatalf("verifyBeforeBackupWrite failed: %v", err)
	}
	if strings.Join(order, ",") != "target,backup" {
		t.Fatalf("verifyBeforeBackupWrite order = %v, want [target backup]", order)
	}

	order = nil
	if err := verifyBeforeTargetWrite(snap); err != nil {
		t.Fatalf("verifyBeforeTargetWrite failed: %v", err)
	}
	if strings.Join(order, ",") != "backup,target" {
		t.Fatalf("verifyBeforeTargetWrite order = %v, want [backup target]", order)
	}
	verifyEntryHook = nil

	// Part B: Full CLI sync --backup: editing target during the final backup
	// verification right before target replacement must be detected and aborted.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env.example"), []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgt := filepath.Join(dir, ".env")
	if err := os.WriteFile(tgt, []byte("A=keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	edited := false
	armed := false
	verifyEntryHook = func(kind string) {
		if armed && !edited && kind == "backup" {
			edited = true
			// Atomically replace .env while backup verification just finished.
			replacement := filepath.Join(dir, "concurrent-edit.tmp")
			if wErr := os.WriteFile(replacement, []byte("A=keep\nEDITED_DURING_BACKUP_CHECK=1\n"), 0o600); wErr == nil {
				_ = os.Rename(replacement, tgt)
			}
		}
	}

	var errBuf bytes.Buffer
	out := &hookWriter{
		trigger: "backup written",
		onMatch: func() {
			armed = true
		},
	}
	code := Run([]string{"sync", "--dir", dir, "--backup"}, IO{
		Stdin:  strings.NewReader(""),
		Stdout: out,
		Stderr: &errBuf,
	})
	if !edited {
		t.Fatalf("expected target edit during final backup verification (code=%d stderr=%q)", code, errBuf.String())
	}
	if code != ExitError || !strings.Contains(errBuf.String(), "target") {
		t.Fatalf("expected abort on target edit during backup check, got code=%d stderr=%q", code, errBuf.String())
	}
	got, _ := os.ReadFile(tgt)
	if string(got) != "A=keep\nEDITED_DURING_BACKUP_CHECK=1\n" {
		t.Fatalf("concurrent target edit during backup check was overwritten: %q", string(got))
	}
}

func TestWriteAtomicAbortsWhenTempFileReplacedOrTamperedBeforePublish(t *testing.T) {
	findTemp := func(t *testing.T, dir string) string {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".envalign-") && strings.HasSuffix(entry.Name(), ".tmp") {
				return filepath.Join(dir, entry.Name())
			}
		}
		t.Fatal("expected temporary file in directory")
		return ""
	}

	t.Run("replace_before_rename", func(t *testing.T) {
		dir1 := t.TempDir()
		tgt1 := filepath.Join(dir1, ".env")
		if err := os.WriteFile(tgt1, []byte("ORIGINAL=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		snap1, err := openTargetSnapshot(tgt1, true, false)
		if err != nil {
			t.Fatal(err)
		}
		defer snap1.close()

		var replacedTmp1 string
		_, _, err = writeFileAtomic(snap1.dh, tgt1, "UPDATED=2\n", 0o600, snap1.targetOwner(), snap1.targetACL(), func() error {
			replacedTmp1 = findTemp(t, dir1)
			decoy := filepath.Join(dir1, "decoy.tmp")
			if wErr := os.WriteFile(decoy, []byte("OTHER=1\n"), 0o600); wErr != nil {
				t.Fatal(wErr)
			}
			if rErr := os.Rename(decoy, replacedTmp1); rErr != nil {
				if isExpectedOpenDirRenameBlock(rErr) {
					t.Skipf("Windows prevented replacing open temp file: %v", rErr)
				}
				t.Fatal(rErr)
			}
			return verifyTargetSnapshot(snap1)
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "temporary file") || !strings.Contains(err.Error(), "replaced") {
			t.Fatalf("expected replaced temp file abort in writeFileAtomic, got: %v", err)
		}
		got1, _ := os.ReadFile(tgt1)
		if string(got1) != "ORIGINAL=1\n" {
			t.Fatalf("target was overwritten by replaced temp file: %q", string(got1))
		}
		gotDecoy1, err := os.ReadFile(replacedTmp1)
		if err != nil || string(gotDecoy1) != "OTHER=1\n" {
			t.Fatalf("cleanup should not delete unrelated replacement file at temp path: got=%q err=%v", string(gotDecoy1), err)
		}
	})

	t.Run("replace_before_link", func(t *testing.T) {
		dir2 := t.TempDir()
		tgt2 := filepath.Join(dir2, ".env")
		snap2, err := openTargetSnapshot(tgt2, false, false)
		if err != nil {
			t.Fatal(err)
		}
		defer snap2.close()

		_, _, err = writeNewFileAtomic(snap2.dh, tgt2, "CREATED=1\n", 0o600, func() error {
			tmpPath := findTemp(t, dir2)
			decoy := filepath.Join(dir2, "decoy.tmp")
			if wErr := os.WriteFile(decoy, []byte("OTHER=1\n"), 0o600); wErr != nil {
				t.Fatal(wErr)
			}
			if rErr := os.Rename(decoy, tmpPath); rErr != nil {
				if isExpectedOpenDirRenameBlock(rErr) {
					t.Skipf("Windows prevented replacing open temp file: %v", rErr)
				}
				t.Fatal(rErr)
			}
			return verifyTargetSnapshot(snap2)
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "temporary file") || !strings.Contains(err.Error(), "replaced") {
			t.Fatalf("expected replaced temp file abort in writeNewFileAtomic, got: %v", err)
		}
		if _, statErr := os.Lstat(tgt2); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("target should not exist after replaced temp file abort: err=%v", statErr)
		}
	})

	t.Run("chmod_before_publish", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX permission tampering check not applicable on Windows")
		}
		dir3 := t.TempDir()
		tgt3 := filepath.Join(dir3, ".env")
		if err := os.WriteFile(tgt3, []byte("ORIGINAL=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		snap3, err := openTargetSnapshot(tgt3, true, false)
		if err != nil {
			t.Fatal(err)
		}
		defer snap3.close()

		_, _, err = writeFileAtomic(snap3.dh, tgt3, "UPDATED=2\n", 0o600, snap3.targetOwner(), snap3.targetACL(), func() error {
			tmpPath := findTemp(t, dir3)
			if chErr := os.Chmod(tmpPath, 0o644); chErr != nil {
				t.Fatal(chErr)
			}
			return verifyTargetSnapshot(snap3)
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "temporary file") || !strings.Contains(err.Error(), "permissions changed") {
			t.Fatalf("expected temp file permissions abort, got: %v", err)
		}
		got3, _ := os.ReadFile(tgt3)
		if string(got3) != "ORIGINAL=1\n" {
			t.Fatalf("target was overwritten despite temp file permission tamper: %q", string(got3))
		}
	})

	t.Run("post_publish_verification", func(t *testing.T) {
		dir4 := t.TempDir()
		tgt4 := filepath.Join(dir4, ".env")
		other4 := filepath.Join(dir4, "other.env")
		if err := os.WriteFile(tgt4, []byte("EXPECTED=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(other4, []byte("EXPECTED=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dh4, err := openDirHandle(dir4)
		if err != nil {
			t.Fatal(err)
		}
		defer dh4.close()
		otherInfo, err := dh4.lstatEntry("other.env")
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyPublishedEntry(dh4, ".env", tgt4, "EXPECTED=1\n", otherInfo, fileACL{}); err == nil || !strings.Contains(err.Error(), "identity") {
			t.Fatalf("expected post-publish identity mismatch error, got: %v", err)
		}
		tgtInfo, err := dh4.lstatEntry(".env")
		if err != nil {
			t.Fatal(err)
		}
		if err := verifyPublishedEntry(dh4, ".env", tgt4, "DIFFERENT=2\n", tgtInfo, fileACL{}); err == nil || !strings.Contains(err.Error(), "content") {
			t.Fatalf("expected post-publish content mismatch error, got: %v", err)
		}
	})

	t.Run("equal_length_tamper_before_rename", func(t *testing.T) {
		dir5 := t.TempDir()
		tgt5 := filepath.Join(dir5, ".env")
		if err := os.WriteFile(tgt5, []byte("ORIGINAL=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		snap5, err := openTargetSnapshot(tgt5, true, false)
		if err != nil {
			t.Fatal(err)
		}
		defer snap5.close()

		_, _, err = writeFileAtomic(snap5.dh, tgt5, "UPDATED=2\n", 0o600, snap5.targetOwner(), snap5.targetACL(), func() error {
			tmpPath := findTemp(t, dir5)
			f, oErr := os.OpenFile(tmpPath, os.O_WRONLY, 0)
			if oErr != nil {
				if isExpectedOpenDirRenameBlock(oErr) {
					t.Skipf("Windows prevented opening active temp file: %v", oErr)
				}
				t.Fatal(oErr)
			}
			_, wErr := f.WriteAt([]byte("BAD_VAL=9\n"), 0)
			cErr := f.Close()
			if wErr != nil || cErr != nil {
				t.Fatalf("in-place equal-length tamper failed: write=%v close=%v", wErr, cErr)
			}
			return verifyTargetSnapshot(snap5)
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "temporary file") || !strings.Contains(err.Error(), "modified") {
			t.Fatalf("expected equal-length temp tamper abort in writeFileAtomic, got: %v", err)
		}
		got5, _ := os.ReadFile(tgt5)
		if string(got5) != "ORIGINAL=1\n" {
			t.Fatalf("target was overwritten with tampered equal-length temp file: %q", string(got5))
		}
	})

	t.Run("equal_length_tamper_before_link", func(t *testing.T) {
		dir6 := t.TempDir()
		tgt6 := filepath.Join(dir6, ".env")
		snap6, err := openTargetSnapshot(tgt6, false, false)
		if err != nil {
			t.Fatal(err)
		}
		defer snap6.close()

		_, _, err = writeNewFileAtomic(snap6.dh, tgt6, "CREATED=1\n", 0o600, func() error {
			tmpPath := findTemp(t, dir6)
			f, oErr := os.OpenFile(tmpPath, os.O_WRONLY, 0)
			if oErr != nil {
				if isExpectedOpenDirRenameBlock(oErr) {
					t.Skipf("Windows prevented opening active temp file: %v", oErr)
				}
				t.Fatal(oErr)
			}
			_, wErr := f.WriteAt([]byte("BAD_VAL=9\n"), 0)
			cErr := f.Close()
			if wErr != nil || cErr != nil {
				t.Fatalf("in-place equal-length tamper failed: write=%v close=%v", wErr, cErr)
			}
			return verifyTargetSnapshot(snap6)
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "temporary file") || !strings.Contains(err.Error(), "modified") {
			t.Fatalf("expected equal-length temp tamper abort in writeNewFileAtomic, got: %v", err)
		}
		if _, statErr := os.Lstat(tgt6); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("target should not exist after equal-length temp tamper abort: err=%v", statErr)
		}
	})
}

func TestReadAndStatEntryDetectsReplacementDuringRead(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env.example"), []byte("A=1\nB=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tgt := filepath.Join(dir, ".env")
	if err := os.WriteFile(tgt, []byte("A=keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Simulate an editor atomically replacing .env while the final snapshot
	// verification read is in progress (after open+ReadAll, before publish).
	t.Cleanup(func() { readAfterContentHook = nil })
	readCount := 0
	replaced := false
	readAfterContentHook = func(base string) {
		if base != ".env" {
			return
		}
		readCount++
		// 1st read = openTargetSnapshot, 2nd = upfront loop verify,
		// 3rd = per-target verify, 4th = final beforeReplace verify.
		if readCount == 4 && !replaced {
			replaced = true
			replacement := filepath.Join(dir, "editor-save.tmp")
			if wErr := os.WriteFile(replacement, []byte("A=keep\nEDITOR_SAVE=1\n"), 0o600); wErr == nil {
				if rErr := os.Rename(replacement, tgt); rErr != nil {
					if isExpectedOpenDirRenameBlock(rErr) {
						t.Skipf("Windows prevented replacing open target during read: %v", rErr)
					}
					t.Fatal(rErr)
				}
			}
		}
	}

	code, _, errOut := runCLI([]string{"sync", "--dir", dir}, "")
	if !replaced {
		t.Fatalf("expected replacement hook to fire on final verification read (readCount=%d code=%d stderr=%q)", readCount, code, errOut)
	}
	if code != ExitError || !strings.Contains(errOut, "replaced while reading") {
		t.Fatalf("expected abort when target is replaced during final verification read, got code=%d stderr=%q", code, errOut)
	}
	got, _ := os.ReadFile(tgt)
	if string(got) != "A=keep\nEDITOR_SAVE=1\n" {
		t.Fatalf("editor replacement during read was overwritten: %q", string(got))
	}
}

func TestRemoveTempIfSameRefusesNilExpectedAndMismatchedIdentity(t *testing.T) {
	dir := t.TempDir()
	keepPath := filepath.Join(dir, "keep.tmp")
	otherPath := filepath.Join(dir, "other.tmp")
	if err := os.WriteFile(keepPath, []byte("KEEP=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherPath, []byte("OTHER=2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dh, err := openDirHandle(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer dh.close()

	// nil expected FileInfo must never unlink by name.
	removeTempIfSame(dh, "keep.tmp", nil)
	if _, err := os.Lstat(keepPath); err != nil {
		t.Fatalf("removeTempIfSame with nil expected deleted file: %v", err)
	}

	// Mismatched FileInfo must not unlink replacement file.
	otherInfo, err := dh.lstatEntry("other.tmp")
	if err != nil {
		t.Fatal(err)
	}
	removeTempIfSame(dh, "keep.tmp", otherInfo)
	if _, err := os.Lstat(keepPath); err != nil {
		t.Fatalf("removeTempIfSame with mismatched identity deleted file: %v", err)
	}

	// Matching FileInfo unlinks cleanly.
	keepInfo, err := dh.lstatEntry("keep.tmp")
	if err != nil {
		t.Fatal(err)
	}
	removeTempIfSame(dh, "keep.tmp", keepInfo)
	if _, err := os.Lstat(keepPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removeTempIfSame with matching identity should remove file, got err=%v", err)
	}
}

func TestCLIInteractiveAbortsWhenTemplateOrConfigChangesDuringPrompting(t *testing.T) {
	t.Run("template_edited_during_interactive_prune", func(t *testing.T) {
		dir := t.TempDir()
		tplPath := filepath.Join(dir, ".env.example")
		tgtPath := filepath.Join(dir, ".env")
		if err := os.WriteFile(tplPath, []byte("NEW=\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tgtPath, []byte("KEEP=synthetic\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var out, errBuf bytes.Buffer
		code := Run([]string{"sync", "--dir", dir, "--interactive", "--prune"}, IO{
			Stdin: &hookReader{
				onRead: func() {
					_ = os.WriteFile(tplPath, []byte("NEW=\nKEEP=\n"), 0o600)
				},
				r: strings.NewReader("new-val\n"),
			},
			Stdout: &out,
			Stderr: &errBuf,
		})
		if code != ExitError || !strings.Contains(errBuf.String(), "template") || !strings.Contains(errBuf.String(), "rerun envalign") {
			t.Fatalf("expected template change abort with rerun hint, got code=%d stderr=%q", code, errBuf.String())
		}
		got, _ := os.ReadFile(tgtPath)
		if string(got) != "KEEP=synthetic\n" {
			t.Fatalf("KEEP value was pruned despite concurrent template update: %q", string(got))
		}
	})

	t.Run("template_removed_during_interactive", func(t *testing.T) {
		dir := t.TempDir()
		tplPath := filepath.Join(dir, ".env.example")
		tgtPath := filepath.Join(dir, ".env")
		if err := os.WriteFile(tplPath, []byte("NEW=\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tgtPath, []byte("KEEP=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var out, errBuf bytes.Buffer
		code := Run([]string{"sync", "--dir", dir, "-i"}, IO{
			Stdin: &hookReader{
				onRead: func() {
					_ = os.Remove(tplPath)
				},
				r: strings.NewReader("val\n"),
			},
			Stdout: &out,
			Stderr: &errBuf,
		})
		if code != ExitError || !strings.Contains(errBuf.String(), "template") || !strings.Contains(errBuf.String(), "removed") {
			t.Fatalf("expected template removal abort, got code=%d stderr=%q", code, errBuf.String())
		}
		got, _ := os.ReadFile(tgtPath)
		if string(got) != "KEEP=1\n" {
			t.Fatalf("target was modified despite template removal: %q", string(got))
		}
	})

	t.Run("config_edited_during_interactive", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, ".envalign.json")
		tplPath := filepath.Join(dir, ".env.example")
		tgtPath := filepath.Join(dir, ".env")
		if err := os.WriteFile(tplPath, []byte("NEW=\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tgtPath, []byte("KEEP=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		initialCfg := `{"prune": true, "targets": [{"template": ".env.example", "target": ".env"}]}`
		updatedCfg := `{"prune": false, "targets": [{"template": ".env.example", "target": ".env"}]}`
		if err := os.WriteFile(cfgPath, []byte(initialCfg), 0o600); err != nil {
			t.Fatal(err)
		}

		var out, errBuf bytes.Buffer
		code := Run([]string{"sync", "--dir", dir, "-i"}, IO{
			Stdin: &hookReader{
				onRead: func() {
					_ = os.WriteFile(cfgPath, []byte(updatedCfg), 0o600)
				},
				r: strings.NewReader("val\n"),
			},
			Stdout: &out,
			Stderr: &errBuf,
		})
		if code != ExitError || !strings.Contains(errBuf.String(), "config") || !strings.Contains(errBuf.String(), "rerun envalign") {
			t.Fatalf("expected config change abort with rerun hint, got code=%d stderr=%q", code, errBuf.String())
		}
		got, _ := os.ReadFile(tgtPath)
		if string(got) != "KEEP=1\n" {
			t.Fatalf("target was modified despite concurrent config edit: %q", string(got))
		}
	})

	t.Run("symlink_template_retargeted_during_interactive", func(t *testing.T) {
		dir := t.TempDir()
		tpl1 := filepath.Join(dir, "tpl1.env")
		tpl2 := filepath.Join(dir, "tpl2.env")
		linkTpl := filepath.Join(dir, ".env.example")
		tgtPath := filepath.Join(dir, ".env")
		if err := os.WriteFile(tpl1, []byte("NEW=\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tpl2, []byte("NEW=\nKEEP=\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(tpl1, linkTpl); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		if err := os.WriteFile(tgtPath, []byte("KEEP=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var out, errBuf bytes.Buffer
		code := Run([]string{"sync", "--dir", dir, "-i", "--prune"}, IO{
			Stdin: &hookReader{
				onRead: func() {
					_ = os.Remove(linkTpl)
					_ = os.Symlink(tpl2, linkTpl)
				},
				r: strings.NewReader("val\n"),
			},
			Stdout: &out,
			Stderr: &errBuf,
		})
		if code != ExitError || !strings.Contains(errBuf.String(), "template") {
			t.Fatalf("expected symlink template retarget abort, got code=%d stderr=%q", code, errBuf.String())
		}
		got, _ := os.ReadFile(tgtPath)
		if string(got) != "KEEP=1\n" {
			t.Fatalf("target was modified despite symlink template retargeting: %q", string(got))
		}
	})

	t.Run("template_parent_traversal_symlink_changed", func(t *testing.T) {
		dir := t.TempDir()
		aSub := filepath.Join(dir, "a", "sub")
		bSub := filepath.Join(dir, "b", "sub")
		for _, d := range []string{aSub, bSub} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, "a", "t"), []byte("NEW=\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "b", "t"), []byte("NEW=\nKEEP=\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "current")
		if err := os.Symlink(aSub, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		tgtPath := filepath.Join(dir, "target")
		if err := os.WriteFile(tgtPath, []byte("KEEP=local\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var out, errBuf bytes.Buffer
		code := Run([]string{"sync", "--dir", dir, "-i", "--prune", "current/../t", "target"}, IO{
			Stdin: &hookReader{
				onRead: func() {
					_ = os.Remove(link)
					_ = os.Symlink(bSub, link)
				},
				r: strings.NewReader("val\n"),
			},
			Stdout: &out,
			Stderr: &errBuf,
		})
		if code != ExitError || !strings.Contains(errBuf.String(), "template") || !strings.Contains(errBuf.String(), "changed destination") {
			t.Fatalf("expected template traversal destination change abort, got code=%d stderr=%q", code, errBuf.String())
		}
		got, _ := os.ReadFile(tgtPath)
		if string(got) != "KEEP=local\n" {
			t.Fatalf("KEEP=local was pruned despite symlink swap before '..': %q", string(got))
		}
	})

	t.Run("target_parent_traversal_symlink_changed", func(t *testing.T) {
		dir := t.TempDir()
		aSub := filepath.Join(dir, "a", "sub")
		bSub := filepath.Join(dir, "b", "sub")
		for _, d := range []string{aSub, bSub} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		tplPath := filepath.Join(dir, "tpl")
		if err := os.WriteFile(tplPath, []byte("NEW=\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		aOut := filepath.Join(dir, "a", "out")
		bOut := filepath.Join(dir, "b", "out")
		if err := os.WriteFile(aOut, []byte("KEEP=a\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bOut, []byte("KEEP=b\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "current")
		if err := os.Symlink(aSub, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		var out, errBuf bytes.Buffer
		code := Run([]string{"sync", "--dir", dir, "-i", "tpl", "current/../out"}, IO{
			Stdin: &hookReader{
				onRead: func() {
					_ = os.Remove(link)
					_ = os.Symlink(bSub, link)
				},
				r: strings.NewReader("val\n"),
			},
			Stdout: &out,
			Stderr: &errBuf,
		})
		if code != ExitError || !strings.Contains(errBuf.String(), "target") || !strings.Contains(errBuf.String(), "changed destination") {
			t.Fatalf("expected target traversal destination change abort, got code=%d stderr=%q", code, errBuf.String())
		}
		gotA, _ := os.ReadFile(aOut)
		gotB, _ := os.ReadFile(bOut)
		if string(gotA) != "KEEP=a\n" || string(gotB) != "KEEP=b\n" {
			t.Fatalf("target modified despite symlink swap before '..': a=%q b=%q", string(gotA), string(gotB))
		}
	})

	t.Run("config_parent_traversal_symlink_changed", func(t *testing.T) {
		dir := t.TempDir()
		aSub := filepath.Join(dir, "a", "sub")
		bSub := filepath.Join(dir, "b", "sub")
		for _, d := range []string{aSub, bSub} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		cfgContent := `{"prune": true, "targets": [{"template": ".env.example", "target": ".env"}]}`
		for _, sub := range []string{"a", "b"} {
			if err := os.WriteFile(filepath.Join(dir, sub, ".envalign.json"), []byte(cfgContent), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, sub, ".env.example"), []byte("NEW=\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, sub, ".env"), []byte("KEEP="+sub+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		link := filepath.Join(dir, "current")
		if err := os.Symlink(aSub, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		var out, errBuf bytes.Buffer
		code := Run([]string{"sync", "--dir", dir, "-i", "--config", "current/../.envalign.json"}, IO{
			Stdin: &hookReader{
				onRead: func() {
					_ = os.Remove(link)
					_ = os.Symlink(bSub, link)
				},
				r: strings.NewReader("val\n"),
			},
			Stdout: &out,
			Stderr: &errBuf,
		})
		if code != ExitError || !strings.Contains(errBuf.String(), "config") || !strings.Contains(errBuf.String(), "changed destination") {
			t.Fatalf("expected config traversal destination change abort, got code=%d stderr=%q", code, errBuf.String())
		}
		gotA, _ := os.ReadFile(filepath.Join(dir, "a", ".env"))
		gotB, _ := os.ReadFile(filepath.Join(dir, "b", ".env"))
		if string(gotA) != "KEEP=a\n" || string(gotB) != "KEEP=b\n" {
			t.Fatalf("targets modified despite config traversal symlink swap: a=%q b=%q", string(gotA), string(gotB))
		}
	})

	t.Run("dir_parent_traversal_symlink_changed", func(t *testing.T) {
		dir := t.TempDir()
		aSub := filepath.Join(dir, "a", "sub")
		bSub := filepath.Join(dir, "b", "sub")
		for _, d := range []string{aSub, bSub} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, sub := range []string{"a", "b"} {
			if err := os.WriteFile(filepath.Join(dir, sub, ".env.example"), []byte("NEW=\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, sub, ".env"), []byte("KEEP="+sub+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		link := filepath.Join(dir, "current")
		if err := os.Symlink(aSub, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		var out, errBuf bytes.Buffer
		rawDir := dir + string(os.PathSeparator) + "current" + string(os.PathSeparator) + ".."
		code := Run([]string{"sync", "--dir", rawDir, "-i", "--prune"}, IO{
			Stdin: &hookReader{
				onRead: func() {
					_ = os.Remove(link)
					_ = os.Symlink(bSub, link)
				},
				r: strings.NewReader("val\n"),
			},
			Stdout: &out,
			Stderr: &errBuf,
		})
		if code != ExitError || !strings.Contains(errBuf.String(), "changed destination") {
			t.Fatalf("expected --dir traversal destination change abort, got code=%d stderr=%q", code, errBuf.String())
		}
		gotA, _ := os.ReadFile(filepath.Join(dir, "a", ".env"))
		gotB, _ := os.ReadFile(filepath.Join(dir, "b", ".env"))
		if string(gotA) != "KEEP=a\n" || string(gotB) != "KEEP=b\n" {
			t.Fatalf("targets modified despite --dir traversal symlink swap: a=%q b=%q", string(gotA), string(gotB))
		}
	})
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

	t.Setenv("ENVALIGN_INVOKED_AS", "envalign-cli")
	code, out, _ = runCLI([]string{"--help"}, "")
	if code != ExitOK || !strings.Contains(out, "envalign-cli [sync]") || !strings.Contains(out, "envalign-cli check") {
		t.Fatalf("expected envalign-cli in help usage, got code=%d out=%q", code, out)
	}
	code, _, errOut := runCLI([]string{"--unknown-flag"}, "")
	if code != ExitError || !strings.Contains(errOut, "Run 'envalign-cli help' for usage.") {
		t.Fatalf("expected envalign-cli help hint on error, got code=%d stderr=%q", code, errOut)
	}

	// Untrusted values must fall back safely to the default command name.
	t.Setenv("ENVALIGN_INVOKED_AS", "evil\ncommand")
	code, out, _ = runCLI([]string{"--help"}, "")
	if code != ExitOK || strings.Contains(out, "evil") || !strings.Contains(out, "envalign [sync]") {
		t.Fatalf("expected untrusted ENVALIGN_INVOKED_AS to fall back to envalign, got code=%d out=%q", code, out)
	}
}
