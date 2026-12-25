package reports

import (
	"testing"
	"time"
)

// The first instant of a day is found here without the package's arithmetic: minute by minute over the day before and the day itself, the
// first whose local date is the day. The zones include clocks that skip midnight and clocks that show it twice.
func TestADayBeginsAtItsFirstInstant(t *testing.T) {
	skipped, twice := 0, 0
	for zone, years := range map[string][]int{"America/Sao_Paulo": {2017, 2018}, "America/Havana": {2025, 2026}, "Asia/Beirut": {2025}, "Atlantic/Azores": {2025}, "America/New_York": {2026}, "Asia/Shanghai": {2026}, "UTC": {2026}} {
		loc, e := time.LoadLocation(zone)
		if e != nil {
			t.Fatal(e)
		}
		for _, year := range years {
			for day := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC); day.Year() == year; day = day.AddDate(0, 0, 1) {
				want := time.Time{}
				midnights := 0
				for at := day.Add(-15 * time.Hour); at.Before(day.Add(15 * time.Hour)); at = at.Add(15 * time.Minute) {
					local := at.In(loc)
					if local.Format(time.DateOnly) != day.Format(time.DateOnly) {
						continue
					}
					if want.IsZero() {
						want = at
					}
					if local.Hour() == 0 && local.Minute() == 0 {
						midnights++
					}
				}
				if midnights == 0 {
					skipped++
				} else if midnights > 1 {
					twice++
				}
				if got := startOf(day, loc); !got.Equal(want) {
					t.Fatalf("%s %s begins at %s, want %s", zone, day.Format(time.DateOnly), got.UTC(), want)
				}
			}
		}
	}
	if skipped == 0 || twice == 0 {
		t.Fatalf("the zones have no day without a midnight (%d) or none with two (%d)", skipped, twice)
	}
}
