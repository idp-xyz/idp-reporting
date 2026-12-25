// Package xlsx renders a generic typed snapshot without product field names.
//
// Since S23-A (docs/ADR_0024_TABLE_REPORT_FORMATTING.md decision 3) every workbook, with or without a layout, writes a decimal or integer
// column as numeric cells with an Excel number format, each followed by a text column `<label>（精确）` that holds the exact frozen string.
// A numeric cell is written only when the exact string survives a float64 and comes back as the same digits at the column's scale; a value
// that does not is written as text in the numeric column too, and the Metadata sheet counts those cells. The workbook stays a record: the
// subtotal rows of a layout are values, never formulas, and no formula is ever generated.
//
// Since S26-C (docs/ADR_0028_CATALOGUE_SEMANTICS.md decision 2) a datetime column follows the same rule: date-time cells that hold the local
// time of the dataset's timezone, which the header names, each followed by the text column of the exact instants. An instant a workbook's
// calendar does not reach is written as text and counted.
//
// Since S20-C (docs/ADR_0023_PUBLISHED_FILTERS_AND_SORTS.md decision 6) the Metadata sheet ends with the scope of the snapshot's query:
// the `query_scope` row, which every workbook has and which counts the query's filters and sort keys (0 and 0 for a query without them,
// so that a reader can tell a workbook of the whole dataset from one written before the row existed), then a row per filter and a row
// per sort key, in the query's normalized order, each with the words and the exact field, operator and value beside them.
package xlsx

import (
	"context"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
	"idp.local/reporting/export/present"
	r "idp.local/reporting/reporting"
)

// The suffix of the exact text column beside each numeric column, and the precision note of the Metadata sheet.
const (
	ExactSuffix   = "（精确）"
	PrecisionNote = "Decimal and integer columns are numeric cells for arithmetic when their exact digits survive a float64 (else text, counted in inexact_cells); the （精确） text columns beside them hold the exact frozen strings for reconciliation. Subtotal rows are values; no formulas generated."
	// InstantNote follows the precision note in a workbook with a column of instants (S26-C).
	InstantNote = " Datetime columns are date-time cells in the local time of the timezone above; the （精确） columns hold the instants in UTC."
)

// DataClassNotes is what the `data_class` row of the Metadata sheet says for the snapshot's data class (S08-A, ADR 0012 decision 6): where
// the data comes from, in the word of the adapter it was read through, one note for each of reporting.DataClasses. The simulator's note
// is what every workbook said before the class was the adapter's word. A source product's data is called that and nothing more: the
// platform cannot know more of it. A stored word outside the set is an integrity failure, never written as it is.
var DataClassNotes = map[string]string{
	r.DataClassSimulator: "CONTRACT SIMULATOR / NOT REAL BUSINESS DATA",
	r.DataClassManual:    "MANUAL ENTRY / NOT FROM A SOURCE PRODUCT",
	r.DataClassBusiness:  "SOURCE PRODUCT DATA",
	r.DataClassDirect:    "DIRECT READ / MEANING AND ACCESS CONFIGURED IN THE REPORTING PLATFORM",
}

// The rows of the query's scope at the end of the Metadata sheet (S20-C). The scope row is `query_scope | filters | <n> | sort_keys | <m>`:
// its third cell counts the query's filters and its fifth the sort keys, as text like every cell of the sheet. The n rows after it are
// the filters, `filter_<i> | <words> | <field> | <operator> | <value>`, and the m rows after those the sort keys,
// `sort_<i> | <words> | <field> | <direction>`, i from 1 in the query's normalized order: the words are English, with the column's label
// (present.ScopeFilter.English), and the three cells beside them are exactly what the query has, the value of an `in` or a `between` the
// JSON array of strings it carries.
const (
	ScopeKey      = "query_scope"
	ScopeFilters  = "filters"
	ScopeSortKeys = "sort_keys"
	FilterKey     = "filter_"
	SortKey       = "sort_"
)

// Writer renders a snapshot as a workbook of three sheets: Data, Totals and Metadata.
type Writer struct{}

