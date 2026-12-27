package httpapi_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"idp.local/reporting/adapters/contractsim"
	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/storage/memory"
	"idp.local/reporting/transport/httpapi"
)

const (
	labelRoute = "/api/reporting/v1/labels"
	// labelPHI is what a PHI prints, cut down to what these labels need.
	labelPHI = `{"source_format":"phi-node-ir","compiler_version":"phi-node-ir/v1","unit":"0.01mm","dpi":[203,300],"rotations":[0,90,180,270],"output_formats":["zpl","tspl"],"min_module_mm":0.16,"max_image_bytes":2097152,` +
		`"node_types":[{"type":"text","output_formats":["zpl","tspl"]},{"type":"group","output_formats":["zpl","tspl"]},{"type":"barcode","output_formats":["zpl","tspl"]}],"symbologies":[{"id":"code128","kind":"linear","output_formats":["zpl","tspl"]}]}`
	labelJSON = `{"schema_version":"1.0","kind":"label","name":"%s","width":100,"height":50,"dpi":203,"fields":[{"name":"sku","label":"物料","type":"text","required":true,"max_length":20,"sample":"A-1"}],` +
		`"elements":[{"id":"e1","type":"text","x":2.5,"y":2.5,"width":50,"height":10,"field":"sku","font_size":10}]}`
)

// labelPrinter is a labels.Gateway of the demo tenant that says what it is told to say.
type labelPrinter struct {
	t        *testing.T
	tenant   string
	list     labels.Capabilities
	answer   error
	drawn    []string // format, then the values
	source   string   // what was drawn last
	orders   []labels.Order
	siteless bool
}

func (p *labelPrinter) Serves(tenant string) bool { return tenant == p.tenant }
func (p *labelPrinter) Capabilities(_ context.Context, tenant string) (labels.Capabilities, error) {
	if tenant != p.tenant {
		p.t.Errorf("PHI is asked as %q", tenant)
	}
	return p.list, p.answer
}
func (p *labelPrinter) Preview(_ context.Context, _ string, out labels.Publication, values map[string]string, format string) ([]byte, error) {
	b, _ := json.Marshal(values)
	p.drawn, p.source = append(p.drawn, format+" "+string(b)), out.Source
	return []byte("\x89PNG " + format), p.answer
}
func (p *labelPrinter) Prints(tenant string) bool { return tenant == p.tenant && !p.siteless }
func (p *labelPrinter) Printers(_ context.Context, tenant string) ([]labels.Printer, error) {
	if tenant != p.tenant {
		p.t.Errorf("PHI is asked as %q", tenant)
	}
	if p.siteless {
		return nil, labels.NoSites()
	}
	return []labels.Printer{{Device: "pc-1", Queue: "Zebra", Name: "Door 2", Site: "a", Online: true, Language: "zpl"}, {Device: "pc-2", Queue: "Old", Name: "Old", Site: "a"}}, p.answer
}
func (p *labelPrinter) Print(_ context.Context, tenant string, o labels.Order) (labels.Job, error) {
	if tenant != p.tenant {
		p.t.Errorf("PHI prints for %q", tenant)
	}
	p.orders = append(p.orders, o)
	return labels.Job{ID: fmt.Sprintf("job-%d", len(p.orders)), Stage: "WAITING", Copies: o.Copies, Device: o.Printer.Device, Printer: o.Printer.Queue, At: time.Unix(1, 0).UTC()}, p.answer
}
func (p *labelPrinter) Jobs(_ context.Context, _, label string) ([]labels.Job, error) {
	if p.siteless {
		return nil, labels.NoSites()
	}
	return []labels.Job{{ID: "job-of-" + label, Stage: "STOPPED", Hold: "RENDER_FAILED", Copies: 1}}, p.answer
}

type labelHTTP struct {
	*datasetHTTP
	phi *labelPrinter
}

