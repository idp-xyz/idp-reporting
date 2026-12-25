package mysql

import (
	"testing"
	"time"

	"idp.local/reporting/adapters/direct"
)

// TestWalls holds the wall times of a stretch of instants to what they were made for: a wall time is in it exactly when its instant is.
func TestWalls(t *testing.T) {
	for _, name := range []string{"UTC", "Asia/Shanghai", "America/New_York", "Europe/London", "Australia/Lord_Howe", "Pacific/Apia", "America/St_Johns", "Africa/Casablanca"} {
		zone, e := time.LoadLocation(name)
		if e != nil {
			t.Fatal(e)
		}
		in := func(spans []span, w time.Time) bool {
			for _, s := range spans {
				if (s.from == nil || !w.Before(*s.from)) && (s.to == nil || w.Before(*s.to)) {
					return true
				}
			}
			return false
		}
		n := 0
		for _, around := range []string{"1986-05-03", "2011-12-30", "2026-03-08", "2026-03-29", "2026-04-04", "2026-10-03", "2026-10-25", "2026-11-01", "2060-11-07", "2060-12-31", "2061-01-01"} {
			day, _ := time.Parse(time.DateOnly, around)
			for lo := day.Add(-26 * time.Hour); lo.Before(day.Add(50 * time.Hour)); lo = lo.Add(95 * time.Minute) {
				hi := lo.Add(100 * time.Minute)
				both, before, after := walls(zone, &lo, &hi), walls(zone, nil, &hi), walls(zone, &lo, nil)
				if len(both) > 3 {
					t.Fatalf("%s: %d pieces from %s", name, len(both), lo)
				}
				for w := day.Add(-50 * time.Hour); w.Before(day.Add(74 * time.Hour)); w = w.Add(10 * time.Minute) {
					at := direct.OnClock(w, zone)
					n++
					if in(both, w) != (!at.Before(lo) && at.Before(hi)) || in(before, w) != at.Before(hi) || in(after, w) != !at.Before(lo) {
						t.Fatalf("%s: the wall time %s is the instant %s, from %s to %s", name, w.Format(time.DateTime), at.UTC(), lo, hi)
					}
				}
			}
		}
		if n < 100000 {
			t.Fatalf("only %d wall times were compared", n)
		}
		for _, g := range gaps(zone) {
			if a, b := direct.OnClock(g.from, zone), direct.OnClock(g.from.Add(g.by), zone); !a.Equal(b) || g.by <= 0 || g.to.Sub(g.from) != g.by {
				t.Fatalf("%s: the skipped %s is not the instant that %s later is", name, g.from, g.by)
			}
		}
	}
	// Every last day of a leap year by the zones' rules is passed.
	newYork, _ := time.LoadLocation("America/New_York")
	first, last := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	if n := len(walls(newYork, &first, &last)); n > 3 {
		t.Fatalf("all of the calendar is %d pieces", n)
	}
	if n := len(gaps(newYork)); n < 170 || n > 201 {
		t.Fatalf("New York's clocks are set forward %d times in two centuries", n)
	}
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	if n := len(gaps(shanghai)); n < 6 {
		t.Fatalf("Shanghai's clocks were set forward %d times", n)
	}
}

// TestGrants: anything the account may do besides reading is found, whatever its names hold.
func TestGrants(t *testing.T) {
	for line, want := range map[string]string{
		"GRANT USAGE ON *.* TO `u`@`%`":                                         "",
		"GRANT SELECT, SHOW VIEW ON `d`.* TO `u`@`%`":                           "",
		"GRANT SHOW DATABASES ON *.* TO `u`@`%`":                                "",
		"GRANT SELECT (`a`, `b ON c, INSERT`), SHOW VIEW ON `d`.`t` TO `u`@`%`": "",
		"GRANT `r1`@`%`,`r2`@`%` TO `u`@`%`":                                    "",
		"REVOKE INSERT ON `mysql`.* FROM `u`@`%`":                               "",
		"GRANT SELECT ON `d`.`TO ``x`` WITH GRANT OPTION` TO `u`@`%`":           "",
		"GRANT SELECT, INSERT ON `d`.* TO `u`@`%`":                              "INSERT on `d`.*",
		"GRANT SELECT (`a`), INSERT (`a`, `b`) ON `d`.`t` TO `u`@`%`":           "INSERT on `d`.`t`",
		"GRANT ALL PRIVILEGES ON *.* TO `u`@`%`":                                "ALL PRIVILEGES on *.*",
		"GRANT EXECUTE ON PROCEDURE `d`.`p` TO `u`@`%`":                         "EXECUTE on PROCEDURE `d`.`p`",
		"GRANT BACKUP_ADMIN,FLUSH_TABLES ON *.* TO `u`@`%`":                     "BACKUP_ADMIN on *.*",
		"GRANT SELECT ON `d`.* TO `u`@`%` WITH GRANT OPTION":                    "GRANT OPTION on `d`.*",
		"GRANT `r1`@`%` TO `u`@`%` WITH ADMIN OPTION":                           "ADMIN OPTION",
		"GRANT PROXY ON ``@`` TO `u`@`%`":                                       "PROXY on ``@``",
		"something else":                                                        "a grant the platform cannot read",
	} {
		if got := beyondReading(line); got != want {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
	}
}
