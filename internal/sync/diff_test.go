package sync

import (
	"math/rand"
	"strings"
	"testing"
)

func TestMaskedDiffHidesAllTargetSecretsWhileShowingLayoutAndAdditions(t *testing.T) {
	templateSrc := strings.Join([]string{
		"# --- Server ---",
		"PORT=3000 # default dev port",
		"NEW_FLAG=false",
		"# REDIS_URL=redis://localhost:6379",
		"API_KEY=",
		"PEM_KEY=\"\"",
		"",
	}, "\n")

	targetSrc := strings.Join([]string{
		"PORT=8080",
		"# REDIS_URL=redis://localhost:6379",
		"API_KEY=sk_live_top_secret_987654",
		"PEM_KEY=\"-----BEGIN KEY-----\nPRIVATE_PAYLOAD_DO_NOT_LEAK\n-----END KEY-----\"",
		"# OLD_COMMENTED_SECRET=commented_secret_abc",
		"LEGACY_SECRET=legacy_secret_xyz",
		"BAD LINE SECRET_PAYLOAD",
		"",
	}, "\n")

	res := Sync(mustParse(t, templateSrc), mustParse(t, targetSrc), Options{})
	diff := res.MaskedDiff(".env")

	if diff == "" {
		t.Fatal("expected non-empty masked diff")
	}

	forbidden := []string{
		"8080",
		"sk_live_top_secret_987654",
		"PRIVATE_PAYLOAD_DO_NOT_LEAK",
		"BEGIN KEY",
		"commented_secret_abc",
		"legacy_secret_xyz",
		"SECRET_PAYLOAD",
	}
	for _, secret := range forbidden {
		if strings.Contains(diff, secret) {
			t.Fatalf("secret %q leaked in masked diff:\n%s", secret, diff)
		}
	}

	expectedFragments := []string{
		"--- .env\n+++ .env\n",
		"+# --- Server ---\n",
		"+PORT=<preserved> # default dev port\n",
		"+NEW_FLAG=false\n",
		" # REDIS_URL=redis://localhost:6379\n",
		" API_KEY=<preserved>\n",
		" PEM_KEY=<preserved>\n",
		"+" + ExtraSectionHeader + "\n",
		" # OLD_COMMENTED_SECRET=<redacted>\n",
		" LEGACY_SECRET=<preserved>\n",
		" <redacted unknown line>\n",
	}
	for _, frag := range expectedFragments {
		if !strings.Contains(diff, frag) {
			t.Fatalf("expected fragment %q in diff:\n%s", frag, diff)
		}
	}
}

func TestMaskedDiffPrunedKeysUseRedactedMask(t *testing.T) {
	templateDoc := mustParse(t, "A=1\n")
	targetDoc := mustParse(t, "A=keep-secret\nOLD=prune-secret\n")

	res := Sync(templateDoc, targetDoc, Options{Prune: true})
	diff := res.MaskedDiff(".env")

	if strings.Contains(diff, "keep-secret") || strings.Contains(diff, "prune-secret") {
		t.Fatalf("secret leaked in pruned diff:\n%s", diff)
	}
	if !strings.Contains(diff, " A=<preserved>\n") {
		t.Fatalf("expected preserved context line for A, got:\n%s", diff)
	}
	if !strings.Contains(diff, "-OLD=<redacted>\n") {
		t.Fatalf("expected redacted deletion line for OLD, got:\n%s", diff)
	}
}

func TestMaskedDiffNilTargetUsesDevNullHeader(t *testing.T) {
	templateDoc := mustParse(t, "# App\nPORT=3000\n")
	res := Sync(templateDoc, nil, Options{})
	diff := res.MaskedDiff("apps/web/.env")

	want := strings.Join([]string{
		"--- /dev/null",
		"+++ apps/web/.env",
		"@@ -0,0 +1,2 @@",
		"+# App",
		"+PORT=3000",
		"",
	}, "\n")
	if diff != want {
		t.Fatalf("diff mismatch:\n--- got ---\n%s--- want ---\n%s", diff, want)
	}
}

