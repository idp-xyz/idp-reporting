package main

import (
	"bytes"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"idp.local/reporting/adapters/httpsource/sourcetest"
)

// A product that verifies the tokens of its own authorization server is checked as the connection would reach it (ADR 0029, S27-A).
func TestAProductThatTakesTokensIsChecked(t *testing.T) {
	const client, secret = "reporting-Zq7-client", "CLIENT-SECRET-Zq7-never-shown"
	tokens := &sourcetest.Tokens{ClientID: client, ClientSecret: secret, Scope: "reporting.read", Audience: "product-api"}
	endpoint := httptest.NewTLSServer(tokens)
	defer endpoint.Close()
	srv := source(t, granted(), sourcetest.Options{Accept: tokens.Valid})
	ca := filepath.Join(t.TempDir(), "tokens.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: endpoint.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	fixed := files(t, srv)
	i := slices.Index(fixed, "-auth-env")
	args := append(slices.Delete(slices.Clone(fixed), i, i+2), "-token-url", endpoint.URL, "-client-id", client, "-client-secret-env", "CHECK_SECRET", "-token-scope", "reporting.read", "-token-audience", "product-api", "-token-ca-file", ca)
	run := func(args []string, value string) (int, string, string) {
		t.Helper()
		var out, errs bytes.Buffer
		code := run(args, func(n string) string {
			return map[string]string{"CHECK_SECRET": value, "CHECK_AUTH": token}[n]
		}, &out, &errs)
		for _, bad := range []string{client, secret, "ACCESS-", "127.0.0.1", "wrong-Zq7", token} {
			if strings.Contains(out.String()+errs.String(), bad) {
				t.Fatalf("the output shows %q:\n%s%s", bad, out.String(), errs.String())
			}
		}
		return code, out.String(), errs.String()
	}
	code, out, _ := run(append(slices.Clone(args), "-issue", "-companies", "-cancellation"), secret)
	if code != 0 || !strings.Contains(out, "PASS A1 a request without the service credential is refused with 401\n") || !strings.HasSuffix(out, everyRulePassed) {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if tokens.Asked() != 1 {
		t.Fatalf("the check asked for %d tokens", tokens.Asked())
	}
	// A product that serves whoever asks fails A1, though the platform has a token.
	open := slices.Clone(args)
	open[slices.Index(open, "-base-url")+1] = source(t, granted(), sourcetest.Options{}).URL
	open[slices.Index(open, "-ca-file")+1] = files(t, source(t, granted(), sourcetest.Options{}))[5]
	if code, out, _ = run(open, secret); code != 1 || !strings.Contains(out, "FAIL A1 ") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	// A client the authorization server refuses: the first rule that needs the source says that no token came, and how.
	if code, out, _ = run(args, "wrong-Zq7"); code != 1 || !strings.Contains(out, "FAIL C1 ") || !strings.Contains(out, "the token endpoint answered status 401") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	// A connection has one bearer, and a client needs its secret.
	if code, _, errs := run(append(slices.Clone(args), "-auth-env", "CHECK_AUTH"), secret); code != 2 || !strings.Contains(errs, "auth_env, token_url must not both be given") {
		t.Fatalf("exit %d %s", code, errs)
	}
	if code, _, errs := run(args, ""); code != 2 || !strings.Contains(errs, "client_secret_env names an environment variable that is not set") {
		t.Fatalf("exit %d %s", code, errs)
	}
}
