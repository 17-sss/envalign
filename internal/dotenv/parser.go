package dotenv

import (
	"fmt"
	"strings"
)

// ParseError indicates invalid syntax that cannot be parsed safely.
type ParseError struct {
	Line    int
	Message string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("line %d: %s", e.Line, e.Message)
}

// Parse parses env file content losslessly into a Document.
func Parse(input string) (*Document, error) {
	doc := &Document{
		LineEnding: "\n",
	}

	if strings.HasPrefix(input, "\xef\xbb\xbf") {
		doc.HasBOM = true
		input = strings.TrimPrefix(input, "\xef\xbb\xbf")
	}

	if idx := strings.IndexByte(input, '\n'); idx >= 0 {
		if idx > 0 && input[idx-1] == '\r' {
			doc.LineEnding = "\r\n"
		}
	}

	if len(input) == 0 {
		return doc, nil
	}

	doc.TrailingNewline = strings.HasSuffix(input, "\n")

	seenKeys := make(map[string]int)
	pos := 0
	line := 1

	for pos < len(input) {
		entryStart := pos
		entryLine := line

		lineEnd, nextPos, hasNewline := scanLineEnd(input, pos)
		lineText := input[pos:lineEnd]

		indentEnd := skipHorizontalSpace(lineText, 0)
		indent := lineText[:indentEnd]
		rest := lineText[indentEnd:]

		// Blank or whitespace-only line.
		if len(rest) == 0 {
			if err := rejectBareCR(entryLine, lineText); err != nil {
				return nil, err
			}
			doc.Entries = append(doc.Entries, Entry{
				Kind: KindBlank,
				Line: entryLine,
				Raw:  lineText,
			})
			pos = nextPos
			if hasNewline {
				line++
			}
			continue
		}

		// Comment or commented-out assignment.
		if rest[0] == '#' {
			if err := rejectBareCR(entryLine, lineText); err != nil {
				return nil, err
			}
			if ca, ok := parseCommentedAssignment(entryLine, lineText, indent, rest); ok {
				doc.Entries = append(doc.Entries, ca)
			} else {
				doc.Entries = append(doc.Entries, Entry{
					Kind:   KindComment,
					Line:   entryLine,
					Raw:    lineText,
					Indent: indent,
				})
			}
			pos = nextPos
			if hasNewline {
				line++
			}
			continue
		}

		// Active assignment attempt.
		prefix, ok := parseAssignmentHeader(rest)
		if !ok {
			if err := rejectBareCR(entryLine, lineText); err != nil {
				return nil, err
			}
			doc.Entries = append(doc.Entries, Entry{
				Kind: KindUnknown,
				Line: entryLine,
				Raw:  lineText,
			})
			doc.Diagnostics = append(doc.Diagnostics, Diagnostic{
				Line:    entryLine,
				Code:    "unknown_line",
				Message: fmt.Sprintf("line %d: unrecognized syntax", entryLine),
			})
			pos = nextPos
			if hasNewline {
				line++
			}
			continue
		}

		afterEqAbs := entryStart + indentEnd + prefix.afterEqOffset
		if err := rejectBareCR(entryLine, input[entryStart:afterEqAbs]); err != nil {
			return nil, err
		}
		entry, endPos, endLine, err := scanAssignmentValue(input, entryStart, entryLine, indent, prefix, afterEqAbs)
		if err != nil {
			return nil, err
		}

		if firstLine, dup := seenKeys[entry.Key]; dup {
			doc.Diagnostics = append(doc.Diagnostics, Diagnostic{
				Line:    entryLine,
				Code:    "duplicate_key",
				Key:     entry.Key,
				Message: fmt.Sprintf("line %d: duplicate key %q (first defined on line %d)", entryLine, entry.Key, firstLine),
			})
		} else {
			seenKeys[entry.Key] = entryLine
		}

		doc.Entries = append(doc.Entries, entry)
		pos = endPos
		line = endLine
	}

	return doc, nil
}

type assignmentHeader struct {
	exportPrefix   string
	key            string
	spacesBeforeEq string
	afterEqOffset  int // offset inside rest right after '='
}