// newLabelHTTP is the labels of the demo tenant; with has a PHI. ada is a designer and a publisher.
func newLabelHTTP(t *testing.T, with bool) *labelHTTP {
	t.Helper()
	p := contractsim.DemoPrincipal()
	v := &labelHTTP{datasetHTTP: &datasetHTTP{t: t, repo: memory.New(time.Now), subject: "ada", roles: []string{r.RoleViewer, r.RoleDesigner, r.RolePublisher}}}
	list, e := labels.DecodeCapabilities([]byte(labelPHI))
	if e != nil {
		t.Fatal(e)
	}
	v.phi = &labelPrinter{t: t, tenant: p.Tenant, list: list}
	demo, _ := httpapi.DemoBearer(secret, p)
	auth := func(req *http.Request) (r.Principal, error) {
		q, e := demo(req)
		q.Subject, q.Roles = v.subject, v.roles
		return q, e
	}
	parts := httpapi.LabelParts{Store: v.repo}
	if with {
		parts.PHI = v.phi
	}
	if v.h, e = httpapi.WithLabels(http.NotFoundHandler(), auth, parts); e != nil {
		t.Fatal(e)
	}
	v.h = httpapi.WithAudit(v.h, v.repo)
	return v
}

func (v *labelHTTP) into(out any, method, path string, body any, want int) {
	v.t.Helper()
	code, text := v.do(method, path, body)
	if code != want || json.Unmarshal([]byte(text), out) != nil {
		v.t.Fatalf("%s %s: %d %s, want %d", method, path, code, text, want)
	}
}

func saveLabel(id string, expected int, name string) string {
	return fmt.Sprintf(`{"id":%q,"expected_version":%d,"template":%s}`, id, expected, fmt.Sprintf(labelJSON, name))
}

func releaseLabel(action string, version, expected int) string {
	return fmt.Sprintf(`{"action":%q,"version":%d,"expected_revision":%d}`, action, version, expected)
}

type labelStanding struct {
	Version  int    `json:"version"`
	Status   string `json:"status"`
	Checksum string `json:"checksum"`
	At       string `json:"at"`
}

type labelRelease struct {
	Revision int             `json:"revision"`
	Versions []labelStanding `json:"versions"`
	History  []struct {
		Revision int    `json:"revision"`
		Action   string `json:"action"`
		Version  int    `json:"version"`
		ByMe     bool   `json:"by_me"`
	} `json:"history"`
}

