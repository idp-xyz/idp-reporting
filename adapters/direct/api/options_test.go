package api_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"idp.local/reporting/adapters/direct"
)

// What an operator can get wrong is refused at the start, by the field's name and never with a value: a request that asks for less than it
// seems to would show a report without rows that nobody misses.
func TestTheOptionsOfAnAPI(t *testing.T) {
	const base = `{"engine":"api","base_url":"https://erp.example.com/api/","auth":"bearer","auth_env":"ERP_KEY","requests":{"moves":{"path":"moves?size=5000","rows":"data.items","whole":{"count":"data.total"},
	  "columns":[{"name":"site","type":"string"},{"name":"day","type":"date"},{"name":"at","type":"instant"},{"name":"n","path":"qty.value","type":"integer","nullable":true}],
	  "as_of":{"column":"day","date":"bizDate","match":"on"},"companies":{"column":"site","parameter":"sites","join":","}},
	 "sites":{"path":"sites","whole":{"always":true},"columns":[{"name":"code","type":"string"},{"name":"title","type":"string","nullable":true},{"name":"area","type":"decimal"}]}}}`
	open := func(text string) error {
		a, e := direct.Factory(engines)(json.RawMessage(text), func(name string) string {
			return map[string]string{"ERP_KEY": testKey, "TWO_LINES": "a\nb"}[name]
		})
		if e == nil {
			a.(*direct.Source).Close()
		}
		return e
	}
	// change sets a place of the document, names joined by dots; null takes it away.
	change := func(edits ...string) string {
		var doc map[string]any
		if e := json.Unmarshal([]byte(base), &doc); e != nil {
			t.Fatal(e)
		}
		for i := 0; i < len(edits); i += 2 {
			at, names := doc, strings.Split(edits[i], "/")
			for _, n := range names[:len(names)-1] {
				at = at[n].(map[string]any)
			}
			var v any
			if e := json.Unmarshal([]byte(edits[i+1]), &v); e != nil {
				t.Fatal(edits[i+1], e)
			}
			if v == nil {
				delete(at, names[len(names)-1])
			} else {
				at[names[len(names)-1]] = v
			}
		}
		b, _ := json.Marshal(doc)
		return string(b)
	}
	const m = "requests/moves/"
	post := []string{m + "method", `"POST"`, m + "body", `{"kinds":["in"],"n":1}`}
	for name, text := range map[string]string{
		"as it is":                  base,
		"the least":                 change("requests/moves", `null`),
		"a body":                    change(post...),
		"names":                     change("companies", `{"relation":{"query":"sites"},"id":"code","name":"title"}`),
		"a test on this machine":    change("base_url", `"http://127.0.0.1:8080/"`, "loopback_plaintext", `true`),
		"a key in a header":         change("auth", `"header"`, "auth_header", `"X-Api-Key"`),
		"no key":                    change("auth", `"none"`, "auth_env", `null`),
		"a list":                    change(m+"rows", `null`, m+"whole", `{"always":true}`),
		"instants":                  change(m+"as_of", `{"column":"at","from":"from","to":"to"}`),
		"a parameter in the path":   change(m+"path", `"a/b?x=1&y=2"`),
		"a parameter with brackets": change(m+"companies/parameter", `"site[]"`),
	} {
		if e := open(text); e != nil {
			t.Errorf("%s: %v", name, e)
		}
	}
	ca := t.TempDir() + "/ca.pem"
	if e := os.WriteFile(ca, []byte("no certificate"), 0o600); e != nil {
		t.Fatal(e)
	}
	for name, c := range map[string]struct{ text, says string }{
		"a database's options":            {change("host", `"db"`), "host, port, database, user, schemas, queries are of a database"},
		"a database with an api's":        {change("engine", `"api"`, "schemas", `["wms"]`), "schemas, queries are of a database"},
		"no address":                      {change("base_url", `null`), "base_url"},
		"no TLS":                          {change("base_url", `"http://erp.example.com/"`), "base_url must be an https URL"},
		"no slash":                        {change("base_url", `"https://erp.example.com/api"`), "base_url"},
		"a password in the address":       {change("base_url", `"https://u:SECRET@erp.example.com/"`), "base_url"},
		"a query in the address":          {change("base_url", `"https://erp.example.com/?key=SECRET"`), "base_url"},
		"another scheme":                  {change("base_url", `"file:///etc/"`), "base_url"},
		"plaintext to elsewhere":          {change("base_url", `"http://10.0.0.7/"`, "loopback_plaintext", `true`), "loopback_plaintext"},
		"plaintext to a name":             {change("base_url", `"http://localhost/"`, "loopback_plaintext", `true`), "loopback_plaintext"},
		"plaintext that is not":           {change("loopback_plaintext", `true`), "loopback_plaintext"},
		"a CA that is none":               {change("ca_file", `"`+ca+`"`), "ca_file must hold"},
		"no way for the key":              {change("auth", `null`), "auth must be"},
		"another way":                     {change("auth", `"SECRET"`), "auth must be"},
		"no key in the environment":       {change("auth_env", `"OTHER"`), "auth_env names an environment variable that is not set"},
		"a key of two lines":              {change("auth_env", `"TWO_LINES"`), "auth_env names an environment variable whose value no header"},
		"a key nobody asked for":          {change("auth", `"none"`), "auth_env has no meaning"},
		"a header without a name":         {change("auth", `"header"`), "auth_header"},
		"a header for nothing":            {change("auth_header", `"X-Api-Key"`), "auth_header"},
		"a header that is not one":        {change("auth", `"header"`, "auth_header", `"X Key"`), "auth_header"},
		"a header that is HTTP's":         {change("auth", `"header"`, "auth_header", `"content-length"`), "auth_header"},
		"no request":                      {change("requests", `null`), "requests must be 1..100"},
		"a name that is none":             {change("requests/a b", `{}`), "requests must be named"},
		"a word misspelt":                 {change(m+"asof", `{"column":"day"}`), "requests: moves must be one object of the documented fields"},
		"a word misspelt further in":      {change(m+"companies/joined", `","`), "requests: moves must be one object of the documented fields"},
		"another method":                  {change(m+"method", `"DELETE"`), "moves: method"},
		"an address for a path":           {change(m+"path", `"https://elsewhere.example.com/"`), "moves: path"},
		"another host":                    {change(m+"path", `"//elsewhere.example.com/x"`), "moves: path"},
		"a path from the root":            {change(m+"path", `"/admin"`), "moves: path"},
		"a path upwards":                  {change(m+"path", `"../admin"`), "moves: path"},
		"a path upwards, hidden":          {change(m+"path", `"x/%2e%2e/%2e%2e/admin"`), "moves: path"},
		"a body for GET":                  {change(m+"body", `{}`), "moves: body is only for POST"},
		"a body that is a list":           {change(m+"method", `"POST"`, m+"body", `[1]`), "requests: moves must be one object"},
		"a body that is long":             {change(m+"method", `"POST"`, m+"body", `{"x":"`+strings.Repeat("x", 16<<10)+`"}`), "moves: body must be"},
		"nothing in a body":               {strings.Replace(change(m+"method", `"POST"`, m+"body", `{"x":"NOTHING"}`), `"NOTHING"`, `null`, 1), "options must be one object"},
		"nothing for a parameter":         {strings.Replace(change(m+"companies", `"NOTHING"`), `"NOTHING"`, `null`, 1), "options must be one object"},
		"nothing for a request":           {strings.Replace(change("requests/moves", `"NOTHING"`), `"NOTHING"`, `null`, 1), "options must be one object"},
		"rows nowhere":                    {change(m+"rows", `"data..items"`), "moves: rows"},
		"not said whether it is whole":    {change(m+"whole", `null`), "moves: whole must be one of"},
		"said twice":                      {change(m+"whole/always", `true`), "moves: whole must be one of"},
		"a list that counts":              {change(m+"rows", `null`), "moves: whole can only be always"},
		"no columns":                      {change(m+"columns", `[]`), "moves: columns"},
		"a column twice":                  {change(m+"columns", `[{"name":"a","type":"string"},{"name":"a","type":"date"}]`), "moves: columns must each have a name"},
		"a type it does not know":         {change(m+"columns", `[{"name":"a","type":"float"}]`), "moves: columns must be of the types"},
		"a date column that is not there": {change(m+"as_of/column", `"shipped"`), "moves: as_of must name"},
		"a date that is a text":           {change(m+"as_of/column", `"site"`), "moves: as_of must name"},
		"a date without a parameter":      {change(m+"as_of/date", `null`), "moves: as_of must have"},
		"a date without its meaning":      {change(m+"as_of/match", `null`), "moves: as_of must have"},
		"an instant by a day":             {change(m+"as_of/column", `"at"`), "moves: as_of must have, for a column of times"},
		"an instant without parameters":   {change(m+"as_of", `{"column":"at"}`), "moves: as_of must have, for a column of times"},
		"a parameter the path has":        {change(m+"as_of/date", `"size"`), "moves: as_of"},
		"a parameter the body has":        {change(append(post, m+"companies/parameter", `"kinds"`)...), "moves: companies"},
		"a parameter for two":             {change(m+"companies/parameter", `"bizDate"`), "moves: companies"},
		"a company that is an amount":     {change("requests/sites/companies", `{"column":"area","parameter":"a"}`), "sites: companies must name"},
		"a long join":                     {change(m+"companies/join", `", or "`), "moves: companies"},
		"names by a day":                  {change("companies", `{"relation":{"query":"moves"},"id":"site","name":"site"}`), "companies must be over a request"},
		"names that are not there":        {change("companies", `{"relation":{"query":"sites"},"id":"code","name":"label"}`), "companies must be over a request"},
		"names of amounts":                {change("companies", `{"relation":{"query":"sites"},"id":"area","name":"title"}`), "companies must be over a request"},
		"names of another request":        {change("companies", `{"relation":{"query":"others"},"id":"code","name":"title"}`), "companies.relation"},
		"a time that is too long":         {change("statement_timeout", `3600`), "statement_timeout"},
		"a database's engine":             {`{"engine":"mysql"}`, "engine must be one of: api"},
	} {
		e := open(c.text)
		if e == nil || !strings.Contains(e.Error(), c.says) {
			t.Errorf("%s: %v, want %q", name, e, c.says)
			continue
		}
		for _, secret := range []string{testKey, "SECRET", "elsewhere", "example.com", "10.0.0.7"} {
			if strings.Contains(e.Error(), secret) {
				t.Errorf("%s: the refusal says %q", name, secret)
			}
		}
	}
}
