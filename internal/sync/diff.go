package sync

import (
	"fmt"
	"strings"

	"github.com/17-sss/envalign/internal/dotenv"
)

const (
	// PreservedValueMask replaces non-empty local values preserved in masked diffs.
	PreservedValueMask = "<preserved>"
	// RedactedValueMask replaces non-empty local values that are pruned or commented out in target.
	RedactedValueMask = "<redacted>"
	// OverrideValueMask replaces non-empty interactive override values in masked diffs.
	OverrideValueMask = "<override>"
	// RedactedLocalComment replaces local-only comment lines in target during masked diff rendering.
	RedactedLocalComment = "# <redacted local comment>"
	// RedactedInlineComment replaces local-only inline comments in target during masked diff rendering.
	RedactedInlineComment = " # <redacted comment>"
	// RedactedUnknownLine replaces unrecognized raw lines in target during masked diff rendering.
	RedactedUnknownLine = "<redacted unknown line>"

	defaultDiffContext = 3
	maxDiffTraceInts   = 4_000_000
)

// MaskedDiff returns a unified diff preview between target and synced output with
// all existing local secret values and non-template local comments masked.
// Returns an empty string when unchanged.
func (r *Result) MaskedDiff(targetLabel string) string {
	if r == nil || !r.Changed {
		return ""
	}
	if targetLabel == "" {
		targetLabel = ".env"
	}
	oldLabel := targetLabel
	if !r.TargetExists {
		oldLabel = "/dev/null"
	}
	metadataChanged := r.TargetExists &&
		(r.beforeHasBOM != r.afterHasBOM || r.beforeLineEnding != r.afterLineEnding)
	return formatUnifiedDiff(
		oldLabel,
		targetLabel,
		r.maskedBefore,
		r.maskedAfter,
		r.beforeTrailingNL,
		r.afterTrailingNL,
		r.TargetExists,
		metadataChanged,
		defaultDiffContext,
	)
}

func collectTemplatePublicText(template *dotenv.Document) (commentRaw map[string]bool, inlineComments map[string]bool) {
	commentRaw = map[string]bool{
		ExtraSectionHeader: true,
	}
	inlineComments = make(map[string]bool)
	if template == nil {
		return commentRaw, inlineComments
	}
	for _, entry := range template.Entries {
		switch entry.Kind {
		case dotenv.KindComment, dotenv.KindCommentedAssignment:
			commentRaw[entry.Raw] = true
			if entry.InlineComment != "" {
				inlineComments[entry.InlineComment] = true
			}
		case dotenv.KindAssignment:
			if entry.InlineComment != "" {
				inlineComments[entry.InlineComment] = true
			}
		}
	}
	return commentRaw, inlineComments
}

func maskInlineComment(inlineComment string, templateInlineComments map[string]bool) string {
	if inlineComment == "" {
		return ""
	}
	if templateInlineComments[inlineComment] {
		return inlineComment
	}
	return RedactedInlineComment
}

func maskLocalComment(entry dotenv.Entry) string {
	return entry.Indent + RedactedLocalComment
}

func maskAssignment(entry dotenv.Entry, mask string, templateInlineComments map[string]bool) string {
	inlineComment := maskInlineComment(entry.InlineComment, templateInlineComments)
	if entry.Value == "" {
		return dotenv.RenderAssignment(
			entry.Indent,
			entry.ExportPrefix,
			entry.Key,
			entry.AssignOp,
			entry.RawValue,
			entry.Quote,
			inlineComment,
		)
	}
	return dotenv.RenderAssignment(
		entry.Indent,
		entry.ExportPrefix,
		entry.Key,
		entry.AssignOp,
		mask,
		dotenv.QuoteNone,
		inlineComment,
	)
}

func maskCommentedAssignment(entry dotenv.Entry, mask string, templateInlineComments map[string]bool) string {
	inlineComment := maskInlineComment(entry.InlineComment, templateInlineComments)
	rest := strings.TrimPrefix(entry.Raw, entry.Indent)
	if len(rest) == 0 || rest[0] != '#' {
		return entry.Indent + RedactedLocalComment
	}
	afterHash := 1
	for afterHash < len(rest) && (rest[afterHash] == ' ' || rest[afterHash] == '\t') {
		afterHash++
	}
	hashPrefix := rest[:afterHash]
	rawVal := mask
	quote := dotenv.QuoteNone
	if entry.Value == "" {
		rawVal = entry.RawValue
		quote = entry.Quote
	}
	return entry.Indent + hashPrefix + dotenv.RenderAssignment(
		"",
		entry.ExportPrefix,
		entry.Key,
		entry.AssignOp,
		rawVal,
		quote,
		inlineComment,
	)
}

