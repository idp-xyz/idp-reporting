package doctemplates

import (
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"idp.local/reporting/export/barcode"
	r "idp.local/reporting/reporting"
)

// RowGroup is one document of a 2.0 template: the rows of the frozen snapshot that have the same
// exact values of the template's group fields (ADR 0004, decision 2).
type RowGroup struct {
	Key  []r.Cell // the exact frozen cells of the group fields, in the order of the template (ADR 0028: a key is a list of cells)
	Rows []int    // the snapshot row indices, in the snapshot's order
}

// groupable is what Groups, GroupOf and BindGroup share: a valid 2.0 document bound to the
// dataset the snapshot is of. A 1.x document is bound by row.
func groupable(d Document, s r.Snapshot) error {
	if e := Validate(d); e != nil {
		return e
	}
	if !d.Banded() {
		return r.ErrInvalid
	}
	if d.Binding.Integration != s.Owner.Integration || d.Binding.Dataset != s.Query.Dataset {
		return r.ErrDenied
	}
	return nil
}

func columnIndex(s r.Snapshot) map[string]int {
	out := map[string]int{}
	for i, c := range s.Result.Columns {
		out[c.ID] = i
	}
	return out
}

// groupColumns returns the snapshot columns of the group fields: each must be a column of the
// snapshot (else it is denied, as any field the snapshot lacks) and a dimension, never a metric.
func groupColumns(d Document, s r.Snapshot) ([]int, error) {
	if d.Group == nil {
		return nil, nil
	}
	cols, dims := columnIndex(s), map[string]bool{}
	for _, f := range s.Query.Dimensions {
		dims[f] = true
	}
	out := make([]int, len(d.Group.Fields))
	for i, f := range d.Group.Fields {
		j, ok := cols[f]
		if !ok {
			return nil, r.ErrDenied
		}
		if !dims[f] {
			return nil, fmt.Errorf("doctemplates: a group field must be a dimension: %w", r.ErrUnsupported)
		}
		out[i] = j
	}
	return out, nil
}

// groupKey is the key of a row: the length of each value before it, so that no two different
// tuples of values make the same key.
//
// A cell without a value is a dash, which no length is: the rows without a value in a group field are one group, and not the group of
// the empty text (ADR 0028 decision 1). In a dimension that is not nullable such a cell is an integrity failure (reporting.Cell.In).
func groupKey(row []r.Cell, cols []int, columns []r.Column) (string, []r.Cell, error) {
	var b strings.Builder
	parts := make([]r.Cell, len(cols))
	for i, j := range cols {
		if j >= len(row) {
			return "", nil, r.ErrIntegrity
		}
		v, has, e := row[j].In(columns[j])
		if e != nil {
			return "", nil, e
		}
		parts[i] = row[j]
		if !has {
			b.WriteByte('-')
			continue
		}
		b.WriteString(strconv.Itoa(len(v)))
		b.WriteByte(':')
		b.WriteString(v)
	}
	return b.String(), parts, nil
}

// Groups partitions the frozen rows of the snapshot by the exact strings of the group fields
// (the empty string is a key like any other, and so is no value at all, null), ordered by their first row; the rows of a group keep
// the snapshot's order. Without a group the whole snapshot is one group, with every row, or none
// when the snapshot has none. It refuses a field the snapshot lacks (denied) and a metric as a group
// field (unsupported).
func Groups(d Document, s r.Snapshot) ([]RowGroup, error) {
	if e := groupable(d, s); e != nil {
		return nil, e
	}
	cols, e := groupColumns(d, s)
	if e != nil {
		return nil, e
	}
	rows := s.Result.Rows
	if d.Group == nil {
		if d.Form() {
			// A form without group fields is one document per row, as a 1.x template is (S06-B).
			out := make([]RowGroup, len(rows))
			for i := range rows {
				out[i] = RowGroup{Rows: []int{i}}
			}
			return out, nil
		}
		all := make([]int, len(rows))
		for i := range rows {
			all[i] = i
		}
		return []RowGroup{{Rows: all}}, nil
	}
	var out []*RowGroup
	byKey := map[string]*RowGroup{}
	for i, row := range rows {
		key, parts, e := groupKey(row, cols, s.Result.Columns)
		if e != nil {
			return nil, e
		}
		g := byKey[key]
		if g == nil {
			g = &RowGroup{Key: parts}
			byKey[key] = g
			out = append(out, g)
		}
		g.Rows = append(g.Rows, i)
	}
	groups := make([]RowGroup, len(out))
	for i, g := range out {
		groups[i] = *g
	}
	return groups, nil
}

