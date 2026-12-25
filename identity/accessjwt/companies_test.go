package accessjwt_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"idp.local/reporting/identity/accessjwt"
	r "idp.local/reporting/reporting"
)

// Companies (S31-A) is whose rows an identity may be shown of a product the platform reads itself: only what every binding that gives it the
// product allows, nothing when one of them says nothing, and what a reload says from then on.
func TestCompaniesAreWhatEveryBindingAllows(t *testing.T) {
	c := config(t, key(t))
	id := r.Identity{Tenant: "platform-a", Issuer: c.Issuer, Subject: "s"}
	bind := func(client string, companies map[string][]string, products ...string) accessjwt.Binding {
		return accessjwt.Binding{Subject: "s", ClientID: client, Tenant: "platform-a", Integrations: products, Companies: companies}
	}
	v, e := accessjwt.New(c)
	if e != nil {
		t.Fatal(e)
	}
	for name, x := range map[string]struct {
		bindings []accessjwt.Binding
		want     []string
	}{
		"one binding, sorted":           {[]accessjwt.Binding{bind("a", map[string][]string{"wms": {"1100", "1000"}}, "wms")}, []string{"1000", "1100"}},
		"everything":                    {[]accessjwt.Binding{bind("a", map[string][]string{"wms": {"*"}}, "wms")}, []string{"*"}},
		"what two bindings share":       {[]accessjwt.Binding{bind("a", map[string][]string{"wms": {"1000", "1100"}}, "wms"), bind("b", map[string][]string{"wms": {"1100", "1200"}}, "wms")}, []string{"1100"}},
		"everything and a list":         {[]accessjwt.Binding{bind("a", map[string][]string{"wms": {"*"}}, "wms"), bind("b", map[string][]string{"wms": {"1000"}}, "wms")}, []string{"1000"}},
		"two bindings that share none":  {[]accessjwt.Binding{bind("a", map[string][]string{"wms": {"1000"}}, "wms"), bind("b", map[string][]string{"wms": {"1100"}}, "wms")}, nil},
		"one of two says nothing":       {[]accessjwt.Binding{bind("a", map[string][]string{"wms": {"*"}}, "wms"), bind("b", nil, "wms")}, nil},
		"a binding of another product":  {[]accessjwt.Binding{bind("a", map[string][]string{"wms": {"1000"}}, "wms"), bind("b", nil, "erp")}, []string{"1000"}},
		"no binding of the product":     {[]accessjwt.Binding{bind("a", map[string][]string{"erp": {"1000"}}, "erp")}, nil},
		"the binding says no companies": {[]accessjwt.Binding{bind("a", nil, "wms")}, nil},
	} {
		c.Bindings = x.bindings
		if e := v.Replace(c); e != nil {
			t.Fatalf("%s: %v", name, e)
		}
		if got, ok := v.Companies(id, "wms"); !slices.Equal(got, x.want) || ok != (x.want != nil) {
			t.Errorf("%s: %v %t, want %v", name, got, ok, x.want)
		}
	}
	c.Bindings = []accessjwt.Binding{bind("a", map[string][]string{"wms": {"1000"}}, "wms")}
	if e = v.Replace(c); e != nil {
		t.Fatal(e)
	}
	for _, other := range []r.Identity{{Tenant: "platform-b", Issuer: c.Issuer, Subject: "s"}, {Tenant: "platform-a", Issuer: "https://other.example", Subject: "s"}, {Tenant: "platform-a", Issuer: c.Issuer, Subject: "z"}, {}} {
		if got, ok := v.Companies(other, "wms"); ok {
			t.Errorf("%+v reads %v", other, got)
		}
	}
	// What is handed out is the caller's own, and so is what was handed in.
	got, _ := v.Companies(id, "wms")
	got[0] = "9999"
	c.Bindings[0].Companies["wms"][0] = "8888"
	if again, _ := v.Companies(id, "wms"); !slices.Equal(again, []string{"1000"}) {
		t.Errorf("the configuration was changed from outside: %v", again)
	}
	many := make([]string, accessjwt.MaxCompanies+1)
	for i := range many {
		many[i] = fmt.Sprint(i)
	}
	for name, bad := range map[string]map[string][]string{
		"no company":             {"wms": {}},
		"an empty id":            {"wms": {""}},
		"an id with a line":      {"wms": {"a\nb"}},
		"an id twice":            {"wms": {"1000", "1000"}},
		"everything and one":     {"wms": {"*", "1000"}},
		"too many":               {"wms": many},
		"a product not of these": {"erp": {"1000"}},
	} {
		c.Bindings = []accessjwt.Binding{bind("a", bad, "wms")}
		if e := v.Replace(c); !errors.Is(e, accessjwt.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, e)
		}
		if got, _ := v.Companies(id, "wms"); !slices.Equal(got, []string{"1000"}) {
			t.Errorf("%s changed what is in force: %v", name, got)
		}
	}
	c.Bindings = []accessjwt.Binding{bind("a", map[string][]string{"wms": many[:accessjwt.MaxCompanies]}, "wms")}
	if e = v.Replace(c); e != nil {
		t.Error("the most companies:", e)
	}
}
