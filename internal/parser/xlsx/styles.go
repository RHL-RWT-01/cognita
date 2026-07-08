package xlsx

import (
	"strings"

	"github.com/cognita/cognita/internal/parser/ooxml"
)

// parseSharedStrings reads xl/sharedStrings.xml into an index-ordered
// slice. Each <si> may be a plain <t> or a sequence of formatted runs.
func parseSharedStrings(data []byte) ([]string, error) {
	if len(data) == 0 {
		return nil, nil
	}
	root, err := ooxml.Parse(data)
	if err != nil {
		return nil, err
	}
	items := root.Elements("si")
	out := make([]string, 0, len(items))
	for _, si := range items {
		out = append(out, richText(si))
	}
	return out, nil
}

// styleTable maps a cell's style index to whether its number format is a
// date/time format, which is how a serial number is recognized as a date.
type styleTable struct {
	// dateXf[styleIndex] is true when that cell format renders a date.
	dateXf []bool
}

// Builtin number-format IDs that render dates or times (ECMA-376 §18.8.30).
var builtinDateFmt = map[int]bool{
	14: true, 15: true, 16: true, 17: true, 18: true, 19: true,
	20: true, 21: true, 22: true, 45: true, 46: true, 47: true,
}

// parseStyles reads xl/styles.xml and records, per cellXfs entry, whether
// its number format is a date format.
func parseStyles(data []byte) (*styleTable, error) {
	st := &styleTable{}
	if len(data) == 0 {
		return st, nil
	}
	root, err := ooxml.Parse(data)
	if err != nil {
		return nil, err
	}

	custom := map[int]bool{}
	if nf := root.Child("numFmts"); nf != nil {
		for _, f := range nf.Elements("numFmt") {
			id := atoiDefault(f.Attr("numFmtId"), -1)
			if id >= 0 {
				custom[id] = looksLikeDate(f.Attr("formatCode"))
			}
		}
	}

	if xfs := root.Child("cellXfs"); xfs != nil {
		for _, xf := range xfs.Elements("xf") {
			id := atoiDefault(xf.Attr("numFmtId"), 0)
			isDate := builtinDateFmt[id]
			if c, ok := custom[id]; ok {
				isDate = c
			}
			st.dateXf = append(st.dateXf, isDate)
		}
	}
	return st, nil
}

// isDate reports whether the given cell style index renders a date.
func (st *styleTable) isDate(styleIdx string) bool {
	if st == nil || styleIdx == "" {
		return false
	}
	i := atoiDefault(styleIdx, -1)
	if i < 0 || i >= len(st.dateXf) {
		return false
	}
	return st.dateXf[i]
}

// looksLikeDate reports whether a custom format code contains date/time
// field tokens, ignoring quoted literals and escaped characters.
func looksLikeDate(code string) bool {
	code = strings.ToLower(code)
	inQuote := false
	for i := 0; i < len(code); i++ {
		switch c := code[i]; c {
		case '"':
			inQuote = !inQuote
		case '\\':
			i++ // skip escaped char
		case 'y', 'd', 'h', 's':
			if !inQuote {
				return true
			}
		case 'm':
			// 'm' is month or minute; either way it is a date/time field.
			if !inQuote {
				return true
			}
		}
	}
	return false
}
