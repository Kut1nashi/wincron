package taskxml

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"

	"github.com/Kut1nashi/wincron/internal/cronexpr"
)

func TestCompileSchedulesRoundTrip(t *testing.T) {
	base := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		schedule string
		raw      bool
		check    func(t *testing.T, parsed Task, res *Result)
	}{
		{
			name:     "on-logon",
			schedule: "@logon",
			check: func(t *testing.T, parsed Task, res *Result) {
				if len(parsed.Triggers.LogonTriggers) != 1 {
					t.Fatalf("expected 1 LogonTrigger, got %d", len(parsed.Triggers.LogonTriggers))
				}
				if !strings.Contains(parsed.Actions.Exec.Arguments, "exec --job on-logon") {
					t.Errorf("expected wrapper args, got %q", parsed.Actions.Exec.Arguments)
				}
			},
		},
		{
			name:     "every-15m",
			schedule: "*/15 * * * *",
			check: func(t *testing.T, parsed Task, res *Result) {
				if len(parsed.Triggers.CalendarTriggers) != 1 {
					t.Fatalf("expected 1 CalendarTrigger, got %d", len(parsed.Triggers.CalendarTriggers))
				}
				tr := parsed.Triggers.CalendarTriggers[0]
				if tr.Repetition == nil || tr.Repetition.Interval != "PT15M" || tr.Repetition.Duration != "PT23H59M" {
					t.Fatalf("expected PT15M / PT23H59M repetition, got %+v", tr.Repetition)
				}
				if tr.ScheduleByDay == nil || tr.ScheduleByDay.DaysInterval != 1 {
					t.Fatalf("expected ScheduleByDay=1, got %+v", tr.ScheduleByDay)
				}
			},
		},
		{
			name:     "workhours-15m",
			schedule: "*/15 9-18 * * 1-5",
			check: func(t *testing.T, parsed Task, res *Result) {
				if len(parsed.Triggers.CalendarTriggers) != 1 {
					t.Fatalf("expected 1 CalendarTrigger, got %d", len(parsed.Triggers.CalendarTriggers))
				}
				tr := parsed.Triggers.CalendarTriggers[0]
				if tr.Repetition == nil || tr.Repetition.Interval != "PT15M" || tr.Repetition.Duration != "PT9H59M" {
					t.Fatalf("expected PT15M / PT9H59M repetition, got %+v", tr.Repetition)
				}
			},
		},
		{
			name:     "daily-2100",
			schedule: "0 21 * * *",
			check: func(t *testing.T, parsed Task, res *Result) {
				if len(parsed.Triggers.CalendarTriggers) != 1 {
					t.Fatalf("expected 1 CalendarTrigger, got %d", len(parsed.Triggers.CalendarTriggers))
				}
				if got := parsed.Triggers.CalendarTriggers[0].StartBoundary; got != "2026-12-29T21:00:00" {
					t.Errorf("StartBoundary = %q, want 2026-12-29T21:00:00", got)
				}
			},
		},
		{
			name:     "weekdays-0830",
			schedule: "30 8 * * 1-5",
			check: func(t *testing.T, parsed Task, res *Result) {
				if len(parsed.Triggers.CalendarTriggers) != 1 {
					t.Fatalf("expected 1 CalendarTrigger, got %d", len(parsed.Triggers.CalendarTriggers))
				}
				wk := parsed.Triggers.CalendarTriggers[0].ScheduleByWeek
				if wk == nil {
					t.Fatalf("expected ScheduleByWeek")
				}
				if wk.DaysOfWeek.Monday == nil || wk.DaysOfWeek.Friday == nil || wk.DaysOfWeek.Sunday != nil {
					t.Fatalf("unexpected weekday flags: %+v", wk.DaysOfWeek)
				}
			},
		},
		{
			name:     "monthly-first",
			schedule: "0 0 1 * *",
			check: func(t *testing.T, parsed Task, res *Result) {
				if len(parsed.Triggers.CalendarTriggers) != 1 {
					t.Fatalf("expected 1 CalendarTrigger, got %d", len(parsed.Triggers.CalendarTriggers))
				}
				mo := parsed.Triggers.CalendarTriggers[0].ScheduleByMonth
				if mo == nil {
					t.Fatalf("expected ScheduleByMonth")
				}
				if len(mo.DaysOfMonth.Days) != 1 || mo.DaysOfMonth.Days[0] != 1 {
					t.Fatalf("expected day 1, got %v", mo.DaysOfMonth.Days)
				}
				if mo.Months.January == nil || mo.Months.December == nil {
					t.Fatalf("expected all 12 months populated")
				}
			},
		},
		{
			name:     "dom-or-dow-split",
			schedule: "0 12 15 * 1",
			check: func(t *testing.T, parsed Task, res *Result) {
				if len(parsed.Triggers.CalendarTriggers) != 2 {
					t.Fatalf("expected 2 triggers (monthly + weekly), got %d", len(parsed.Triggers.CalendarTriggers))
				}
				if len(res.Warnings) == 0 {
					t.Fatalf("expected warning explaining DOM/DOW OR split")
				}
			},
		},
		{
			name:     "raw-mode",
			schedule: "0 9 * * *",
			raw:      true,
			check: func(t *testing.T, parsed Task, res *Result) {
				if parsed.Actions.Exec.Command != `C:\Program Files\App\tool.exe` {
					t.Errorf("raw command mismatch: %q", parsed.Actions.Exec.Command)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Compile(Options{
				Name:          tc.name,
				Schedule:      tc.schedule,
				Command:       `C:\Program Files\App\tool.exe`,
				Args:          []string{"--flag", "hello world"},
				Cwd:           `E:\data`,
				Timeout:       10 * time.Minute,
				LogDir:        `E:\logs`,
				Raw:           tc.raw,
				StartBoundary: base,
			})
			if err != nil {
				t.Fatalf("Compile failed: %v", err)
			}

			// Verify UTF-16LE BOM is present.
			if len(res.UTF16LE) < 2 || res.UTF16LE[0] != 0xFF || res.UTF16LE[1] != 0xFE {
				t.Fatalf("missing UTF-16LE BOM")
			}

			// Verify round-trip XML decoding.
			var parsed Task
			if err := xml.Unmarshal([]byte(res.XML), &parsed); err != nil {
				t.Fatalf("xml.Unmarshal failed: %v\nXML:\n%s", err, res.XML)
			}
			if parsed.Version != "1.2" {
				t.Errorf("Version = %q, want 1.2", parsed.Version)
			}
			if parsed.Xmlns != TaskNamespace {
				t.Errorf("Xmlns = %q, want %q", parsed.Xmlns, TaskNamespace)
			}
			if parsed.RegistrationInfo.URI != TaskFolder+tc.name {
				t.Errorf("URI = %q, want %q", parsed.RegistrationInfo.URI, TaskFolder+tc.name)
			}
			if parsed.Settings.MultipleInstancesPolicy != "IgnoreNew" {
				t.Errorf("MultipleInstancesPolicy = %q, want IgnoreNew", parsed.Settings.MultipleInstancesPolicy)
			}
			if parsed.Settings.DisallowStartIfOnBatteries {
				t.Errorf("DisallowStartIfOnBatteries should be false")
			}
			tc.check(t, parsed, res)
		})
	}
}

