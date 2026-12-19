package dotenv

import "strings"

// EntryKind classifies each preserved top-level entry in an env document.
type EntryKind int

const (
	KindBlank EntryKind = iota
	KindComment
	KindCommentedAssignment
	KindAssignment
	KindUnknown
)

// QuoteStyle records the quoting used by an assignment value.
type QuoteStyle int

const (
	QuoteNone QuoteStyle = iota
	QuoteSingle
	QuoteDouble
	QuoteBacktick
)

// Diagnostic reports non-fatal issues discovered while parsing a document.
type Diagnostic struct {
	Line    int
	Code    string
	Key     string
	Message string
}

// Entry represents a lossless line or multi-line block in an env file.
type Entry struct {
	Kind          EntryKind
	Line          int
	Raw           string
	Indent        string
	ExportPrefix  string
	Key           string
	AssignOp      string
	RawValue      string
	Value         string
	Quote         QuoteStyle
	InlineComment string
}

// Document represents a parsed env file with enough fidelity for lossless round-trips.
type Document struct {
	HasBOM          bool
	LineEnding      string
	TrailingNewline bool
	Entries         []Entry
	Diagnostics     []Diagnostic
}

// Format reconstructs the document text using its preserved raw entries and line endings.
func (d *Document) Format() string {
	if d == nil {
		return ""
	}
	le := d.LineEnding
	if le == "" {
		le = "\n"
	}

	var b strings.Builder
	if d.HasBOM {
		b.WriteString("\xef\xbb\xbf")
	}
	for i, entry := range d.Entries {
		if i > 0 {
			b.WriteString(le)
		}
		b.WriteString(entry.Raw)
	}
	if d.TrailingNewline && len(d.Entries) > 0 {
		b.WriteString(le)
	}
	return b.String()
}

// ActiveAssignments returns a last-wins map of active KEY=VALUE entries.
func (d *Document) ActiveAssignments() map[string]Entry {
	out := make(map[string]Entry)
	if d == nil {
		return out
	}
	for _, entry := range d.Entries {
		if entry.Kind == KindAssignment {
			out[entry.Key] = entry
		}
	}
	return out
}

// ActiveEntriesOrdered returns the final (last-wins) active entry for each unique key,
// ordered by first appearance.
func (d *Document) ActiveEntriesOrdered() []Entry {
	if d == nil {
		return nil
	}
	lastByKey := d.ActiveAssignments()
	seen := make(map[string]bool, len(lastByKey))
	var ordered []Entry
	for _, entry := range d.Entries {
		if entry.Kind != KindAssignment || seen[entry.Key] {
			continue
		}
		seen[entry.Key] = true
		ordered = append(ordered, lastByKey[entry.Key])
	}
	return ordered
}

// UnknownLines returns the 1-based line numbers of all unrecognized entries.
func (d *Document) UnknownLines() []int {
	if d == nil {
		return nil
	}
	var lines []int
	for _, entry := range d.Entries {
		if entry.Kind == KindUnknown {
			lines = append(lines, entry.Line)
		}
	}
	return lines
}

// DuplicateKeys returns diagnostics for all duplicate active keys in the document.
func (d *Document) DuplicateKeys() []Diagnostic {
	if d == nil {
		return nil
	}
	var dups []Diagnostic
	for _, diag := range d.Diagnostics {
		if diag.Code == "duplicate_key" {
			dups = append(dups, diag)
		}
	}
	return dups
}

// NormalizeValueForAssignOp returns the serialized rawValue and QuoteStyle that
// RenderAssignment emits for assignOp, quoting leading '#' unquoted values when
// assignOp ends with horizontal whitespace.
func NormalizeValueForAssignOp(assignOp, rawValue string, quote QuoteStyle) (string, QuoteStyle) {
	if rawValue != "" && quote == QuoteNone && strings.HasPrefix(rawValue, "#") &&
		(strings.HasSuffix(assignOp, " ") || strings.HasSuffix(assignOp, "\t")) {
		return quoteDouble(rawValue), QuoteDouble
	}
	return rawValue, quote
}

// RenderAssignment builds a valid serialized assignment line/block from structured parts.
func RenderAssignment(indent, exportPrefix, key, assignOp, rawValue string, quote QuoteStyle, inlineComment string) string {
	if assignOp == "" {
		assignOp = "="
	}
	if rawValue == "" {
		// Trim trailing horizontal spaces after '=' for empty values so repeated
		// sync runs with inline comments do not accumulate extra spaces.
		assignOp = strings.TrimRight(assignOp, " \t")
		if assignOp == "" {
			assignOp = "="
		}
	} else {
		rawValue, quote = NormalizeValueForAssignOp(assignOp, rawValue, quote)
	}
	var b strings.Builder
	b.WriteString(indent)
	b.WriteString(exportPrefix)
	b.WriteString(key)
	b.WriteString(assignOp)
	b.WriteString(rawValue)
	if inlineComment != "" {
		needsSpace := quote == QuoteNone && !strings.HasPrefix(inlineComment, " ") && !strings.HasPrefix(inlineComment, "\t")
		if needsSpace {
			b.WriteByte(' ')
		}
		b.WriteString(inlineComment)
	}
	return b.String()
}

func quoteDouble(val string) string {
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
	return b.String()
}