// Write renders the whole snapshot: every column in catalogue order under the dataset's label, as the exports have always shown it.
func (w Writer) Write(ctx context.Context, s r.Snapshot) ([]byte, error) {
	return w.write(ctx, s, present.Whole(s))
}

// WritePresented renders the snapshot through a presentation (S23-A): the layout's columns in its order with its labels and formats, each
// subtotal group followed by its subtotal row in bold, the marks as cell fills, and the layout, its title and its footnote in Metadata. A
// presentation that does not fit the snapshot is refused whole.
func (w Writer) WritePresented(ctx context.Context, s r.Snapshot, p r.Presentation) ([]byte, error) {
	return w.write(ctx, s, p)
}

// styles makes and keeps the cell styles a workbook uses: bold or not, a number format or none, a mark fill or none.
type styles struct {
	f     *excelize.File
	cache map[styleKey]int
}

type styleKey struct {
	bold   bool
	numFmt string
	fill   string
}

func (s *styles) of(k styleKey) (int, error) {
	if id, ok := s.cache[k]; ok {
		return id, nil
	}
	st := &excelize.Style{}
	if k.bold {
		st.Font = &excelize.Font{Bold: true}
	}
	if k.numFmt != "" {
		custom := k.numFmt
		st.CustomNumFmt = &custom
	}
	if k.fill != "" {
		st.Fill = excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{k.fill}}
	}
	id, e := s.f.NewStyle(st)
	if e != nil {
		return 0, e
	}
	s.cache[k] = id
	return id, nil
}

func (Writer) write(ctx context.Context, s r.Snapshot, p r.Presentation) ([]byte, error) {
	if len(s.Result.Rows) > r.MaxRows || s.Result.Large() {
		return nil, r.ErrBudget
	}
	b, e := newBook(ctx, s, p, func() (*present.Table, error) {
		if len(p.Columns) == 0 {
			return &present.Table{Title: p.Title, Footnote: p.Footnote}, nil
		}
		return present.Build(s, p)
	})
	if e != nil {
		return nil, e
	}
	defer b.f.Close()
	summaries, e := present.NewSummaries(s, p)
	if e == nil {
		e = summaries.Add(s.Result.Rows)
	}
	if e != nil {
		return nil, e
	}
	groupings, e := summaries.Groupings(r.SummarySheet)
	if e == nil {
		e = b.putSummaries(groupings)
	}
	if e != nil {
		return nil, e
	}
	if e := b.data(); e != nil {
		return nil, e
	}
	return b.finish()
}

// data writes the Data sheet of a small result, if the presentation shows the rows.
func (b *book) data() error {
	if len(b.p.Columns) == 0 {
		return nil
	}
	head := b.head()
	if e := b.putText("Data", 1, head); e != nil {
		return e
	}
	for i, row := range b.table.Rows {
		if e := b.ctx.Err(); e != nil {
			return e
		}
		cells, e := b.cells(row)
		if e != nil {
			return e
		}
		for k, c := range cells {
			name, e := excelize.CoordinatesToCellName(k+1, i+2)
			if e != nil {
				return e
			}
			if e = b.put("Data", name, c); e != nil {
				return e
			}
		}
	}
	return b.dressSheet("Data", 1, len(head))
}

// finish writes the sheets after the rows and gives the workbook.
func (b *book) finish() ([]byte, error) {
	if e := b.totals(); e != nil {
		return nil, e
	}
	if e := b.metadata(); e != nil {
		return nil, e
	}
	if e := b.ctx.Err(); e != nil {
		return nil, e
	}
	buffer, e := b.f.WriteToBuffer()
	if e != nil {
		return nil, e
	}
	if buffer.Len() > r.MaxArtifactBytes {
		return nil, r.ErrBudget
	}
	return buffer.Bytes(), nil
}

// book is a workbook being written: the snapshot as the presentation shows it, and how many cells so far hold a text in place of a number or
// a date-time a workbook cannot hold.
type book struct {
	ctx       context.Context
	f         *excelize.File
	st        *styles
	s         r.Snapshot
	p         r.Presentation
	table     *present.Table
	dataClass string
	scope     [][]string
	summaries []string // the sheets of the summaries
	inexact   int
}

