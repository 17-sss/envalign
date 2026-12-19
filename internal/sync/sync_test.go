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