func TestCompileInvalidJobName(t *testing.T) {
	_, err := Compile(Options{
		Name:     `bad\name`,
		Schedule: "0 0 * * *",
		Command:  "cmd.exe",
	})
	if err == nil {
		t.Fatal("expected error for job name containing backslash")
	}
}

func TestWC01MinuteStepFullDayEquivalence(t *testing.T) {
	// Monday 2027-01-04 so weekday 1-5 matches.
	base := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	exprs := []string{
		"*/15 * * * *",
		"*/35 * * * *",
		"*/59 * * * *",
		"*/15 9-18 * * 1-5",
		"*/35 9-18 * * 1-5",
	}

	for _, sched := range exprs {
		t.Run(sched, func(t *testing.T) {
			expr, err := cronexpr.Parse(sched)
			if err != nil {
				t.Fatalf("cronexpr.Parse(%q): %v", sched, err)
			}
			// Collect expected firing minutes from cronexpr.Next across [0, 1440).
			expected := make(map[int]bool)
			cur := base.Add(-time.Minute)
			end := base.Add(24 * time.Hour)
			for {
				next := expr.Next(cur, 1)
				if len(next) == 0 || !next[0].Before(end) {
					break
				}
				minOfDay := int(next[0].Sub(base) / time.Minute)
				expected[minOfDay] = true
				cur = next[0]
			}

			res, err := Compile(Options{
				Name:          "wc01-test",
				Schedule:      sched,
				Command:       "cmd.exe",
				StartBoundary: base,
			})
			if err != nil {
				t.Fatalf("Compile(%q): %v", sched, err)
			}
			var parsed Task
			if err := xml.Unmarshal([]byte(res.XML), &parsed); err != nil {
				t.Fatalf("xml.Unmarshal: %v", err)
			}

			actual := make(map[int]bool)
			for _, tr := range parsed.Triggers.CalendarTriggers {
				sb, err := time.ParseInLocation("2006-01-02T15:04:05", tr.StartBoundary, time.UTC)
				if err != nil {
					t.Fatalf("parse StartBoundary %q: %v", tr.StartBoundary, err)
				}
				startMin := int(sb.Sub(base) / time.Minute)
				if tr.Repetition == nil {
					if startMin >= 0 && startMin < 1440 {
						actual[startMin] = true
					}
					continue
				}
				interval := parseTestISODurationMinutes(t, tr.Repetition.Interval)
				duration := parseTestISODurationMinutes(t, tr.Repetition.Duration)
				for offset := 0; offset <= duration; offset += interval {
					m := startMin + offset
					if m >= 0 && m < 1440 {
						actual[m] = true
					}
				}
			}

			for m := range expected {
				if !actual[m] {
					t.Errorf("%s: missing firing minute %02d:%02d", sched, m/60, m%60)
				}
			}
			for m := range actual {
				if !expected[m] {
					t.Errorf("%s: extra firing minute %02d:%02d", sched, m/60, m%60)
				}
			}
		})
	}
}