// GroupOf returns the group that contains the snapshot row; a row the snapshot lacks is invalid.
func GroupOf(d Document, s r.Snapshot, row int) (RowGroup, error) {
	groups, e := Groups(d, s)
	if e != nil {
		return RowGroup{}, e
	}
	if row < 0 || row >= len(s.Result.Rows) {
		return RowGroup{}, r.ErrInvalid
	}
	for _, g := range groups {
		for _, i := range g.Rows {
			if i == row {
				return g, nil
			}
		}
	}
	return RowGroup{}, r.ErrIntegrity
}

// GroupByKey returns the group whose key is exactly the given values, in the order of the template's group fields
// (none for a template without a group, whose one group is the whole snapshot). A key of another length is
// invalid; a key that no group of the snapshot has, and the whole-snapshot group of a snapshot without rows,
// is not found (there are no rows to make a document of). Errors carry no value.
func GroupByKey(d Document, s r.Snapshot, key []r.Cell) (RowGroup, error) {
	groups, e := Groups(d, s)
	if e != nil {
		return RowGroup{}, e
	}
	fields := 0
	if d.Group != nil {
		fields = len(d.Group.Fields)
	}
	if len(key) != fields {
		return RowGroup{}, r.ErrInvalid
	}
	for _, g := range groups {
		if len(g.Rows) > 0 && slices.Equal(g.Key, key) {
			return g, nil
		}
	}
	return RowGroup{}, r.ErrNotFound
}