// L2 through the API: one person saves and publishes, a second version goes beside the first, and a withdrawal needs nobody.
func TestALabelFromTheFirstSaveToItsWithdrawal(t *testing.T) {
	v := newLabelHTTP(t, true)
	var saved struct {
		ID       string          `json:"id"`
		Version  int             `json:"version"`
		Template labels.Template `json:"template"`
		Mine     bool            `json:"saved_by_me"`
	}
	v.into(&saved, "POST", labelRoute, saveLabel("", 0, "箱唛"), 201)
	if len(saved.ID) != 32 || saved.Version != 1 || saved.Template.Name != "箱唛" || !saved.Mine {
		t.Fatalf("%+v", saved)
	}
	one := labelRoute + "/" + saved.ID
	var state labelRelease
	v.into(&state, "GET", one+"/release", nil, 200)
	if state.Revision != 0 || len(state.Versions) != 0 || len(state.History) != 0 {
		t.Fatalf("a label that nobody published: %+v", state)
	}
	v.into(&state, "POST", one+"/release", releaseLabel("publish", 1, 0), 200)
	if state.Revision != 1 || len(state.Versions) != 1 || state.Versions[0].Status != "published" || state.Versions[0].At == "" || !strings.HasPrefix(state.Versions[0].Checksum, "sha256:") {
		t.Fatalf("published: %+v", state)
	}
	if want := []string{`zpl {"sku":"A-1"}`, `tspl {"sku":"A-1"}`}; !slices.Equal(v.phi.drawn, want) {
		t.Fatalf("PHI drew %q before the publication, want %q", v.phi.drawn, want)
	}
	// The next version, by somebody else: made from the latest or not at all, and shown as not ada's.
	v.as("bob", r.RoleViewer, r.RoleDesigner, r.RolePublisher)
	v.into(&saved, "POST", labelRoute, saveLabel(saved.ID, 1, "箱唛"), 201)
	if saved.Version != 2 {
		t.Fatalf("%+v", saved)
	}
	if code, text := v.do("POST", labelRoute, saveLabel(saved.ID, 1, "箱唛")); code != 409 {
		t.Fatalf("a save over a version she did not see: %d %s", code, text)
	}
	v.into(&state, "POST", one+"/release", releaseLabel("publish", 2, 1), 200)
	v.as("ada", r.RoleViewer)
	var list struct {
		PHI    bool `json:"phi"`
		Prints bool `json:"printing"`
		Labels []struct {
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Latest   int             `json:"latest_version"`
			Revision int             `json:"revision"`
			Versions []labelStanding `json:"versions"`
		} `json:"labels"`
	}
	v.into(&list, "GET", labelRoute, nil, 200)
	if !list.PHI || !list.Prints || len(list.Labels) != 1 || list.Labels[0].ID != saved.ID || list.Labels[0].Name != "箱唛" || list.Labels[0].Latest != 2 || list.Labels[0].Revision != 2 || len(list.Labels[0].Versions) != 2 {
		t.Fatalf("%+v", list)
	}
	for _, s := range list.Labels[0].Versions {
		if s.Status != "published" {
			t.Errorf("version %d is %s", s.Version, s.Status)
		}
	}
	v.into(&saved, "GET", one, nil, 200)
	if saved.Version != 2 || saved.Mine {
		t.Errorf("the latest is hers? %+v", saved)
	}
	v.into(&saved, "GET", one+"?version=1", nil, 200)
	if saved.Version != 1 || !saved.Mine {
		t.Errorf("%+v", saved)
	}
	// A withdrawal does not need PHI.
	v.as("ada", r.RolePublisher)
	v.phi.answer = &labels.Outage{Code: labels.CodeUnavailable}
	v.into(&state, "POST", one+"/release", releaseLabel("withdraw", 2, 2), 200)
	i := slices.IndexFunc(state.Versions, func(s labelStanding) bool { return s.Version == 2 })
	if state.Revision != 3 || state.Versions[i].Status != "withdrawn" {
		t.Fatalf("%+v", state)
	}
	if n := len(state.History); n != 3 {
		t.Fatalf("%+v", state.History)
	}
	for _, h := range state.History {
		if (h.Revision != 2) != h.ByMe {
			t.Errorf("revision %d by me: %t", h.Revision, h.ByMe)
		}
	}
	v.as("ada", r.RoleViewer, r.RoleDesigner)
	if code, text := v.do("DELETE", one, nil); code != 409 {
		t.Fatalf("a label that is still printed is deleted: %d %s", code, text)
	}
	v.as("ada", r.RoleViewer, r.RoleDesigner, r.RolePublisher)
	v.into(&state, "POST", one+"/release", releaseLabel("withdraw", 1, 3), 200)
	if code, text := v.do("DELETE", one, nil); code != 200 || text != `{"id":"`+saved.ID+`","state":"deleted"}` {
		t.Fatalf("%d %s", code, text)
	}
	if code, _ := v.do("GET", one, nil); code != 404 {
		t.Fatal("a deleted label is open", code)
	}
}