func TestMaskedDiffUnchangedReturnsEmpty(t *testing.T) {
	templateDoc := mustParse(t, "A=1\nB=2\n")
	targetDoc := mustParse(t, "A=custom1\nB=custom2\n")

	res := Sync(templateDoc, targetDoc, Options{})
	if res.Changed {
		t.Fatal("expected Changed=false")
	}
	if diff := res.MaskedDiff(".env"); diff != "" {
		t.Fatalf("expected empty diff when unchanged, got:\n%s", diff)
	}
}

func TestMaskedDiffTrailingNewlineChange(t *testing.T) {
	templateDoc := mustParse(t, "A=1\n")
	targetDoc := mustParse(t, "A=secret") // no trailing newline

	res := Sync(templateDoc, targetDoc, Options{})
	if !res.Changed {
		t.Fatal("expected Changed=true when trailing newline added")
	}
	diff := res.MaskedDiff(".env")
	if strings.Contains(diff, "secret") {
		t.Fatalf("secret leaked in trailing-newline diff:\n%s", diff)
	}
	want := strings.Join([]string{
		"--- .env",
		"+++ .env",
		"@@ -1 +1 @@",
		"-A=<preserved>",
		`\ No newline at end of file`,
		"+A=<preserved>",
		"",
	}, "\n")
	if diff != want {
		t.Fatalf("trailing newline diff mismatch:\n--- got ---\n%s--- want ---\n%s", diff, want)
	}
}

func TestMaskedDiffSeparatesDistantHunks(t *testing.T) {
	var tplLines, tgtLines []string
	tplLines = append(tplLines, "TOP_NEW=1")
	for i := 1; i <= 10; i++ {
		line := "K" + string(rune('A'+i-1)) + "=val"
		tplLines = append(tplLines, line)
		tgtLines = append(tgtLines, line)
	}
	tplLines = append(tplLines, "BOTTOM_NEW=2")

	res := Sync(
		mustParse(t, strings.Join(tplLines, "\n")+"\n"),
		mustParse(t, strings.Join(tgtLines, "\n")+"\n"),
		Options{},
	)
	diff := res.MaskedDiff(".env")
	if count := strings.Count(diff, "@@ "); count != 2 {
		t.Fatalf("expected 2 separate hunks, got %d:\n%s", count, diff)
	}
}

func TestMaskedDiffRedactsLocalCommentsAndInlineComments(t *testing.T) {
	templateDoc := mustParse(t, "# Public Header\nA=1 # public note\nEMPTY=\n")
	targetDoc := mustParse(t, strings.Join([]string{
		"# token = synthetic_lower",
		"# API-KEY=synthetic_hyphen",
		"# backup password is hunter2",
		"A=secret_val # local inline secret_inline",
		"EMPTY= # empty inline secret_empty_inline",
		"",
	}, "\n"))

	for _, prune := range []bool{false, true} {
		res := Sync(templateDoc, targetDoc, Options{Prune: prune})
		diff := res.MaskedDiff(".env")
		if diff == "" {
			t.Fatalf("prune=%v: expected non-empty diff", prune)
		}
		for _, leaked := range []string{
			"synthetic_lower",
			"synthetic_hyphen",
			"hunter2",
			"secret_val",
			"secret_inline",
			"secret_empty_inline",
		} {
			if strings.Contains(diff, leaked) {
				t.Fatalf("prune=%v: leaked %q in diff:\n%s", prune, leaked, diff)
			}
		}
		if !strings.Contains(diff, "# <redacted local comment>") {
			t.Fatalf("prune=%v: expected redacted local comment marker in diff:\n%s", prune, diff)
		}
		if !strings.Contains(diff, "A=<preserved> # <redacted comment>") {
			t.Fatalf("prune=%v: expected redacted inline comment in diff:\n%s", prune, diff)
		}
	}
}

