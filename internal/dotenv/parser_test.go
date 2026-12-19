package dotenv

import (
	"errors"
	"strings"
	"testing"
)

func TestParseRoundTripAllEdgeCases(t *testing.T) {
	input := strings.Join([]string{
		"# --- App Config ---",
		"",
		"APP_ENV=development",
		"PORT=3000 # local dev server",
		"DATABASE_URL=postgres://user:pass@localhost:5432/app?sslmode=require&pool=5",
		"COLOR=#ff00aa",
		"URL_WITH_FRAGMENT=https://example.com/docs#section",
		"EMPTY_VALUE=",
		"EMPTY_WITH_COMMENT= # intentionally blank",
		"SPACED_KEY = spaced value # note",
		"export EXPORTED_KEY=enabled",
		`DOUBLE_QUOTED="hello # not a comment \"escaped\"" # trailing note`,
		`SINGLE_QUOTED='literal # \n stay raw' # single note`,
		"BACKTICK_QUOTED=`contains \"double\" and 'single' and # hash`",
		"MULTILINE_DOUBLE=\"-----BEGIN KEY-----\nLINE1=abc\n# not a comment\n-----END KEY-----\" # pem",
		"MULTILINE_SINGLE='first line\nsecond line'",
		"# REDIS_URL=redis://localhost:6379",
		"# export DEBUG_SQL=true",
		"# Note: a = b is just a prose comment",
		"# --- End ---",
		"",
	}, "\n")

	doc, err := Parse(input)
	if err != nil {
		t.Fatalf("Parse returned unexpected error: %v", err)
	}
	if len(doc.Diagnostics) != 0 {
		t.Fatalf("expected no diagnostics, got %+v", doc.Diagnostics)
	}
	if got := doc.Format(); got != input {
		t.Fatalf("round-trip mismatch:\n--- got ---\n%q\n--- want ---\n%q", got, input)
	}

	active := doc.ActiveAssignments()
	checks := []struct {
		key           string
		rawValue      string
		value         string
		quote         QuoteStyle
		inlineComment string
		exportPrefix  string
	}{
		{"APP_ENV", "development", "development", QuoteNone, "", ""},
		{"PORT", "3000", "3000", QuoteNone, " # local dev server", ""},
		{"DATABASE_URL", "postgres://user:pass@localhost:5432/app?sslmode=require&pool=5", "postgres://user:pass@localhost:5432/app?sslmode=require&pool=5", QuoteNone, "", ""},
		{"COLOR", "#ff00aa", "#ff00aa", QuoteNone, "", ""},
		{"URL_WITH_FRAGMENT", "https://example.com/docs#section", "https://example.com/docs#section", QuoteNone, "", ""},
		{"EMPTY_VALUE", "", "", QuoteNone, "", ""},
		{"EMPTY_WITH_COMMENT", "", "", QuoteNone, " # intentionally blank", ""},
		{"SPACED_KEY", "spaced value", "spaced value", QuoteNone, " # note", ""},
		{"EXPORTED_KEY", "enabled", "enabled", QuoteNone, "", "export "},
		{"DOUBLE_QUOTED", `"hello # not a comment \"escaped\""`, `hello # not a comment "escaped"`, QuoteDouble, " # trailing note", ""},
		{"SINGLE_QUOTED", `'literal # \n stay raw'`, `literal # \n stay raw`, QuoteSingle, " # single note", ""},
		{"BACKTICK_QUOTED", "`contains \"double\" and 'single' and # hash`", `contains "double" and 'single' and # hash`, QuoteBacktick, "", ""},
		{"MULTILINE_DOUBLE", "\"-----BEGIN KEY-----\nLINE1=abc\n# not a comment\n-----END KEY-----\"", "-----BEGIN KEY-----\nLINE1=abc\n# not a comment\n-----END KEY-----", QuoteDouble, " # pem", ""},
		{"MULTILINE_SINGLE", "'first line\nsecond line'", "first line\nsecond line", QuoteSingle, "", ""},
	}

	for _, tc := range checks {
		entry, ok := active[tc.key]
		if !ok {
			t.Fatalf("expected active key %q", tc.key)
		}
		if entry.RawValue != tc.rawValue || entry.Value != tc.value || entry.Quote != tc.quote || entry.InlineComment != tc.inlineComment || entry.ExportPrefix != tc.exportPrefix {
			t.Errorf("key %q mismatch:\n got: raw=%q val=%q quote=%v comment=%q export=%q\nwant: raw=%q val=%q quote=%v comment=%q export=%q",
				tc.key,
				entry.RawValue, entry.Value, entry.Quote, entry.InlineComment, entry.ExportPrefix,
				tc.rawValue, tc.value, tc.quote, tc.inlineComment, tc.exportPrefix,
			)
		}
	}

	// Verify commented-out assignments vs prose comments.
	var commentedKeys []string
	var proseComments []string
	for _, e := range doc.Entries {
		switch e.Kind {
		case KindCommentedAssignment:
			commentedKeys = append(commentedKeys, e.Key)
		case KindComment:
			proseComments = append(proseComments, e.Raw)
		}
	}
	if strings.Join(commentedKeys, ",") != "REDIS_URL,DEBUG_SQL" {
		t.Fatalf("unexpected commented assignment keys: %v", commentedKeys)
	}
	if len(proseComments) != 3 {
		t.Fatalf("expected 3 prose comments, got %d: %v", len(proseComments), proseComments)
	}
}

