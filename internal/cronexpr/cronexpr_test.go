package cronexpr

import (
	"strings"
	"testing"
	"time"
)

func TestParseAndExplain(t *testing.T) {
	cases := []struct {
		expr    string
		wantSub string
		isLogon bool
	}{
		{"*/15 * * * *", "Every 15 minutes", false},
		{"*/15 9-18 * * 1-5", "Every 15 minutes between 09:00 and 18:59, Monday through Friday", false},
		{"0 21 * * *", "At 21:00 daily", false},
		{"30 8 * * 1-5", "At 08:30, Monday through Friday", false},
		{"0 0 1 * *", "At 00:00, on day 1 of the month", false},
		{"0,30 9-17 * * MON-FRI", "At minutes 0 and 30 past the hour, between 09:00 and 17:59, Monday through Friday", false},
		{"0 0 1 JAN,JUL *", "January and July", false},
		{"0 6 * * 7", "Sunday", false},
		{"0 6 * * 0", "Sunday", false},
		{"@hourly", "Every hour on the hour", false},
		{"@daily", "At 00:00 daily", false},
		{"@midnight", "At 00:00 daily", false},
		{"@weekly", "Sunday", false},
		{"@monthly", "day 1 of the month", false},
		{"@yearly", "January", false},
		{"@annually", "January", false},
		{"@reboot", "At user logon", true},
		{"@logon", "At user logon", true},
	}

	for _, tc := range cases {
		e, err := Parse(tc.expr)
		if err != nil {
			t.Fatalf("Parse(%q) unexpected error: %v", tc.expr, err)
		}
		if e.IsLogon != tc.isLogon {
			t.Errorf("Parse(%q).IsLogon = %v, want %v", tc.expr, e.IsLogon, tc.isLogon)
		}
		got := e.Explain()
		if !strings.Contains(got, tc.wantSub) {
			t.Errorf("Explain(%q) = %q, want substring %q", tc.expr, got, tc.wantSub)
		}
	}
}

func TestParseErrors(t *testing.T) {
	invalid := []string{
		"",
		"   ",
		"* * * *",
		"* * * * * *",
		"60 * * * *",
		"* 24 * * *",
		"* * 0 * *",
		"* * 32 * *",
		"* * * 0 *",
		"* * * 13 *",
		"* * * * 8",
		"*/0 * * * *",
		"10-5 * * * *",
		"*/100 * * * *",
		"0 0 1 FOO *",
		"0 0 * * BAR",
		"@unknown",
		"1,,2 * * * *",
		"1/2/3 * * * *",
	}

	for _, expr := range invalid {
		if _, err := Parse(expr); err == nil {
			t.Errorf("Parse(%q) expected error, got nil", expr)
		}
	}
}

func TestNextEvery15Min(t *testing.T) {
	e, err := Parse("*/15 * * * *")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 12, 29, 10, 7, 30, 0, time.UTC)
	got := e.Next(from, 4)
	want := []time.Time{
		time.Date(2026, 12, 29, 10, 15, 0, 0, time.UTC),
		time.Date(2026, 12, 29, 10, 30, 0, 0, time.UTC),
		time.Date(2026, 12, 29, 10, 45, 0, 0, time.UTC),
		time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC),
	}
	assertTimesEqual(t, got, want)
}

func TestNextLeapYear(t *testing.T) {
	e, err := Parse("0 0 29 2 *")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	got := e.Next(from, 2)
	want := []time.Time{
		time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC),
		time.Date(2032, 2, 29, 0, 0, 0, 0, time.UTC),
	}
	assertTimesEqual(t, got, want)
}

func TestNextYearRollover(t *testing.T) {
	e, err := Parse("0 0 1 1 *")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 12, 31, 23, 59, 0, 0, time.UTC)
	got := e.Next(from, 2)
	want := []time.Time{
		time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	assertTimesEqual(t, got, want)
}

func TestNextWeekdaysAndSunday7(t *testing.T) {
	e, err := Parse("30 8 * * 1-5")
	if err != nil {
		t.Fatal(err)
	}
	// Friday 2026-12-25 09:00 -> next weekday is Monday 2026-12-28.
	from := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	got := e.Next(from, 2)
	want := []time.Time{
		time.Date(2026, 12, 28, 8, 30, 0, 0, time.UTC),
		time.Date(2026, 12, 29, 8, 30, 0, 0, time.UTC),
	}
	assertTimesEqual(t, got, want)

	sun, err := Parse("0 9 * * 7")
	if err != nil {
		t.Fatal(err)
	}
	sunGot := sun.Next(from, 1)
	sunWant := []time.Time{time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)}
	assertTimesEqual(t, sunGot, sunWant)
}

func TestNextDOMOrDOWSemantics(t *testing.T) {
	// 15th of month OR every Monday.
	e, err := Parse("0 12 15 * 1")
	if err != nil {
		t.Fatal(err)
	}
	// 2026-12-13 is Sunday. 2026-12-14 is Monday. 2026-12-15 is Tuesday (15th).
	from := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	got := e.Next(from, 2)
	want := []time.Time{
		time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
	}
	assertTimesEqual(t, got, want)
}

func TestNextImpossibleDateStops(t *testing.T) {
	e, err := Parse("0 0 31 2 *")
	if err != nil {
		t.Fatal(err)
	}
	got := e.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 3)
	if len(got) != 0 {
		t.Fatalf("expected 0 matches for Feb 31, got %v", got)
	}
}

func TestNextLogonReturnsEmpty(t *testing.T) {
	e, err := Parse("@logon")
	if err != nil {
		t.Fatal(err)
	}
	got := e.Next(time.Now(), 5)
	if len(got) != 0 {
		t.Fatalf("expected empty Next() for @logon, got %v", got)
	}
}

func assertTimesEqual(t *testing.T, got, want []time.Time) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d times (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Errorf("index %d: got %v, want %v", i, got[i], want[i])
		}
	}
}
