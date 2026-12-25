// Package files is the direct source of what no system holds (S31-F, docs/S31F_SCOPE.md, docs/ADR_0012_MANUAL_DATASETS.md): tables that people keep
// in a spreadsheet and give the platform as a text, pasted or in a CSV file. Read makes the text a table, exactly or not at all; the versions of a
// file are in the platform's own store (direct.FileStore), and the Backend here answers a read from the version in force.
package files

import (
	"cmp"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"idp.local/reporting/adapters/direct"
)

// Problem is one place of the text that cannot be taken: the row of the table as the person sees it, the row of the names being 1, the column from
// 1, and a code of the set below. It carries no value: a value of the data belongs in no answer that says what is wrong.
type Problem struct {
	Row    int    `json:"row,omitempty"`
	Column int    `json:"column,omitempty"`
	Code   string `json:"code"`
}

// Note is something a person should look at before they keep the table: it is taken, and may not be what was meant. Rows are the first it is about
// and Count is all of them.
type Note struct {
	Column int    `json:"column,omitempty"`
	Code   string `json:"code"`
	Rows   []int  `json:"rows,omitempty"`
	Count  int    `json:"count,omitempty"`
}

// The codes of what is not taken.
const (
	CodeEmpty         = "NO_ROWS"
	CodeTooManyRows   = "TOO_MANY_ROWS"
	CodeTooWide       = "TOO_MANY_COLUMNS"
	CodeHeaderMissing = "COLUMN_WITHOUT_A_NAME"
	CodeHeaderTwice   = "COLUMN_NAMED_TWICE"
	CodeHeaderLong    = "COLUMN_NAME_TOO_LONG"
	CodeRowWidth      = "ROW_OF_ANOTHER_WIDTH"
	CodeQuotes        = "QUOTES_DO_NOT_CLOSE"
	CodeCharacter     = "UNREADABLE_CHARACTER"
	CodeTextLong      = "TEXT_TOO_LONG"
	CodeSheetError    = "SPREADSHEET_ERROR" // #N/A, #REF!, #####
	CodeDigitsLost    = "DIGITS_LOST"       // 1.23E+14: the spreadsheet showed a number shortened, and the text has only what it showed
	CodeNotNumber     = "NOT_A_NUMBER"
	CodeNotWhole      = "NOT_A_WHOLE_NUMBER"
	CodeNumberLong    = "NUMBER_TOO_LONG"
	CodePercent       = "PERCENT"
	CodeCurrency      = "CURRENCY_SIGN"
	CodeParentheses   = "NEGATIVE_IN_PARENTHESES"
	CodeNotDate       = "NOT_A_DATE"
	CodeDateOrder     = "DATE_WITHOUT_THE_YEAR_FIRST"
	CodeNotTime       = "NOT_A_TIME"
	CodeNotBoolean    = "NOT_TRUE_OR_FALSE"
	CodeTypeUnknown   = "TYPE_OF_NO_COLUMN" // a type was chosen for a column that is not there
)

// The codes of a note. A note may also carry the code of a problem: the column is kept as a text because its values are of that form.
const (
	NoteMixed     = "MOSTLY_ANOTHER_TYPE" // kept as a text because of the rows it names; the others are numbers or dates
	NoteGrouped   = "GROUPED_NUMBERS"     // 1,234 was read as 1234
	NoteRounded   = "DIGITS_MAY_BE_LOST"  // a spreadsheet keeps fifteen digits of a number: the ones after them are all zero
	NoteTotalRow  = "ROW_LOOKS_LIKE_A_TOTAL"
	NoteBlankRows = "BLANK_ROWS_LEFT_OUT"
)

const (
	maxProblems = 100 // of one text that are told; Reading.Count says how many there are
	maxNoteRows = 5
	maxText     = 4096 // bytes of a text a dataset can hold (reporting's rule of a cell)
	maxNumber   = 100  // characters of a number: with the most decimals a column can have, still within reporting's rule of a cell
	maxName     = direct.MaxSourceNameBytes
	exactDigits = 15 // of a number that a spreadsheet keeps
)