func TestComputeDiffOpsReconstructsTargetAcrossRandomInputs(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	alphabet := []string{"A", "B", "C", "D", "E", "F"}

	for trial := 0; trial < 500; trial++ {
		n := rng.Intn(18)
		m := rng.Intn(18)
		a := make([]string, n)
		b := make([]string, m)
		for i := range a {
			a[i] = alphabet[rng.Intn(len(alphabet))]
		}
		for j := range b {
			b[j] = alphabet[rng.Intn(len(alphabet))]
		}

		ops := computeDiffOps(a, b)
		var rebuiltOld, rebuiltNew []string
		for _, op := range ops {
			switch op.kind {
			case opEqual:
				rebuiltOld = append(rebuiltOld, op.line)
				rebuiltNew = append(rebuiltNew, op.line)
			case opDelete:
				rebuiltOld = append(rebuiltOld, op.line)
			case opInsert:
				rebuiltNew = append(rebuiltNew, op.line)
			}
		}
		if strings.Join(rebuiltOld, ",") != strings.Join(a, ",") {
			t.Fatalf("trial %d: old mismatch got %v want %v", trial, rebuiltOld, a)
		}
		if strings.Join(rebuiltNew, ",") != strings.Join(b, ",") {
			t.Fatalf("trial %d: new mismatch got %v want %v", trial, rebuiltNew, b)
		}
	}
}

func TestComputeDiffOpsFallsBackCleanlyWhenTraceBudgetExceeded(t *testing.T) {
	a := []string{"HEAD", "OLD_1", "OLD_2", "OLD_3", "OLD_4", "TAIL"}
	b := []string{"HEAD", "NEW_1", "NEW_2", "NEW_3", "NEW_4", "TAIL"}

	ops := computeDiffOpsWithBudget(a, b, 10)
	var rebuiltOld, rebuiltNew []string
	for _, op := range ops {
		switch op.kind {
		case opEqual:
			rebuiltOld = append(rebuiltOld, op.line)
			rebuiltNew = append(rebuiltNew, op.line)
		case opDelete:
			rebuiltOld = append(rebuiltOld, op.line)
		case opInsert:
			rebuiltNew = append(rebuiltNew, op.line)
		}
	}
	if strings.Join(rebuiltOld, ",") != strings.Join(a, ",") {
		t.Fatalf("fallback old mismatch: got %v want %v", rebuiltOld, a)
	}
	if strings.Join(rebuiltNew, ",") != strings.Join(b, ",") {
		t.Fatalf("fallback new mismatch: got %v want %v", rebuiltNew, b)
	}
	// Common prefix and suffix must remain unchanged even under fallback.
	if ops[0].kind != opEqual || ops[0].line != "HEAD" || ops[len(ops)-1].kind != opEqual || ops[len(ops)-1].line != "TAIL" {
		t.Fatalf("expected prefix/suffix preserved in fallback, got %+v", ops)
	}
}

func TestMaskedDiffDistinguishesHiddenWhitespaceChangeFromBOMOrLineEndings(t *testing.T) {
	templateDoc := mustParse(t, "A=1\n")
	targetDoc := mustParse(t, "A=secret   \n")

	res := Sync(templateDoc, targetDoc, Options{})
	if !res.Changed {
		t.Fatal("expected Changed=true when trailing whitespace after unquoted value is normalized")
	}
	diff := res.MaskedDiff(".env")
	if strings.Contains(diff, "secret") {
		t.Fatalf("secret leaked in diff:\n%s", diff)
	}
	if strings.Contains(diff, "BOM or line endings") {
		t.Fatalf("diff falsely claimed BOM/line-ending change:\n%s", diff)
	}
	if !strings.Contains(diff, "changes hidden by masking or whitespace normalization") {
		t.Fatalf("expected accurate masked-change notice in diff:\n%s", diff)
	}
}
