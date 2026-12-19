package sync

import (
	"fmt"
	"strings"

	"github.com/17-sss/envalign/internal/dotenv"
)

// ExtraSectionHeader marks target-only keys preserved at the bottom of the output.
const ExtraSectionHeader = "# --- Extra / Deprecated (not in template) ---"

// Options controls how template and target documents are reconciled.
type Options struct {
	Prune     bool
	Overrides map[string]string
}

// KeyChange records the sync disposition for a single environment key.
type KeyChange struct {
	Key         string
	Line        int
	Uncommented bool
}

// Warning carries a parser diagnostic annotated with its source ("template" or "target").
type Warning struct {
	Source     string
	Diagnostic dotenv.Diagnostic
}

// Result holds the rendered output and structured summary of a sync operation.
type Result struct {
	Output       string
	Changed      bool
	TargetExists bool
	Added        []KeyChange
	Kept         []KeyChange
	Extra        []KeyChange
	Pruned       []KeyChange
	Warnings     []Warning
}

// HasMissing reports whether any required template keys are absent from target
// or the target file does not exist yet.
func (r *Result) HasMissing() bool {
	return !r.TargetExists || len(r.Added) > 0
}

// InSync reports whether target satisfies the template check under the chosen strictness.
func (r *Result) InSync(strict bool) bool {
	if r.HasMissing() {
		return false
	}
	if strict && (len(r.Extra) > 0 || len(r.Pruned) > 0) {
		return false
	}
	return true
}

// Sync reconciles target against template while preserving template layout and existing target values.
// target may be nil when the target file does not exist yet.
func Sync(template, target *dotenv.Document, opts Options) *Result {
	res := &Result{
		TargetExists: target != nil,
	}

	if template == nil {
		template = &dotenv.Document{LineEnding: "\n"}
	}

	for _, diag := range template.Diagnostics {
		res.Warnings = append(res.Warnings, Warning{Source: "template", Diagnostic: diag})
	}
	if target != nil {
		for _, diag := range target.Diagnostics {
			res.Warnings = append(res.Warnings, Warning{Source: "target", Diagnostic: diag})
		}
	}

	targetActive := map[string]dotenv.Entry{}
	var targetOrdered []dotenv.Entry
	if target != nil {
		targetActive = target.ActiveAssignments()
		targetOrdered = target.ActiveEntriesOrdered()
	}

	consumed := make(map[string]bool, len(targetActive))
	recordedAdded := make(map[string]bool)
	recordedKept := make(map[string]bool)

	out := &dotenv.Document{
		HasBOM:          template.HasBOM,
		LineEnding:      template.LineEnding,
		TrailingNewline: template.TrailingNewline,
	}
	if target != nil && len(target.Entries) > 0 {
		out.HasBOM = target.HasBOM
		if target.LineEnding != "" {
			out.LineEnding = target.LineEnding
		}
		out.TrailingNewline = target.TrailingNewline || template.TrailingNewline
	}
	if out.LineEnding == "" {
		out.LineEnding = "\n"
	}

	for _, entry := range template.Entries {
		switch entry.Kind {
		case dotenv.KindBlank, dotenv.KindComment, dotenv.KindUnknown:
			out.Entries = append(out.Entries, entry)

		case dotenv.KindAssignment:
			if existing, ok := targetActive[entry.Key]; ok {
				consumed[entry.Key] = true
				exportPrefix := entry.ExportPrefix
				if exportPrefix == "" {
					exportPrefix = existing.ExportPrefix
				}
				inlineComment := existing.InlineComment
				if inlineComment == "" {
					inlineComment = entry.InlineComment
				}
				rendered := dotenv.RenderAssignment(
					entry.Indent,
					exportPrefix,
					entry.Key,
					entry.AssignOp,
					existing.RawValue,
					existing.Quote,
					inlineComment,
				)
				out.Entries = append(out.Entries, dotenv.Entry{
					Kind:          dotenv.KindAssignment,
					Line:          entry.Line,
					Raw:           rendered,
					Indent:        entry.Indent,
					ExportPrefix:  exportPrefix,
					Key:           entry.Key,
					AssignOp:      entry.AssignOp,
					RawValue:      existing.RawValue,
					Value:         existing.Value,
					Quote:         existing.Quote,
					InlineComment: inlineComment,
				})
				if !recordedKept[entry.Key] {
					recordedKept[entry.Key] = true
					res.Kept = append(res.Kept, KeyChange{Key: entry.Key, Line: entry.Line})
				}
				continue
			}

			// Key missing in target: use override if supplied (interactive mode), else template default.
			if overrideVal, hasOverride := opts.Overrides[entry.Key]; hasOverride {
				rawVal, quote := FormatInteractiveValue(overrideVal)
				rendered := dotenv.RenderAssignment(
					entry.Indent,
					entry.ExportPrefix,
					entry.Key,
					entry.AssignOp,
					rawVal,
					quote,
					entry.InlineComment,
				)
				out.Entries = append(out.Entries, dotenv.Entry{
					Kind:          dotenv.KindAssignment,
					Line:          entry.Line,
					Raw:           rendered,
					Indent:        entry.Indent,
					ExportPrefix:  entry.ExportPrefix,
					Key:           entry.Key,
					AssignOp:      entry.AssignOp,
					RawValue:      rawVal,
					Value:         overrideVal,
					Quote:         quote,
					InlineComment: entry.InlineComment,
				})
			} else {
				out.Entries = append(out.Entries, entry)
			}
			if !recordedAdded[entry.Key] {
				recordedAdded[entry.Key] = true
				res.Added = append(res.Added, KeyChange{Key: entry.Key, Line: entry.Line})
			}

		case dotenv.KindCommentedAssignment:
			// If the user explicitly uncommented and set this optional key in target,
			// preserve it in place rather than relegating it to Extra/Deprecated.
			if existing, ok := targetActive[entry.Key]; ok {
				consumed[entry.Key] = true
				exportPrefix := existing.ExportPrefix
				if exportPrefix == "" {
					exportPrefix = entry.ExportPrefix
				}
				inlineComment := existing.InlineComment
				if inlineComment == "" {
					inlineComment = entry.InlineComment
				}
				rendered := dotenv.RenderAssignment(
					entry.Indent,
					exportPrefix,
					entry.Key,
					entry.AssignOp,
					existing.RawValue,
					existing.Quote,
					inlineComment,
				)
				out.Entries = append(out.Entries, dotenv.Entry{
					Kind:          dotenv.KindAssignment,
					Line:          entry.Line,
					Raw:           rendered,
					Indent:        entry.Indent,
					ExportPrefix:  exportPrefix,
					Key:           entry.Key,
					AssignOp:      entry.AssignOp,
					RawValue:      existing.RawValue,
					Value:         existing.Value,
					Quote:         existing.Quote,
					InlineComment: inlineComment,
				})
				if !recordedKept[entry.Key] {
					recordedKept[entry.Key] = true
					res.Kept = append(res.Kept, KeyChange{Key: entry.Key, Line: entry.Line, Uncommented: true})
				}
				continue
			}

			out.Entries = append(out.Entries, entry)
		}
	}

	var extras []dotenv.Entry
	for _, entry := range targetOrdered {
		if consumed[entry.Key] {
			continue
		}
		extras = append(extras, entry)
	}

	if len(extras) > 0 {
		if opts.Prune {
			for _, entry := range extras {
				res.Pruned = append(res.Pruned, KeyChange{Key: entry.Key, Line: entry.Line})
			}
		} else {
			if len(out.Entries) > 0 && out.Entries[len(out.Entries)-1].Kind != dotenv.KindBlank {
				out.Entries = append(out.Entries, dotenv.Entry{Kind: dotenv.KindBlank, Raw: ""})
			}
			out.Entries = append(out.Entries, dotenv.Entry{
				Kind: dotenv.KindComment,
				Raw:  ExtraSectionHeader,
			})
			for _, entry := range extras {
				out.Entries = append(out.Entries, entry)
				res.Extra = append(res.Extra, KeyChange{Key: entry.Key, Line: entry.Line})
			}
		}
	}

	res.Output = out.Format()
	if target == nil {
		res.Changed = true
	} else {
		res.Changed = res.Output != target.Format()
	}
	return res
}