func TestParseCRLFAndBOMPreserved(t *testing.T) {
	input := "\xef\xbb\xbfFOO=bar\r\n# comment\r\nBAZ=\"line1\r\nline2\"\r\n"
	doc, err := Parse(input)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !doc.HasBOM {
		t.Fatal("expected HasBOM=true")
	}
	if doc.LineEnding != "\r\n" {
		t.Fatalf("expected CRLF, got %q", doc.LineEnding)
	}
	if got := doc.Format(); got != input {
		t.Fatalf("CRLF+BOM round-trip mismatch:\n got: %q\nwant: %q", got, input)
	}
}

func TestParseNoTrailingNewlineAndEmptyFile(t *testing.T) {
	empty, err := Parse("")
	if err != nil {
		t.Fatalf("Parse empty failed: %v", err)
	}
	if empty.Format() != "" {
		t.Fatalf("expected empty output, got %q", empty.Format())
	}

	noNL := "A=1\nB=2"
	doc, err := Parse(noNL)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if doc.TrailingNewline {
		t.Fatal("expected TrailingNewline=false")
	}
	if got := doc.Format(); got != noNL {
		t.Fatalf("round-trip mismatch: got %q want %q", got, noNL)
	}
}

func TestParseDuplicateKeyAndUnknownLineDiagnostics(t *testing.T) {
	input := "FOO=first\nNOT_A_VALID_LINE\nFOO=second\n"
	doc, err := Parse(input)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if got := doc.Format(); got != input {
		t.Fatalf("round-trip mismatch: got %q want %q", got, input)
	}
	if active := doc.ActiveAssignments(); active["FOO"].Value != "second" {
		t.Fatalf("expected last-wins value 'second', got %q", active["FOO"].Value)
	}
	if len(doc.Diagnostics) != 2 {
		t.Fatalf("expected 2 diagnostics, got %+v", doc.Diagnostics)
	}
	if doc.Diagnostics[0].Code != "unknown_line" || doc.Diagnostics[0].Line != 2 {
		t.Errorf("unexpected first diagnostic: %+v", doc.Diagnostics[0])
	}
	if doc.Diagnostics[1].Code != "duplicate_key" || doc.Diagnostics[1].Line != 3 || doc.Diagnostics[1].Key != "FOO" {
		t.Errorf("unexpected second diagnostic: %+v", doc.Diagnostics[1])
	}
}

func TestParseExportPrefixedKeyNameIsNotExportKeyword(t *testing.T) {
	doc, err := Parse("export_dir=/tmp/out\n")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	active := doc.ActiveAssignments()
	entry, ok := active["export_dir"]
	if !ok {
		t.Fatalf("expected key 'export_dir', got %+v", active)
	}
	if entry.ExportPrefix != "" {
		t.Fatalf("expected empty ExportPrefix, got %q", entry.ExportPrefix)
	}
}