// Choice is what is known of the table before it is read: the types a person chose for columns, by name, and the columns of the version before,
// whose types are kept where the values allow it, so that next month's numbers in a column of texts do not make it another column.
type Choice struct {
	Types map[string]direct.Family
	Like  []direct.SourceColumn
}

// Reading is what a text holds. With a problem nothing of it is taken, and Content is what could be read of the columns, for a page to show.
type Reading struct {
	Content  direct.FileContent
	Problems []Problem // the first maxProblems, by row and column
	Count    int       // of the problems
	Notes    []Note
}

// Read makes a text the table it writes out: cells apart by tabs, as a spreadsheet copies them, or by commas, as a CSV file has them; the first row
// names the columns. The space around a cell is dropped and an empty cell is no value. Every value is kept exactly or refused: nothing is rounded,
// and nothing that has two readings is given one.
func Read(text string, choice Choice) Reading {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.TrimPrefix(text, "\ufeff"))
	rows, broken := split(text)
	v := &reader{}
	if broken > 0 {
		v.wrong(broken, 0, CodeQuotes)
		return v.done()
	}
	first := slices.IndexFunc(rows, func(row []string) bool { return !blank(row) })
	if first < 0 {
		v.wrong(0, 0, CodeEmpty)
		return v.done()
	}
	names := v.header(first+1, rows[first], rows[first+1:])
	if len(v.problems) > 0 {
		return v.done()
	}
	var body [][]string
	var at []int // the row each stands in
	var blanks []int
	for i, row := range rows[first+1:] {
		n := first + 2 + i
		if blank(row) {
			blanks = append(blanks, n)
			continue
		}
		if len(row) < len(names) || !blank(row[len(names):]) {
			v.wrong(n, 0, CodeRowWidth)
			continue
		}
		body, at = append(body, row[:len(names)]), append(at, n)
	}
	// The rows after the last one are the end of the text and nothing left out.
	last := first + 1
	if len(at) > 0 {
		last = max(last, at[len(at)-1])
	}
	blanks = slices.DeleteFunc(blanks, func(n int) bool { return n > last })
	switch {
	case len(body) == 0 && len(v.problems) == 0:
		v.wrong(0, 0, CodeEmpty)
	case len(body) > direct.MaxFileRows:
		v.wrong(0, 0, CodeTooManyRows)
	}
	for name := range choice.Types {
		if !slices.Contains(names, name) {
			v.wrong(0, 0, CodeTypeUnknown)
		}
	}
	if len(v.problems) > 0 {
		for _, name := range names { // their names are known, whatever they hold
			v.columns = append(v.columns, direct.SourceColumn{Name: name, Type: string(direct.FamilyString), Family: direct.FamilyString})
		}
		return v.done()
	}
	out := make([][]*string, len(body))
	for i := range out {
		out[i] = make([]*string, len(names))
	}
	for c, name := range names {
		cells := make([]string, len(body))
		for i, row := range body {
			cells[i] = row[c]
		}
		column, raws := v.column(c+1, name, cells, at, choice)
		v.columns = append(v.columns, column)
		for i, raw := range raws {
			out[i][c] = raw
		}
	}
	v.rows = out
	v.note(Note{Code: NoteBlankRows}, blanks)
	var totals []int
	for i, row := range body {
		if slices.ContainsFunc(row, isTotal) {
			totals = append(totals, at[i])
		}
	}
	v.note(Note{Code: NoteTotalRow}, totals)
	return v.done()
}

type reader struct {
	columns  []direct.SourceColumn
	rows     [][]*string
	problems []Problem
	notes    []Note
}

func (v *reader) wrong(row, column int, code string) {
	v.problems = append(v.problems, Problem{Row: row, Column: column, Code: code})
}

func (v *reader) note(n Note, rows []int) {
	if len(rows) == 0 {
		return
	}
	n.Rows, n.Count = slices.Clone(rows[:min(len(rows), maxNoteRows)]), len(rows)
	v.notes = append(v.notes, n)
}

func (v *reader) done() Reading {
	slices.SortStableFunc(v.problems, func(a, b Problem) int { return cmp.Or(a.Row-b.Row, a.Column-b.Column) })
	out := Reading{Problems: v.problems[:min(len(v.problems), maxProblems)], Count: len(v.problems), Notes: v.notes, Content: direct.FileContent{Columns: v.columns, Rows: v.rows}}
	if out.Count > 0 {
		out.Content.Rows = nil
	}
	return out
}

