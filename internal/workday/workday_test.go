package workday

import (
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, Warsaw)
	if err != nil {
		panic(err)
	}
	return t
}

func TestNextMorning(t *testing.T) {
	cases := map[string]string{
		"2026-12-18 15:00": "2026-12-21 08:00", // Friday -> Monday
		"2026-12-21 06:00": "2026-12-22 08:00", // early Monday -> Tuesday, never the same day
		"2026-12-23 20:00": "2026-12-28 08:00", // Wigilia, Christmas and the weekend
		"2026-12-31 10:00": "2027-01-04 08:00", // New Year's Day, then the weekend
		"2027-03-26 12:00": "2027-03-30 08:00", // weekend and Easter Monday (Easter 2027-03-28)
		"2027-05-26 12:00": "2027-05-28 08:00", // Corpus Christi 2027-05-27
		"2027-04-30 09:00": "2027-05-04 08:00", // 1 May (Sat), 3 May (Mon)
	}
	for from, want := range cases {
		if got := NextMorning(at(from), 8); !got.Equal(at(want)) {
			t.Errorf("NextMorning(%s) = %s, want %s", from, got.Format("2006-01-02 15:04 Mon"), want)
		}
	}
}

func TestEaster(t *testing.T) {
	for year, want := range map[int]string{2025: "2025-04-20", 2026: "2026-04-05", 2027: "2027-03-28", 2028: "2028-04-16"} {
		if got := easter(year).Format("2006-01-02"); got != want {
			t.Errorf("easter(%d) = %s, want %s", year, got, want)
		}
	}
}

func TestElapsed(t *testing.T) {
	for _, c := range []struct {
		from, to string
		want     int
	}{
		{"2026-03-06 15:00", "2026-03-06 18:00", 0}, // the same day
		{"2026-03-06 15:00", "2026-03-09 09:00", 1}, // Friday → Monday: one working day
		{"2026-03-06 15:00", "2026-03-07 09:00", 0}, // Saturday does not count
		{"2026-03-02 09:00", "2026-03-06 09:00", 4},
		{"2026-04-01 09:00", "2026-04-08 09:00", 4}, // Easter: Fri 3 April is a working day, Mon 6 April is a holiday
		{"2026-12-23 09:00", "2026-12-28 09:00", 1}, // 24, 25, 26 Dec are holidays (24 since 2025)
		{"2026-05-01 09:00", "2026-05-04 09:00", 1}, // 1 May holiday and weekend before Monday
	} {
		if got := Elapsed(at(c.from), at(c.to)); got != c.want {
			t.Errorf("%s → %s: got %d want %d", c.from, c.to, got, c.want)
		}
	}
	// near midnight UTC the Warsaw date decides
	from := time.Date(2026, 3, 6, 23, 30, 0, 0, time.UTC) // already Saturday 00:30 in Warsaw
	if got := Elapsed(from, time.Date(2026, 3, 9, 8, 0, 0, 0, Warsaw)); got != 1 {
		t.Errorf("zone: %d", got)
	}
	if d := Add(at("2026-03-06 15:00"), 3); d.Format("2006-01-02") != "2026-03-11" {
		t.Errorf("Add: %v", d)
	}
}
