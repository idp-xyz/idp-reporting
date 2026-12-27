package pdf

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"idp.local/reporting/doctemplates"
	r "idp.local/reporting/reporting"
)

//go:embed document.typ
var documentTemplate []byte

const (
	mm = 72 / 25.4
	// ascent places a text's baseline below the top of its box, in font sizes. Document
	// previews have always used it (it is Noto Sans SC's ascender), so calibrated templates
	// keep their positions.
	ascent = 1.16
	// fitMargin is room kept free at the end of a box: a value must be this much narrower.
	fitMargin = 2.0
	// The permanent banner's text.
	bannerText = "PREVIEW - NOT AN ISSUED DOCUMENT"
	// stampLead is the distance between the two lines of a stamp that a narrow strip breaks, in font sizes.
	stampLead = 1.25
	// The message of the template's width assertion, which fails a render in Typst.
	widerThanMeasured = "reporting: a glyph is wider than measured"
)

// The A4 strip, in millimetres and points, from the preset table (doctemplates.Presets, the one truth about a page): the permanent
// banner at bannerSize, and the issue stamp, which takes the strip and left edge at stampSize (8 pt, where the preview banner is
// 10 pt). At this size every stamp the contract allows fits the strip (a 32-character number of the widest glyphs
// ValidIssueNumber accepts, a record id of the widest hex digit and the widest time: TestTypstIssuesTheWidestLegalStamp), so that an
// issue never fails on its layout after the product reserved the number. The baseline is the strip's top plus ascent font sizes,
// as for any text. Another preset has its own strip (bannerFor, stampLines), proved the same way.
var (
	bannerX    = doctemplates.DefaultPreset.Strip.X
	bannerY    = doctemplates.DefaultPreset.Strip.Y
	bannerW    = doctemplates.DefaultPreset.Strip.Width
	bannerH    = doctemplates.DefaultPreset.Strip.Height
	bannerSize = doctemplates.DefaultPreset.Strip.BannerSize
	stampSize  = doctemplates.DefaultPreset.Strip.StampSize
)

// bannerFor is the preview banner in a preset's strip.
func bannerFor(s doctemplates.Strip) banner {
	return banner{Left: s.X * mm, Top: s.Y * mm, Baseline: s.Y*mm + ascent*s.BannerSize, Width: s.Width * mm, Height: s.Height * mm, Size: s.BannerSize, Text: bannerText, Fill: bannerFill}
}

// stampLines breaks a stamp for a strip of the given number of lines: one line is the stamp; two break after the first " - ", so
// that the lines read in order, joined by a space, are the stamp ("ISSUED No. 7 -" and "2026-10-28T06:12:03Z - <id>"). A stamp
// without that separator stays on one line.
func stampLines(stamp string, lines int) []string {
	if lines >= 2 {
		if i := strings.Index(stamp, " - "); i >= 0 {
			return []string{stamp[:i+2], stamp[i+3:]}
		}
	}
	return []string{stamp}
}

// pageSize is the size of a page that is not A4 portrait, in millimetres; A4 portrait leaves it out of data.json, which
// is then what it has always been.
type pageSize struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// bannerLine is a further line of a stamp: its text and baseline (points), at the banner's left edge and size.
type bannerLine struct {
	Text     string  `json:"text"`
	Baseline float64 `json:"baseline"`
}

// glyph is one piece of text placed at the x the plain advances of the fonts give it, as pdfme
// placed text: one grapheme cluster of a box value, or one line of a table cell; Typst checks
// that it draws no wider than Width.
type glyph struct {
	X        float64 `json:"x"` // points from the left edge of the page
	Baseline float64 `json:"baseline"`
	Size     float64 `json:"size"`
	Width    float64 `json:"width"`
	Text     string  `json:"text"`
	Bold     bool    `json:"bold"`
}

// rect and rule are the table's fills, cells and the rule above the total row, in points.
type rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type rule struct {
	X0     float64 `json:"x0"`
	Y0     float64 `json:"y0"`
	X1     float64 `json:"x1"`
	Y1     float64 `json:"y1"`
	Stroke float64 `json:"stroke"`
}

