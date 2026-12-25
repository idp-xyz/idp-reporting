package direct_test

import (
	"math/big"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"

	"idp.local/reporting/adapters/direct"
)

// What a program or a person wrote is taken for exactly what it says, or not at all.
func TestRawValuesAreExactOrNone(t *testing.T) {
	for _, c := range []struct {
		family     direct.Family
		text, want string // "" is none
	}{
		{"string", " a ", " a "}, {"integer", "1000", "1000"}, {"integer", "1000.0", "1000"}, {"integer", "-007", "-7"}, {"integer", "-0", "0"}, {"integer", "9007199254740993", "9007199254740993"},
		{"integer", "1.5", ""}, {"integer", "", ""}, {"integer", "+1", ""}, {"integer", "1e3", ""}, {"integer", " 1", ""}, {"integer", "1,000", ""}, {"integer", "１", ""}, {"integer", "-", ""}, {"integer", "1.", ""}, {"integer", ".5", ""},
		{"decimal", "0.10", "0.10"}, {"decimal", "-12.5", "-12.5"}, {"decimal", "1.234,50", ""}, {"decimal", "NaN", ""}, {"decimal", "0x10", ""}, {"decimal", "--1", ""}, {"decimal", "￥1", ""},
		{"date", "2026-12-24", "2026-12-24"}, {"date", "2026-02-29", ""}, {"date", "24.12.2026", ""}, {"date", "2026-12-24T00:00:00", ""}, {"date", "2026-1-2", ""}, {"date", "0000-00-00", ""}, {"date", "", ""},
		{"time", "2026-12-24T08:00:00", "2026-12-24T08:00:00"}, {"time", "2026-12-24 08:00:00.250", "2026-12-24T08:00:00.25"}, {"time", "2026-12-24T08:00:00Z", ""}, {"time", "2026-12-24T24:00:00", ""}, {"time", "2026-12-24", ""},
		{"instant", "2026-12-24T08:00:00+08:00", "2026-12-24T00:00:00Z"}, {"instant", "2026-12-24 00:00:00.5Z", "2026-12-24T00:00:00.5Z"}, {"instant", "2026-12-24T08:00:00", ""}, {"instant", "2026-12-24T08:00:00+0800", ""}, {"instant", "2026-12-24T23:59:60Z", ""},
		{"boolean", "true", "true"}, {"boolean", "false", "false"}, {"boolean", "1", ""}, {"boolean", "是", ""}, {"boolean", "TRUE", ""},
		{"other", "x", ""},
	} {
		if got, ok := direct.Raw(c.family, c.text); ok != (c.want != "") || ok && got != c.want {
			t.Errorf("%s %q: %q %v, want %q", c.family, c.text, got, ok, c.want)
		}
	}
	for text, want := range map[string]string{"0": "0", "-0": "-0", "1.50": "1.50", "1.5e3": "1500", "1.5E+3": "1500", "25e-1": "2.5", "1e-3": "0.001", "-1.25e1": "-12.5", "0e5": "0", "12e64": "12" + strings.Repeat("0", 64), "1e65": "", "1e-65": "", "1e99999999999999999999": "", "1e400": "", "e3": "", "1e": "", "1e1.5": ""} {
		if got, ok := direct.JSONNumber(text); ok != (want != "") || ok && got != want {
			t.Errorf("%s: %q %v, want %q", text, got, ok, want)
		}
	}
	// Against exact arithmetic.
	random := rand.New(rand.NewPCG(1, 2))
	digits := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte('0' + random.IntN(10))
		}
		return string(b)
	}
	for range 20000 {
		text := []string{"", "-"}[random.IntN(2)] + strconv.Itoa(random.IntN(1000))
		if random.IntN(2) == 0 {
			text += "." + digits(1+random.IntN(20))
		}
		text += "e" + []string{"", "+", "-"}[random.IntN(3)] + strconv.Itoa(random.IntN(65))
		plain, ok := direct.JSONNumber(text)
		if !ok || strings.ContainsAny(plain, "eE+") {
			t.Fatalf("%s: %q %v", text, plain, ok)
		}
		want, _ := new(big.Rat).SetString(text)
		if got, ok := new(big.Rat).SetString(plain); !ok || got.Cmp(want) != 0 {
			t.Fatalf("%s is not %s", text, plain)
		}
	}
}
