// Package workday knows Polish working days: weekends and public holidays are days off.
package workday

import "time"

// Warsaw is the time zone of the communities.
var Warsaw = mustLoad("Europe/Warsaw")

func mustLoad(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return l
}

// easter returns Easter Sunday of a year (anonymous Gregorian algorithm).
func easter(year int) time.Time {
	a := year % 19
	b, c := year/100, year%100
	d, e := b/4, b%4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	month := (h + l - 7*m + 114) / 31
	day := (h+l-7*m+114)%31 + 1
	return time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
}

// IsHoliday reports whether the date is a Polish public holiday (Ustawa o dniach wolnych od pracy).
func IsHoliday(t time.Time) bool {
	y, m, d := t.Date()
	switch {
	case m == time.January && (d == 1 || d == 6),
		m == time.May && (d == 1 || d == 3),
		m == time.August && d == 15,
		m == time.November && (d == 1 || d == 11),
		m == time.December && (d == 25 || d == 26),
		m == time.December && d == 24 && y >= 2025:
		return true
	}
	e := easter(y)
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	for _, offset := range []int{0, 1, 49, 60} { // Easter, Easter Monday, Pentecost, Corpus Christi
		if day.Equal(e.AddDate(0, 0, offset)) {
			return true
		}
	}
	return false
}

// IsWorkday reports whether the date is neither a weekend nor a public holiday.
func IsWorkday(t time.Time) bool {
	wd := t.Weekday()
	return wd != time.Saturday && wd != time.Sunday && !IsHoliday(t)
}

// NextMorning returns hour:00 Warsaw time on the first working day after the day of now.
func NextMorning(now time.Time, hour int) time.Time {
	local := now.In(Warsaw)
	y, m, d := local.Date()
	day := time.Date(y, m, d, hour, 0, 0, 0, Warsaw)
	for {
		day = day.AddDate(0, 0, 1)
		if IsWorkday(day) {
			return day
		}
	}
}

// Elapsed counts the working days (Warsaw dates) after the day of from, up to and including the day of to.
// A message sent on Friday has one working day of silence on Monday, unless Monday is a holiday.
func Elapsed(from, to time.Time) int {
	f, t := from.In(Warsaw), to.In(Warsaw)
	y, m, d := f.Date()
	day := time.Date(y, m, d, 12, 0, 0, 0, Warsaw)
	y, m, d = t.Date()
	end := time.Date(y, m, d, 12, 0, 0, 0, Warsaw)
	n := 0
	for day.Before(end) {
		day = day.AddDate(0, 0, 1)
		if IsWorkday(day) {
			n++
		}
	}
	return n
}

// Add returns the date that is n working days after the day of from (at noon, Warsaw time).
func Add(from time.Time, n int) time.Time {
	f := from.In(Warsaw)
	y, m, d := f.Date()
	day := time.Date(y, m, d, 12, 0, 0, 0, Warsaw)
	for n > 0 {
		day = day.AddDate(0, 0, 1)
		if IsWorkday(day) {
			n--
		}
	}
	return day
}