func parseTestISODurationMinutes(t *testing.T, iso string) int {
	t.Helper()
	if !strings.HasPrefix(iso, "PT") {
		t.Fatalf("unexpected ISO duration %q", iso)
	}
	s := strings.TrimPrefix(iso, "PT")
	total := 0
	num := 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			num = num*10 + int(r-'0')
		case r == 'H':
			total += num * 60
			num = 0
		case r == 'M':
			total += num
			num = 0
		default:
			t.Fatalf("unsupported unit %q in %q", r, iso)
		}
	}
	return total
}

func TestWC02ScheduleByMonthDayOfWeek(t *testing.T) {
	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	t.Run("dom-and-dow-with-month", func(t *testing.T) {
		res, err := Compile(Options{
			Name:          "wc02-jan",
			Schedule:      "0 9 1 JAN MON",
			Command:       "cmd.exe",
			StartBoundary: base,
		})
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		var parsed Task
		if err := xml.Unmarshal([]byte(res.XML), &parsed); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if len(parsed.Triggers.CalendarTriggers) != 2 {
			t.Fatalf("expected 2 triggers, got %d", len(parsed.Triggers.CalendarTriggers))
		}
		var hasMonth, hasMonthDOW bool
		for _, tr := range parsed.Triggers.CalendarTriggers {
			if tr.ScheduleByWeek != nil {
				t.Fatalf("must not emit unrestricted ScheduleByWeek:\n%s", res.XML)
			}
			if tr.ScheduleByMonth != nil {
				hasMonth = true
				if tr.ScheduleByMonth.Months.January == nil || tr.ScheduleByMonth.Months.February != nil {
					t.Errorf("unexpected ScheduleByMonth months: %+v", tr.ScheduleByMonth.Months)
				}
			}
			if tr.ScheduleByMonthDayOfWeek != nil {
				hasMonthDOW = true
				md := tr.ScheduleByMonthDayOfWeek
				if md.Months.January == nil || md.Months.February != nil {
					t.Errorf("unexpected ScheduleByMonthDayOfWeek months: %+v", md.Months)
				}
				if md.DaysOfWeek.Monday == nil || md.DaysOfWeek.Tuesday != nil {
					t.Errorf("unexpected DaysOfWeek: %+v", md.DaysOfWeek)
				}
				wantWeeks := []string{"1", "2", "3", "4", "Last"}
				if len(md.Weeks.Week) != len(wantWeeks) {
					t.Fatalf("Weeks = %v, want %v", md.Weeks.Week, wantWeeks)
				}
				for i, w := range wantWeeks {
					if md.Weeks.Week[i] != w {
						t.Errorf("Weeks[%d] = %q, want %q", i, md.Weeks.Week[i], w)
					}
				}
			}
		}
		if !hasMonth || !hasMonthDOW {
			t.Fatalf("expected both ScheduleByMonth and ScheduleByMonthDayOfWeek (hasMonth=%v, hasMonthDOW=%v)", hasMonth, hasMonthDOW)
		}
	})

	t.Run("dow-only-with-month", func(t *testing.T) {
		res, err := Compile(Options{
			Name:          "wc02-feb",
			Schedule:      "0 9 * FEB MON",
			Command:       "cmd.exe",
			StartBoundary: base,
		})
		if err != nil {
			t.Fatalf("Compile: %v", err)
		}
		var parsed Task
		if err := xml.Unmarshal([]byte(res.XML), &parsed); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if len(parsed.Triggers.CalendarTriggers) != 1 {
			t.Fatalf("expected 1 trigger, got %d", len(parsed.Triggers.CalendarTriggers))
		}
		tr := parsed.Triggers.CalendarTriggers[0]
		if tr.ScheduleByWeek != nil {
			t.Fatalf("must not emit unrestricted ScheduleByWeek:\n%s", res.XML)
		}
		if tr.ScheduleByMonthDayOfWeek == nil {
			t.Fatalf("expected ScheduleByMonthDayOfWeek:\n%s", res.XML)
		}
		if tr.ScheduleByMonthDayOfWeek.Months.February == nil || tr.ScheduleByMonthDayOfWeek.Months.January != nil {
			t.Errorf("unexpected months: %+v", tr.ScheduleByMonthDayOfWeek.Months)
		}
	})
}