// separator is what keeps the cells of the first row that has anything apart: a tab where there is one, else a comma. A row with neither is of one
// column, as it is copied out of a spreadsheet, and a comma below it is a character.
func separator(text string) byte {
	comma, start, line := false, true, 0 // start: at the start of a cell; line: where the row begins, all before it being empty
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == '\t':
			return '\t'
		case c == '"' && start:
			start = false
			for end := i + 1; end < len(text); end++ { // a cell that does not close is read as it stands
				if text[end] != '"' {
					continue
				}
				if end+1 < len(text) && text[end+1] == '"' {
					end++
					continue
				}
				i = end
				break
			}
		case c == ',':
			comma, start = true, true
		case c == '\n':
			if comma {
				return ','
			}
			if strings.TrimSpace(text[line:i]) != "" {
				return '\t'
			}
			start, line = true, i+1
		default:
			start = false
		}
	}
	if comma {
		return ','
	}
	return '\t'
}

// split cuts a text into rows of cells, which the separator keeps apart. A cell that begins with a quote and ends with one holds what is between them, line ends too, a doubled quote being one. A spreadsheet copies a cell that has a
// quote in it and no line end as it stands, so among tabs a quote that does not close a cell is a character of it; among commas it is an error,
// whose row is answered.
func split(text string) (rows [][]string, broken int) {
	comma := separator(text)
	row := []string{}
	for i := 0; ; {
		cell, next, ok := "", i, false
		if i < len(text) && text[i] == '"' {
			if cell, next, ok = quoted(text, i, comma); !ok && comma == ',' {
				return nil, len(rows) + 1
			}
		}
		if !ok {
			next = i + strings.IndexFunc(text[i:], func(c rune) bool { return c == rune(comma) || c == '\n' })
			if next < i {
				next = len(text)
			}
			cell = text[i:next]
		}
		row = append(row, strings.TrimFunc(cell, space))
		if next < len(text) && text[next] == comma {
			i = next + 1
			continue
		}
		rows, row = append(rows, row), []string{}
		if next >= len(text)-1 { // the end, with or without a last line end
			return rows, 0
		}
		i = next + 1
	}
}

// quoted reads the cell that begins with the quote at i, and answers where it ends: at the separator, the line end or the end of the text.
func quoted(text string, i int, comma byte) (cell string, next int, ok bool) {
	var b strings.Builder
	for i++; i < len(text); i++ {
		if text[i] != '"' {
			b.WriteByte(text[i])
			continue
		}
		if i+1 < len(text) && text[i+1] == '"' {
			b.WriteByte('"')
			i++
			continue
		}
		if i+1 == len(text) || text[i+1] == comma || text[i+1] == '\n' {
			return b.String(), i + 1, true
		}
		return "", 0, false
	}
	return "", 0, false
}

// space is what is dropped around a cell: every white space, and the marks without a width that a copied page leaves.
func space(c rune) bool { return unicode.IsSpace(c) || c == '\u200b' || c == '\ufeff' }

func blank(row []string) bool {
	return !slices.ContainsFunc(row, func(s string) bool { return s != "" })
}

// filled is how many cells a row has up to the last one with something in it.
func filled(row []string) int {
	n := len(row)
	for n > 0 && row[n-1] == "" {
		n--
	}
	return n
}

// header reads the names of the columns. Columns after the last name that have nothing in them are the empty part of the sheet.
func (v *reader) header(at int, row []string, rest [][]string) []string {
	wide := filled(row)
	for _, below := range rest {
		wide = max(wide, filled(below[:min(len(below), len(row))]))
	}
	if wide > direct.MaxFileColumns {
		v.wrong(at, 0, CodeTooWide)
		return nil
	}
	names := make([]string, wide)
	for i, cell := range row[:wide] {
		name := strings.Join(strings.FieldsFunc(cell, space), " ") // a name in two lines of its cell is one name
		switch {
		case name == "":
			v.wrong(at, i+1, CodeHeaderMissing)
		case len(name) > maxName:
			v.wrong(at, i+1, CodeHeaderLong)
		case !readable(name) || strings.ContainsFunc(name, unicode.IsControl):
			v.wrong(at, i+1, CodeCharacter)
		case slices.Contains(names[:i], name):
			v.wrong(at, i+1, CodeHeaderTwice)
		}
		names[i] = name
	}
	return names
}

