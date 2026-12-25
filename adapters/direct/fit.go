package direct

import (
	"encoding/json"
	"math/big"
	"strings"
	"time"

	r "idp.local/reporting/reporting"
)

// The raw forms a backend answers, which fit takes and nothing else:
//
//   - integer, decimal: an optional minus sign, digits, and an optional point with digits; no exponent, no plus sign, no grouping;
//   - date: YYYY-MM-DD;
//   - datetime: YYYY-MM-DDTHH:MM:SS, an optional point with digits, and Z: the instant in UTC;
//   - boolean: true or false;
//   - string: the text.
//
// fit makes the raw text the exact text of the column, or says why it cannot (a code). It never rounds: a number that has a digit beyond
// the declared scale, and a time that has a fraction of a second the definition does not cut off, do not fit.
func fit(c Column, raw *string) (r.Cell, string) {
	if raw == nil {
		if c.Nullable {
			return r.NoValue(), ""
		}
		return r.Cell{}, CodeValueMissing
	}
	text, ok := *raw, true
	switch c.Type {
	case "integer":
		text, ok = number(text, 0)
	case "decimal":
		text, ok = number(text, c.Scale)
	case "datetime":
		text, ok = instant(text, c.CutFraction)
	}
	if !ok || r.ValidateSourcePage([][]r.Cell{{r.Text(text)}}, map[string]r.Cell{}, r.Dataset{Columns: []r.Column{{ID: "c", Label: "c", Type: c.Type, Scale: c.Scale}}, Dimensions: []string{"c"}}) != nil {
		return r.Cell{}, CodeValueMisfit
	}
	return r.Text(text), ""
}

// number is the raw number with exactly scale digits after the point, when it has no other digit there.
func number(s string, scale int) (string, bool) {
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	whole, fraction, pointed := strings.Cut(s, ".")
	if !digits(whole) || pointed && !digits(fraction) {
		return "", false
	}
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	for len(fraction) > scale {
		if fraction[len(fraction)-1] != '0' {
			return "", false
		}
		fraction = fraction[:len(fraction)-1]
	}
	fraction += strings.Repeat("0", scale-len(fraction))
	if whole == "0" && strings.Trim(fraction, "0") == "" {
		sign = "" // a zero has one text
	}
	if scale == 0 {
		return sign + whole, true
	}
	return sign + whole + "." + fraction, true
}

func digits(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(c rune) bool { return c < '0' || c > '9' })
}

// instant is the raw instant to the second.
func instant(s string, cut bool) (string, bool) {
	body, zoned := strings.CutSuffix(s, "Z")
	second, fraction, pointed := strings.Cut(body, ".")
	if !zoned || pointed && !digits(fraction) || !cut && strings.Trim(fraction, "0") != "" {
		return "", false
	}
	_, ok := r.ParseInstant(second + "Z")
	return second + "Z", ok
}

// total is the exact sum of a metric over the rows, by the column's own scale; absent when no row has a value, or when the metric's values
// may not be added.
func total(c Column, rows [][]r.Cell, at int) r.Cell {
	if c.untotalled() {
		return r.NoValue()
	}
	sum, any := new(big.Int), !c.Nullable
	for _, row := range rows {
		text, ok := row[at].Value()
		if !ok {
			continue
		}
		n, _ := new(big.Int).SetString(strings.ReplaceAll(text, ".", ""), 10)
		sum.Add(sum, n)
		any = true
	}
	if !any {
		return r.NoValue()
	}
	return r.Text(scaled(sum, c.Scale))
}

// scaled writes an integer count of the scale's units as a decimal text.
func scaled(n *big.Int, scale int) string {
	text := new(big.Int).Abs(n).String()
	if scale > 0 {
		if len(text) <= scale {
			text = strings.Repeat("0", scale-len(text)+1) + text
		}
		text = text[:len(text)-scale] + "." + text[len(text)-scale:]
	}
	if n.Sign() < 0 {
		text = "-" + text
	}
	return text
}

// jsonInner is a text as it stands between the quotes of a JSON string.
func jsonInner(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

// watermark is the moment of the read as the evidence says it.
func watermark(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05Z") }