// BindGroup gives the values of the text elements of a 2.0 document, by element id, and the table's
// data, for one group of an already authorized frozen snapshot, never caller values: a literal as it
// is, a page text with its placeholders still in it (the layout fills them once the pages are known),
// a field from the rows of the group, a group sum as the exact decimal sum of the rows (bound exactly;
// the layout prints it with grouped digits, as the table prints its totals, see GroupDigits). The group
// must be one of the snapshot's, whole. A field that is not a group field must hold the same value
// in every row, else the document is refused with INCONSISTENT_GROUP: picking one row's value would
// be a silent decision, and a value beside an absent one is not the same value. An absent value prints
// nothing; it is left out of a sum, and a sum of values that are all absent prints nothing either. A sum
// of a value that is not a decimal is an integrity failure, and a sum of a metric that its source does not
// declare may be added is refused with NOT_SUMMED (ADR 0028 decision 3).
func BindGroup(d Document, s r.Snapshot, g RowGroup) (map[string]string, *TableData, error) {
	if e := groupable(d, s); e != nil {
		return nil, nil, e
	}
	if e := wholeGroup(d, s, g); e != nil {
		return nil, nil, e
	}
	cols, metrics := columnIndex(s), map[string]bool{}
	for _, m := range s.Query.Metrics {
		metrics[m.ID] = true
	}
	clock, e := r.ClockFor(s.Query.Timezone, s.Result.Columns)
	if e != nil {
		return nil, nil, e
	}
	groupPos := map[string]int{}
	if d.Group != nil {
		for i, f := range d.Group.Fields {
			groupPos[f] = i
		}
	}
	values := map[string]string{}
	for _, bi := range d.Items() {
		it := bi.Item
		// A text, and the value a barcode or a QR code encodes (schema 2.1): bound the same way. The issue number is no value of the
		// snapshot: the renderer supplies it (a placeholder in a preview, the worst case in the check, the product's in the issue).
		if (it.Type != TypeText && it.Type != TypeBarcode && it.Type != TypeQRCode) || it.Source == SourceIssueNumber {
			continue
		}
		text := it.Text
		switch it.Source {
		case SourceField:
			j, ok := cols[it.Field]
			if !ok {
				return nil, nil, r.ErrDenied
			}
			// A code encodes an instant as it is written, for a machine to read; a text shows the local time.
			show := func(cell r.Cell) (string, error) {
				if it.Type != TypeText {
					v, _, e := cell.In(s.Result.Columns[j])
					return v, e
				}
				return fieldText(cell, s.Result.Columns[j], clock, it.Instant)
			}
			if it.Instant != "" && !s.Result.Columns[j].Instant() {
				return nil, nil, fmt.Errorf("doctemplates: a form of an instant for a field that holds none: %w", r.ErrUnsupported)
			}
			if i, isGroup := groupPos[it.Field]; isGroup {
				v, e := show(g.Key[i])
				if e != nil {
					return nil, nil, e
				}
				text = v
				break
			}
			var first r.Cell
			for n, i := range g.Rows {
				row := s.Result.Rows[i]
				if j >= len(row) {
					return nil, nil, r.ErrIntegrity
				}
				v, e := show(row[j])
				if e != nil {
					return nil, nil, e
				}
				if n == 0 {
					first, text = row[j], v
				} else if row[j] != first {
					return nil, nil, Refuse(r.ErrUnsupported, Detail{Reason: ReasonInconsistentGroup, Band: bi.Band, Element: it.ID, Column: it.Field}.At(i))
				}
			}
			if len(g.Rows) == 0 {
				text = ""
			}
		case SourceGroupSum:
			j, ok := cols[it.Field]
			if !ok {
				return nil, nil, r.ErrDenied
			}
			// Only a metric is summed, as only a metric has a total in 1.x; a metric that is no number is no sum.
			if !metrics[it.Field] {
				return nil, nil, r.ErrDenied
			}
			if c := s.Result.Columns[j]; c.Type != "decimal" && c.Type != "integer" {
				return nil, nil, fmt.Errorf("doctemplates: a group sum needs a numeric metric: %w", r.ErrUnsupported)
			} else if !c.Summed() {
				return nil, nil, Refuse(r.ErrUnsupported, Detail{Reason: ReasonNotSummed, Band: bi.Band, Element: it.ID, Column: it.Field})
			}
			sum, added := newDecimalSum(s.Result.Columns[j].Scale), false
			for _, i := range g.Rows {
				row := s.Result.Rows[i]
				if j >= len(row) {
					return nil, nil, r.ErrIntegrity
				}
				v, has, e := row[j].In(s.Result.Columns[j])
				if e != nil {
					return nil, nil, e
				}
				if !has {
					continue
				}
				if e := sum.add(v); e != nil {
					return nil, nil, e
				}
				added = true
			}
			if text = ""; added || !s.Result.Columns[j].Nullable {
				text = sum.String()
			}
		}
		// A value a code cannot encode as it is: outside the symbology's alphabet or empty, or longer than it takes.
		if it.Type != TypeText {
			if reason := CodeValueReason(it, text); reason != "" {
				return nil, nil, Refuse(r.ErrUnsupported, Detail{Reason: reason, Band: bi.Band, Element: it.ID})
			}
			values[it.ID] = text
			continue
		}
		// A value the box cannot print as it is: one line takes no control and at most 256
		// characters, a wrapped value up to 1024 and its line breaks.
		limit := MaxTextRunes
		if it.Wrap {
			limit = MaxWrapTextRunes
		}
		if !printableBound(text, it.Wrap) {
			reason := ReasonNotCovered
			if utf8.ValidString(text) && utf8.RuneCountInString(text) > limit {
				reason = ReasonDoesNotFit
			}
			return nil, nil, Refuse(r.ErrUnsupported, Detail{Reason: reason, Band: bi.Band, Element: it.ID})
		}
		values[it.ID] = text
	}
	if d.Form() {
		return values, nil, nil // a form has no table: its bands are all it draws
	}
	table, e := bindGroupTable(*d.TableItem(), s, g.Rows, metrics, clock, d.Group == nil)
	if e != nil {
		return nil, nil, e
	}
	return values, table, nil
}