// Nothing is published that PHI did not draw, and the answer says whose words they are.
func TestWhatIsNotPublished(t *testing.T) {
	v := newLabelHTTP(t, true)
	var saved struct {
		ID string `json:"id"`
	}
	v.into(&saved, "POST", labelRoute, saveLabel("", 0, "n"), 201)
	release := labelRoute + "/" + saved.ID + "/release"
	type problem struct {
		Code   string `json:"error"`
		Detail struct {
			Reason string `json:"reason"`
		} `json:"detail"`
		PHI struct {
			Code   string `json:"code"`
			Reason string `json:"reason"`
		} `json:"phi"`
	}
	for name, c := range map[string]struct {
		answer             error
		status             int
		code, said, reason string
	}{
		"PHI is away":     {&labels.Outage{Code: labels.CodeUnavailable}, 503, "AUTHORITY_UNAVAILABLE", "PHI_UNAVAILABLE", ""},
		"PHI's key":       {&labels.Outage{Code: labels.CodeDenied}, 503, "AUTHORITY_UNAVAILABLE", "PHI_DENIED", ""},
		"PHI refuses it":  {&labels.Refused{Code: labels.CodeRefused, Reason: "nodes[0]: x"}, 422, "UNSUPPORTED_COMBINATION", "PHI_REFUSED", "nodes[0]: x"},
		"PHI has another": {&labels.Refused{Code: labels.CodeConflict, Reason: "taken"}, 409, "IDEMPOTENCY_CONFLICT", "PHI_CONFLICT", "taken"},
	} {
		v.phi.answer = c.answer
		for path, body := range map[string]string{release: releaseLabel("publish", 1, 0), labelRoute + "/previews": `{"template":` + fmt.Sprintf(labelJSON, "n") + `,"output_format":"zpl"}`} {
			var got problem
			v.into(&got, "POST", path, body, c.status)
			if got.PHI.Code != c.said || got.PHI.Reason != c.reason || got.Code != c.code {
				t.Errorf("%s, %s: %+v", name, path, got)
			}
		}
	}
	v.phi.answer = nil
	// PHI prints, but not at this resolution: the reason is the template's.
	v.phi.list.DPI = []int{600}
	var got problem
	v.into(&got, "POST", release, releaseLabel("publish", 1, 0), 422)
	if got.Detail.Reason == "" || got.PHI.Code != "" {
		t.Errorf("another resolution: %+v", got)
	}
	v.phi.list.DPI = []int{203}
	for name, c := range map[string]struct {
		path, body string
		status     int
	}{
		"an unknown action":       {release, releaseLabel("print", 1, 0), 400},
		"no version":              {release, releaseLabel("publish", 0, 0), 400},
		"a version that is not":   {release, releaseLabel("publish", 2, 0), 404},
		"another revision":        {release, releaseLabel("publish", 1, 7), 409},
		"a withdrawal of nothing": {release, releaseLabel("withdraw", 1, 0), 409},
		"another label":           {labelRoute + "/0123456789abcdef0123456789abcdef/release", releaseLabel("publish", 1, 0), 404},
		"a field nobody knows":    {release, `{"action":"publish","version":1,"expected_revision":0,"force":true}`, 400},
		"a template with more":    {labelRoute, `{"id":"","expected_version":0,"template":{"zpl":"^XA"}}`, 400},
	} {
		if code, text := v.do("POST", c.path, c.body); code != c.status {
			t.Errorf("%s: %d %s, want %d", name, code, text, c.status)
		}
	}
	for _, path := range []string{labelRoute + "?all=1", release + "?x=1", labelRoute + "/" + saved.ID + "?version=0", labelRoute + "/" + saved.ID + "?version=1&version=2", labelRoute + "/capabilities?x=1"} {
		if code, text := v.do("GET", path, nil); code != 400 {
			t.Errorf("%s: %d %s", path, code, text)
		}
	}
	var state labelRelease
	if v.into(&state, "GET", release, nil, 200); state.Revision != 0 || len(state.Versions) != 0 {
		t.Errorf("published after refusals: %+v", state)
	}
}

// The preview is PHI's picture of what is sent, saved or not: with the samples, or with the values that are given.
func TestTheLabelPreviewIsPHIs(t *testing.T) {
	v := newLabelHTTP(t, true).as("vera", r.RoleViewer)
	draw := func(rest string) (int, string) {
		return v.do("POST", labelRoute+"/previews", `{"template":`+fmt.Sprintf(labelJSON, "n")+rest+`}`)
	}
	w := request(v.h, "POST", labelRoute+"/previews", []byte(`{"template":`+fmt.Sprintf(labelJSON, "n")+`,"output_format":"zpl"}`), true)
	if w.Code != 200 || w.Body.String() != "\x89PNG zpl" || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Security-Policy"), "default-src 'none'; sandbox") {
		t.Fatalf("%d %q %v", w.Code, w.Body, w.Header())
	}
	if code, _ := draw(`,"output_format":"tspl","values":{"sku":"长长长"}`); code != 200 {
		t.Fatal(code)
	}
	if want := []string{`zpl {"sku":"A-1"}`, `tspl {"sku":"长长长"}`}; !slices.Equal(v.drawn(), want) {
		t.Errorf("drawn: %q, want %q", v.drawn(), want)
	}
	for _, rest := range []string{"", `,"output_format":"pdf"`, `,"output_format":"zpl","values":{"sku":1}`} {
		if code, text := draw(rest); code != 400 {
			t.Errorf("%s: %d %s", rest, code, text)
		}
	}
	var list labels.Capabilities
	v.into(&list, "GET", labelRoute+"/capabilities", nil, 200)
	if !slices.Equal(list.DPI, []int{203, 300}) || len(list.Symbologies) != 1 {
		t.Errorf("%+v", list)
	}
	if list, e := v.repo.Labels(t.Context(), r.TeamOf(contractsim.DemoPrincipal().Identity)); e != nil || len(list) != 0 {
		t.Errorf("a preview left %d labels %v", len(list), e)
	}
}