// pageData is one page: its texts, header fills, cell rectangles and rules. Every list is
// present in data.json, empty or not: the template loops over each.
type pageData struct {
	Texts []glyph `json:"texts"`
	Fills []rect  `json:"fills"`
	Cells []rect  `json:"cells"`
	Rules []rule  `json:"rules"`
	// Boxes are the rectangle elements of a 2.0 document; a 1.x page has none and does not write the key.
	Boxes []frame `json:"boxes,omitempty"`
	// Bars are the filled rectangles of the codes of a 2.1 document (the modules of a QR code, the bars of a Code 128), in black,
	// and Images the pictures, each at the rectangle Go computed; a page without them does not write the keys.
	Bars   []rect        `json:"bars,omitempty"`
	Images []placedImage `json:"images,omitempty"`
}

// placedImage is a picture of Media drawn at a rectangle, in points.
type placedImage struct {
	File string  `json:"file"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

func newPage(texts []glyph) pageData {
	return pageData{Texts: append([]glyph{}, texts...), Fills: []rect{}, Cells: []rect{}, Rules: []rule{}}
}

type banner struct {
	Left     float64 `json:"left"`
	Top      float64 `json:"top"`
	Baseline float64 `json:"baseline"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
	Size     float64 `json:"size"`
	Text     string  `json:"text"`
	Fill     string  `json:"fill"` // the text colour: the preview's red or the issue stamp's text colour
	// Extra are the lines after the first of a stamp in a narrow strip (S06-B); a stamp of one line has none.
	Extra []bannerLine `json:"extra,omitempty"`
}

const (
	bannerFill = "#8C3B20" // the preview banner
	stampFill  = "#132238" // the issue stamp, in the text colour
)

type page struct {
	Title       string     `json:"title"`
	Fonts       []string   `json:"fonts"`
	Background  bool       `json:"background"` // drawn on every page
	Pages       []pageData `json:"pages"`
	Banner      banner     `json:"banner"`                 // on every page
	Page        *pageSize  `json:"page,omitempty"`         // the page, when it is not A4 portrait
	HeaderLines int        `json:"header_lines,omitempty"` // the table header's height in lines, for the checker
	// Footer is where a 2.0 document's footer band was put, for the tests that record what the checker
	// verifies; it is not part of data.json.
	Footer *footerPlace `json:"-"`
	// Media are the files the pictures of a 2.1 document are read from, by name, written next to data.json.
	Media map[string][]byte `json:"-"`
	// PPI, when set, asks for a picture of the one page at this many pixels an inch, and not for a document (FillPicture).
	PPI int `json:"-"`
}

// footerPlace is the page (from 1) and top (points) of the document footer band of a 2.0 document.
type footerPlace struct {
	Page int
	Top  float64
}

// Render draws one document template preview: an A4 page with the template's background in
// full mode, each element's value on one line in its box, and a permanent preview banner. It
// implements httpapi.DocumentRenderer. A value is never shrunk, clipped or wrapped: one that
// does not fit its box, or holds a character the fonts lack, is unsupported. A document with a
// table (schema 1.3) takes as many pages as its rows need; table is then the rows bound by
// doctemplates.BindTable. A schema 2.0 document (S03-J) is laid out by bands (layout2.go): values
// and table are those doctemplates.BindGroup bound for one row group, and there is no background.
// Previews hold at most all but one of the Config.Concurrency Typst
// processes, so that they never keep the export worker waiting for more than one render; a
// preview whose wait and render together take longer than the render timeout is a budget
// error.
func (w *Writer) Render(ctx context.Context, d doctemplates.Document, values map[string]string, background []byte, table *doctemplates.TableData) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := layOut(d, values, background, table, newPlainMeasurer(w.fonts))
	if err != nil {
		return nil, err
	}
	return w.renderDocument(ctx, p, background, w.previews, w.cfg.Now())
}

