package direct

import (
	"math/big"
	"strings"
	"time"
)

// Raw is a text that a program or a person wrote for a value of the family, in the raw form that fit and Select read; false when it is no such
// value. It is for sources that are not databases, whose catalogue does not vouch for their values: a date that is none would otherwise not
// be missed, because no day has it. Nothing is guessed: 24.12.2026, 1,234.50 and "yes" are no values.
func Raw(f Family, text string) (string, bool) {
	switch f {
	case FamilyString:
		return text, true
	case FamilyInteger:
		return number(text, 0) // one text for one number: a company 1000 is also the 1000.0 of a program that counts in floats
	case FamilyDecimal:
		return text, plainNumber(text)
	case FamilyDate:
		_, e := time.Parse(time.DateOnly, text)
		return text, e == nil
	case FamilyTime:
		at, e := time.Parse("2006-01-02T15:04:05", strings.Replace(text, " ", "T", 1))
		return at.Format("2006-01-02T15:04:05.999999999"), e == nil
	case FamilyInstant:
		at, e := time.Parse(time.RFC3339, strings.Replace(text, " ", "T", 1))
		return at.UTC().Format("2006-01-02T15:04:05.999999999") + "Z", e == nil
	case FamilyBoolean:
		return text, text == "true" || text == "false"
	}
	return "", false
}

func plainNumber(s string) bool {
	whole, fraction, pointed := strings.Cut(strings.TrimPrefix(s, "-"), ".")
	return digits(whole) && (!pointed || digits(fraction))
}

// maxExponent bounds the zeros a number written with an exponent is given.
const maxExponent = 64

// JSONNumber is the exact plain text of a number as JSON writes it: 1.5e3 is 1500. False for an exponent no figure of a report has.
func JSONNumber(s string) (string, bool) {
	i := strings.IndexAny(s, "eE")
	if i < 0 {
		return s, plainNumber(s)
	}
	mantissa, exponent := s[:i], strings.TrimPrefix(s[i+1:], "+")
	n, ok := new(big.Int).SetString(exponent, 10)
	if !ok || !n.IsInt64() || n.Int64() > maxExponent || n.Int64() < -maxExponent || !plainNumber(mantissa) {
		return "", false
	}
	sign := ""
	if strings.HasPrefix(mantissa, "-") {
		sign, mantissa = "-", mantissa[1:]
	}
	before, after, _ := strings.Cut(mantissa, ".")
	at := len(before) + int(n.Int64()) // where the point stands among the digits
	all := before + after
	if at <= 0 {
		all, at = strings.Repeat("0", 1-at)+all, 1
	}
	if at > len(all) {
		all += strings.Repeat("0", at-len(all))
	}
	before, after = strings.TrimLeft(all[:at], "0"), all[at:]
	if before == "" {
		before = "0"
	}
	if after != "" {
		before += "." + after
	}
	return sign + before, true
}