func TestWC05ExecutionTimeLimitHeadroom(t *testing.T) {
	base := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		timeout time.Duration
		raw     bool
		want    string
	}{
		{name: "wrapper-1500ms", timeout: 1500 * time.Millisecond, raw: false, want: "PT32S"},
		{name: "raw-1500ms", timeout: 1500 * time.Millisecond, raw: true, want: "PT2S"},
		{name: "wrapper-10m", timeout: 10 * time.Minute, raw: false, want: "PT10M30S"},
		{name: "raw-10m", timeout: 10 * time.Minute, raw: true, want: "PT10M"},
		{name: "default-unset", timeout: 0, raw: false, want: "PT1H"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Compile(Options{
				Name:          tc.name,
				Schedule:      "0 9 * * *",
				Command:       "cmd.exe",
				Timeout:       tc.timeout,
				Raw:           tc.raw,
				StartBoundary: base,
			})
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			var parsed Task
			if err := xml.Unmarshal([]byte(res.XML), &parsed); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if parsed.Settings.ExecutionTimeLimit != tc.want {
				t.Errorf("ExecutionTimeLimit = %q, want %q", parsed.Settings.ExecutionTimeLimit, tc.want)
			}
		})
	}
}

func TestWC07EquivalentManagedXML(t *testing.T) {
	day1 := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)

	resDay1, err := Compile(Options{
		Name:          "daily-report",
		Schedule:      "30 8 * * 1-5",
		Command:       "cmd.exe",
		Args:          []string{"/C", "echo ok"},
		Timeout:       5 * time.Minute,
		StartBoundary: day1,
	})
	if err != nil {
		t.Fatalf("Compile day1: %v", err)
	}
	resDay2, err := Compile(Options{
		Name:          "daily-report",
		Schedule:      "30 8 * * 1-5",
		Command:       "cmd.exe",
		Args:          []string{"/C", "echo ok"},
		Timeout:       5 * time.Minute,
		StartBoundary: day2,
	})
	if err != nil {
		t.Fatalf("Compile day2: %v", err)
	}

	if !EquivalentManagedXML(resDay1.UTF16LE, resDay2.UTF16LE) {
		t.Errorf("expected same schedule across day1/day2 StartBoundary to be equivalent")
	}

	// Reformatted UTF-8 XML with different indentation and no XML declaration.
	reformatted := strings.ReplaceAll(strings.TrimPrefix(resDay1.XML, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n"), "  ", "    ")
	if !EquivalentManagedXML([]byte(reformatted), resDay2.UTF16LE) {
		t.Errorf("expected reformatted UTF-8 XML to be equivalent to UTF-16LE XML")
	}

	// Different time of day (08:30 -> 09:00) must NOT be equivalent.
	resTimeChanged, err := Compile(Options{
		Name:          "daily-report",
		Schedule:      "0 9 * * 1-5",
		Command:       "cmd.exe",
		Args:          []string{"/C", "echo ok"},
		Timeout:       5 * time.Minute,
		StartBoundary: day2,
	})
	if err != nil {
		t.Fatalf("Compile time changed: %v", err)
	}
	if EquivalentManagedXML(resDay1.UTF16LE, resTimeChanged.UTF16LE) {
		t.Errorf("expected 08:30 vs 09:00 schedule to differ")
	}

	// Different command must NOT be equivalent.
	resCmdChanged, err := Compile(Options{
		Name:          "daily-report",
		Schedule:      "30 8 * * 1-5",
		Command:       "pwsh.exe",
		Args:          []string{"/C", "echo ok"},
		Timeout:       5 * time.Minute,
		StartBoundary: day2,
	})
	if err != nil {
		t.Fatalf("Compile cmd changed: %v", err)
	}
	if EquivalentManagedXML(resDay1.UTF16LE, resCmdChanged.UTF16LE) {
		t.Errorf("expected changed command to differ")
	}

	// Different timeout must NOT be equivalent.
	resTimeoutChanged, err := Compile(Options{
		Name:          "daily-report",
		Schedule:      "30 8 * * 1-5",
		Command:       "cmd.exe",
		Args:          []string{"/C", "echo ok"},
		Timeout:       10 * time.Minute,
		StartBoundary: day2,
	})
	if err != nil {
		t.Fatalf("Compile timeout changed: %v", err)
	}
	if EquivalentManagedXML(resDay1.UTF16LE, resTimeoutChanged.UTF16LE) {
		t.Errorf("expected changed timeout to differ")
	}
}
