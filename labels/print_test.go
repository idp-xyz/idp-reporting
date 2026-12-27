package labels_test

import (
	"errors"
	"strings"
	"testing"

	"idp.local/reporting/labels"
	r "idp.local/reporting/reporting"
)

// The values of a print are refused by the field: what is missing, what the field does not take, and what nobody declared.
func TestTheValuesOfAPrint(t *testing.T) {
	l := labels.Template{Fields: []labels.Field{
		{Name: "sku", Type: "text", Required: true, MaxLength: 5},
		{Name: "qty", Type: "integer", Required: true},
		{Name: "expiry", Type: "date"},
	}}
	with := func(more map[string]string) map[string]string {
		v := map[string]string{"sku": "A-1", "qty": "12"}
		for name, value := range more {
			v[name] = value
		}
		return v
	}
	for name, values := range map[string]map[string]string{"the required ones": with(nil), "an optional one": with(map[string]string{"expiry": "2028-02-29"}), "an optional one that is empty": with(map[string]string{"expiry": ""})} {
		if e := l.CheckValues(values); e != nil {
			t.Errorf("%s: %v", name, e)
		}
	}
	for name, c := range map[string]struct {
		values        map[string]string
		reason, field string
	}{
		"nothing at all":          {nil, "VALUE", "sku"},
		"one is missing":          {map[string]string{"sku": "A-1"}, "VALUE", "qty"},
		"a required one empty":    {with(map[string]string{"sku": " "}), "VALUE", "sku"},
		"too long":                {with(map[string]string{"sku": "A-1234"}), "VALUE", "sku"},
		"a line in it":            {with(map[string]string{"sku": "A\n1"}), "VALUE", "sku"},
		"a number with a point":   {with(map[string]string{"qty": "12.0"}), "VALUE", "qty"},
		"a day that is not":       {with(map[string]string{"expiry": "2027-02-29"}), "VALUE", "expiry"},
		"one that is not a field": {with(map[string]string{"batchno": "7"}), "UNKNOWN_FIELD", "batchno"},
	} {
		d, ok := labels.DetailOf(l.CheckValues(c.values))
		if !ok || d.Reason != c.reason || d.Field != c.field {
			t.Errorf("%s: %+v, want %s %s", name, d, c.reason, c.field)
		}
	}
	// What no field could be called is not repeated to whoever sent it.
	if e := l.CheckValues(with(map[string]string{"<b>secret": "1"})); !errors.Is(e, r.ErrInvalid) || strings.Contains(e.Error(), "secret") {
		t.Error(e)
	}
}

// One person's key names one print of one label. The digest was computed with sha256sum: printf 'ada\n1' | sha256sum.
func TestTheKeyOfAPrint(t *testing.T) {
	const want = "idp-reporting-label-l1-aa1e136ff0aa2c05b651caf6c357011c"
	if got := labels.PrintKey("l1", "ada", "1"); got != want {
		t.Errorf("%s, want %s", got, want)
	}
	seen := map[string]bool{want: true}
	for _, other := range []string{labels.PrintKey("l2", "ada", "1"), labels.PrintKey("l1", "bob", "1"), labels.PrintKey("l1", "ada", "2")} {
		if seen[other] || !strings.HasPrefix(other, "idp-reporting-label-l") {
			t.Errorf("%s is the key of two prints", other)
		}
		seen[other] = true
	}
	if !strings.HasPrefix(want, labels.PrintsOf("l1")) || strings.HasPrefix(want, labels.PrintsOf("l")) {
		t.Error("the prints of a label are not found by its text")
	}
}

func TestThePrinterThatWasNamed(t *testing.T) {
	all := []labels.Printer{{Device: "pc-1", Queue: "Zebra", Site: "s", Language: "zpl"}, {Device: "pc-2", Queue: "Zebra", Site: "s"}}
	if p, e := labels.Choose(all, "pc-1", "Zebra", ""); e != nil || p.Language != "zpl" {
		t.Errorf("%+v %v", p, e)
	}
	if p, e := labels.Choose(all, "pc-2", "Zebra", "tspl"); e != nil || p.Device != "pc-2" {
		t.Errorf("%+v %v", p, e)
	}
	for want, asked := range map[string][3]string{"PRINTER": {"pc-1", "TSC", ""}, "LANGUAGE": {"pc-2", "Zebra", ""}} {
		_, e := labels.Choose(all, asked[0], asked[1], asked[2])
		if d, ok := labels.DetailOf(e); !ok || d.Reason != want || !errors.Is(e, r.ErrUnsupported) {
			t.Errorf("%v: %v, want %s", asked, e, want)
		}
	}
}