// Issue renders an official document (S03-G): the same pages as Render, with the issue stamp
// in the strip the preview banner occupies, in the text colour, at stampSize, on every page. A schema 2.0
// document (S03-K) is issued as it is previewed: values and table are those doctemplates.BindGroup bound for
// the row group the issue froze. The stamp is one
// line of ASCII the fonts cover; one that does not fit the strip is unsupported, as any value
// (the stamp of any number, id and time the contract allows fits). at is the issue time the
// source product reserved (S03-H): a UTC whole second between 1970 and 9999, else ErrInvalid.
// It is the PDF's creation date instead of the writer's clock, so that the bytes depend on the
// arguments alone: issuing them again, with the same Typst and fonts, yields the same file. It
// returns the page count with the PDF. Issues run on the worker and take an export slot, not a
// preview slot. Errors never carry values.
func (w *Writer) Issue(ctx context.Context, d doctemplates.Document, values map[string]string, background []byte, table *doctemplates.TableData, stamp string, at time.Time) ([]byte, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if !validIssueTime(at) {
		return nil, 0, fmt.Errorf("pdf: the issue time is not a UTC whole second between 1970 and 9999: %w", r.ErrInvalid)
	}
	p, err := w.issuePage(d, values, background, table, stamp)
	if err != nil {
		return nil, 0, err
	}
	out, err := w.renderDocument(ctx, p, background, nil, at)
	if err != nil {
		return nil, 0, err
	}
	return out, len(p.Pages), nil
}

// CheckIssue is the layout of Issue without the stamp and without the render: the same document,
// values, background and table, checked the way Issue lays them out, with the plain advances of
// the fonts and no Typst process or slot. It refuses what Issue refuses for them: the preview
// banner text as a value or a cell, a value or cell the fonts cannot print exactly or that does not
// fit, a table that cannot be laid out, a background that is not the one the template names, and
// every other refusal of the layout. The stamp is not part of it (the stamp of every number, id
// and time the contract allows fits its strip: TestTypstIssuesTheWidestLegalStamp), nor is the
// issue time; what only the render can find, a glyph Typst would draw wider than measured or a
// Typst failure, is not either. The worker asks for it before it asks the source product for a
// number (S03-H), so that nothing the layout refuses costs the product a reservation to void.
// Errors never carry values.
func (w *Writer) CheckIssue(ctx context.Context, d doctemplates.Document, values map[string]string, background []byte, table *doctemplates.TableData) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := issueLayout(d, values, background, table, newPlainMeasurer(w.fonts))
	return err
}

var (
	// The creation dates Typst can write: it takes no negative timestamp (a command-line
	// argument starting with a minus sign is not one) and no date after the year 9999.
	earliestIssue = time.Unix(0, 0).UTC()
	latestIssue   = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
)

// validIssueTime: the product's issue time is a UTC whole second (never the zero time) that a
// PDF can carry as its creation date.
func validIssueTime(at time.Time) bool {
	return at.Location() == time.UTC && at.Nanosecond() == 0 && !at.Before(earliestIssue) && !at.After(latestIssue)
}

// issuePage lays out an issued document: the preview's pages with the stamp in the strip, at
// stampSize. A stamp is any one line the fonts cover that fits the strip and is not the banner;
// the width check is a guard, for stamps the contract does not produce.
func (w *Writer) issuePage(d doctemplates.Document, values map[string]string, background []byte, table *doctemplates.TableData, stamp string) (*page, error) {
	return w.issuePageWith(d, values, background, table, stamp, coded{mode: numberIssue})
}

// issuePageWith is issuePage for a document that may be of schema 2.1: c says what the issue number is and what the images are.
func (w *Writer) issuePageWith(d doctemplates.Document, values map[string]string, background []byte, table *doctemplates.TableData, stamp string, c coded) (*page, error) {
	if !validStamp(stamp) {
		return nil, r.ErrInvalid
	}
	m := newPlainMeasurer(w.fonts)
	p, err := issueLayoutWith(d, values, background, table, m, c)
	if err != nil {
		return nil, err
	}
	if err := stampPage(p, d, stamp, m); err != nil {
		return nil, err
	}
	p.Title = "Issued document"
	return p, nil
}

func validStamp(stamp string) bool {
	return stamp != "" && !hasControl(stamp) && utf8.RuneCountInString(stamp) <= 128 && !strings.Contains(stamp, bannerText)
}