// newBook is the workbook with its three empty sheets, once everything about the snapshot that could refuse it has been looked at.
func newBook(ctx context.Context, s r.Snapshot, p r.Presentation, show func() (*present.Table, error)) (*book, error) {
	// The data class the Metadata sheet says (S08-A): the snapshot's own word, which must be one of the three.
	dataClass, known := DataClassNotes[s.Result.Evidence.DataClass]
	if !known {
		return nil, fmt.Errorf("xlsx: the snapshot's data class is not one the platform knows: %w", r.ErrIntegrity)
	}
	table, e := show()
	if e != nil {
		return nil, e
	}
	// The scope of the query (S20-C), the query's own whatever the presentation shows, as the rows that end the Metadata sheet: the
	// scope row, always, then the filters and the sort keys. A cell holds at most excelize.TotalCellChars characters and the library
	// cuts a longer text without saying so; a scope text that long (only a column label beyond every sensible length makes one) is
	// refused, never cut.
	scope, e := present.ScopeOf(s)
	if e != nil {
		return nil, e
	}
	scopeRows := [][]string{{ScopeKey, ScopeFilters, strconv.Itoa(len(scope.Filters)), ScopeSortKeys, strconv.Itoa(len(scope.Sort))}}
	for i, filter := range scope.Filters {
		scopeRows = append(scopeRows, []string{FilterKey + strconv.Itoa(i+1), filter.English(), filter.Field, filter.Operator, filter.Value})
	}
	for i, key := range scope.Sort {
		scopeRows = append(scopeRows, []string{SortKey + strconv.Itoa(i+1), key.English(), key.Field, key.Direction})
	}
	for _, row := range scopeRows {
		for _, v := range row {
			if utf8.RuneCountInString(v) > excelize.TotalCellChars {
				return nil, fmt.Errorf("xlsx: a filter or a sort key of the query is longer than a cell holds: %w", r.ErrUnsupported)
			}
		}
	}
	f := excelize.NewFile()
	b := &book{ctx: ctx, f: f, st: &styles{f: f, cache: map[styleKey]int{}}, s: s, p: p, table: table, dataClass: dataClass, scope: scopeRows}
	e = f.SetSheetName("Sheet1", "Data")
	for _, name := range []string{"Totals", "Metadata"} {
		if e == nil {
			if _, e = f.NewSheet(name); e == nil {
				e = f.SetColWidth(name, "A", "F", 28)
			}
		}
	}
	if e == nil {
		e = b.openSummaries()
	}
	if e != nil {
		_ = f.Close()
		return nil, e
	}
	return b, nil
}

// cell is what a cell of a sheet holds: a text, or, with isNumber, a number written with that many decimals (-1: as many as it takes); and
// the style it is shown in.
type cell struct {
	text     string
	isNumber bool
	number   float64
	decimals int
	style    styleKey
}

// number is the cell of an exact decimal string: a numeric cell when it round-trips through a float64 at the scale, else its formatted text
// (counted as inexact); the style carries the number format, the weight and the fill.
func (b *book) number(exact string, scale int, format r.NumberFormat, bold bool, fill string) (cell, error) {
	style := styleKey{bold: bold, fill: fill}
	if !present.RoundTrips(exact, scale) {
		b.inexact++
		return cell{text: present.Format(exact, format), style: style}, nil
	}
	v, e := strconv.ParseFloat(exact, 64)
	if e != nil {
		return cell{}, e
	}
	style.numFmt = present.ExcelNumberFormat(scale, format)
	return cell{isNumber: true, number: v, decimals: scale, style: style}, nil
}

// instant is the cell of an instant, as the dataset's local time: a date-time cell when a workbook can hold it, else its shown text (counted
// as inexact), by the same rule as a number's.
func (b *book) instant(exact, shown string, clock *r.Clock, form string, bold bool, fill string) (cell, error) {
	local, e := clock.Local(exact)
	if e != nil {
		return cell{}, e
	}
	style := styleKey{bold: bold, fill: fill}
	serial, ok := present.ExcelInstant(local)
	if !ok {
		b.inexact++
		return cell{text: shown, style: style}, nil
	}
	style.numFmt = present.ExcelInstantFormats[form]
	return cell{isNumber: true, number: serial, decimals: -1, style: style}, nil
}

