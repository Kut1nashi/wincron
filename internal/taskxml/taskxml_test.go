package taskxml

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"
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
