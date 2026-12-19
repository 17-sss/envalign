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

// CheckOptions configures check-mode pass/fail rules.
type CheckOptions struct {
	Strict        bool
	DisallowEmpty bool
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
	Empty        []KeyChange
	Extra        []KeyChange
	Pruned       []KeyChange
	Warnings     []Warning

	maskedBefore     []string
	maskedAfter      []string
	beforeTrailingNL bool
	afterTrailingNL  bool
	beforeHasBOM     bool
	afterHasBOM      bool
	beforeLineEnding string
	afterLineEnding  string
}

// HasMissing reports whether any required template keys are absent from target
// or the target file does not exist yet.
func (r *Result) HasMissing() bool {
	return !r.TargetExists || len(r.Added) > 0
}

// Satisfies reports whether target passes check mode under the given options.
func (r *Result) Satisfies(opts CheckOptions) bool {
	if r.HasMissing() {
		return false
	}
	if opts.Strict && (len(r.Extra) > 0 || len(r.Pruned) > 0) {
		return false
	}
	if opts.DisallowEmpty && len(r.Empty) > 0 {
		return false
	}
	return true
}

// InSync reports whether target satisfies the template check under the chosen strictness.
func (r *Result) InSync(strict bool) bool {
	return r.Satisfies(CheckOptions{Strict: strict})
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

	templateActiveKeys := template.ActiveAssignments()
	templateCommentRaw, templateInlineComments := collectTemplatePublicText(template)

	targetActive := map[string]dotenv.Entry{}
	if target != nil {
		targetActive = target.ActiveAssignments()
	}

	consumed := make(map[string]bool, len(targetActive))
	recordedAdded := make(map[string]bool)
	recordedKept := make(map[string]bool)

	var maskedAfter []string

	out := &dotenv.Document{
		HasBOM:          template.HasBOM,
		LineEnding:      template.LineEnding,
		TrailingNewline: template.TrailingNewline,
	}
	if target != nil {
		if target.HasBOM {
			out.HasBOM = true
		} else if len(target.Entries) > 0 {
			out.HasBOM = false
		}
		if len(target.Entries) > 0 {
			if target.LineEnding != "" {
				out.LineEnding = target.LineEnding
			}
			out.TrailingNewline = target.TrailingNewline || template.TrailingNewline
		}
	}
	if out.LineEnding == "" {
		out.LineEnding = "\n"
	}

	for _, entry := range template.Entries {
		switch entry.Kind {
		case dotenv.KindBlank, dotenv.KindComment, dotenv.KindUnknown:
			out.Entries = append(out.Entries, entry)
			maskedAfter = appendDisplayLines(maskedAfter, entry.Raw)

		case dotenv.KindAssignment:
			effective := templateActiveKeys[entry.Key]
			if existing, ok := targetActive[entry.Key]; ok {
				consumed[entry.Key] = true
				exportPrefix := entry.ExportPrefix
				if exportPrefix == "" {
					exportPrefix = effective.ExportPrefix
				}
				if exportPrefix == "" {
					exportPrefix = existing.ExportPrefix
				}
				inlineComment := existing.InlineComment
				if inlineComment == "" {
					inlineComment = effective.InlineComment
				}
				if inlineComment == "" {
					inlineComment = entry.InlineComment
				}
				rawVal, quote := dotenv.NormalizeValueForAssignOp(effective.AssignOp, existing.RawValue, existing.Quote)
				rendered := dotenv.RenderAssignment(
					entry.Indent,
					exportPrefix,
					entry.Key,
					entry.AssignOp,
					rawVal,
					quote,
					inlineComment,
				)
				outEntry := dotenv.Entry{
					Kind:          dotenv.KindAssignment,
					Line:          entry.Line,
					Raw:           rendered,
					Indent:        entry.Indent,
					ExportPrefix:  exportPrefix,
					Key:           entry.Key,
					AssignOp:      entry.AssignOp,
					RawValue:      rawVal,
					Value:         existing.Value,
					Quote:         quote,
					InlineComment: inlineComment,
				}
				out.Entries = append(out.Entries, outEntry)
				maskedAfter = appendDisplayLines(maskedAfter, maskAssignment(outEntry, PreservedValueMask, templateInlineComments))
				if !recordedKept[entry.Key] {
					recordedKept[entry.Key] = true
					change := KeyChange{Key: entry.Key, Line: entry.Line}
					res.Kept = append(res.Kept, change)
					if existing.Value == "" {
						res.Empty = append(res.Empty, change)
					}
				}
				continue
			}

			// Key missing in target: use override if supplied (interactive mode), else template default.
			// Share effective export prefix and inline comment selection across both branches
			// so templates with duplicate active keys stay idempotent even under direct API calls.
			exportPrefix := entry.ExportPrefix
			if exportPrefix == "" {
				exportPrefix = effective.ExportPrefix
			}
			inlineComment := effective.InlineComment
			if inlineComment == "" {
				inlineComment = entry.InlineComment
			}
			if overrideVal, hasOverride := opts.Overrides[entry.Key]; hasOverride {
				rawVal, quote := FormatInteractiveValue(overrideVal)
				rendered := dotenv.RenderAssignment(
					entry.Indent,
					exportPrefix,
					entry.Key,
					entry.AssignOp,
					rawVal,
					quote,
					inlineComment,
				)
				outEntry := dotenv.Entry{
					Kind:          dotenv.KindAssignment,
					Line:          entry.Line,
					Raw:           rendered,
					Indent:        entry.Indent,
					ExportPrefix:  exportPrefix,
					Key:           entry.Key,
					AssignOp:      entry.AssignOp,
					RawValue:      rawVal,
					Value:         overrideVal,
					Quote:         quote,
					InlineComment: inlineComment,
				}
				out.Entries = append(out.Entries, outEntry)
				maskedAfter = appendDisplayLines(maskedAfter, maskAssignment(outEntry, OverrideValueMask, templateInlineComments))
			} else {
				rawVal, quote := dotenv.NormalizeValueForAssignOp(effective.AssignOp, effective.RawValue, effective.Quote)
				rendered := dotenv.RenderAssignment(
					entry.Indent,
					exportPrefix,
					entry.Key,
					entry.AssignOp,
					rawVal,
					quote,
					inlineComment,
				)
				outEntry := dotenv.Entry{
					Kind:          dotenv.KindAssignment,
					Line:          entry.Line,
					Raw:           rendered,
					Indent:        entry.Indent,
					ExportPrefix:  exportPrefix,
					Key:           entry.Key,
					AssignOp:      entry.AssignOp,
					RawValue:      rawVal,
					Value:         effective.Value,
					Quote:         quote,
					InlineComment: inlineComment,
				}
				out.Entries = append(out.Entries, outEntry)
				maskedAfter = appendDisplayLines(maskedAfter, outEntry.Raw)
			}
			if !recordedAdded[entry.Key] {
				recordedAdded[entry.Key] = true
				res.Added = append(res.Added, KeyChange{Key: entry.Key, Line: entry.Line})
			}

		case dotenv.KindCommentedAssignment:
			// If the user explicitly uncommented and set this optional key in target,
			// preserve it in place unless the template already defines an active assignment
			// for the same key or an earlier commented example already consumed it.
			_, hasActiveInTemplate := templateActiveKeys[entry.Key]
			if !hasActiveInTemplate && !consumed[entry.Key] {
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
					outEntry := dotenv.Entry{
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
					}
					out.Entries = append(out.Entries, outEntry)
					maskedAfter = appendDisplayLines(maskedAfter, maskAssignment(outEntry, PreservedValueMask, templateInlineComments))
					if !recordedKept[entry.Key] {
						recordedKept[entry.Key] = true
						change := KeyChange{Key: entry.Key, Line: entry.Line, Uncommented: true}
						res.Kept = append(res.Kept, change)
						if existing.Value == "" {
							res.Empty = append(res.Empty, change)
						}
					}
					continue
				}
			}

			out.Entries = append(out.Entries, entry)
			maskedAfter = appendDisplayLines(maskedAfter, entry.Raw)
		}
	}

	var extraEntries []dotenv.Entry
	var extraKeyChanges []KeyChange
	if target != nil {
		seenExtraKey := make(map[string]bool)
		for _, entry := range target.Entries {
			switch entry.Kind {
			case dotenv.KindAssignment:
				if consumed[entry.Key] || seenExtraKey[entry.Key] {
					continue
				}
				seenExtraKey[entry.Key] = true
				finalEntry := targetActive[entry.Key]
				extraEntries = append(extraEntries, finalEntry)
				extraKeyChanges = append(extraKeyChanges, KeyChange{Key: finalEntry.Key, Line: finalEntry.Line})
			case dotenv.KindComment, dotenv.KindCommentedAssignment:
				if templateCommentRaw[entry.Raw] {
					continue
				}
				extraEntries = append(extraEntries, entry)
			case dotenv.KindUnknown:
				extraEntries = append(extraEntries, entry)
			}
		}
	}

	if len(extraEntries) > 0 {
		if opts.Prune {
			res.Pruned = append(res.Pruned, extraKeyChanges...)
		} else {
			res.Extra = append(res.Extra, extraKeyChanges...)
			if len(out.Entries) > 0 && out.Entries[len(out.Entries)-1].Kind != dotenv.KindBlank {
				out.Entries = append(out.Entries, dotenv.Entry{Kind: dotenv.KindBlank, Raw: ""})
				maskedAfter = appendDisplayLines(maskedAfter, "")
			}
			out.Entries = append(out.Entries, dotenv.Entry{
				Kind: dotenv.KindComment,
				Raw:  ExtraSectionHeader,
			})
			maskedAfter = appendDisplayLines(maskedAfter, ExtraSectionHeader)
			for _, entry := range extraEntries {
				out.Entries = append(out.Entries, entry)
				switch entry.Kind {
				case dotenv.KindAssignment:
					maskedAfter = appendDisplayLines(maskedAfter, maskAssignment(entry, PreservedValueMask, templateInlineComments))
				case dotenv.KindComment:
					maskedAfter = appendDisplayLines(maskedAfter, maskLocalComment(entry))
				case dotenv.KindCommentedAssignment:
					maskedAfter = appendDisplayLines(maskedAfter, maskCommentedAssignment(entry, RedactedValueMask, templateInlineComments))
				case dotenv.KindUnknown:
					maskedAfter = append(maskedAfter, RedactedUnknownLine)
				}
			}
		}
	}

	res.Output = out.Format()
	if target == nil {
		res.Changed = true
	} else {
		res.Changed = res.Output != target.Format()
	}

	res.maskedBefore = buildMaskedBefore(target, consumed, opts.Prune, templateCommentRaw, templateInlineComments)
	res.maskedAfter = maskedAfter
	if target != nil {
		res.beforeTrailingNL = target.TrailingNewline
		res.beforeHasBOM = target.HasBOM
		res.beforeLineEnding = target.LineEnding
	}
	res.afterTrailingNL = out.TrailingNewline
	res.afterHasBOM = out.HasBOM
	res.afterLineEnding = out.LineEnding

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
	if val[0] == '"' || val[0] == '\'' || val[0] == '`' || val[0] == '#' {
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
	return r.formatSummary(false)
}

// FormatCheckSummaryLine returns a compact key-count summary for check mode,
// including empty-value counts when DisallowEmpty is enabled.
func (r *Result) FormatCheckSummaryLine(opts CheckOptions) string {
	return r.formatSummary(opts.DisallowEmpty)
}

func (r *Result) formatSummary(includeEmpty bool) string {
	parts := []string{
		fmt.Sprintf("added=%d", len(r.Added)),
		fmt.Sprintf("kept=%d", len(r.Kept)),
	}
	if includeEmpty && len(r.Empty) > 0 {
		parts = append(parts, fmt.Sprintf("empty=%d", len(r.Empty)))
	}
	if len(r.Extra) > 0 {
		parts = append(parts, fmt.Sprintf("extra=%d", len(r.Extra)))
	}
	if len(r.Pruned) > 0 {
		parts = append(parts, fmt.Sprintf("pruned=%d", len(r.Pruned)))
	}
	return strings.Join(parts, ", ")
}
