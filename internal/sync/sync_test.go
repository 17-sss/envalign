package sync

import (
	"strings"
	"testing"

	"github.com/17-sss/envalign/internal/dotenv"
)

func mustParse(t *testing.T, src string) *dotenv.Document {
	t.Helper()
	doc, err := dotenv.Parse(src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	return doc
}

func TestSyncPreservesValuesLayoutCommentedOptionalsAndExtrasIdempotently(t *testing.T) {
	templateSrc := strings.Join([]string{
		"# --- Server ---",
		"PORT=3000 # default dev port",
		"HOST=localhost",
		"NEW_FEATURE_FLAG=false",
		"",
		"# --- Optional Cache ---",
		"# REDIS_URL=redis://localhost:6379",
		"# SENTRY_DSN=",
		"",
		"# --- Secrets ---",
		"API_KEY=replace-me",
		"PEM_KEY=\"\"",
		"",
	}, "\n")

	targetSrc := strings.Join([]string{
		"HOST=0.0.0.0 # custom bind",
		"PORT=8080",
		"API_KEY=",
		"REDIS_URL=redis://127.0.0.1:6380",
		"PEM_KEY=\"-----BEGIN KEY-----\nSECRET_LINE\n-----END KEY-----\"",
		"LEGACY_TOKEN=keep-this-safe",
		"",
	}, "\n")

	templateDoc := mustParse(t, templateSrc)
	targetDoc := mustParse(t, targetSrc)

	res := Sync(templateDoc, targetDoc, Options{})

	want := strings.Join([]string{
		"# --- Server ---",
		"PORT=8080 # default dev port",
		"HOST=0.0.0.0 # custom bind",
		"NEW_FEATURE_FLAG=false",
		"",
		"# --- Optional Cache ---",
		"REDIS_URL=redis://127.0.0.1:6380",
		"# SENTRY_DSN=",
		"",
		"# --- Secrets ---",
		"API_KEY=",
		"PEM_KEY=\"-----BEGIN KEY-----\nSECRET_LINE\n-----END KEY-----\"",
		"",
		ExtraSectionHeader,
		"LEGACY_TOKEN=keep-this-safe",
		"",
	}, "\n")

	if res.Output != want {
		t.Fatalf("sync output mismatch:\n--- got ---\n%s--- want ---\n%s", res.Output, want)
	}
	if !res.Changed {
		t.Fatal("expected Changed=true on first sync")
	}
	if len(res.Added) != 1 || res.Added[0].Key != "NEW_FEATURE_FLAG" {
		t.Fatalf("unexpected Added: %+v", res.Added)
	}
	if len(res.Extra) != 1 || res.Extra[0].Key != "LEGACY_TOKEN" {
		t.Fatalf("unexpected Extra: %+v", res.Extra)
	}
	if len(res.Kept) != 5 {
		t.Fatalf("expected 5 kept keys (PORT, HOST, REDIS_URL, API_KEY, PEM_KEY), got %+v", res.Kept)
	}

	// Second run on the generated output must be 100% byte-for-byte idempotent
	// and must NOT duplicate ExtraSectionHeader.
	secondTarget := mustParse(t, res.Output)
	second := Sync(templateDoc, secondTarget, Options{})
	if second.Output != res.Output {
		t.Fatalf("second sync was not idempotent:\n--- first ---\n%s--- second ---\n%s", res.Output, second.Output)
	}
	if second.Changed {
		t.Fatal("expected Changed=false on second sync")
	}
	if len(second.Added) != 0 {
		t.Fatalf("expected 0 added on second sync, got %+v", second.Added)
	}
	if !second.InSync(false) {
		t.Fatal("expected InSync(strict=false)=true when only extra keys remain")
	}
	if second.InSync(true) {
		t.Fatal("expected InSync(strict=true)=false when extra keys remain")
	}
}

func TestSyncPruneRemovesTargetOnlyKeys(t *testing.T) {
	templateDoc := mustParse(t, "A=1\n")
	targetDoc := mustParse(t, "A=custom\nOLD_KEY=legacy\n")

	res := Sync(templateDoc, targetDoc, Options{Prune: true})
	if res.Output != "A=custom\n" {
		t.Fatalf("unexpected pruned output: %q", res.Output)
	}
	if len(res.Pruned) != 1 || res.Pruned[0].Key != "OLD_KEY" {
		t.Fatalf("unexpected pruned list: %+v", res.Pruned)
	}
	if len(res.Extra) != 0 {
		t.Fatalf("expected no extra keys when pruned, got %+v", res.Extra)
	}
}

func TestSyncNilTargetCreatesFromTemplate(t *testing.T) {
	templateSrc := "# header\nFOO=bar\n"
	templateDoc := mustParse(t, templateSrc)

	res := Sync(templateDoc, nil, Options{})
	if res.TargetExists {
		t.Fatal("expected TargetExists=false")
	}
	if !res.HasMissing() || res.InSync(false) {
		t.Fatal("expected nil target to be out of sync")
	}
	if res.Output != templateSrc {
		t.Fatalf("got %q, want %q", res.Output, templateSrc)
	}
	if len(res.Added) != 1 || res.Added[0].Key != "FOO" {
		t.Fatalf("unexpected Added: %+v", res.Added)
	}
}

func TestSyncInteractiveOverridesQuoteSafely(t *testing.T) {
	templateDoc := mustParse(t, "SIMPLE=placeholder\nWITH_HASH=placeholder # note\n")
	targetDoc := mustParse(t, "")

	res := Sync(templateDoc, targetDoc, Options{
		Overrides: map[string]string{
			"SIMPLE":    "sk_test_123",
			"WITH_HASH": "val # with comment char",
		},
	})

	want := "SIMPLE=sk_test_123\nWITH_HASH=\"val # with comment char\" # note\n"
	if res.Output != want {
		t.Fatalf("got:\n%q\nwant:\n%q", res.Output, want)
	}
	// Ensure re-parsing recovers the exact logical value.
	reparsed := mustParse(t, res.Output)
	if got := reparsed.ActiveAssignments()["WITH_HASH"].Value; got != "val # with comment char" {
		t.Fatalf("re-parsed value mismatch: got %q", got)
	}
}

func TestSyncPreservesEmptyTargetValueEvenWithTemplateDefaultAndInlineComment(t *testing.T) {
	templateDoc := mustParse(t, "TOKEN=default-token # required\n")
	targetDoc := mustParse(t, "TOKEN=\n")

	res := Sync(templateDoc, targetDoc, Options{})
	if res.Output != "TOKEN= # required\n" {
		t.Fatalf("got %q, want %q", res.Output, "TOKEN= # required\n")
	}
	reparsed := mustParse(t, res.Output)
	entry := reparsed.ActiveAssignments()["TOKEN"]
	if entry.Value != "" || entry.InlineComment != " # required" {
		t.Fatalf("re-parsed entry mismatch: %+v", entry)
	}
}

func TestSyncPreservesTargetCRLF(t *testing.T) {
	templateDoc := mustParse(t, "A=1\nB=2\n")
	targetDoc := mustParse(t, "A=10\r\n")

	res := Sync(templateDoc, targetDoc, Options{})
	if res.Output != "A=10\r\nB=2\r\n" {
		t.Fatalf("expected CRLF preservation, got %q", res.Output)
	}
}

func TestSyncTracksEmptyValuesAndCheckOptions(t *testing.T) {
	templateDoc := mustParse(t, strings.Join([]string{
		"REQUIRED_EMPTY=",
		"REQUIRED_QUOTED_EMPTY=default",
		"REQUIRED_SPACE=default",
		"REQUIRED_OK=default",
		"MISSING_EMPTY=",
		"# OPTIONAL_UNCOMMENTED_EMPTY=opt",
		"# OPTIONAL_STILL_COMMENTED=",
		"",
	}, "\n"))

	targetDoc := mustParse(t, strings.Join([]string{
		"REQUIRED_EMPTY=",
		"REQUIRED_QUOTED_EMPTY=\"\"",
		"REQUIRED_SPACE=\" \"",
		"REQUIRED_OK=live-value",
		"OPTIONAL_UNCOMMENTED_EMPTY=''",
		"EXTRA_EMPTY=",
		"",
	}, "\n"))

	res := Sync(templateDoc, targetDoc, Options{})

	// Only present template keys (active or uncommented optional) with empty Value are reported.
	// MISSING_EMPTY is reported in Added (missing), REQUIRED_SPACE is non-empty (" "),
	// EXTRA_EMPTY is not in template.
	wantEmpty := []string{"REQUIRED_EMPTY", "REQUIRED_QUOTED_EMPTY", "OPTIONAL_UNCOMMENTED_EMPTY"}
	if len(res.Empty) != len(wantEmpty) {
		t.Fatalf("Empty=%+v, want %v", res.Empty, wantEmpty)
	}
	for i, key := range wantEmpty {
		if res.Empty[i].Key != key {
			t.Fatalf("Empty[%d]=%q, want %q", i, res.Empty[i].Key, key)
		}
	}
	if !res.Empty[2].Uncommented {
		t.Fatalf("expected OPTIONAL_UNCOMMENTED_EMPTY to have Uncommented=true: %+v", res.Empty[2])
	}

	// Satisfies checks with all required keys present.
	fullTarget := mustParse(t, "REQUIRED_EMPTY=\nREQUIRED_QUOTED_EMPTY=\"\"\nREQUIRED_SPACE=\" \"\nREQUIRED_OK=ok\nMISSING_EMPTY=set\nOPTIONAL_UNCOMMENTED_EMPTY=\n")
	fullRes := Sync(templateDoc, fullTarget, Options{})
	if !fullRes.Satisfies(CheckOptions{}) {
		t.Fatal("expected Satisfies({}) to pass when empty values are allowed")
	}
	if fullRes.Satisfies(CheckOptions{DisallowEmpty: true}) {
		t.Fatal("expected Satisfies({DisallowEmpty: true}) to fail when empty values exist")
	}
	if got := fullRes.FormatCheckSummaryLine(CheckOptions{DisallowEmpty: true}); !strings.Contains(got, "empty=3") {
		t.Fatalf("expected empty=3 in check summary, got %q", got)
	}
	if got := fullRes.FormatSummaryLine(); strings.Contains(got, "empty=") {
		t.Fatalf("did not expect empty= in default summary line, got %q", got)
	}
}

func TestSyncPreservesHashLeadingValuesWithSpacedTemplateAndInteractive(t *testing.T) {
	templateDoc := mustParse(t, "TOKEN = default\nEMPTY = default # note\nNEW_HASH = default\n")
	targetDoc := mustParse(t, "TOKEN=#synthetic\nEMPTY=\n")

	res := Sync(templateDoc, targetDoc, Options{
		Overrides: map[string]string{
			"NEW_HASH": "#interactive-secret",
		},
	})
	want := "TOKEN = \"#synthetic\"\nEMPTY = # note\nNEW_HASH = \"#interactive-secret\"\n"
	if res.Output != want {
		t.Fatalf("output mismatch:\n--- got ---\n%q\n--- want ---\n%q", res.Output, want)
	}

	reparsed := mustParse(t, res.Output)
	active := reparsed.ActiveAssignments()
	if active["TOKEN"].Value != "#synthetic" {
		t.Fatalf("TOKEN value corrupted: got %q", active["TOKEN"].Value)
	}
	if active["EMPTY"].Value != "" || active["EMPTY"].InlineComment != " # note" {
		t.Fatalf("EMPTY entry mismatch: %+v", active["EMPTY"])
	}
	if active["NEW_HASH"].Value != "#interactive-secret" {
		t.Fatalf("NEW_HASH value corrupted: got %q", active["NEW_HASH"].Value)
	}

	// Second run must be byte-for-byte idempotent.
	second := Sync(templateDoc, reparsed, Options{})
	if second.Changed || second.Output != res.Output {
		t.Fatalf("second sync not idempotent: changed=%v out=%q", second.Changed, second.Output)
	}
}

func TestSyncPreservesLocalOnlyCommentsAndUnknownLinesUnlessPruned(t *testing.T) {
	templateDoc := mustParse(t, "# Template Header\nPORT=3000\n")
	targetDoc := mustParse(t, strings.Join([]string{
		"# Local staging settings",
		"# REDIS_URL=redis://localhost:6379",
		"PORT=8080",
		"LOCAL.KEY=custom",
		"",
	}, "\n"))

	res := Sync(templateDoc, targetDoc, Options{})
	want := strings.Join([]string{
		"# Template Header",
		"PORT=8080",
		"",
		ExtraSectionHeader,
		"# Local staging settings",
		"# REDIS_URL=redis://localhost:6379",
		"LOCAL.KEY=custom",
		"",
	}, "\n")
	if res.Output != want {
		t.Fatalf("output mismatch:\n--- got ---\n%s--- want ---\n%s", res.Output, want)
	}
	if len(res.Extra) != 0 {
		t.Fatalf("local comments/unknown lines should not count as active extra keys: %+v", res.Extra)
	}

	// Idempotent on second sync.
	second := Sync(templateDoc, mustParse(t, res.Output), Options{})
	if second.Changed || second.Output != res.Output {
		t.Fatalf("second sync not idempotent:\n--- first ---\n%s--- second ---\n%s", res.Output, second.Output)
	}

	// Explicit --prune removes them.
	pruned := Sync(templateDoc, targetDoc, Options{Prune: true})
	if pruned.Output != "# Template Header\nPORT=8080\n" {
		t.Fatalf("unexpected pruned output: %q", pruned.Output)
	}
}

func TestSyncDoesNotActivateCommentedExampleWhenKeyIsActiveOrDuplicate(t *testing.T) {
	templateDoc := mustParse(t, strings.Join([]string{
		"# A=0",
		"A=1",
		"# A=2",
		"# MODE=dev",
		"# MODE=prod",
		"",
	}, "\n"))

	// Creating from nil target then re-syncing must stay idempotent.
	first := Sync(templateDoc, nil, Options{})
	second := Sync(templateDoc, mustParse(t, first.Output), Options{})
	if second.Changed || second.Output != first.Output {
		t.Fatalf("active+commented template broke idempotency:\n--- first ---\n%s--- second ---\n%s", first.Output, second.Output)
	}

	// Uncommented optional key with duplicate commented examples only activates once.
	targetDoc := mustParse(t, "A=custom\nMODE=staging\n")
	synced := Sync(templateDoc, targetDoc, Options{})
	want := strings.Join([]string{
		"# A=0",
		"A=custom",
		"# A=2",
		"MODE=staging",
		"# MODE=prod",
		"",
	}, "\n")
	if synced.Output != want {
		t.Fatalf("output mismatch:\n--- got ---\n%s--- want ---\n%s", synced.Output, want)
	}
	again := Sync(templateDoc, mustParse(t, synced.Output), Options{})
	if again.Changed || again.Output != want {
		t.Fatalf("duplicate commented optional not idempotent: changed=%v out=%q", again.Changed, again.Output)
	}
}

func TestSyncDuplicateActiveTemplateKeyRemainsIdempotent(t *testing.T) {
	templateDoc := mustParse(t, "A=one # first\nexport A=two # second\n")
	first := Sync(templateDoc, nil, Options{})
	second := Sync(templateDoc, mustParse(t, first.Output), Options{})
	if second.Changed || second.Output != first.Output {
		t.Fatalf("duplicate active template key not idempotent:\n--- first ---\n%q\n--- second ---\n%q", first.Output, second.Output)
	}

	firstOverride := Sync(templateDoc, nil, Options{Overrides: map[string]string{"A": "custom"}})
	secondOverride := Sync(templateDoc, mustParse(t, firstOverride.Output), Options{})
	if secondOverride.Changed || secondOverride.Output != firstOverride.Output {
		t.Fatalf("duplicate active template key with override not idempotent:\n--- first ---\n%q\n--- second ---\n%q", firstOverride.Output, secondOverride.Output)
	}

	firstExisting := Sync(templateDoc, mustParse(t, "A=custom\n"), Options{})
	secondExisting := Sync(templateDoc, mustParse(t, firstExisting.Output), Options{})
	if secondExisting.Changed || secondExisting.Output != firstExisting.Output {
		t.Fatalf("duplicate active template key with existing target not idempotent:\n--- first ---\n%q\n--- second ---\n%q", firstExisting.Output, secondExisting.Output)
	}

	// Duplicate active template keys with differing AssignOp spacing and a '#' value.
	for _, tpl := range []string{"A=one\nA= two\n", "A= one\nA=two\n"} {
		tplDoc := mustParse(t, tpl)
		run1 := Sync(tplDoc, mustParse(t, "A=#local\n"), Options{})
		run2 := Sync(tplDoc, mustParse(t, run1.Output), Options{})
		if run2.Changed || run2.Output != run1.Output {
			t.Fatalf("duplicate template %q with #local not idempotent:\n--- first ---\n%q\n--- second ---\n%q", tpl, run1.Output, run2.Output)
		}
		if got := mustParse(t, run1.Output).ActiveAssignments()["A"].Value; got != "#local" {
			t.Fatalf("duplicate template %q corrupted #local value: got %q", tpl, got)
		}
	}
}

func TestSyncTemplateWithTrailingWhitespaceIsIdempotentOnFirstRun(t *testing.T) {
	templateDoc := mustParse(t, strings.Join([]string{
		"UNQUOTED=value   ",
		"QUOTED=\"value\"   ",
		"EMPTY=   ",
		"EMPTY_NOTE =   # note",
		"",
	}, "\n"))

	first := Sync(templateDoc, nil, Options{})
	second := Sync(templateDoc, mustParse(t, first.Output), Options{})
	if second.Changed || second.Output != first.Output {
		t.Fatalf("template with trailing whitespace required second sync:\n--- first ---\n%q\n--- second ---\n%q", first.Output, second.Output)
	}
}

func TestSyncPreservesBOMOnBOMOnlyTarget(t *testing.T) {
	templateDoc := mustParse(t, "A=1\n")
	targetDoc := mustParse(t, "\xef\xbb\xbf")

	res := Sync(templateDoc, targetDoc, Options{})
	want := "\xef\xbb\xbfA=1\n"
	if res.Output != want {
		t.Fatalf("expected BOM preserved on BOM-only target: got %q want %q", res.Output, want)
	}
	second := Sync(templateDoc, mustParse(t, res.Output), Options{})
	if second.Changed || second.Output != want {
		t.Fatalf("second sync on BOM-only target not idempotent: changed=%v out=%q", second.Changed, second.Output)
	}
}