func parseAssignmentHeader(rest string) (assignmentHeader, bool) {
	i := 0
	exportPrefix := ""
	if strings.HasPrefix(rest, "export") && len(rest) > len("export") && isHorizontalSpace(rest[len("export")]) {
		wsEnd := skipHorizontalSpace(rest, len("export"))
		if wsEnd < len(rest) && isKeyStart(rest[wsEnd]) {
			exportPrefix = rest[:wsEnd]
			i = wsEnd
		}
	}

	keyStart := i
	if keyStart >= len(rest) || !isKeyStart(rest[keyStart]) {
		return assignmentHeader{}, false
	}
	i++
	for i < len(rest) && isKeyContinue(rest[i]) {
		i++
	}
	key := rest[keyStart:i]

	wsStart := i
	i = skipHorizontalSpace(rest, i)
	if i >= len(rest) || rest[i] != '=' {
		return assignmentHeader{}, false
	}

	return assignmentHeader{
		exportPrefix:   exportPrefix,
		key:            key,
		spacesBeforeEq: rest[wsStart:i],
		afterEqOffset:  i + 1,
	}, true
}

func parseCommentedAssignment(lineNum int, rawLine, indent, rest string) (Entry, bool) {
	// rest starts with '#'.
	afterHash := skipHorizontalSpace(rest, 1)
	if afterHash >= len(rest) {
		return Entry{}, false
	}
	candidate := rest[afterHash:]
	hdr, ok := parseAssignmentHeader(candidate)
	if !ok {
		return Entry{}, false
	}

	// Guard against prose comments like "# x = 1": allow spaces before '=' only for
	// uppercase env-style keys of length >= 2; otherwise require "KEY=" directly.
	if len(hdr.spacesBeforeEq) > 0 && !isAllUpperKey(hdr.key) {
		return Entry{}, false
	}

	afterEq := candidate[hdr.afterEqOffset:]
	wsAfterEqEnd := skipHorizontalSpace(afterEq, 0)
	wsAfterEq := afterEq[:wsAfterEqEnd]
	valPart := afterEq[wsAfterEqEnd:]

	assignOp := hdr.spacesBeforeEq + "="
	var rawValue, value, inlineComment string
	quote := QuoteNone

	switch {
	case len(valPart) == 0:
		// Commented empty key like "# API_KEY=".
	case valPart[0] == '#' && len(wsAfterEq) > 0:
		inlineComment = wsAfterEq + valPart
	default:
		assignOp += wsAfterEq
		if valPart[0] == '"' || valPart[0] == '\'' || valPart[0] == '`' {
			if q, rv, val, ic, closed := scanSingleLineQuoted(valPart); closed {
				quote = q
				rawValue = rv
				value = val
				inlineComment = ic
			} else {
				rawValue = valPart
				value = valPart
			}
		} else {
			rv, val, ic := splitUnquotedInlineComment(valPart)
			rawValue = rv
			value = val
			inlineComment = ic
		}
	}

	return Entry{
		Kind:          KindCommentedAssignment,
		Line:          lineNum,
		Raw:           rawLine,
		Indent:        indent,
		ExportPrefix:  hdr.exportPrefix,
		Key:           hdr.key,
		AssignOp:      assignOp,
		RawValue:      rawValue,
		Value:         value,
		Quote:         quote,
		InlineComment: inlineComment,
	}, true
}

