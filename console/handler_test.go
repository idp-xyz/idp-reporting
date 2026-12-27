package console_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"idp.local/reporting/console"
)

const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'"

func TestConsoleServesOnlyBundledAssetsAndPreservesAPI(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte("private-api"))
	})
	h, err := console.Handler(api)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path    string
		status  int
		content string
	}{
		{"/", 303, ""}, {"/console/", 200, "IDP Reporting"}, {"/console/app.js", 200, "/api/reporting/v1"}, {"/console/styles.css", 200, "--ink"}, {"/console/dashboard.js", 200, "createReportingDashboard"}, {"/console/documents.js", 200, "createReportingDocuments"}, {"/console/canvas.js", 200, "createReportingCanvas"}, {"/console/versions.js", 200, "createReportingVersions"}, {"/console/studio.js", 200, "createReportingStudio"}, {"/console/fill-model.js", 200, "reportingFillModel"}, {"/console/fill-fields.js", 200, "createReportingFillFields"}, {"/console/fills.js", 200, "createReportingFills"}, {"/console/studio.css", 200, "#page-documents"}, {"/console/library.js", 200, "createReportingLibrary"}, {"/console/issue-batch.js", 200, "createReportingIssueBatch"}, {"/console/issue.js", 200, "createReportingIssuePage"}, {"/console/library.css", 200, "#page-library"}, {"/console/board.js", 200, "createReportingBoardStudio"}, {"/console/companies.js", 200, "createReportingCompanyPicker"}, {"/console/present.js", 200, "reportingPresent"}, {"/console/filters.js", 200, "createReportingFilters"}, {"/console/summaries.js", 200, "reportingSummaries"}, {"/console/prints.js", 200, "createReportingPrints"}, {"/console/reports.js", 200, "createReportingReports"}, {"/console/report-editor.js", 200, "createReportingReportEditor"}, {"/console/files.js", 200, "createReportingFiles"}, {"/console/datasets.js", 200, "createReportingDatasets"}, {"/console/label-editor.js", 200, "createReportingLabelEditor"}, {"/console/label-print.js", 200, "createReportingLabelPrint"}, {"/console/labels.js", 200, "createReportingLabels"},
		{"/console/embed.js", 200, "createReportingEmbed"}, {"/console/en.js", 200, "reportingEnglish"}, {"/console/lang.js", 200, "reportingLanguage"}, {"/console/embed.css", 200, "data-theme"},
		// The embed page is served only through the origin-checked /embed/ routes, never as a console asset.
		{"/console/embed.html", 404, ""}, {"/console/private.json", 404, ""}, {"/console/assets/", 404, ""}, {"/api/reporting/v1/session", 401, "private-api"},
		// The user manual (S07-D): the page as the directory, its stylesheet, screenshots and test data by name; no listing, no other file.
		{"/console/manual/", 200, "用户手册"}, {"/console/manual/manual.css", 200, ".toc"}, {"/console/manual/img/01-signin.png", 200, "PNG"}, {"/console/manual/testdata/catalog.json", 200, "dataset"},
		{"/console/manual/index.html", 404, ""}, {"/console/manual/img/", 404, ""}, {"/console/manual/testdata/", 404, ""}, {"/console/manual/manual.go", 404, ""}, {"/console/manual/img/x.svg", 404, ""}, {"/console/manual", 404, ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.content) {
				t.Fatalf("path=%s status=%d", tc.path, w.Code)
			}
			if tc.status == 200 && (w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || w.Header().Get("X-Content-Type-Options") != "nosniff") {
				t.Fatal("missing static protection")
			}
			// Every served file, the canvas script included, carries exactly the same headers: the policy
			// allows scripts and styles from the console's own origin only, so no inline style or script.
			if tc.status == 200 {
				for name, want := range map[string]string{"Content-Security-Policy": contentSecurityPolicy, "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer"} {
					if got := w.Header().Get(name); got != want {
						t.Fatalf("%s = %q", name, got)
					}
				}
			}
		})
	}
	if _, err := console.Handler(nil); err == nil {
		t.Fatal("nil API accepted")
	}
}
