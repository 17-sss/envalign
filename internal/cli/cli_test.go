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
		{"--disallow-empty"},
		{"--diff"},
		{"sync", "--diff"},
		{"--config", ""},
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
