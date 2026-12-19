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
