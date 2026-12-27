// Package toon writes the tools' results in TOON (toonformat.dev), the parts of
// it they use: fields, nested objects, string lists and tables.
package toon

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Doc is a document being written.
type Doc struct {
	b     strings.Builder
	depth int
}

func (d *Doc) line(format string, args ...any) {
	d.b.WriteString(strings.Repeat("  ", d.depth))
	fmt.Fprintf(&d.b, format, args...)
	d.b.WriteByte('\n')
}

// Field writes key: value.
func (d *Doc) Field(key string, v any) { d.line("%s: %s", encodeKey(key), value(v)) }

// Object writes key: and what fill writes, one level deeper.
func (d *Doc) Object(key string, fill func()) {
	d.line("%s:", encodeKey(key))
	d.depth++
	fill()
	d.depth--
}

// List writes a list of strings, on one line as TOON asks for plain values.
func (d *Doc) List(key string, items ...string) {
	if len(items) == 0 {
		d.line("%s: []", encodeKey(key))
		return
	}
	cells := make([]string, len(items))
	for i, s := range items {
		cells[i] = value(s)
	}
	d.line("%s[%d]: %s", encodeKey(key), len(items), strings.Join(cells, ","))
}

// Table writes rows that all have the same fields. A table with no rows says
// so with empty, so that nothing found never reads as nothing printed.
func (d *Doc) Table(key, empty string, fields []string, rows [][]any) {
	if len(rows) == 0 {
		d.Field(key, empty)
		return
	}
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = encodeKey(f)
	}
	d.line("%s[%d]{%s}:", encodeKey(key), len(rows), strings.Join(names, ","))
	d.depth++
	for _, r := range rows {
		cells := make([]string, len(r))
		for i, c := range r {
			cells[i] = value(c)
		}
		d.line("%s", strings.Join(cells, ","))
	}
	d.depth--
}

// String is the document, with the newline a terminal expects after it.
func (d *Doc) String() string { return d.b.String() }

var (
	bareKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)
	numeric = regexp.MustCompile(`(?i)^[+-]?[0-9]+(\.[0-9]+)?(e[+-]?[0-9]+)?$`)
)

func encodeKey(k string) string {
	if bareKey.MatchString(k) {
		return k
	}
	return quote(k)
}

func value(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case string:
		if needsQuotes(x) {
			return quote(x)
		}
		return x
	}
	return value(fmt.Sprint(v))
}

// needsQuotes follows section 7.2 of the specification, for a comma delimiter.
func needsQuotes(s string) bool {
	switch {
	case s == "", s == "true", s == "false", s == "null", numeric.MatchString(s):
		return true
	case strings.TrimSpace(s) != s, s[0] == '-', s[0] == '#':
		return true
	}
	return strings.ContainsAny(s, `:"\[]{},`) || strings.ContainsFunc(s, unicode.IsControl)
}

func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