func scanAssignmentValue(input string, entryStart, entryLine int, indent string, hdr assignmentHeader, afterEqAbs int) (Entry, int, int, error) {
	lineEnd, nextPos, hasNewline := scanLineEnd(input, afterEqAbs)
	wsAfterEqAbs := afterEqAbs
	for wsAfterEqAbs < lineEnd && isHorizontalSpace(input[wsAfterEqAbs]) {
		wsAfterEqAbs++
	}
	wsAfterEq := input[afterEqAbs:wsAfterEqAbs]

	// Empty value (possibly followed by trailing spaces or inline comment).
	if wsAfterEqAbs == lineEnd {
		if err := rejectBareCR(entryLine, input[afterEqAbs:lineEnd]); err != nil {
			return Entry{}, 0, 0, err
		}
		endLine := entryLine
		if hasNewline {
			endLine++
		}
		return Entry{
			Kind:         KindAssignment,
			Line:         entryLine,
			Raw:          input[entryStart:lineEnd],
			Indent:       indent,
			ExportPrefix: hdr.exportPrefix,
			Key:          hdr.key,
			AssignOp:     hdr.spacesBeforeEq + "=",
			RawValue:     "",
			Value:        "",
			Quote:        QuoteNone,
		}, nextPos, endLine, nil
	}

	// Space followed by '#' immediately after '=' is an empty value with an inline comment.
	if input[wsAfterEqAbs] == '#' && len(wsAfterEq) > 0 {
		if err := rejectBareCR(entryLine, input[afterEqAbs:lineEnd]); err != nil {
			return Entry{}, 0, 0, err
		}
		endLine := entryLine
		if hasNewline {
			endLine++
		}
		return Entry{
			Kind:          KindAssignment,
			Line:          entryLine,
			Raw:           input[entryStart:lineEnd],
			Indent:        indent,
			ExportPrefix:  hdr.exportPrefix,
			Key:           hdr.key,
			AssignOp:      hdr.spacesBeforeEq + "=",
			RawValue:      "",
			Value:         "",
			Quote:         QuoteNone,
			InlineComment: input[afterEqAbs:lineEnd],
		}, nextPos, endLine, nil
	}

	assignOp := hdr.spacesBeforeEq + "=" + wsAfterEq
	first := input[wsAfterEqAbs]

	if first == '"' || first == '\'' || first == '`' {
		return scanQuotedAssignment(input, entryStart, entryLine, indent, hdr, assignOp, wsAfterEqAbs)
	}

	// Unquoted single-line value.
	if err := rejectBareCR(entryLine, input[wsAfterEqAbs:lineEnd]); err != nil {
		return Entry{}, 0, 0, err
	}
	rawVal, val, inlineComment := splitUnquotedInlineComment(input[wsAfterEqAbs:lineEnd])
	endLine := entryLine
	if hasNewline {
		endLine++
	}
	return Entry{
		Kind:          KindAssignment,
		Line:          entryLine,
		Raw:           input[entryStart:lineEnd],
		Indent:        indent,
		ExportPrefix:  hdr.exportPrefix,
		Key:           hdr.key,
		AssignOp:      assignOp,
		RawValue:      rawVal,
		Value:         val,
		Quote:         QuoteNone,
		InlineComment: inlineComment,
	}, nextPos, endLine, nil
}

func scanQuotedAssignment(input string, entryStart, entryLine int, indent string, hdr assignmentHeader, assignOp string, valStart int) (Entry, int, int, error) {
	delim := input[valStart]
	var quoteStyle QuoteStyle
	var quoteName string
	switch delim {
	case '"':
		quoteStyle = QuoteDouble
		quoteName = "double-quoted"
	case '\'':
		quoteStyle = QuoteSingle
		quoteName = "single-quoted"
	case '`':
		quoteStyle = QuoteBacktick
		quoteName = "backtick-quoted"
	}

	curLine := entryLine
	closeIdx := -1
	for i := valStart + 1; i < len(input); i++ {
		ch := input[i]
		if ch == '\n' {
			curLine++
			continue
		}
		if delim == '"' && ch == '\\' {
			if i+1 < len(input) {
				if input[i+1] == '\n' {
					curLine++
				}
				i++
			}
			continue
		}
		if ch == delim {
			closeIdx = i
			break
		}
	}

	if closeIdx < 0 {
		return Entry{}, 0, 0, &ParseError{
			Line:    entryLine,
			Message: fmt.Sprintf("unterminated %s value for key %q", quoteName, hdr.key),
		}
	}

	rawValue := input[valStart : closeIdx+1]
	inner := input[valStart+1 : closeIdx]
	decoded := inner
	if quoteStyle == QuoteDouble {
		decoded = decodeDoubleQuoted(inner)
	}

	lineEnd, nextPos, hasNewline := scanLineEnd(input, closeIdx+1)
	trailing := input[closeIdx+1 : lineEnd]
	if err := rejectBareCR(curLine, trailing); err != nil {
		return Entry{}, 0, 0, err
	}
	wsEnd := skipHorizontalSpace(trailing, 0)
	inlineComment := ""
	if wsEnd < len(trailing) {
		if trailing[wsEnd] != '#' {
			return Entry{}, 0, 0, &ParseError{
				Line:    curLine,
				Message: fmt.Sprintf("unexpected characters after closing quote for key %q", hdr.key),
			}
		}
		inlineComment = trailing
	}

	endLine := curLine
	if hasNewline {
		endLine++
	}

	return Entry{
		Kind:          KindAssignment,
		Line:          entryLine,
		Raw:           input[entryStart:lineEnd],
		Indent:        indent,
		ExportPrefix:  hdr.exportPrefix,
		Key:           hdr.key,
		AssignOp:      assignOp,
		RawValue:      rawValue,
		Value:         decoded,
		Quote:         quoteStyle,
		InlineComment: inlineComment,
	}, nextPos, endLine, nil
}