func buildMaskedBefore(
	target *dotenv.Document,
	consumed map[string]bool,
	prune bool,
	templateCommentRaw map[string]bool,
	templateInlineComments map[string]bool,
) []string {
	if target == nil {
		return nil
	}

	var lines []string
	for _, entry := range target.Entries {
		switch entry.Kind {
		case dotenv.KindBlank:
			lines = appendDisplayLines(lines, entry.Raw)
		case dotenv.KindComment:
			if templateCommentRaw[entry.Raw] {
				lines = appendDisplayLines(lines, entry.Raw)
			} else {
				lines = append(lines, maskLocalComment(entry))
			}
		case dotenv.KindAssignment:
			mask := PreservedValueMask
			if prune && !consumed[entry.Key] {
				mask = RedactedValueMask
			}
			lines = appendDisplayLines(lines, maskAssignment(entry, mask, templateInlineComments))
		case dotenv.KindCommentedAssignment:
			if templateCommentRaw[entry.Raw] {
				lines = appendDisplayLines(lines, entry.Raw)
			} else {
				lines = appendDisplayLines(lines, maskCommentedAssignment(entry, RedactedValueMask, templateInlineComments))
			}
		case dotenv.KindUnknown:
			lines = append(lines, RedactedUnknownLine)
		}
	}
	return lines
}

func appendDisplayLines(dst []string, raw string) []string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	parts := strings.Split(normalized, "\n")
	return append(dst, parts...)
}

type diffOpKind int

const (
	opEqual diffOpKind = iota
	opDelete
	opInsert
)

type diffOp struct {
	kind    diffOpKind
	line    string
	oldLine int // 1-based line number in before
	newLine int // 1-based line number in after
}

func computeDiffOps(a, b []string) []diffOp {
	return computeDiffOpsWithBudget(a, b, maxDiffTraceInts)
}

func computeDiffOpsWithBudget(a, b []string, traceBudget int) []diffOp {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}

	// Trim matching prefix and suffix so large files with localized edits stay tiny.
	prefix := 0
	for prefix < n && prefix < m && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && a[n-1-suffix] == b[m-1-suffix] {
		suffix++
	}

	midA := a[prefix : n-suffix]
	midB := b[prefix : m-suffix]

	ops := make([]diffOp, 0, n+m)
	for i := 0; i < prefix; i++ {
		ops = append(ops, diffOp{kind: opEqual, line: a[i]})
	}
	ops = append(ops, myersMiddleOps(midA, midB, traceBudget)...)
	for i := n - suffix; i < n; i++ {
		ops = append(ops, diffOp{kind: opEqual, line: a[i]})
	}
	return annotateLineNumbers(ops)
}

func myersMiddleOps(a, b []string, traceBudget int) []diffOp {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil
	}
	if n == 0 {
		ops := make([]diffOp, m)
		for i, s := range b {
			ops[i] = diffOp{kind: opInsert, line: s}
		}
		return ops
	}
	if m == 0 {
		ops := make([]diffOp, n)
		for i, s := range a {
			ops[i] = diffOp{kind: opDelete, line: s}
		}
		return ops
	}

	maxD := n + m
	offset := maxD
	v := make([]int, 2*maxD+1)
	// Store only the active diagonal slice [-d..+d] per step to bound memory tightly.
	trace := make([][]int, 0, 16)
	traceInts := 0

	found := false
	for d := 0; d <= maxD; d++ {
		windowLen := 2*d + 1
		if traceBudget > 0 && traceInts+windowLen > traceBudget {
			return fallbackReplaceOps(a, b)
		}
		snap := make([]int, windowLen)
		copy(snap, v[offset-d:offset+d+1])
		trace = append(trace, snap)
		traceInts += windowLen

		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				found = true
				break
			}
		}
		if found {
			break
		}
	}

	var rev []diffOp
	x, y := n, m
	for d := len(trace) - 1; d > 0; d-- {
		prev := trace[d]
		prevOffset := d
		k := x - y
		var prevK int
		if k == -d || (k != d && prev[prevOffset+k-1] < prev[prevOffset+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := prev[prevOffset+prevK]
		prevY := prevX - prevK

		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, diffOp{kind: opEqual, line: a[x]})
		}
		if x == prevX {
			y--
			rev = append(rev, diffOp{kind: opInsert, line: b[y]})
		} else {
			x--
			rev = append(rev, diffOp{kind: opDelete, line: a[x]})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, diffOp{kind: opEqual, line: a[x]})
	}

	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func fallbackReplaceOps(a, b []string) []diffOp {
	ops := make([]diffOp, 0, len(a)+len(b))
	for _, s := range a {
		ops = append(ops, diffOp{kind: opDelete, line: s})
	}
	for _, s := range b {
		ops = append(ops, diffOp{kind: opInsert, line: s})
	}
	return ops
}