func (v *labelHTTP) drawn() []string { return v.phi.drawn }

// as keeps the type of the labels' own requests.
func (v *labelHTTP) as(subject string, roles ...string) *labelHTTP {
	v.datasetHTTP.as(subject, roles...)
	return v
}

// ADR 0035 decision 9: a deployment, or a tenant, without PHI has no label designer and says so. What was made before can be read and withdrawn.
func TestADeploymentWithoutPHISaysSo(t *testing.T) {
	for name, v := range map[string]*labelHTTP{"no PHI at all": newLabelHTTP(t, false), "not of this tenant": newLabelHTTP(t, true)} {
		v.phi.tenant = "somebody else"
		if code, text := v.do("GET", labelRoute, nil); code != 200 || text != `{"labels":[],"phi":false,"printing":false}` {
			t.Errorf("%s: %d %s", name, code, text)
		}
		template, e := labels.Decode([]byte(fmt.Sprintf(labelJSON, "n")))
		if e != nil {
			t.Fatal(e)
		}
		team := r.TeamOf(contractsim.DemoPrincipal().Identity)
		kept, e := v.repo.SaveLabel(t.Context(), team, "0123456789abcdef0123456789abcdef", "", 0, template)
		if e != nil {
			t.Fatal(e)
		}
		for _, c := range [][3]string{{"POST", labelRoute, saveLabel("", 0, "n")}, {"POST", labelRoute + "/" + kept.ID + "/release", releaseLabel("publish", 1, 0)}, {"GET", labelRoute + "/capabilities", ""}, {"GET", labelRoute + "/printers", ""}, {"GET", labelRoute + "/" + kept.ID + "/prints", ""}, {"POST", labelRoute + "/previews", `{"template":` + fmt.Sprintf(labelJSON, "n") + `,"output_format":"zpl"}`}} {
			var body any
			if c[2] != "" {
				body = c[2]
			}
			if code, text := v.do(c[0], c[1], body); code != 422 || !strings.Contains(text, `"reason":"NO_PHI"`) {
				t.Errorf("%s: %s %s: %d %s", name, c[0], c[1], code, text)
			}
		}
		if code, _ := v.do("GET", labelRoute+"/"+kept.ID, nil); code != 200 {
			t.Errorf("%s: what was saved cannot be read: %d", name, code)
		}
		if code, _ := v.do("DELETE", labelRoute+"/"+kept.ID, nil); code != 200 {
			t.Errorf("%s: what was saved cannot be deleted: %d", name, code)
		}
	}
}