// CodeValueReason says why a barcode or QR code cannot encode a value as it is: ReasonNotCovered for a value outside the
// symbology's alphabet (a character it lacks, a control, invalid UTF-8) or empty, ReasonDoesNotFit for one longer than it takes
// (64 characters, 256 bytes); empty when it can. It names the rule, never the value.
func CodeValueReason(it Item, value string) string {
	var err error
	switch it.Type {
	case TypeBarcode:
		err = barcode.CheckCode128(value)
	case TypeQRCode:
		err = barcode.CheckQR(value)
	default:
		return ReasonNotCovered
	}
	switch err {
	case nil:
		return ""
	case barcode.ErrTooLong:
		return ReasonDoesNotFit
	}
	return ReasonNotCovered
}

// printableBound reports whether a bound value can be printed in a text element: valid UTF-8,
// within the length limit, without controls. A wrapped value may hold line breaks (a CR, a CRLF or an
// LF) and tabs, which the layout turns into line breaks and spaces, as it does in table cells.
func printableBound(text string, wrap bool) bool {
	limit := MaxTextRunes
	if wrap {
		limit = MaxWrapTextRunes
	}
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > limit {
		return false
	}
	for _, c := range text {
		if c < 32 || c == 0x7F {
			if wrap && (c == '\n' || c == '\r' || c == '\t') {
				continue
			}
			return false
		}
	}
	return true
}

// wholeGroup checks that g is a group of the snapshot as Groups makes it: rows in range and in
// order, each with the group's key, and every row of the snapshot with that key in it.
func wholeGroup(d Document, s r.Snapshot, g RowGroup) error {
	cols, e := groupColumns(d, s)
	if e != nil {
		return e
	}
	rows := s.Result.Rows
	if len(g.Key) != len(cols) {
		return r.ErrInvalid
	}
	// The group of a form without group fields is one row.
	if d.Form() && d.Group == nil {
		if len(g.Rows) != 1 || g.Rows[0] < 0 || g.Rows[0] >= len(rows) {
			return r.ErrInvalid
		}
		return nil
	}
	prev := -1
	for _, i := range g.Rows {
		if i <= prev || i >= len(rows) {
			return r.ErrInvalid
		}
		prev = i
		for k, j := range cols {
			if j >= len(rows[i]) {
				return r.ErrIntegrity
			}
			if rows[i][j] != g.Key[k] {
				return r.ErrInvalid
			}
		}
	}
	count := 0
	for _, row := range rows {
		match := true
		for k, j := range cols {
			if j >= len(row) {
				return r.ErrIntegrity
			}
			if row[j] != g.Key[k] {
				match = false
				break
			}
		}
		if match {
			count++
		}
	}
	// Without a group the group is every row, none included; with one it has at least one.
	if count != len(g.Rows) || (d.Group != nil && count == 0) {
		return r.ErrInvalid
	}
	return nil
}

// bindGroupTable takes the table's columns and the group's rows from the snapshot: a field the
// snapshot lacks is a denial, a cell that is not valid UTF-8 an integrity failure. Cells wrap, so any
// text is accepted here. The snapshot's totals are not carried: a group's sums are the layout's. A metric
// that is not summed has none, and only the source's own figure can stand in the total row: it has one for
// the whole read, which the one group of a template without a group is (whole), and none for a part of it.
func bindGroupTable(t Item, s r.Snapshot, rows []int, metrics map[string]bool, clock *r.Clock, whole bool) (*TableData, error) {
	index := columnIndex(s)
	out := &TableData{Totals: map[string]string{}, Index: append([]int{}, rows...), Clock: clock}
	picked := make([]int, len(t.Columns))
	for i, c := range t.Columns {
		j, ok := index[c.Field]
		if !ok {
			return nil, r.ErrDenied
		}
		picked[i] = j
		out.Columns = append(out.Columns, s.Result.Columns[j])
		out.Metric = append(out.Metric, metrics[c.Field])
		if c.Instant != "" && !s.Result.Columns[j].Instant() {
			return nil, fmt.Errorf("doctemplates: a form of an instant for a column that holds none: %w", r.ErrUnsupported)
		}
		if total, ok := s.Result.Totals[c.Field]; ok && whole && metrics[c.Field] && !s.Result.Columns[j].Summed() {
			v, _, e := total.In(s.Result.Columns[j])
			if e != nil {
				return nil, e
			}
			out.Totals[c.Field] = v
		}
	}
	out.Rows = make([][]string, len(rows))
	for n, i := range rows {
		row := s.Result.Rows[i]
		out.Rows[n] = make([]string, len(picked))
		for k, j := range picked {
			if j >= len(row) {
				return nil, r.ErrIntegrity
			}
			v, e := tableText(row[j], s.Result.Columns[j], clock, t.Columns[k].Instant)
			if e != nil {
				return nil, e
			}
			out.Rows[n][k] = v
		}
	}
	return out, nil
}

