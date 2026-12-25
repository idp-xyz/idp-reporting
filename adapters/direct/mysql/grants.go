package mysql

import (
	"strings"
)

// reading is the privileges of an account that only reads. Everything else is refused, what MySQL adds later too: EXECUTE as well, because a
// procedure or a function writes with the rights of who made it.
var reading = map[string]bool{"USAGE": true, "SELECT": true, "SHOW VIEW": true, "SHOW DATABASES": true}

// beyondReading is what a line of SHOW GRANTS gives besides reading, and empty when that is nothing. The names in a line are quoted with
// backticks (the session's sql_mode has no ANSI_QUOTES), so a word outside of them is the server's.
func beyondReading(line string) string {
	words, ok := strings.CutPrefix(line, "GRANT ")
	if !ok {
		if strings.HasPrefix(line, "REVOKE ") {
			return "" // a part taken out of a wider grant, which has a line of its own
		}
		return "a grant the platform cannot read"
	}
	given, rest, on := cutOutside(words, " ON ")
	if !on {
		_, after, ok := cutOutside(words, " TO ")
		switch {
		case !ok:
			return "a grant the platform cannot read"
		case strings.HasSuffix(after, " WITH ADMIN OPTION"):
			return "ADMIN OPTION"
		}
		return "" // roles, which are active and have lines of their own
	}
	object, to, ok := cutOutside(rest, " TO ")
	if !ok {
		return "a grant the platform cannot read"
	}
	for given != "" {
		var one string
		one, given, _ = cutOutside(given, ",")
		one, _, _ = cutOutside(strings.TrimSpace(one), "(")
		if one = strings.TrimSpace(one); !reading[one] {
			return one + " on " + object
		}
	}
	if _, _, with := cutOutside(to, " WITH GRANT OPTION"); with {
		return "GRANT OPTION on " + object
	}
	return ""
}

// cutOutside cuts s at the first sep that stands outside of quoted names and of parentheses.
func cutOutside(s, sep string) (before, after string, found bool) {
	quoted, depth := false, 0
	for i := 0; i < len(s); i++ {
		if !quoted && depth == 0 && strings.HasPrefix(s[i:], sep) {
			return s[:i], s[i+len(sep):], true
		}
		switch {
		case s[i] == '`':
			quoted = !quoted
		case quoted:
		case s[i] == '(':
			depth++
		case s[i] == ')':
			depth--
		}
	}
	return s, "", false
}