// Who may do what, and what the audit says of it: a release is recorded before it runs.
func TestTheRolesAndTheAuditOfLabels(t *testing.T) {
	for _, c := range []struct {
		pattern, role, action string
		mandatory             bool
	}{
		{"GET " + labelRoute, r.RoleViewer, "", false}, {"GET " + labelRoute + "/{id}", r.RoleViewer, "", false}, {"GET " + labelRoute + "/{id}/release", r.RoleViewer, "", false},
		{"GET " + labelRoute + "/capabilities", r.RoleViewer, "", false}, {"POST " + labelRoute + "/previews", r.RoleViewer, "", false},
		{"POST " + labelRoute, r.RoleDesigner, "design.change", false}, {"DELETE " + labelRoute + "/{id}", r.RoleDesigner, "design.change", false},
		{"POST " + labelRoute + "/{id}/release", r.RolePublisher, "design.release", true},
		{"GET " + labelRoute + "/printers", r.RoleViewer, "", false}, {"GET " + labelRoute + "/{id}/prints", r.RoleViewer, "", false},
		{"POST " + labelRoute + "/{id}/prints", r.RoleViewer, "label.print", false},
		{"GET " + labelRoute + "/images", r.RoleViewer, "", false}, {"GET " + labelRoute + "/images/{id}/content", r.RoleViewer, "", false},
		{"POST " + labelRoute + "/images", r.RoleDesigner, "design.change", false}, {"DELETE " + labelRoute + "/images/{id}", r.RoleDesigner, "design.change", false},
	} {
		object := "label"
		if strings.Contains(c.pattern, "/images") {
			object = "image"
		}
		method, _, _ := strings.Cut(c.pattern, " ")
		action, kind, mandatory := httpapi.AuditAction(method, c.pattern)
		if got := httpapi.RequiredRole(method, c.pattern); got != c.role || action != c.action || (action != "") != (kind == object) || mandatory != c.mandatory {
			t.Errorf("%s: %s %q %q %t", c.pattern, got, action, kind, mandatory)
		}
	}
	v := newLabelHTTP(t, true).as("vera", r.RoleViewer)
	if code, _ := v.do("POST", labelRoute, saveLabel("", 0, "n")); code != 403 {
		t.Errorf("a reader saves a label: %d", code)
	}
	var saved struct {
		ID string `json:"id"`
	}
	v.as("dora", r.RoleDesigner).into(&saved, "POST", labelRoute, saveLabel("", 0, "n"), 201)
	if code, _ := v.do("POST", labelRoute+"/"+saved.ID+"/release", releaseLabel("publish", 1, 0)); code != 403 {
		t.Errorf("a designer publishes: %d", code)
	}
	if code, text := v.as("paul", r.RolePublisher).do("POST", labelRoute+"/"+saved.ID+"/release", releaseLabel("publish", 1, 0)); code != 200 {
		t.Errorf("a publisher: %d %s", code, text)
	}
	events, e := v.repo.Events(t.Context(), contractsim.DemoPrincipal().Identity, true, 100, "")
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{"dora design.change label " + saved.ID + " succeeded", "paul design.release label " + saved.ID + " requested", "paul design.release label " + saved.ID + " succeeded"} {
		if !slices.ContainsFunc(events, func(e r.AuditEvent) bool {
			return strings.Join([]string{e.Identity.Subject, e.Action, e.ObjectKind, e.ObjectID, e.Outcome}, " ") == want
		}) {
			t.Errorf("no event %q in %+v", want, events)
		}
	}
}

func TestLabelsNeedTheirParts(t *testing.T) {
	auth := func(*http.Request) (r.Principal, error) { return r.Principal{}, r.ErrDenied }
	store := httpapi.LabelParts{Store: memory.New(time.Now)}
	if _, e := httpapi.WithLabels(nil, auth, store); e == nil {
		t.Error("no fallback")
	}
	if _, e := httpapi.WithLabels(http.NotFoundHandler(), nil, store); e == nil {
		t.Error("no authentication")
	}
	if _, e := httpapi.WithLabels(http.NotFoundHandler(), auth, httpapi.LabelParts{}); e == nil {
		t.Error("no store")
	}
}