// stampPage puts a stamp in the strip of every page, in place of the preview's banner: of an issued document, or of a print (print.go).
func stampPage(p *page, d doctemplates.Document, stamp string, m *measurer) error {
	if !validStamp(stamp) {
		return r.ErrInvalid
	}
	pre, _ := d.PagePreset()
	strip := pre.Strip
	lines := stampLines(stamp, strip.StampLines)
	for k, line := range lines {
		width, err := m.width(line, strip.StampSize, false)
		if err != nil {
			return err
		}
		if width > strip.Width*mm+0.05 {
			return fmt.Errorf("pdf: the stamp does not fit its strip: %w", r.ErrUnsupported)
		}
		if k == 0 {
			continue
		}
		p.Banner.Extra = append(p.Banner.Extra, bannerLine{Text: line, Baseline: strip.Y*mm + ascent*strip.StampSize + float64(k)*stampLead*strip.StampSize})
	}
	p.Banner.Text, p.Banner.Fill = lines[0], stampFill
	p.Banner.Size, p.Banner.Baseline = strip.StampSize, strip.Y*mm+ascent*strip.StampSize
	return nil
}

// issueLayout is what an issued document and its check have in common: the preview's pages laid
// out for the values, the background and the table, after the refusal of the preview's banner
// text, which is never printed on an issued document, not even as data (the literals that
// variables mode does not print are not data). The stamp is set by the caller.
func issueLayout(d doctemplates.Document, values map[string]string, background []byte, table *doctemplates.TableData, m *measurer) (*page, error) {
	return issueLayoutWith(d, values, background, table, m, coded{mode: numberWorst})
}

// issueLayoutWith is issueLayout for a document that may be of schema 2.1: c says what the issue number is (the check proves the
// worst case) and what the images are. A code that encodes the preview's banner text is refused as a text that shows it is.
func issueLayoutWith(d doctemplates.Document, values map[string]string, background []byte, table *doctemplates.TableData, m *measurer, c coded) (*page, error) {
	full := d.Print == nil || d.Print.Mode == "full"
	for _, e := range d.Elements {
		if (full || e.Source != "literal") && strings.Contains(values[e.ID], bannerText) {
			return nil, refuse(doctemplates.ReasonNotCovered, doctemplates.Detail{Element: e.ID}, "pdf: a value of an issued document holds the preview banner text")
		}
	}
	_, _, variables, _ := d.Overprint()
	for _, bi := range d.Items() {
		if variables && doctemplates.OmittedInVariables(bi.Item) {
			continue // a variables-only print leaves it out, as 1.x leaves out its literals
		}
		if (bi.Item.Type == doctemplates.TypeText || bi.Item.Type == doctemplates.TypeBarcode || bi.Item.Type == doctemplates.TypeQRCode) && strings.Contains(values[bi.Item.ID], bannerText) {
			return nil, refuse(doctemplates.ReasonNotCovered, doctemplates.Detail{Band: bi.Band, Element: bi.Item.ID}, "pdf: a value of an issued document holds the preview banner text")
		}
	}
	if table != nil {
		for i, row := range table.Rows {
			for j, cell := range row {
				if strings.Contains(cell, bannerText) {
					place := doctemplates.Detail{Row: ptr(table.SnapshotRow(i))}
					if j < len(table.Columns) {
						place.Column = table.Columns[j].ID
					}
					if t := d.TableItem(); t != nil {
						place.Band, place.Element = doctemplates.BandDetail, t.ID
					}
					return nil, refuse(doctemplates.ReasonNotCovered, place, "pdf: a cell of an issued document holds the preview banner text")
				}
			}
		}
	}
	return layOutWith(d, values, background, table, m, c)
}