// readable: a text the platform can keep and show. U+FFFD stands where a file was read in another encoding than it was written in.
func readable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(c rune) bool {
		return c < 0x20 && c != '\t' && c != '\n' || c == 0x7f || c == utf8.RuneError || c == 0xFFFE || c == 0xFFFF
	})
}

// Types are the types a person may choose for a column.
var Types = append([]direct.Family{direct.FamilyString}, inferred...)

// inferred are the types a column may turn out to be, the narrowest first; a column that is none of them is of texts.
var inferred = []direct.Family{direct.FamilyInteger, direct.FamilyDecimal, direct.FamilyDate, direct.FamilyTime, direct.FamilyInstant, direct.FamilyBoolean}

// column makes the cells of one column values of one type: the one a person chose, else the one it had in the version before, else the narrowest that
// takes every value. A column that was chosen names every cell that is not of the type; one that was not becomes a column of texts, with a note
// when most of its cells say something else.
func (v *reader) column(n int, name string, cells []string, at []int, choice Choice) (direct.SourceColumn, []*string) {
	out := direct.SourceColumn{Name: name, Type: string(direct.FamilyString), Family: direct.FamilyString}
	bad := false
	for i, cell := range cells {
		code := ""
		switch {
		case cell == "":
			out.Nullable = true
		case !readable(cell):
			code = CodeCharacter
		case len(cell) > maxText:
			code = CodeTextLong
		case sheetError(cell):
			code = CodeSheetError
		case shortened.MatchString(cell):
			code = CodeDigitsLost
		}
		if code != "" {
			v.wrong(at[i], n, code)
			bad = true
		}
	}
	chosen, wasChosen := choice.Types[name]
	if bad {
		if wasChosen {
			out.Family, out.Type = chosen, string(chosen)
		}
		return out, nil
	}
	fits := func(f direct.Family, freely bool) bool {
		return !slices.ContainsFunc(cells, func(cell string) bool {
			if cell == "" {
				return false
			}
			_, code := value(f, cell)
			return code != "" || !freely && names(f, cell)
		})
	}
	empty := !slices.ContainsFunc(cells, func(cell string) bool { return cell != "" })
	switch before := slices.IndexFunc(choice.Like, func(c direct.SourceColumn) bool { return c.Name == name }); {
	case wasChosen:
		out.Family = chosen
	case before >= 0 && fits(choice.Like[before].Family, true):
		out.Family = choice.Like[before].Family
	case !empty:
		if i := slices.IndexFunc(inferred, func(f direct.Family) bool { return fits(f, false) }); i >= 0 {
			out.Family = inferred[i]
		}
	}
	raws := make([]*string, len(cells))
	var grouped, rounded []int
	whole, scale := 0, 0
	for i, cell := range cells {
		if cell == "" {
			continue
		}
		raw, code := value(out.Family, cell)
		if code != "" {
			v.wrong(at[i], n, code)
			continue
		}
		raws[i] = &raw
		if number.MatchString(cell) {
			if out.Family != direct.FamilyString && strings.Contains(cell, ",") {
				grouped = append(grouped, at[i])
			}
			if d := strings.TrimLeft(raw, "-"); len(d) > exactDigits && !strings.Contains(d, ".") && strings.Trim(d[exactDigits:], "0") == "" {
				rounded = append(rounded, at[i])
			}
			before, after, _ := strings.Cut(strings.TrimPrefix(raw, "-"), ".")
			whole, scale = max(whole, len(before)), max(scale, len(after))
		}
	}
	switch out.Family {
	case direct.FamilyDecimal:
		out.Type = fmt.Sprintf("decimal(%d,%d)", whole+scale, scale)
	default:
		out.Type = string(out.Family)
	}
	v.note(Note{Column: n, Code: NoteGrouped}, grouped)
	v.note(Note{Column: n, Code: NoteRounded}, rounded)
	if out.Family == direct.FamilyString && !wasChosen {
		v.asText(n, cells, at)
	}
	return out, raws
}