// FormatInteractiveValue serializes user-provided text safely for an env assignment.
func FormatInteractiveValue(val string) (string, dotenv.QuoteStyle) {
	if val == "" {
		return "", dotenv.QuoteNone
	}
	needsQuotes := false
	if val[0] == ' ' || val[0] == '\t' || val[len(val)-1] == ' ' || val[len(val)-1] == '\t' {
		needsQuotes = true
	}
	if val[0] == '"' || val[0] == '\'' || val[0] == '`' {
		needsQuotes = true
	}
	for i := 0; i < len(val); i++ {
		ch := val[i]
		if ch == '\n' || ch == '\r' || ch == '"' {
			needsQuotes = true
			break
		}
		if ch == '#' && i > 0 && (val[i-1] == ' ' || val[i-1] == '\t') {
			needsQuotes = true
			break
		}
	}
	if !needsQuotes {
		return val, dotenv.QuoteNone
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(val); i++ {
		switch val[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(val[i])
		}
	}
	b.WriteByte('"')
	return b.String(), dotenv.QuoteDouble
}

// FormatSummaryLine returns a compact key-count summary without echoing any secret values.
func (r *Result) FormatSummaryLine() string {
	parts := []string{
		fmt.Sprintf("added=%d", len(r.Added)),
		fmt.Sprintf("kept=%d", len(r.Kept)),
	}
	if len(r.Extra) > 0 {
		parts = append(parts, fmt.Sprintf("extra=%d", len(r.Extra)))
	}
	if len(r.Pruned) > 0 {
		parts = append(parts, fmt.Sprintf("pruned=%d", len(r.Pruned)))
	}
	return strings.Join(parts, ", ")
}