// renderDocument runs Typst on a laid-out page, recording created as the document's creation
// date; with previews, it holds a preview slot first.
func (w *Writer) renderDocument(ctx context.Context, p *page, background []byte, previews chan struct{}, created time.Time) ([]byte, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	bounded, cancel, budget := w.bounded(ctx)
	defer cancel()
	if previews != nil {
		if err := acquire(bounded, previews); err != nil {
			return nil, budget(err)
		}
		defer release(previews)
	}
	if err := acquire(bounded, w.slots); err != nil {
		return nil, budget(err)
	}
	defer release(w.slots)
	if err := w.unchanged(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(w.cfg.WorkDir, "reporting-pdf-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	files := map[string][]byte{"main.typ": documentTemplate, "data.json": data}
	if p.Background {
		files["background.png"] = background
	}
	// The pictures of a 2.1 document, under names the layout chose (a digest and an extension), never a caller's.
	for name, b := range p.Media {
		files[name] = b
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			return nil, err
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "packages"), 0o700); err != nil {
		return nil, err
	}
	out, err := w.render(bounded, dir, created, p.PPI)
	if err != nil {
		return nil, budget(widerThanMeasuredError(err))
	}
	if start := map[bool]string{false: "%PDF-", true: "\x89PNG\r\n"}[p.PPI > 0]; !bytes.HasPrefix(out, []byte(start)) {
		return nil, errors.New("pdf: Typst wrote no PDF")
	}
	return out, nil
}

// widerThanMeasuredError turns the template's own assertion failure into an unsupported-value
// error: Typst would draw a cluster wider than the fonts' advances, so the value cannot be
// placed exactly.
func widerThanMeasuredError(err error) error {
	var re *RenderError
	if errors.As(err, &re) && bytes.Contains(re.stderr, []byte(widerThanMeasured)) {
		return fmt.Errorf("pdf: Typst would draw a value wider than measured: %w", r.ErrUnsupported)
	}
	return err
}

// BackgroundFits renders a probe document on the given PNG background and reports whether the
// result stays within the artifact limit, so that a background is refused at upload rather
// than failing every later preview. Its errors are those of Render.
func (w *Writer) BackgroundFits(ctx context.Context, background []byte) error {
	sum := sha256.Sum256(background)
	d, values, _ := documentProbe()
	d.Schema, d.Background = "1.2", &doctemplates.BackgroundRef{ID: strings.Repeat("0", 32), SHA256: hex.EncodeToString(sum[:])}
	_, err := w.Render(ctx, d, values, background, nil)
	return err
}

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// layOut checks a document and its values and computes where every grapheme cluster goes:
// the value's width is the sum of its characters' plain advances, it starts at the box's left
// edge, ends at its right edge or is centred, and its baseline is ascent font sizes below the
// top of the box. Trailing white space is not drawn, as the previews never drew it. A table
// adds its pages after the boxes are placed; the boxes repeat on every page.
func layOut(d doctemplates.Document, values map[string]string, background []byte, table *doctemplates.TableData, m *measurer) (*page, error) {
	return layOutWith(d, values, background, table, m, coded{mode: numberPreview})
}

// layOutWith is layOut for a document that may be of schema 2.1: c says what the issue number is and what the images are.
func layOutWith(d doctemplates.Document, values map[string]string, background []byte, table *doctemplates.TableData, m *measurer, c coded) (*page, error) {
	if err := doctemplates.Validate(d); err != nil {
		return nil, err
	}
	// A 2.x document is laid out by bands (layout2.go); its page is a preset and its background, if any, that of its profile.
	if d.Banded() {
		return layOutBanded(d, values, background, table, m, c)
	}
	profile := doctemplates.PrintProfile{Mode: "full"}
	if d.Print != nil {
		profile = *d.Print
	}
	// The background is drawn in full mode only, and must be the one the template names.
	full := profile.Mode == "full"
	switch {
	case len(background) > doctemplates.MaxBackgroundBytes:
		return nil, r.ErrBudget
	case d.Background == nil && len(background) > 0, !full && len(background) > 0, d.Background != nil && full && len(background) == 0:
		return nil, r.ErrInvalid
	case len(background) > 0:
		sum := sha256.Sum256(background)
		if hex.EncodeToString(sum[:]) != d.Background.SHA256 || !bytes.HasPrefix(background, pngSignature) {
			return nil, r.ErrIntegrity
		}
	}
	p := &page{Title: "Document preview", Fonts: m.families, Background: len(background) > 0, Pages: []pageData{newPage(nil)},
		Banner: bannerFor(doctemplates.DefaultPreset.Strip)}
	first := &p.Pages[0]
	if _, err := m.width(bannerText, bannerSize, false); err != nil {
		return nil, err
	}
	for _, e := range d.Elements {
		if !full && e.Source == "literal" {
			continue
		}
		v, ok := values[e.ID]
		if !ok || !utf8.ValidString(v) {
			return nil, r.ErrInvalid
		}
		// What the single-line preview cannot print: controls, over 256 characters (as Bind
		// refuses them) and a value starting with a combining mark, which Typst and pdfme
		// would draw over the next character.
		if utf8.RuneCountInString(v) > 256 {
			return nil, refuse(doctemplates.ReasonDoesNotFit, doctemplates.Detail{Element: e.ID}, "pdf: a value the preview cannot print")
		}
		if hasControl(v) {
			return nil, refuse(doctemplates.ReasonNotCovered, doctemplates.Detail{Element: e.ID}, "pdf: a value the preview cannot print")
		}
		size := float64(e.FontSize)
		pieces := clusters(strings.TrimRightFunc(v, unicode.IsSpace))
		if len(pieces) > 0 && unicode.Is(unicode.M, []rune(pieces[0])[0]) {
			return nil, refuse(doctemplates.ReasonNotCovered, doctemplates.Detail{Element: e.ID}, "pdf: a value starts with a combining mark")
		}
		widths := make([]float64, len(pieces))
		total := 0.0
		for i, c := range pieces {
			w, err := m.width(c, size, false)
			if err != nil {
				return nil, placed(err, doctemplates.Detail{Element: e.ID})
			}
			widths[i], total = w, total+w
		}
		left, right := (e.X+profile.OffsetX)*mm, (e.X+profile.OffsetX+e.Width)*mm
		if total > e.Width*mm-fitMargin {
			return nil, refuse(doctemplates.ReasonDoesNotFit, doctemplates.Detail{Element: e.ID}, "pdf: a value does not fit its box on one line")
		}
		x := left
		switch e.Align {
		case "right":
			x = right - total
		case "center":
			x = (left+right)/2 - total/2
		}
		baseline := (e.Y+profile.OffsetY)*mm + ascent*size
		for i, c := range pieces {
			first.Texts = append(first.Texts, glyph{X: x, Baseline: baseline, Size: size, Width: widths[i], Text: c})
			x += widths[i]
		}
	}
	if d.Table != nil {
		if err := layOutTable(p, d, profile, table, m); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// clusters splits s into grapheme clusters: a character and the combining marks after it.
func clusters(s string) []string {
	var out []string
	for _, c := range s {
		if len(out) > 0 && unicode.Is(unicode.M, c) {
			out[len(out)-1] += string(c)
		} else {
			out = append(out, string(c))
		}
	}
	return out
}

func hasControl(s string) bool {
	for _, c := range s {
		if c < 32 || c == 0x7F {
			return true
		}
	}
	return false
}

// documentProbe is rendered by New next to the table probe, so that a host that cannot draw
// documents fails at startup: every alignment, Chinese punctuation, a dash and a background.
func documentProbe() (doctemplates.Document, map[string]string, []byte) {
	background := probeBackground()
	sum := sha256.Sum256(background)
	d := doctemplates.Document{Schema: "1.2", Kind: "document", Binding: doctemplates.Binding{Integration: "probe", Dataset: r.Ref{ID: "probe", Version: "1"}},
		Elements: []doctemplates.Element{
			{ID: "n1", Source: "literal", Text: "单据 Probe 0123456789", X: 20, Y: 30, Width: 120, Height: 10, FontSize: 10, Align: "left"},
			{ID: "n2", Source: "literal", Text: "（甲）。", X: 20, Y: 50, Width: 120, Height: 10, FontSize: 12, Align: "right"},
			{ID: "n3", Source: "literal", Text: "a—b", X: 20, Y: 70, Width: 120, Height: 10, FontSize: 8, Align: "center"},
		},
		Print:      &doctemplates.PrintProfile{Mode: "full"},
		Background: &doctemplates.BackgroundRef{ID: strings.Repeat("0", 32), SHA256: hex.EncodeToString(sum[:])}}
	return d, map[string]string{"n1": "单据 Probe 0123456789", "n2": "（甲）。", "n3": "a—b"}, background
}

// probeBackground is the smallest A4 PNG the templates accept: white with a grey frame.
func probeBackground() []byte {
	im := image.NewGray(image.Rect(0, 0, 210, 297))
	for y := 0; y < 297; y++ {
		for x := 0; x < 210; x++ {
			if x < 4 || y < 4 || x >= 206 || y >= 293 {
				im.SetGray(x, y, color.Gray{Y: 160})
			} else {
				im.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		panic(err)
	}
	return b.Bytes()
}
