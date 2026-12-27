package httpapi_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// print asks for a print under a key; "" is none.
func (v *labelHTTP) print(id, key, body string) (int, string) {
	v.t.Helper()
	req := httptest.NewRequest("POST", labelRoute+"/"+id+"/prints", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	v.h.ServeHTTP(w, req)
	return w.Code, strings.TrimSpace(w.Body.String())
}

func labelOrder(version int, sku string, copies int, printer, language string) string {
	return fmt.Sprintf(`{"version":%d,"values":{"sku":%q},"copies":%d,"printer":{"device":"pc-1","printer":%q},"output_format":%q}`, version, sku, copies, printer, language)
}

// L4: whoever may open a label prints what was published of it. The label and the values go to PHI together; the audit says who it was and
// which job at PHI came of it.
func TestAReaderPrintsAPublishedLabel(t *testing.T) {
	v := newLabelHTTP(t, true)
	var saved struct {
		ID string `json:"id"`
	}
	v.into(&saved, "POST", labelRoute, saveLabel("", 0, "箱唛"), 201)
	var state labelRelease
	v.into(&state, "POST", labelRoute+"/"+saved.ID+"/release", releaseLabel("publish", 1, 0), 200)
	published := v.phi.source

	v.as("vera", r.RoleViewer)
	code, text := v.print(saved.ID, "k1", labelOrder(1, "B-2", 3, "Zebra", ""))
	if want := `{"id":"job-1","stage":"WAITING","copies":3,"device":"pc-1","printer":"Zebra","at":"1970-01-01T00:00:01Z"}`; code != 202 || text != want {
		t.Fatalf("%d %s, want %s", code, text, want)
	}
	o := v.phi.orders[0]
	if o.Publication.Source != published || o.Publication.Checksum != state.Versions[0].Checksum || len(o.Publication.Schema) == 0 || o.Values["sku"] != "B-2" || len(o.Values) != 1 || o.Copies != 3 || o.Printer.Site != "a" || o.Reference != "箱唛 / 1" || o.Language != "" {
		t.Fatalf("%+v", o)
	}
	// The same key is the same print; hers is not another's, and another label's is another.
	v.print(saved.ID, "k1", labelOrder(1, "B-2", 3, "Zebra", ""))
	v.print(saved.ID, "k2", labelOrder(1, "B-2", 3, "Zebra", ""))
	v.as("bob", r.RoleViewer).print(saved.ID, "k1", labelOrder(1, "B-2", 3, "Zebra", ""))
	keys := v.phi.orders
	if len(keys) != 4 || keys[1].Key != keys[0].Key || keys[2].Key == keys[0].Key || keys[3].Key == keys[0].Key || !strings.HasPrefix(o.Key, "idp-reporting-label-"+saved.ID+"-") || strings.Contains(o.Key, "k1") {
		t.Fatalf("%q %q %q %q", keys[0].Key, keys[1].Key, keys[2].Key, keys[3].Key)
	}
	if code, text = v.do("GET", labelRoute+"/"+saved.ID+"/prints", nil); code != 200 || !strings.HasPrefix(text, `{"prints":[{"id":"job-of-`+saved.ID+`","stage":"STOPPED","hold":"RENDER_FAILED",`) {
		t.Errorf("%d %s", code, text)
	}
	if code, text = v.do("GET", labelRoute+"/printers", nil); code != 200 || !strings.HasPrefix(text, `{"printers":[{"device":"pc-1","printer":"Zebra","name":"Door 2","site":"a","online":true,"language":"zpl"},`) {
		t.Errorf("%d %s", code, text)
	}
	events, e := v.repo.Events(t.Context(), contractsim.DemoPrincipal().Identity, true, 100, "")
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, x := range events {
		found = found || x.Identity.Subject == "vera" && x.Action == "label.print" && x.ObjectKind == "label" && x.ObjectID == "job-1" && x.Outcome == "succeeded"
	}
	if !found {
		t.Errorf("nobody can say who printed job-1: %+v", events)
	}
}

// Only what was published is printed, and not what was withdrawn. Who designs may try an unpublished version on paper, one copy.
func TestWhichVersionsArePrinted(t *testing.T) {
	v := newLabelHTTP(t, true)
	var saved struct {
		ID string `json:"id"`
	}
	v.into(&saved, "POST", labelRoute, saveLabel("", 0, "n"), 201)
	try := func(what string, copies, want int, says string) {
		t.Helper()
		before := len(v.phi.orders)
		code, text := v.print(saved.ID, "k", labelOrder(1, "A", copies, "Zebra", ""))
		if code != want || !strings.Contains(text, says) || (len(v.phi.orders) > before) != (want == 202) {
			t.Errorf("%s: %d %s, want %d", what, code, text, want)
		}
	}
	try("its designer, one copy", 1, 202, "job-1")
	try("its designer, two copies", 2, 400, "INVALID_REQUEST")
	try("a publisher", 1, 202, "job-2")
	v.as("vera", r.RoleViewer)
	try("a reader", 1, 409, "TEMPLATE_NOT_PUBLISHED")
	v.as("ada", r.RoleViewer, r.RoleDesigner, r.RolePublisher)
	var state labelRelease
	v.into(&state, "POST", labelRoute+"/"+saved.ID+"/release", releaseLabel("publish", 1, 0), 200)
	v.into(&state, "POST", labelRoute+"/"+saved.ID+"/release", releaseLabel("withdraw", 1, 1), 200)
	try("withdrawn, its designer", 1, 409, "TEMPLATE_NOT_PUBLISHED")
}

// What is wrong with a print is said before PHI is asked for it, by the field or by what is missing.
func TestWhatIsNotPrinted(t *testing.T) {
	v := newLabelHTTP(t, true)
	var saved struct {
		ID string `json:"id"`
	}
	v.into(&saved, "POST", labelRoute, saveLabel("", 0, "n"), 201)
	var state labelRelease
	v.into(&state, "POST", labelRoute+"/"+saved.ID+"/release", releaseLabel("publish", 1, 0), 200)
	good := labelOrder(1, "A", 1, "Zebra", "")
	old := strings.Replace(good, "pc-1", "pc-2", 1)
	for name, c := range map[string]struct {
		id, key, body string
		status        int
		says          string
	}{
		"no key":                   {saved.ID, "", good, 400, "INVALID_REQUEST"},
		"a long key":               {saved.ID, strings.Repeat("k", 129), good, 400, "INVALID_REQUEST"},
		"no copies":                {saved.ID, "k", labelOrder(1, "A", 0, "Zebra", ""), 400, "INVALID_REQUEST"},
		"a roll of copies":         {saved.ID, "k", labelOrder(1, "A", 501, "Zebra", ""), 400, "INVALID_REQUEST"},
		"no version":               {saved.ID, "k", labelOrder(0, "A", 1, "Zebra", ""), 400, "INVALID_REQUEST"},
		"a version that is not":    {saved.ID, "k", labelOrder(2, "A", 1, "Zebra", ""), 404, "NOT_FOUND"},
		"another label":            {strings.Repeat("0", 32), "k", good, 404, "NOT_FOUND"},
		"a value that is too long": {saved.ID, "k", labelOrder(1, strings.Repeat("A", 21), 1, "Zebra", ""), 400, `"detail":{"reason":"VALUE","field":"sku"}`},
		"a value of a number":      {saved.ID, "k", strings.Replace(good, `"A"`, `1`, 1), 400, "INVALID_REQUEST"},
		"a value nobody declared":  {saved.ID, "k", strings.Replace(good, `"sku":"A"`, `"sku":"A","lot":"1"`, 1), 400, `"detail":{"reason":"UNKNOWN_FIELD","field":"lot"}`},
		"a printer that is not":    {saved.ID, "k", labelOrder(1, "A", 1, "TSC", ""), 422, `"detail":{"reason":"PRINTER"}`},
		"a printer nobody knows":   {saved.ID, "k", strings.Replace(old, "Zebra", "Old", 1), 422, `"detail":{"reason":"LANGUAGE"}`},
		"a setting of PHI's own":   {saved.ID, "k", strings.Replace(good, `"copies"`, `"priority":"realtime","copies"`, 1), 400, "INVALID_REQUEST"},
	} {
		if code, text := v.print(c.id, c.key, c.body); code != c.status || !strings.Contains(text, c.says) {
			t.Errorf("%s: %d %s, want %d %s", name, code, text, c.status, c.says)
		}
	}
	if len(v.phi.orders) != 0 {
		t.Fatalf("PHI was asked for %+v", v.phi.orders)
	}
	if code, text := v.print(saved.ID, "k", strings.Replace(labelOrder(1, "A", 1, "Old", "tspl"), "pc-1", "pc-2", 1)); code != 202 || v.phi.orders[0].Language != "tspl" {
		t.Errorf("a language that is said: %d %s", code, text)
	}
	for name, c := range map[string]struct {
		answer error
		status int
		says   string
	}{
		"PHI is away":    {&labels.Outage{Code: labels.CodeUnavailable}, http.StatusServiceUnavailable, `"phi":{"code":"PHI_UNAVAILABLE"}`},
		"PHI refuses it": {&labels.Refused{Code: labels.CodeRefused, Reason: "nodes[0]: x"}, 422, `"phi":{"code":"PHI_REFUSED","reason":"nodes[0]: x"}`},
	} {
		v.phi.answer = c.answer
		if code, text := v.print(saved.ID, "k", good); code != c.status || !strings.Contains(text, c.says) {
			t.Errorf("%s: %d %s", name, code, text)
		}
	}
	// A tenant without a site designs and looks, and the listing says that it prints nothing.
	v.phi.answer, v.phi.siteless = nil, true
	if code, text := v.print(saved.ID, "k", good); code != 422 || !strings.Contains(text, "NO_SITES") {
		t.Errorf("no site: %d %s", code, text)
	}
	if code, text := v.do("GET", labelRoute, nil); code != 200 || !strings.Contains(text, `"phi":true,"printing":false`) {
		t.Errorf("no site: %d %s", code, text)
	}
}