// exactNumber is the form of the integer and decimal values a published snapshot holds.
var exactNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// decimalSum accumulates exact decimal strings, as the table's totals do (export/pdf column): the sum
// is an integer scaled to the longest fraction seen or the column's declared scale, so no digit is ever
// rounded.
type decimalSum struct {
	scale int // the column's declared scale
	frac  int // the longest fraction seen; sum is scaled by 10^frac
	sum   big.Int
}

func newDecimalSum(scale int) *decimalSum { return &decimalSum{scale: scale} }

func (c *decimalSum) add(v string) error {
	if !exactNumber.MatchString(v) {
		return r.ErrIntegrity
	}
	_, f, _ := strings.Cut(v, ".")
	if len(f) > c.frac {
		c.sum.Mul(&c.sum, pow10(len(f)-c.frac))
		c.frac = len(f)
	}
	c.sum.Add(&c.sum, scaledInt(v, c.frac))
	return nil
}

func pow10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

// scaledInt is v as an integer with frac fraction digits.
func scaledInt(v string, frac int) *big.Int {
	whole, f, _ := strings.Cut(v, ".")
	f += strings.Repeat("0", frac-len(f))
	n, _ := new(big.Int).SetString(whole+f, 10)
	return n
}

// String is the sum with the column's fraction digits: the longest fraction seen or the scale.
func (c *decimalSum) String() string {
	frac := max(c.frac, c.scale)
	digits := new(big.Int).Abs(&c.sum)
	if frac > c.frac {
		digits.Mul(digits, pow10(frac-c.frac))
	}
	s := digits.String()
	if frac > 0 {
		for len(s) <= frac {
			s = "0" + s
		}
		s = s[:len(s)-frac] + "." + s[len(s)-frac:]
	}
	if c.sum.Sign() < 0 {
		s = "-" + s
	}
	return s
}

// GroupDigits inserts thousands separators into the integer part of an exact decimal string and changes
// no digit: how the table prints its amounts, carried sums and totals, and so how a group_sum text prints
// its sum (export/pdf groupDigits is the same rule). The value must be an exact decimal (exactNumber);
// anything else is returned as it is.
func GroupDigits(v string) string {
	if !exactNumber.MatchString(v) {
		return v
	}
	sign, rest := "", v
	if strings.HasPrefix(rest, "-") {
		sign, rest = "-", rest[1:]
	}
	whole, frac, dot := strings.Cut(rest, ".")
	var b strings.Builder
	for i, ch := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(ch)
	}
	if dot {
		return sign + b.String() + "." + frac
	}
	return sign + b.String()
}

// SumDecimals is the exact decimal sum of the values, printed with the longest fraction among them or
// the declared scale: the rule of the table's totals and of a group_sum element. A value that is not
// an exact decimal is an integrity failure. It sums nothing for presentation but the platform's own.
func SumDecimals(values []string, scale int) (string, error) {
	sum := newDecimalSum(scale)
	for _, v := range values {
		if e := sum.add(v); e != nil {
			return "", e
		}
	}
	return sum.String(), nil
}