// L3: the pictures on labels. PHI is sent the bytes that were uploaded, whichever label names them.
func TestTheImagesOfLabels(t *testing.T) {
	v := newLabelHTTP(t, true)
	const images = labelRoute + "/images"
	upload := func(data []byte) string { return `{"image":"` + base64.StdEncoding.EncodeToString(data) + `"}` }
	type picture struct {
		ID     string `json:"id"`
		SHA256 string `json:"sha256"`
		Format string `json:"format"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	if code, text := v.do("GET", images, nil); code != 200 || text != `{"images":[],"limit":200}` {
		t.Fatalf("%d %s", code, text)
	}
	var saved, again picture
	v.into(&saved, "POST", images, upload(pngBytes(t, 30, 20)), 201)
	if len(saved.ID) != 32 || saved.Format != "png" || saved.Width != 30 || saved.Height != 20 {
		t.Fatalf("%+v", saved)
	}
	v.into(&again, "POST", images, upload(pngBytes(t, 30, 20)), 201)
	if again != saved {
		t.Errorf("the same picture again: %+v, want %+v", again, saved)
	}
	w := request(v.h, "GET", images+"/"+saved.ID+"/content", nil, true)
	sum := sha256.Sum256(w.Body.Bytes())
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || hex.EncodeToString(sum[:]) != saved.SHA256 || w.Header().Get("X-Content-SHA256") != saved.SHA256 || w.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox; frame-ancestors 'none'" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	var photo picture
	v.into(&photo, "POST", images, upload(jpegBytes(t, 8, 8)), 201)
	if w = request(v.h, "GET", images+"/"+photo.ID+"/content", nil, true); w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("Content-Disposition") != `inline; filename="image.jpg"` {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	for name, c := range map[string]struct {
		body   string
		status int
	}{
		"no base64":         {`{"image":"?"}`, 400},
		"no picture":        {upload([]byte("GIF89a")), 400},
		"more than it asks": {`{"image":"","name":"logo"}`, 400},
		"too large":         {upload(make([]byte, 524289)), 413},
	} {
		if code, text := v.do("POST", images, c.body); code != c.status {
			t.Errorf("%s: %d %s, want %d", name, code, text, c.status)
		}
	}

	// A label with the picture: drawn with it, saved, and then the picture stays as long as the label.
	v.phi.list.NodeTypes = append(v.phi.list.NodeTypes, labels.NodeType{Type: "image", OutputFormats: []string{"zpl", "tspl"}})
	template := func(p picture) string {
		return strings.Replace(fmt.Sprintf(labelJSON, "n"), `"elements":[`, `"elements":[{"id":"e2","type":"image","x":60,"y":2.5,"width":30,"height":20,"image":{"id":"`+p.ID+`","sha256":"`+p.SHA256+`"}},`, 1)
	}
	if code, text := v.do("POST", labelRoute+"/previews", `{"template":`+template(saved)+`,"output_format":"zpl"}`); code != 200 || !strings.Contains(v.phi.source, `"data:image/png;base64,`+base64.StdEncoding.EncodeToString(request(v.h, "GET", images+"/"+saved.ID+"/content", nil, true).Body.Bytes())+`"`) {
		t.Errorf("%d %s: %s", code, text, v.phi.source)
	}
	for path, body := range map[string]string{labelRoute + "/previews": `{"template":` + template(picture{ID: saved.ID, SHA256: photo.SHA256}) + `,"output_format":"zpl"}`, labelRoute: `{"id":"","expected_version":0,"template":` + template(picture{ID: saved.ID, SHA256: photo.SHA256}) + `}`} {
		if code, text := v.do("POST", path, body); code != 422 || !strings.Contains(text, `"element":"e2"`) || !strings.Contains(text, `"reason":"IMAGE"`) {
			t.Errorf("another picture under the id, %s: %d %s", path, code, text)
		}
	}
	var label struct {
		ID string `json:"id"`
	}
	v.into(&label, "POST", labelRoute, `{"id":"","expected_version":0,"template":`+template(saved)+`}`, 201)
	if code, text := v.do("DELETE", images+"/"+saved.ID, nil); code != 409 {
		t.Errorf("deleted under its label: %d %s", code, text)
	}
	if code, text := v.do("DELETE", images+"/"+photo.ID, nil); code != 200 || text != `{"id":"`+photo.ID+`","state":"deleted"}` {
		t.Errorf("%d %s", code, text)
	}
	if code, _ := v.do("GET", images+"/"+photo.ID+"/content", nil); code != 404 {
		t.Errorf("opened after it was deleted: %d", code)
	}
	if code, _ := v.as("vera", r.RoleViewer).do("POST", images, upload(pngBytes(t, 3, 3))); code != 403 {
		t.Errorf("a reader uploads: %d", code)
	}
	if code, _ := v.do("GET", images+"/"+saved.ID+"/content", nil); code != 200 {
		t.Errorf("a reader looks at a label's picture: %d", code)
	}
	events, e := v.repo.Events(t.Context(), contractsim.DemoPrincipal().Identity, true, 100, "")
	if e != nil {
		t.Fatal(e)
	}
	if !slices.ContainsFunc(events, func(e r.AuditEvent) bool {
		return e.Action == "design.change" && e.ObjectKind == "image" && e.ObjectID == saved.ID && e.Outcome == "succeeded"
	}) {
		t.Errorf("the upload is not recorded: %+v", events)
	}

	without := newLabelHTTP(t, false)
	if code, text := without.do("POST", images, upload(pngBytes(t, 3, 3))); code != 422 || !strings.Contains(text, `"reason":"NO_PHI"`) {
		t.Errorf("a deployment without PHI: %d %s", code, text)
	}
}
