package web

import (
	"testing"
	"time"
)

func TestHumanTimeAroundMonthAndYearEnds(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, warsaw)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct{ now, when, want string }{
		{"2026-12-31 10:00", "2027-01-04 08:00", "4 stycznia 2027, 08:00"}, // the next working day is in the new year
		{"2026-12-31 10:00", "2027-01-01 08:00", "jutro, 08:00"},
		{"2027-01-01 10:00", "2026-12-31 18:40", "wczoraj, 18:40"},
		{"2027-03-01 10:00", "2027-02-28 18:40", "wczoraj, 18:40"},
		{"2026-12-31 10:00", "2026-12-31 18:40", "dziś, 18:40"},
		{"2026-12-31 10:00", "2026-12-15 18:40", "15 grudnia, 18:40"},
		{"2027-02-01 10:00", "2026-12-15 18:40", "15 grudnia 2026"},
	} {
		if got := humanTimeAt(at(c.when), at(c.now)); got != c.want {
			t.Errorf("humanTimeAt(%s, now %s) = %q, want %q", c.when, c.now, got, c.want)
		}
	}
}