func scanSingleLineQuoted(s string) (QuoteStyle, string, string, string, bool) {
	delim := s[0]
	var style QuoteStyle
	switch delim {
	case '"':
		style = QuoteDouble
	case '\'':
		style = QuoteSingle
	case '`':
		style = QuoteBacktick
	default:
		return QuoteNone, "", "", "", false
	}
	for i := 1; i < len(s); i++ {
		if delim == '"' && s[i] == '\\' {
			i++
			continue
		}
		if s[i] == delim {
			rawVal := s[:i+1]
			inner := s[1:i]
			val := inner
			if style == QuoteDouble {
				val = decodeDoubleQuoted(inner)
			}
			trailing := s[i+1:]
			wsEnd := skipHorizontalSpace(trailing, 0)
			if wsEnd < len(trailing) && trailing[wsEnd] == '#' {
				return style, rawVal, val, trailing, true
			}
			if wsEnd == len(trailing) {
				return style, rawVal, val, "", true
			}
			return QuoteNone, "", "", "", false
		}
	}
	return QuoteNone, "", "", "", false
}

func splitUnquotedInlineComment(valPart string) (rawValue, value, inlineComment string) {
	for i := 1; i < len(valPart); i++ {
		if valPart[i] == '#' && isHorizontalSpace(valPart[i-1]) {
			wsStart := i
			for wsStart > 0 && isHorizontalSpace(valPart[wsStart-1]) {
				wsStart--
			}
			rawValue = valPart[:wsStart]
			value = strings.TrimRight(rawValue, " \t")
			inlineComment = valPart[wsStart:]
			return rawValue, value, inlineComment
		}
	}
	trimmed := strings.TrimRight(valPart, " \t")
	return trimmed, trimmed, ""
}

func decodeDoubleQuoted(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case 'n':
				b.WriteByte('\n')
				i++
				continue
			case 'r':
				b.WriteByte('\r')
				i++
				continue
			case 't':
				b.WriteByte('\t')
				i++
				continue
			case '"':
				b.WriteByte('"')
				i++
				continue
			case '\\':
				b.WriteByte('\\')
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func rejectBareCR(line int, text string) error {
	if strings.IndexByte(text, '\r') >= 0 {
		return &ParseError{
			Line:    line,
			Message: "unsupported bare carriage return (CR); use LF or CRLF line endings",
		}
	}
	return nil
}

func scanLineEnd(input string, pos int) (lineEnd int, nextPos int, hasNewline bool) {
	nl := strings.IndexByte(input[pos:], '\n')
	if nl < 0 {
		return len(input), len(input), false
	}
	absNL := pos + nl
	lineEnd = absNL
	if lineEnd > pos && input[lineEnd-1] == '\r' {
		lineEnd--
	}
	return lineEnd, absNL + 1, true
}

func skipHorizontalSpace(s string, i int) int {
	for i < len(s) && isHorizontalSpace(s[i]) {
		i++
	}
	return i
}

func isHorizontalSpace(b byte) bool {
	return b == ' ' || b == '\t'
}

func isKeyStart(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '_'
}

func isKeyContinue(b byte) bool {
	return isKeyStart(b) || (b >= '0' && b <= '9')
}

func isAllUpperKey(s string) bool {
	if len(s) < 2 {
		return false
	}
	hasUpper := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 'a' && b <= 'z' {
			return false
		}
		if b >= 'A' && b <= 'Z' {
			hasUpper = true
		}
	}
	return hasUpper
}
