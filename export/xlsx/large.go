package xlsx

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"iter"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"

	"idp.local/reporting/export/present"
	r "idp.local/reporting/reporting"
)

// The workbook of a large result (S29-B, ADR 0033 decision 7) is the workbook of a small one, with its Data sheet written as the rows come and
// never held: the library makes everything else, and gives the sheet's own beginning and end. The texts of the rows are in their cells
// (inlineStr), not in the table of shared strings, which would have to be held; a spreadsheet shows them alike.
//
// Nothing is written to a file of the platform's host.

const (
	dataSheet = "xl/worksheets/sheet1.xml"
	// maxSheetBytes is the most a sheet may be, uncompressed: what every reader of the format can take without its 64-bit extension.
	maxSheetBytes = 1<<32 - 1
)

// ahead are the parts of the package that go before the Data sheet, for the programs that tell a workbook by how it begins.
var ahead = []string{"[Content_Types].xml", "_rels/.rels"}

// WriteLarge implements reporting.LargeWriter.
func (Writer) WriteLarge(ctx context.Context, out io.Writer, s r.Snapshot, presentation *r.Presentation, rows iter.Seq2[[][]r.Cell, error]) error {
	p := present.Whole(s)
	if presentation != nil {
		p = *presentation
	}
	var flow *present.Flow
	b, e := newBook(ctx, s, p, func() (*present.Table, error) {
		var e error
		if flow, e = present.NewFlow(s, p); e != nil {
			return nil, e
		}
		return flow.Table, nil
	})
	if e != nil {
		return e
	}
	defer b.f.Close()
	head := b.head()
	if e = b.putText("Data", 1, head); e != nil {
		return e
	}
	if e = b.dress(len(head)); e != nil {
		return e
	}
	frame, e := b.saved()
	if e != nil {
		return e
	}
	zw := zip.NewWriter(out)
	for _, name := range ahead {
		if e = frame.copy(zw, name); e != nil {
			return e
		}
	}
	begin, end, e := frame.around(dataSheet)
	if e != nil {
		return e
	}
	entry, e := zw.Create(dataSheet)
	if e != nil {
		return e
	}
	sheet := &sheet{b: b, w: bufio.NewWriterSize(entry, 64<<10), row: 1}
	sheet.raw(begin)
	for some, e := range rows {
		if e != nil {
			return e
		}
		for _, row := range some {
			printed, e := flow.Add(row)
			if e != nil {
				return e
			}
			if e = sheet.rows(printed); e != nil {
				return e
			}
		}
		if e := ctx.Err(); e != nil {
			return e
		}
	}
	if e = sheet.rows(flow.End()); e != nil {
		return e
	}
	sheet.raw(end)
	if e = sheet.w.Flush(); e != nil {
		return e
	}
	if e = b.totals(); e != nil {
		return e
	}
	if e = b.metadata(); e != nil {
		return e
	}
	// Everything else as it is now: the styles the rows asked for, the other sheets and their texts.
	if frame, e = b.saved(); e != nil {
		return e
	}
	for _, f := range frame.File {
		if f.Name == dataSheet || f.Name == ahead[0] || f.Name == ahead[1] {
			continue
		}
		if e = zw.Copy(f); e != nil {
			return e
		}
	}
	return zw.Close()
}

// saved is the workbook as the library writes it now.
type saved struct{ *zip.Reader }

func (b *book) saved() (saved, error) {
	buffer, e := b.f.WriteToBuffer()
	if e != nil {
		return saved{}, e
	}
	z, e := zip.NewReader(bytes.NewReader(buffer.Bytes()), int64(buffer.Len()))
	return saved{z}, e
}

func (s saved) copy(to *zip.Writer, name string) error {
	for _, f := range s.File {
		if f.Name == name {
			return to.Copy(f)
		}
	}
	return fmt.Errorf("xlsx: the workbook has no %s: %w", name, r.ErrIntegrity)
}

// around gives a sheet that has its headings only as what goes before the row after them and what goes after the last. It does not say how
// far the sheet goes, which is not known yet and which the format does not ask for.
func (s saved) around(name string) (string, string, error) {
	f, e := s.Open(name)
	if e != nil {
		return "", "", e
	}
	defer f.Close()
	b, e := io.ReadAll(f)
	if e != nil {
		return "", "", e
	}
	begin, end, ok := strings.Cut(string(b), "</sheetData>")
	if !ok || strings.Count(begin, "<row") != 1 {
		return "", "", fmt.Errorf("xlsx: the sheet is not what the library is known to write: %w", r.ErrIntegrity)
	}
	if before, rest, ok := strings.Cut(begin, "<dimension"); ok {
		if _, after, ok := strings.Cut(rest, ">"); ok {
			begin = before + strings.TrimPrefix(after, "</dimension>")
		}
	}
	return begin, "</sheetData>" + end, nil
}

// sheet is the Data sheet being written. row is the number of the last row.
type sheet struct {
	b    *book
	w    *bufio.Writer
	row  int
	size int64
	line strings.Builder
	cols []string
}

func (s *sheet) raw(v string) {
	s.size += int64(len(v))
	_, _ = s.w.WriteString(v) // a bufio.Writer keeps its first error, and rows and WriteLarge ask for it
}

func (s *sheet) rows(rows []present.Row) error {
	for _, row := range rows {
		if s.row++; s.row > excelize.TotalRows {
			return r.ErrBudget
		}
		cells, e := s.b.cells(row)
		if e != nil {
			return e
		}
		for len(s.cols) < len(cells) {
			name, e := excelize.ColumnNumberToName(len(s.cols) + 1)
			if e != nil {
				return e
			}
			s.cols = append(s.cols, name)
		}
		number := strconv.Itoa(s.row)
		s.line.Reset()
		s.line.WriteString(`<row r="` + number + `">`)
		for k, c := range cells {
			s.line.WriteString(`<c r="` + s.cols[k] + number + `"`)
			if c.style != (styleKey{}) {
				id, e := s.b.st.of(c.style)
				if e != nil {
					return e
				}
				s.line.WriteString(` s="` + strconv.Itoa(id) + `"`)
			}
			if c.isNumber {
				s.line.WriteString(`><v>` + strconv.FormatFloat(c.number, 'f', c.decimals, 64) + `</v></c>`)
				continue
			}
			s.line.WriteString(` t="inlineStr"><is><t xml:space="preserve">`)
			if e := xml.EscapeText(&s.line, []byte(literal(c.text))); e != nil {
				return e
			}
			s.line.WriteString(`</t></is></c>`)
		}
		s.line.WriteString(`</row>`)
		if s.raw(s.line.String()); s.size > maxSheetBytes {
			return r.ErrBudget
		}
	}
	// What the writer below refused, it refused for good: said now, and not after the last row.
	_, e := s.w.Write(nil)
	return e
}

// literal is the text as the format says a text that looks like one of its own escapes (_x0041_): the underscore that begins it is escaped.
func literal(v string) string {
	if !strings.Contains(v, "_x") {
		return v
	}
	var out strings.Builder
	for i := range len(v) {
		if v[i] == '_' && i+7 <= len(v) && v[i+1] == 'x' && v[i+6] == '_' && hexadecimal(v[i+2:i+6]) {
			out.WriteString("_x005F")
		}
		out.WriteByte(v[i])
	}
	return out.String()
}

func hexadecimal(v string) bool {
	return strings.Trim(v, "0123456789abcdefABCDEF") == ""
}

var _ r.LargeWriter = Writer{}