func (b *book) put(sheet, name string, c cell) error {
	var e error
	if c.isNumber {
		// As text: since 2.11.1 the library writes a number with 15 digits, and an instant needs more.
		e = b.f.SetCellDefault(sheet, name, strconv.FormatFloat(c.number, 'f', c.decimals, 64))
	} else {
		e = b.f.SetCellStr(sheet, name, c.text)
	}
	if e != nil || c.style == (styleKey{}) {
		return e
	}
	id, e := b.st.of(c.style)
	if e != nil {
		return e
	}
	return b.f.SetCellStyle(sheet, name, name, id)
}

func (b *book) putText(sheet string, row int, values []string) error {
	if e := b.ctx.Err(); e != nil {
		return e
	}
	for i, v := range values {
		name, e := excelize.CoordinatesToCellName(i+1, row)
		if e != nil {
			return e
		}
		if e = b.f.SetCellStr(sheet, name, v); e != nil {
			return e
		}
	}
	return nil
}

// exactBeside says whether the column is followed by the column of its exact texts: one of numbers or of instants is.
func exactBeside(c present.Column) bool { return c.Numeric() || c.Clock != nil }

// head is the headings of the Data sheet: the shown columns, each that has one followed by its exact text column.
func (b *book) head() []string {
	var head []string
	for _, c := range b.table.Columns {
		head = append(head, c.Header())
		if exactBeside(c) {
			head = append(head, c.Header()+ExactSuffix)
		}
	}
	return head
}

// cells is a printed row as the cells of the Data sheet, one for each heading.
func (b *book) cells(row present.Row) ([]cell, error) {
	out := make([]cell, 0, 2*len(row.Cells))
	for k, c := range b.table.Columns {
		v := row.Cells[k]
		fill := present.Palette[v.Mark]
		plain := cell{text: v.Text, style: styleKey{bold: row.Subtotal, fill: fill}}
		exact := cell{text: v.Exact, style: styleKey{bold: row.Subtotal}}
		switch {
		case !exactBeside(c):
			out = append(out, plain)
		case v.Exact == "":
			// The label cell of a subtotal row in such a column, a metric that is not summed there, or a value that is not there: no exact text.
			out = append(out, plain, exact)
		default:
			var shown cell
			var e error
			if c.Clock != nil {
				shown, e = b.instant(v.Exact, v.Text, c.Clock, c.Form, row.Subtotal, fill)
			} else {
				shown, e = b.number(v.Exact, c.Source.Scale, c.Format, row.Subtotal, fill)
			}
			if e != nil {
				return nil, e
			}
			out = append(out, shown, exact)
		}
	}
	return out, nil
}

// totals writes the Totals sheet: the source's total of every metric of the query, as a number under the same rule and as its exact string.
func (b *book) totals() error {
	if e := b.putText("Totals", 1, []string{"metric", "value", "exact_value", "currency", "unit"}); e != nil {
		return e
	}
	s := b.s
	formats, forms := map[string]r.NumberFormat{}, map[string]string{}
	for _, c := range b.table.Columns {
		formats[c.Source.ID], forms[c.Source.ID] = c.Format, c.Form
	}
	clock, e := r.ClockFor(s.Query.Timezone, s.Result.Columns)
	if e != nil {
		return e
	}
	for i, m := range s.Query.Metrics {
		var col r.Column
		for _, c := range s.Result.Columns {
			if c.ID == m.ID {
				col = c
			}
		}
		// The source's total as its exact text; empty cells, and no number, for a total without a value.
		exact, has, e := s.Result.Totals[m.ID].In(col)
		if e != nil {
			return e
		}
		if e := b.putText("Totals", i+2, []string{m.ID, "", exact, col.Currency, col.Unit}); e != nil {
			return e
		}
		if !has {
			continue
		}
		var c cell
		switch {
		case r.NumericColumnType(col.Type):
			format, ok := formats[m.ID]
			if !ok {
				format = r.DefaultNumberFormat
			}
			c, e = b.number(exact, col.Scale, format, false, "")
		case col.Instant():
			form := forms[m.ID]
			if form == "" {
				form = r.InstantSecond
			}
			var shown string
			if shown, e = clock.Show(exact, form); e == nil {
				c, e = b.instant(exact, shown, clock, form, false, "")
			}
		default:
			continue
		}
		if e != nil {
			return e
		}
		if e = b.put("Totals", "B"+strconv.Itoa(i+2), c); e != nil {
			return e
		}
	}
	return nil
}