func annotateLineNumbers(ops []diffOp) []diffOp {
	oldLine := 1
	newLine := 1
	for i := range ops {
		ops[i].oldLine = oldLine
		ops[i].newLine = newLine
		switch ops[i].kind {
		case opEqual:
			oldLine++
			newLine++
		case opDelete:
			oldLine++
		case opInsert:
			newLine++
		}
	}
	return ops
}

type diffHunk struct {
	start int // inclusive index in ops
	end   int // exclusive index in ops
}

func formatUnifiedDiff(
	oldLabel, newLabel string,
	before, after []string,
	beforeTrailingNL, afterTrailingNL bool,
	targetExists bool,
	metadataChanged bool,
	context int,
) string {
	ops := computeDiffOps(before, after)

	// If an equal line is the last line of before or after and differs in whether
	// it is followed by a newline, split it into delete+insert so unified diff
	// renders "\ No newline at end of file" accurately.
	if targetExists && len(ops) > 0 {
		lastOldLine := len(before)
		lastNewLine := len(after)
		expanded := make([]diffOp, 0, len(ops)+1)
		for _, op := range ops {
			if op.kind == opEqual {
				oldNoNL := op.oldLine == lastOldLine && !beforeTrailingNL
				newNoNL := op.newLine == lastNewLine && !afterTrailingNL
				if oldNoNL != newNoNL {
					expanded = append(expanded,
						diffOp{kind: opDelete, line: op.line, oldLine: op.oldLine, newLine: op.newLine},
						diffOp{kind: opInsert, line: op.line, oldLine: op.oldLine + 1, newLine: op.newLine},
					)
					continue
				}
			}
			expanded = append(expanded, op)
		}
		ops = expanded
	}

	var hunks []diffHunk
	for i, op := range ops {
		if op.kind == opEqual {
			continue
		}
		hStart := i - context
		if hStart < 0 {
			hStart = 0
		}
		hEnd := i + 1 + context
		if hEnd > len(ops) {
			hEnd = len(ops)
		}
		if len(hunks) > 0 && hStart <= hunks[len(hunks)-1].end {
			hunks[len(hunks)-1].end = hEnd
		} else {
			hunks = append(hunks, diffHunk{start: hStart, end: hEnd})
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n", oldLabel)
	fmt.Fprintf(&b, "+++ %s\n", newLabel)

	if len(hunks) == 0 {
		if targetExists {
			if metadataChanged {
				b.WriteString("# (metadata-only change: BOM or line endings)\n")
			} else {
				b.WriteString("# (changes hidden by masking or whitespace normalization)\n")
			}
		}
		return b.String()
	}

	lastOldLine := len(before)
	lastNewLine := len(after)

	for _, h := range hunks {
		oldCount := 0
		newCount := 0
		for _, op := range ops[h.start:h.end] {
			switch op.kind {
			case opEqual:
				oldCount++
				newCount++
			case opDelete:
				oldCount++
			case opInsert:
				newCount++
			}
		}

		oldStart := ops[h.start].oldLine
		if oldCount == 0 {
			oldStart--
		}
		newStart := ops[h.start].newLine
		if newCount == 0 {
			newStart--
		}

		fmt.Fprintf(&b, "@@ -%s +%s @@\n", formatHunkRange(oldStart, oldCount), formatHunkRange(newStart, newCount))
		for _, op := range ops[h.start:h.end] {
			switch op.kind {
			case opEqual:
				b.WriteByte(' ')
				b.WriteString(op.line)
				b.WriteByte('\n')
				if op.oldLine == lastOldLine && !beforeTrailingNL && targetExists {
					b.WriteString("\\ No newline at end of file\n")
				}
			case opDelete:
				b.WriteByte('-')
				b.WriteString(op.line)
				b.WriteByte('\n')
				if op.oldLine == lastOldLine && !beforeTrailingNL && targetExists {
					b.WriteString("\\ No newline at end of file\n")
				}
			case opInsert:
				b.WriteByte('+')
				b.WriteString(op.line)
				b.WriteByte('\n')
				if op.newLine == lastNewLine && !afterTrailingNL {
					b.WriteString("\\ No newline at end of file\n")
				}
			}
		}
	}

	return b.String()
}

func formatHunkRange(start, count int) string {
	if count == 1 {
		return fmt.Sprintf("%d", start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}