// asText says why a column that looks like another type is kept as a text: all its cells are of one form that is not taken, or most of them are
// numbers or dates and some are not.
func (v *reader) asText(n int, cells []string, at []int) {
	filled, forms, plain, others := 0, map[string][]int{}, 0, []int{}
	for i, cell := range cells {
		if cell == "" {
			continue
		}
		filled++
		if slices.ContainsFunc(inferred, func(f direct.Family) bool { _, code := value(f, cell); return code == "" && !names(f, cell) }) {
			plain++
			continue
		}
		others = append(others, at[i])
		if code := form(cell); code != "" {
			forms[code] = append(forms[code], at[i])
		}
	}
	for code, rows := range forms {
		if len(rows)+plain == filled && len(rows)*2 > filled {
			v.note(Note{Column: n, Code: code}, rows)
			return
		}
	}
	if plain*2 > filled {
		if len(others) == 0 { // numbers and dates in one column: the first that is not like the first cell
			return
		}
		v.note(Note{Column: n, Code: NoteMixed}, others)
	}
}

var (
	number     = regexp.MustCompile(`^-?(\d+|\d{1,3}(,\d{3})+)(\.\d+)?$`)
	percent    = regexp.MustCompile(`^-?[\d,]+(\.\d+)?\s*[%％‰]$`)
	currency   = regexp.MustCompile(`^(-?\s*[¥￥$€£]\s*-?[\d,]+(\.\d+)?|-?[\d,]+(\.\d+)?\s*元)$`)
	accounting = regexp.MustCompile(`^[(（][\d,]+(\.\d+)?[)）]$`)
	dayFirst   = regexp.MustCompile(`^\d{1,2}[-/.]\d{1,2}[-/.](\d{4}|\d{2})$`)
	shortened  = regexp.MustCompile(`^-?\d(\.\d+)?[Ee]\+\d{2,3}$`)
	day        = regexp.MustCompile(`^(\d{4})(?:-(\d{1,2})-(\d{1,2})|/(\d{1,2})/(\d{1,2})|\.(\d{1,2})\.(\d{1,2})|年(\d{1,2})月(\d{1,2})日)$`)
	compact    = regexp.MustCompile(`^\d{8}$`)
	clock      = regexp.MustCompile(`^(\d{1,2}):(\d{2})(?::(\d{2})(\.\d{1,9})?)?$`)
	zone       = regexp.MustCompile(`(Z|[+-]\d{2}:\d{2})$`)
	total      = regexp.MustCompile(`^(合计|总计|小计|共计|累计|总合计|本页合计|total|grandtotal|subtotal|sum)[:：]?$`)
	sheetErrs  = []string{"#N/A", "#VALUE!", "#REF!", "#DIV/0!", "#NUM!", "#NAME?", "#NULL!", "#SPILL!", "#CALC!", "#FIELD!", "#GETTING_DATA", "#BLOCKED!", "#CONNECT!", "#BUSY!", "#UNKNOWN!"}
)

func sheetError(s string) bool {
	return slices.Contains(sheetErrs, s) || len(s) > 1 && strings.Trim(s, "#") == ""
}

func isTotal(s string) bool {
	return total.MatchString(strings.ToLower(strings.Join(strings.FieldsFunc(s, space), "")))
}

// names: a cell that could be of the type and is more likely a text: 007, an account of eighteen digits, a yes in Chinese. A column that has one is
// not taken for the type unless somebody says so.
func names(f direct.Family, cell string) bool {
	if f == direct.FamilyBoolean {
		return cell == "是" || cell == "否"
	}
	if f != direct.FamilyInteger && f != direct.FamilyDecimal {
		return false
	}
	whole, _, _ := strings.Cut(strings.TrimPrefix(cell, "-"), ".")
	return len(whole) > 1 && whole[0] == '0' || len(strings.ReplaceAll(whole, ",", "")) > exactDigits
}

// form says which form that is not taken a cell is in: a code, or "".
func form(cell string) string {
	switch {
	case percent.MatchString(cell):
		return CodePercent
	case currency.MatchString(cell):
		return CodeCurrency
	case accounting.MatchString(cell):
		return CodeParentheses
	case dayFirst.MatchString(cell):
		return CodeDateOrder
	}
	return ""
}

