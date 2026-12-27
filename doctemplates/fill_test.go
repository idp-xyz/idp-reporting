package doctemplates

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	r "idp.local/reporting/reporting"
)

// quotation is a fill-in template with a table: a customer, a date, a kind, and lines of a name, a quantity, a price and their product.
func quotation(t *testing.T, change func(d map[string]any)) (Document, error) {
	t.Helper()
	field := func(id, label, kind, scope string, more map[string]any) map[string]any {
		out := map[string]any{"id": id, "label": label, "type": kind, "scope": scope}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	text := func(id, source, field string, x, y float64) map[string]any {
		return map[string]any{"id": id, "type": "text", "source": source, "text": "", "field": field, "wrap": false, "x": x, "y": y, "width": 60, "height": 8, "font_size": 10, "align": "left", "bold": false}
	}
	d := map[string]any{"schema_version": "2.0", "kind": "document", "name": "报价单", "binding": map[string]any{"integration_id": "~fill", "dataset": map[string]any{"id": "fill", "version": "1"}},
		"fields": []any{
			field("customer", "客户", "text", "document", map[string]any{"required": true, "max_length": 20, "sample": "示例客户"}),
			field("day", "日期", "date", "document", map[string]any{"sample": "2026-12-27"}),
			field("kind", "运输方式", "choice", "document", map[string]any{"options": []any{"海运", "空运"}}),
			field("name", "品名", "text", "row", map[string]any{"required": true, "sample": "纸箱"}),
			field("qty", "数量", "integer", "row", map[string]any{"sum": true, "sample": "2"}),
			field("price", "单价", "decimal", "row", map[string]any{"scale": 2, "sample": "1.50"}),
			field("amount", "金额", "decimal", "row", map[string]any{"scale": 2, "sum": true, "product": []any{"qty", "price"}}),
		},
		"bands": map[string]any{
			"document_header": map[string]any{"height": 30, "elements": []any{text("e1", "field", "customer", 0, 0), text("e2", "field", "day", 0, 10), text("e3", "field", "kind", 0, 20)}},
			"detail": map[string]any{"elements": []any{map[string]any{"id": "e4", "type": "table", "x": 0, "width": 160, "font_size": 10, "columns": []any{
				map[string]any{"field": "name", "width": 70}, map[string]any{"field": "qty", "width": 30}, map[string]any{"field": "price", "width": 30}, map[string]any{"field": "amount", "width": 30}}}}},
			"document_footer": map[string]any{"height": 10, "elements": []any{text("e5", "group_sum", "amount", 100, 0)}},
		}}
	if change != nil {
		change(d)
	}
	raw, _ := json.Marshal(d)
	var out Document
	if e := json.Unmarshal(raw, &out); e != nil {
		return out, e
	}
	return out, Validate(out)
}

func fieldAt(d map[string]any, i int) map[string]any { return d["fields"].([]any)[i].(map[string]any) }

func elementOf(d map[string]any, band string, i int) map[string]any {
	return d["bands"].(map[string]any)[band].(map[string]any)["elements"].([]any)[i].(map[string]any)
}

func TestATemplateThatIsFilledInDeclaresWhatItShows(t *testing.T) {
	d, e := quotation(t, nil)
	if e != nil {
		t.Fatal(e)
	}
	first, e := Canonical(d)
	if e != nil {
		t.Fatal(e)
	}
	var again Document
	if e = json.Unmarshal(first, &again); e != nil {
		t.Fatal(e)
	}
	if second, e := Canonical(again); e != nil || string(second) != string(first) || !again.FilledIn() {
		t.Fatalf("%v\n%s\n%s", e, first, second)
	}
	for name, change := range map[string]func(map[string]any){
		"no fields":                func(d map[string]any) { delete(d, "fields") },
		"an empty list":            func(d map[string]any) { d["fields"] = []any{} },
		"a dataset with fields":    func(d map[string]any) { d["binding"].(map[string]any)["integration_id"] = "finance" },
		"another reserved dataset": func(d map[string]any) { d["binding"].(map[string]any)["dataset"].(map[string]any)["version"] = "2" },
		"a group":                  func(d map[string]any) { d["group"] = map[string]any{"fields": []any{"customer"}} },
		"two fields of one id":     func(d map[string]any) { fieldAt(d, 1)["id"] = "customer" },
		"two fields of one label":  func(d map[string]any) { fieldAt(d, 1)["label"] = "客户" },
		"an id with a space":       func(d map[string]any) { fieldAt(d, 1)["id"] = "a b" },
		"a type nobody knows":      func(d map[string]any) { fieldAt(d, 1)["type"] = "datetime"; delete(fieldAt(d, 1), "sample") },
		"a scope nobody knows":     func(d map[string]any) { fieldAt(d, 1)["scope"] = "page" },
		"a choice without options": func(d map[string]any) { delete(fieldAt(d, 2), "options") },
		"options twice":            func(d map[string]any) { fieldAt(d, 2)["options"] = []any{"海运", "海运"} },
		"options of a text":        func(d map[string]any) { fieldAt(d, 0)["options"] = []any{"x"} },
		"a sum of the document": func(d map[string]any) {
			fieldAt(d, 1)["type"] = "integer"
			fieldAt(d, 1)["sample"] = "1"
			fieldAt(d, 1)["sum"] = true
		},
		"a scale of an integer":             func(d map[string]any) { fieldAt(d, 4)["scale"] = 2 },
		"a sample of another type":          func(d map[string]any) { fieldAt(d, 1)["sample"] = "tomorrow" },
		"a sample that is too long":         func(d map[string]any) { fieldAt(d, 0)["sample"] = strings.Repeat("长", 21) },
		"a product of a text":               func(d map[string]any) { fieldAt(d, 6)["product"] = []any{"name", "price"} },
		"a product of itself":               func(d map[string]any) { fieldAt(d, 6)["product"] = []any{"amount", "price"} },
		"a product of three":                func(d map[string]any) { fieldAt(d, 6)["product"] = []any{"qty", "price", "qty"} },
		"a product that is asked for":       func(d map[string]any) { fieldAt(d, 6)["required"] = true },
		"a product of rows in the document": func(d map[string]any) { fieldAt(d, 6)["scope"] = "document"; delete(fieldAt(d, 6), "sum") },
		"an element of an unknown field":    func(d map[string]any) { elementOf(d, "document_header", 0)["field"] = "else" },
		"a field of the rows in the header": func(d map[string]any) { elementOf(d, "document_header", 0)["field"] = "name" },
		"a total of what is not added":      func(d map[string]any) { elementOf(d, "document_footer", 0)["field"] = "price" },
		"the issue number": func(d map[string]any) {
			d["schema_version"] = "2.1"
			elementOf(d, "document_header", 0)["source"], elementOf(d, "document_header", 0)["field"] = "issue_number", ""
		},
		"a key nobody knows": func(d map[string]any) { fieldAt(d, 0)["default"] = "x" },
	} {
		if _, e := quotation(t, change); e == nil {
			t.Errorf("%s: taken", name)
		}
	}
	old := `{"schema_version":"1.0","kind":"document","binding":{"integration_id":"~fill","dataset":{"id":"fill","version":"1"}},"elements":[{"id":"n1","source":"literal","field":"","text":"x","x":10,"y":25,"width":100,"height":10,"font_size":12,"align":"left"}]}`
	var one Document
	if e := json.Unmarshal([]byte(old), &one); e == nil && Validate(one) == nil {
		t.Error("a template of schema 1.0 is filled in")
	}
}

func TestWhatIsTypedIsBoundAsASnapshotIs(t *testing.T) {
	d, e := quotation(t, nil)
	if e != nil {
		t.Fatal(e)
	}
	doc := FillDocument{Values: map[string]string{"customer": "远洋", "day": "2026-01-31", "kind": "空运"}, Rows: []map[string]string{
		{"name": "纸箱", "qty": "3", "price": "0.335"[:4]}, {"name": "托盘", "qty": "-7", "price": "12"}, {"name": "人工", "qty": "", "price": "8"}}}
	bound, e := FillIn(d, doc, 0, true)
	if e != nil {
		t.Fatal(e)
	}
	if want := map[string]string{"e1": "远洋", "e2": "2026-01-31", "e3": "空运", "e5": "-83.01"}; !reflect.DeepEqual(bound.Values, want) {
		t.Errorf("%v", bound.Values)
	}
	if want := [][]string{{"纸箱", "3", "0.33", "0.99"}, {"托盘", "-7", "12.00", "-84.00"}, {"人工", "", "8.00", ""}}; !reflect.DeepEqual(bound.Table.Rows, want) {
		t.Errorf("%v", bound.Table.Rows)
	}
	if _, _, e := BindGroup(d, r.Snapshot{Owner: r.Owner{Integration: "finance"}}, RowGroup{}); !errors.Is(e, r.ErrDenied) {
		t.Errorf("a product's snapshot: %v", e)
	}
	sample, e := FillIn(d, FillSample(d), 0, true)
	if e != nil || len(sample.Table.Rows) != fillSampleRows || sample.Values["e5"] != "6.00" {
		t.Errorf("%v %v", e, sample)
	}
	empty, e := FillIn(d, FillDocument{Values: map[string]string{}}, 0, false)
	if e != nil || empty.Values["e1"] != "" {
		t.Errorf("a preview of nothing yet: %v", e)
	}
}

func TestEverythingWrongIsNamedAtOnce(t *testing.T) {
	d, e := quotation(t, nil)
	if e != nil {
		t.Fatal(e)
	}
	const secret = "VALUE-Zq7"
	problems := func(doc FillDocument, complete bool) []string {
		t.Helper()
		_, e := FillIn(d, doc, 4, complete)
		var refused *FillRefusal
		if e == nil {
			return nil
		}
		if !errors.As(e, &refused) || !errors.Is(e, r.ErrUnsupported) {
			t.Fatal(e)
		}
		if b, _ := json.Marshal(refused.Problems); strings.Contains(string(b), secret) {
			t.Errorf("a value is told: %s", b)
		}
		var out []string
		for _, p := range refused.Problems {
			at := "-"
			if p.Row != nil {
				at = string(rune('0' + *p.Row))
			}
			if p.Document != 4 {
				t.Errorf("document %d", p.Document)
			}
			out = append(out, at+" "+p.Field+" "+p.Reason)
		}
		return out
	}
	row := func(kv ...string) map[string]string {
		out := map[string]string{"name": "x"}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	got := problems(FillDocument{Values: map[string]string{"customer": " ", "day": "2026-02-30", "kind": secret, "else": secret, "amount": "1"}, Rows: []map[string]string{
		row("qty", "1.5", "price", "1.005"), row("name", "", "qty", "1,000", "price", secret), row("qty", strings.Repeat("9", 29), "name", "a\nb"), row("customer", "x", "name", strings.Repeat("长", 257))}}, true)
	want := []string{"- customer MISSING", "- day NOT_A_DATE", "- kind NOT_AN_OPTION", "- amount UNKNOWN_FIELD", "- else UNKNOWN_FIELD", "0 qty TOO_MANY_DECIMALS", "0 price TOO_MANY_DECIMALS",
		"1 name MISSING", "1 qty NOT_A_NUMBER", "1 price NOT_A_NUMBER", "2 name NOT_PRINTABLE", "2 qty TOO_LONG", "3 name TOO_LONG", "3 customer UNKNOWN_FIELD"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if got = problems(FillDocument{Values: map[string]string{"customer": "x"}}, true); !slices.Equal(got, []string{"-  NO_ROWS"}) {
		t.Errorf("%q", got)
	}
	if got = problems(FillDocument{Values: map[string]string{}, Rows: []map[string]string{{}}}, false); got != nil {
		t.Errorf("a preview of an empty row: %q", got)
	}
	if got = problems(FillDocument{Values: map[string]string{"customer": "x"}, Rows: make([]map[string]string, MaxFillRows+1)}, true); !slices.Equal(got, []string{"-  TOO_MANY_ROWS"}) {
		t.Errorf("%q", got)
	}
	many := make([]map[string]string, MaxFillRows)
	if got = problems(FillDocument{Values: map[string]string{}, Rows: many}, true); len(got) != maxFillProblems {
		t.Errorf("%d problems", len(got))
	}
}

func TestProductsAreRoundedHalfAwayFromZero(t *testing.T) {
	for _, c := range [][4]string{{"3", "0.335", "2", "1.01"}, {"3", "-0.335", "2", "-1.01"}, {"1", "0.0049", "2", "0.00"}, {"2", "3", "2", "6.00"}, {"0", "-5", "0", "0"}, {"99999999999999", "99999999999999.99", "2", "9999999999999899000000000000.01"}} {
		if got := product(c[0], c[1], int(c[2][0]-'0')); got != c[3] {
			t.Errorf("%s x %s = %s, not %s", c[0], c[1], got, c[3])
		}
	}
}

// Every sample becomes a template that people fill in, and shows in its preview what the sample shows; and it goes on to a dataset with the
// layout as it is.
func TestEverySampleCanBeFilledIn(t *testing.T) {
	all, e := Samples()
	if e != nil {
		t.Fatal(e)
	}
	for _, s := range all {
		d, e := s.FillIn("填写的" + s.Kind)
		if e != nil {
			t.Errorf("%s: %v", s.Kind, e)
			continue
		}
		if raw, e := Canonical(d); e != nil || len(raw) > 65536 {
			t.Errorf("%s: %d bytes, %v", s.Kind, len(raw), e)
		}
		bound, e := FillIn(d, FillSample(d), 0, true)
		if e != nil {
			t.Errorf("%s: %v", s.Kind, e)
			continue
		}
		shown, _, e := s.BindPreview()
		if e != nil {
			t.Fatal(e)
		}
		for _, bi := range d.Items() {
			if bi.Item.Source == SourceField && bi.Item.Type == TypeText && bound.Values[bi.Item.ID] != shown[bi.Item.ID] {
				t.Errorf("%s: %s shows %q, the sample %q", s.Kind, bi.Item.ID, bound.Values[bi.Item.ID], shown[bi.Item.ID])
			}
		}
		mapping, dataset := map[string]FieldMapping{}, Binding{Integration: "finance", Dataset: r.Ref{ID: "x", Version: "1"}}
		for _, f := range d.Fields {
			column := "c_" + f.ID
			mapping[f.ID] = FieldMapping{Column: &column}
		}
		moved, e := d.BindFields(dataset, "接到数据集", mapping)
		if e != nil || Validate(moved) != nil || moved.FilledIn() || moved.Fields != nil || moved.Binding != dataset || len(moved.Items()) != len(d.Items()) {
			t.Errorf("%s: to a dataset: %v", s.Kind, e)
		}
	}
	if _, e := all[0].Document.BindFields(FillBinding, "x", nil); e == nil {
		t.Error("a template that is not filled in has no fields to bind")
	}
}