// metadata writes the Metadata sheet: last of the three, because it says how many cells of the others are inexact.
func (b *book) metadata() error {
	s := b.s
	clock, e := r.ClockFor(s.Query.Timezone, s.Result.Columns)
	if e != nil {
		return e
	}
	precision := PrecisionNote
	if clock != nil {
		precision += InstantNote
	}
	metadata := [][]string{
		{"data_class", b.dataClass},
		{"snapshot_id", s.ID},
		{"integration_id", s.Owner.Integration},
		{"dataset", s.Query.Dataset.ID + "@" + s.Query.Dataset.Version},
		{"as_of", s.Query.AsOf},
		{"timezone", s.Query.Timezone},
		{"query_hash", s.Prepared.QueryHash},
		{"source_watermark", s.Prepared.Watermark},
		{"source_snapshot_ref", s.Prepared.Ref},
		{"expires_at", s.ExpiresAt.Format("2006-01-02T15:04:05Z07:00")},
		{"precision", precision},
		{"inexact_cells", strconv.Itoa(b.inexact)},
		{"layout_id", b.table.LayoutID},
		{"layout_version", layoutVersion(b.table.LayoutVersion)},
		{"layout_title", b.table.Title},
		{"layout_footnote", b.table.Footnote},
		{"subtotal_by", b.p.SubtotalBy},
		{"field", "type", "scale", "currency", "unit"},
	}
	for _, c := range s.Result.Columns {
		metadata = append(metadata, []string{c.ID, c.Type, strconv.Itoa(c.Scale), c.Currency, c.Unit})
	}
	// The scope of the query, after every row the sheet had before S20-C, so that no cell of those moves.
	metadata = append(metadata, b.scope...)
	// Which report the snapshot is a run of, and with what (S28-B): last, for the same reason.
	if run := s.Report; run != nil {
		metadata = append(metadata, []string{"report_name", run.Name}, []string{"report_id", run.ID}, []string{"report_version", strconv.Itoa(run.Version)})
		for _, p := range run.Parameters {
			metadata = append(metadata, append([]string{"report_parameter", p.ID, p.Label}, p.Values...))
		}
	}
	metadata = append(metadata, b.summaryRows()...)
	for i, row := range metadata {
		if e := b.putText("Metadata", i+1, row); e != nil {
			return e
		}
	}
	return nil
}

// dressSheet gives the headings of a sheet, in the row head, their style and keeps them in view, and its columns their width.
func (b *book) dressSheet(sheet string, head, columns int) error {
	style, e := b.f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true, Color: "FFFFFF"}, Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"174A8B"}}})
	if e != nil {
		return e
	}
	begin := "A" + strconv.Itoa(head)
	end, e := excelize.CoordinatesToCellName(columns, head)
	if e != nil {
		return e
	}
	if e = b.f.SetCellStyle(sheet, begin, end, style); e != nil {
		return e
	}
	last, e := excelize.ColumnNumberToName(max(columns, 6))
	if e != nil {
		return e
	}
	if e = b.f.SetColWidth(sheet, "A", last, 28); e != nil {
		return e
	}
	return b.f.SetPanes(sheet, &excelize.Panes{Freeze: true, YSplit: head, TopLeftCell: "A" + strconv.Itoa(head+1), ActivePane: "bottomLeft"})
}

// layoutVersion is the version as the Metadata sheet writes it: empty without a layout.
func layoutVersion(v int) string {
	if v == 0 {
		return ""
	}
	return strconv.Itoa(v)
}

var _ r.PresentedWriter = Writer{}