// value is a cell as a value of the type, in the raw form a direct source reads (direct.Raw), or the code of why it is none.
func value(f direct.Family, cell string) (raw, code string) {
	wrong := func(own string) (string, string) {
		if known := form(cell); known != "" && (known == CodeDateOrder) == (own == CodeNotDate || own == CodeNotTime) {
			return "", known
		}
		return "", own
	}
	switch f {
	case direct.FamilyString:
		return cell, ""
	case direct.FamilyInteger, direct.FamilyDecimal:
		if !number.MatchString(cell) {
			return wrong(CodeNotNumber)
		}
		if len(cell) > maxNumber {
			return "", CodeNumberLong
		}
		plain := strings.ReplaceAll(cell, ",", "")
		if f == direct.FamilyDecimal {
			return plain, ""
		}
		if text, ok := direct.Raw(f, plain); ok {
			return text, ""
		}
		return "", CodeNotWhole
	case direct.FamilyDate:
		if text, ok := dayOf(cell); ok {
			return text, ""
		}
		if compact.MatchString(cell) {
			if text, ok := direct.Raw(f, cell[:4]+"-"+cell[4:6]+"-"+cell[6:]); ok {
				return text, ""
			}
		}
		return wrong(CodeNotDate)
	case direct.FamilyTime, direct.FamilyInstant:
		if text, ok := momentOf(f, cell); ok {
			return text, ""
		}
		return wrong(CodeNotTime)
	case direct.FamilyBoolean:
		switch strings.ToLower(cell) {
		case "true", "是":
			return "true", ""
		case "false", "否":
			return "false", ""
		}
		return "", CodeNotBoolean
	}
	return "", CodeTypeUnknown
}

// dayOf reads a day that is written with the year first: 2026-12-24, 2026/1/2, 2026.1.2, 2026年1月2日.
func dayOf(cell string) (string, bool) {
	m := day.FindStringSubmatch(cell)
	if m == nil {
		return "", false
	}
	parts := slices.DeleteFunc(m[1:], func(s string) bool { return s == "" })
	two := func(s string) string { return strings.Repeat("0", 2-len(s)) + s }
	return direct.Raw(direct.FamilyDate, parts[0]+"-"+two(parts[1])+"-"+two(parts[2]))
}

// momentOf reads a day and a time of it: without a zone it is what a clock showed, with one it is an instant.
func momentOf(f direct.Family, cell string) (string, bool) {
	body, offset := cell, ""
	if at := zone.FindStringIndex(cell); at != nil && at[0] > 10 {
		body, offset = strings.TrimSpace(cell[:at[0]]), cell[at[0]:]
	}
	if (offset != "") != (f == direct.FamilyInstant) {
		return "", false
	}
	cut := strings.IndexAny(body, " T")
	if cut < 0 {
		return "", false
	}
	date, ok := dayOf(body[:cut])
	m := clock.FindStringSubmatch(strings.TrimSpace(body[cut+1:]))
	if !ok || m == nil {
		return "", false
	}
	if m[3] == "" {
		m[3] = "00"
	}
	if len(m[1]) == 1 {
		m[1] = "0" + m[1]
	}
	return direct.Raw(f, date+"T"+m[1]+":"+m[2]+":"+m[3]+m[4]+offset)
}

// Total is the exact sum of a column of numbers, for a person who compares two versions; "" for any other column.
func Total(c direct.FileContent, at int) string {
	if f := c.Columns[at].Family; f != direct.FamilyInteger && f != direct.FamilyDecimal {
		return ""
	}
	scale := 0
	for _, row := range c.Rows {
		if row[at] != nil {
			_, fraction, _ := strings.Cut(*row[at], ".")
			scale = max(scale, len(fraction))
		}
	}
	sum := new(big.Int)
	for _, row := range c.Rows {
		if row[at] != nil {
			whole, fraction, _ := strings.Cut(*row[at], ".")
			n, _ := new(big.Int).SetString(whole+fraction+strings.Repeat("0", scale-len(fraction)), 10)
			sum.Add(sum, n)
		}
	}
	return new(big.Rat).SetFrac(sum, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)).FloatString(scale)
}
