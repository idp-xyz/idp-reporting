package httpapi_test

import (
	"strings"
	"testing"

	r "idp.local/reporting/reporting"
)

// Summaries over the API (S30-A, ADR 0036). Lines 1 to 1,260 are twenty times each of the 63 pairs of a service and a country with its pieces,
// so that the pieces of a service are 420 times what its lines have on average: 4, 5 and 6.
func TestTheSummariesOfALargeResult(t *testing.T) {
	_, h, id := largeSetup(t, 1260)
	ask := func(id, body string) (int, string) {
		t.Helper()
		w := request(h, "POST", "/api/reporting/v1/snapshots/"+id+"/summaries", []byte(body), true)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	code, got := ask(id, `{"summaries":[{"rows":[{"field":"line.service_code"}],"metrics":["line.pieces"],"order":{"by":"metric","metric":0,"direction":"desc"}},{"rows":[{"field":"line.no"}],"across":{"field":"line.booked_on","by":"quarter"},"top":1}]}`)
	want := `{"snapshot_id":"` + id + `","summaries":[{"rows":1260,"lines":[{"kind":"group","key":["standard"],"count":420,"sums":["2520"]},{"kind":"group","key":["express"],"count":420,"sums":["2100"]},{"kind":"group","key":["economy"],"count":420,"sums":["1680"]}],"total":{"kind":"total","key":[],"count":1260,"sums":["6300"]}},` +
		`{"rows":1260,"across":["2026-Q4"],"lines":[{"kind":"group","key":["SL-0000001"],"count":1,"sums":[],"across":[{"count":1,"sums":[]}]},{"kind":"rest","key":[],"groups":1259,"count":1259,"sums":[],"across":[{"count":1259,"sums":[]}]}],"total":{"kind":"total","key":[],"count":1260,"sums":[],"across":[{"count":1260,"sums":[]}]}}]}`
	if code != 200 || got != want {
		t.Errorf("%d %s\nwant %s", code, got, want)
	}
	for _, c := range []struct {
		body string
		code int
		want string
	}{
		{`{"summaries":[]}`, 400, `{"detail":{"reason":"SHAPE"},"error":"INVALID_REQUEST"}`},
		{`{"summaries":[{"rows":[{"field":"line.service_code"}]},{"rows":[]}]}`, 400, `{"detail":{"reason":"SHAPE","entry":"1.rows"},"error":"INVALID_REQUEST"}`},
		{`{"summaries":[{"rows":[{"field":"line.service_code"}],"average":true}]}`, 400, `{"error":"INVALID_REQUEST"}`},
		{`{"summaries":[{"rows":[{"field":"line.pieces"}]}]}`, 422, `{"detail":{"reason":"NOT_A_DIMENSION","entry":"0.rows.0"},"error":"UNSUPPORTED_COMBINATION"}`},
		{`{"summaries":[{"rows":[{"field":"line.service_code"}],"metrics":["line.no"]}]}`, 422, `{"detail":{"reason":"NOT_SUMMED","entry":"0.metrics.0"},"error":"UNSUPPORTED_COMBINATION"}`},
		{`{"summaries":[{"rows":[{"field":"line.service_code"}],"across":{"field":"line.no"}}]}`, 413, `{"detail":{"reason":"TOO_MANY_ACROSS","entry":"0","limit":60},"error":"BUDGET_EXCEEDED"}`},
	} {
		if code, got := ask(id, c.body); code != c.code || got != c.want {
			t.Errorf("%s: %d %s", c.body, code, got)
		}
	}
	if code, got := ask(r.NewID(), `{"summaries":[{"rows":[{"field":"line.service_code"}]}]}`); code != 404 {
		t.Errorf("no such snapshot: %d %s", code, got)
	}
}
