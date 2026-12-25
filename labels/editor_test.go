package labels_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"idp.local/reporting/labels"
)

// The console's canvas offers what a template may hold from a table of its own (RULES, console/assets/label-editor.js). It is held here to what
// Validate takes, so that nobody designs with a choice that is refused, or misses one that is not.
func TestTheEditorKnowsTheRules(t *testing.T) {
	b, e := os.ReadFile("../console/assets/label-editor.js")
	if e != nil {
		t.Fatal(e)
	}
	_, rest, _ := strings.Cut(string(b), "/*rules:begin*/")
	table, _, ok := strings.Cut(rest, "/*rules:end*/")
	var rules struct {
		MinSide     int                 `json:"min_side"`
		MaxSide     int                 `json:"max_side"`
		MinFont     int                 `json:"min_font"`
		MaxFont     int                 `json:"max_font"`
		MaxText     int                 `json:"max_text"`
		MaxNumber   int                 `json:"max_number"`
		MaxLabel    int                 `json:"max_label"`
		MaxName     int                 `json:"max_name"`
		MaxFields   int                 `json:"max_fields"`
		MaxElements int                 `json:"max_elements"`
		Operators   map[string][]string `json:"operators"`
	}
	d := json.NewDecoder(strings.NewReader(table))
	d.DisallowUnknownFields()
	if e = d.Decode(&rules); !ok || e != nil {
		t.Fatal("the table of the rules:", e)
	}
	// base has one field of each type, optional so that it can be asked whether it is empty, and one element.
	base := func() map[string]any {
		return map[string]any{"schema_version": "1.0", "kind": "label", "name": "x", "width": 100, "height": 100, "dpi": 203,
			"fields": []any{
				map[string]any{"name": "text", "label": "x", "type": "text", "max_length": 9, "sample": "1"}, map[string]any{"name": "integer", "label": "x", "type": "integer", "max_length": 9, "sample": "1"},
				map[string]any{"name": "decimal", "label": "x", "type": "decimal", "max_length": 9, "sample": "1"}, map[string]any{"name": "date", "label": "x", "type": "date", "sample": "2026-12-31"},
			},
			"elements": []any{map[string]any{"id": "e1", "type": "line", "x": 0, "y": 0, "width": 1, "height": 1}}}
	}
	taken := func(change func(map[string]any)) bool {
		v := base()
		change(v)
		b, _ := json.Marshal(v)
		_, e := labels.Decode(b)
		return e == nil
	}
	if !taken(func(map[string]any) {}) {
		t.Fatal("the label the cases start from is refused")
	}
	set := func(key string) func(int) func(map[string]any) {
		return func(n int) func(map[string]any) { return func(v map[string]any) { v[key] = n } }
	}
	text := func(change func(map[string]any, int)) func(int) func(map[string]any) {
		return func(n int) func(map[string]any) {
			return func(v map[string]any) {
				el := map[string]any{"id": "e1", "type": "text", "x": 0, "y": 0, "width": 100, "height": 100, "text": "x", "font_size": 10}
				change(el, n)
				v["elements"] = []any{el}
			}
		}
	}
	field := func(kind int, key string) func(int) func(map[string]any) {
		return func(n int) func(map[string]any) {
			return func(v map[string]any) { v["fields"].([]any)[kind].(map[string]any)[key] = n }
		}
	}
	// least and most are the last values that are taken; one beyond is refused.
	for name, c := range map[string]struct {
		least, most int
		change      func(int) func(map[string]any)
	}{
		"width":    {rules.MinSide, rules.MaxSide, set("width")},
		"height":   {rules.MinSide, rules.MaxSide, set("height")},
		"font":     {rules.MinFont, rules.MaxFont, text(func(el map[string]any, n int) { el["font_size"] = n })},
		"text":     {1, rules.MaxText, text(func(el map[string]any, n int) { el["text"] = strings.Repeat("字", n) })},
		"values":   {1, rules.MaxText, field(0, "max_length")},
		"integers": {1, rules.MaxNumber, field(1, "max_length")},
		"decimals": {1, rules.MaxNumber, field(2, "max_length")},
		"label": {1, rules.MaxLabel, func(n int) func(map[string]any) {
			return func(v map[string]any) { v["fields"].([]any)[0].(map[string]any)["label"] = strings.Repeat("字", n) }
		}},
		"name": {-1, rules.MaxName, func(n int) func(map[string]any) {
			return func(v map[string]any) { v["name"] = strings.Repeat("字", n) }
		}},
		"fields": {-1, rules.MaxFields, func(n int) func(map[string]any) {
			return func(v map[string]any) {
				all := []any{}
				for i := range n {
					all = append(all, map[string]any{"name": fmt.Sprintf("f%d", i), "label": "x", "type": "text", "max_length": 1})
				}
				v["fields"] = all
			}
		}},
		"elements": {1, rules.MaxElements, func(n int) func(map[string]any) {
			return func(v map[string]any) {
				all := []any{}
				for i := range n {
					all = append(all, map[string]any{"id": fmt.Sprintf("e%d", i+1), "type": "line", "x": 0, "y": 0, "width": 1, "height": 1})
				}
				v["elements"] = all
			}
		}},
	} {
		if c.least >= 0 && (!taken(c.change(c.least)) || taken(c.change(c.least-1))) {
			t.Errorf("%s: %d is not the least", name, c.least)
		}
		if !taken(c.change(c.most)) || taken(c.change(c.most+1)) {
			t.Errorf("%s: %d is not the most", name, c.most)
		}
	}
	if len(rules.Operators) != 4 {
		t.Errorf("operators of %d types", len(rules.Operators))
	}
	for _, kind := range []string{"text", "integer", "decimal", "date"} {
		offered := map[string]bool{}
		for _, o := range rules.Operators[kind] {
			offered[o] = true
		}
		for _, o := range []string{"eq", "ne", "gt", "gte", "lt", "lte", "empty", "not_empty", "in"} {
			when := map[string]any{"field": kind, "operator": o}
			if !strings.HasSuffix(o, "empty") {
				when["value"] = map[bool]string{true: "2026-12-31", false: "1"}[kind == "date"]
			}
			got := taken(func(v map[string]any) { v["elements"].([]any)[0].(map[string]any)["when"] = when })
			if got != offered[o] {
				t.Errorf("%s of %s: taken %v, offered %v", o, kind, got, offered[o])
			}
		}
	}
}