func TestParseErrorsOnUnterminatedAndTrailingQuotes(t *testing.T) {
	cases := []struct {
		name  string
		input string
		line  int
	}{
		{"unterminated double", "A=1\nB=\"hello\nworld", 2},
		{"unterminated single", "B='hello", 1},
		{"unterminated backtick", "B=`hello", 1},
		{"trailing garbage after quote", "B=\"hello\"world\n", 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.input)
			if err == nil {
				t.Fatal("expected parse error, got nil")
			}
			var pe *ParseError
			if !errors.As(err, &pe) {
				t.Fatalf("expected *ParseError, got %T: %v", err, err)
			}
			if pe.Line != tc.line {
				t.Fatalf("expected error line %d, got %d (%v)", tc.line, pe.Line, pe)
			}
		})
	}
}

func TestRenderAssignmentSeparatesTightInlineCommentOnUnquotedValue(t *testing.T) {
	got := RenderAssignment("", "", "KEY", "=", "secret", QuoteNone, "#note")
	if got != "KEY=secret #note" {
		t.Fatalf("got %q, want %q", got, "KEY=secret #note")
	}
	doc, err := Parse(got + "\n")
	if err != nil {
		t.Fatalf("re-parse failed: %v", err)
	}
	entry := doc.ActiveAssignments()["KEY"]
	if entry.Value != "secret" || entry.InlineComment != " #note" {
		t.Fatalf("unexpected re-parsed entry: %+v", entry)
	}
}

func TestRenderAssignmentQuotesHashLeadingValueAfterSpacedEquals(t *testing.T) {
	got := RenderAssignment("", "", "TOKEN", " = ", "#synthetic", QuoteNone, " # note")
	if got != `TOKEN = "#synthetic" # note` {
		t.Fatalf("got %q, want %q", got, `TOKEN = "#synthetic" # note`)
	}
	doc, err := Parse(got + "\n")
	if err != nil {
		t.Fatalf("re-parse failed: %v", err)
	}
	entry := doc.ActiveAssignments()["TOKEN"]
	if entry.Value != "#synthetic" || entry.InlineComment != " # note" {
		t.Fatalf("re-parsed entry mismatch: %+v", entry)
	}
}

func TestRenderAssignmentEmptyValueWithSpacedEqualsIsIdempotent(t *testing.T) {
	got := RenderAssignment("", "", "TOKEN", " = ", "", QuoteNone, " # note")
	if got != "TOKEN = # note" {
		t.Fatalf("got %q, want %q", got, "TOKEN = # note")
	}
	doc, err := Parse(got + "\n")
	if err != nil {
		t.Fatalf("re-parse failed: %v", err)
	}
	entry := doc.ActiveAssignments()["TOKEN"]
	if entry.Value != "" || entry.InlineComment != " # note" {
		t.Fatalf("re-parsed entry mismatch: %+v", entry)
	}
	second := RenderAssignment("", "", "TOKEN", " = ", entry.RawValue, entry.Quote, entry.InlineComment)
	if second != got {
		t.Fatalf("not idempotent: first=%q second=%q", got, second)
	}
}

func TestParseRejectsBareCRLineEndings(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"unquoted value with bare CR", "A=one\rBAD LINE\rB=two\r"},
		{"comment with bare CR", "# header\rSECRET=1\n"},
		{"blank line with bare CR", "   \r"},
		{"trailing bare CR after quote", "A=\"1\"\rB=2\n"},
		{"unrecognized line with bare CR", "BAD\rLINE\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.input)
			if err == nil {
				t.Fatalf("expected parse error for bare CR input %q", tc.input)
			}
			var pe *ParseError
			if !errors.As(err, &pe) || !strings.Contains(pe.Message, "bare carriage return") {
				t.Fatalf("unexpected error for %q: %v", tc.input, err)
			}
		})
	}
}
