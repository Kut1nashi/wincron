// Package taskxml compiles parsed cron schedules into Microsoft Task Scheduler 2.0 XML.
package taskxml

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/Kut1nashi/wincron/internal/cronexpr"
)

const (
	// TaskNamespace is the official Windows Task Scheduler 2.0 schema namespace.
	TaskNamespace = "http://schemas.microsoft.com/windows/2004/02/mit/task"
	// TaskFolder isolates all wincron-managed scheduled tasks.
	TaskFolder = `\wincron\`

	maxTriggers            = 48
	wrapperTimeoutHeadroom = 30 * time.Second
)

var xmlMonthTags = []string{
	"", "January", "February", "March", "April", "May", "June",
	"July", "August", "September", "October", "November", "December",
}

var xmlDayTags = []string{
	"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday",
}

// Options configures Task Scheduler XML generation for a single job.
type Options struct {
	Name          string
	Schedule      string
	Command       string
	Args          []string
	Cwd           string
	Timeout       time.Duration
	LogDir        string
	MaxLogBytes   int64
	Raw           bool
	WakeToRun     bool
	WincronBinary string
	StartBoundary time.Time
}

// Result contains the compiled XML in UTF-8 and UTF-16LE (with BOM) encodings,
// plus any boundary warnings emitted during compilation.
type Result struct {
	XML      string
	UTF16LE  []byte
	Warnings []string
	Triggers int
}

// Task XML schema structs for deterministic marshaling and round-trip verification.
type Task struct {
	XMLName          xml.Name         `xml:"Task"`
	Version          string           `xml:"version,attr"`
	Xmlns            string           `xml:"xmlns,attr"`
	RegistrationInfo RegistrationInfo `xml:"RegistrationInfo"`
	Triggers         Triggers         `xml:"Triggers"`
	Principals       Principals       `xml:"Principals"`
	Settings         Settings         `xml:"Settings"`
	Actions          Actions          `xml:"Actions"`
}

type RegistrationInfo struct {
	Author      string `xml:"Author,omitempty"`
	Description string `xml:"Description,omitempty"`
	URI         string `xml:"URI"`
}

type Triggers struct {
	LogonTriggers    []LogonTrigger    `xml:"LogonTrigger,omitempty"`
	CalendarTriggers []CalendarTrigger `xml:"CalendarTrigger,omitempty"`
}

type LogonTrigger struct {
	Enabled bool `xml:"Enabled"`
}

type CalendarTrigger struct {
	Repetition               *Repetition               `xml:"Repetition,omitempty"`
	StartBoundary            string                    `xml:"StartBoundary"`
	Enabled                  bool                      `xml:"Enabled"`
	ScheduleByDay            *ScheduleByDay            `xml:"ScheduleByDay,omitempty"`
	ScheduleByWeek           *ScheduleByWeek           `xml:"ScheduleByWeek,omitempty"`
	ScheduleByMonth          *ScheduleByMonth          `xml:"ScheduleByMonth,omitempty"`
	ScheduleByMonthDayOfWeek *ScheduleByMonthDayOfWeek `xml:"ScheduleByMonthDayOfWeek,omitempty"`
}

type ScheduleByMonthDayOfWeek struct {
	Weeks      Weeks      `xml:"Weeks"`
	DaysOfWeek DaysOfWeek `xml:"DaysOfWeek"`
	Months     Months     `xml:"Months"`
}

type Weeks struct {
	Week []string `xml:"Week"`
}

type Repetition struct {
	Interval          string `xml:"Interval"`
	Duration          string `xml:"Duration,omitempty"`
	StopAtDurationEnd bool   `xml:"StopAtDurationEnd"`
}

type ScheduleByDay struct {
	DaysInterval int `xml:"DaysInterval"`
}

type ScheduleByWeek struct {
	DaysOfWeek    DaysOfWeek `xml:"DaysOfWeek"`
	WeeksInterval int        `xml:"WeeksInterval"`
}

type DaysOfWeek struct {
	Sunday    *struct{} `xml:"Sunday,omitempty"`
	Monday    *struct{} `xml:"Monday,omitempty"`
	Tuesday   *struct{} `xml:"Tuesday,omitempty"`
	Wednesday *struct{} `xml:"Wednesday,omitempty"`
	Thursday  *struct{} `xml:"Thursday,omitempty"`
	Friday    *struct{} `xml:"Friday,omitempty"`
	Saturday  *struct{} `xml:"Saturday,omitempty"`
}

type ScheduleByMonth struct {
	DaysOfMonth DaysOfMonth `xml:"DaysOfMonth"`
	Months      Months      `xml:"Months"`
}

type DaysOfMonth struct {
	Days []int `xml:"Day"`
}

type Months struct {
	January   *struct{} `xml:"January,omitempty"`
	February  *struct{} `xml:"February,omitempty"`
	March     *struct{} `xml:"March,omitempty"`
	April     *struct{} `xml:"April,omitempty"`
	May       *struct{} `xml:"May,omitempty"`
	June      *struct{} `xml:"June,omitempty"`
	July      *struct{} `xml:"July,omitempty"`
	August    *struct{} `xml:"August,omitempty"`
	September *struct{} `xml:"September,omitempty"`
	October   *struct{} `xml:"October,omitempty"`
	November  *struct{} `xml:"November,omitempty"`
	December  *struct{} `xml:"December,omitempty"`
}

type Principals struct {
	Principal Principal `xml:"Principal"`
}

type Principal struct {
	ID        string `xml:"id,attr"`
	LogonType string `xml:"LogonType"`
	RunLevel  string `xml:"RunLevel"`
}

type Settings struct {
	MultipleInstancesPolicy   string     `xml:"MultipleInstancesPolicy"`
	DisallowStartIfOnBatteries bool      `xml:"DisallowStartIfOnBatteries"`
	StopIfGoingOnBatteries    bool       `xml:"StopIfGoingOnBatteries"`
	AllowHardTerminate        bool       `xml:"AllowHardTerminate"`
	StartWhenAvailable        bool       `xml:"StartWhenAvailable"`
	RunOnlyIfNetworkAvailable bool       `xml:"RunOnlyIfNetworkAvailable"`
	IdleSettings              IdleConfig `xml:"IdleSettings"`
	AllowStartOnDemand        bool       `xml:"AllowStartOnDemand"`
	Enabled                   bool       `xml:"Enabled"`
	Hidden                    bool       `xml:"Hidden"`
	RunOnlyIfIdle             bool       `xml:"RunOnlyIfIdle"`
	WakeToRun                 bool       `xml:"WakeToRun"`
	ExecutionTimeLimit        string     `xml:"ExecutionTimeLimit"`
	Priority                  int        `xml:"Priority"`
}

type IdleConfig struct {
	StopOnIdleEnd bool `xml:"StopOnIdleEnd"`
	RestartOnIdle bool `xml:"RestartOnIdle"`
}

type Actions struct {
	Context string     `xml:"Context,attr"`
	Exec    ExecAction `xml:"Exec"`
}

type ExecAction struct {
	Command          string `xml:"Command"`
	Arguments        string `xml:"Arguments,omitempty"`
	WorkingDirectory string `xml:"WorkingDirectory,omitempty"`
}

// Compile validates opts and compiles the schedule into Windows Task Scheduler 2.0 XML.
func Compile(opts Options) (*Result, error) {
	if err := validateJobName(opts.Name); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.Command) == "" {
		return nil, fmt.Errorf("command cannot be empty")
	}

	expr, err := cronexpr.Parse(opts.Schedule)
	if err != nil {
		return nil, fmt.Errorf("invalid schedule %q: %w", opts.Schedule, err)
	}

	baseDate := opts.StartBoundary
	if baseDate.IsZero() {
		now := time.Now()
		baseDate = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	}

	triggers, warnings, err := buildTriggers(expr, baseDate)
	if err != nil {
		return nil, err
	}

	execLimit := "PT1H"
	if opts.Timeout > 0 {
		limit := opts.Timeout
		if !opts.Raw {
			limit += wrapperTimeoutHeadroom
		}
		execLimit = formatISODurationCeil(limit)
	}

	execAction := buildExecAction(opts)

	task := Task{
		Version: "1.2",
		Xmlns:   TaskNamespace,
		RegistrationInfo: RegistrationInfo{
			Author:      "wincron",
			Description: fmt.Sprintf("wincron [%s]: %s", opts.Schedule, expr.Explain()),
			URI:         TaskFolder + opts.Name,
		},
		Triggers: triggers,
		Principals: Principals{
			Principal: Principal{
				ID:        "Author",
				LogonType: "InteractiveToken",
				RunLevel:  "LeastPrivilege",
			},
		},
		Settings: Settings{
			MultipleInstancesPolicy:    "IgnoreNew",
			DisallowStartIfOnBatteries: false,
			StopIfGoingOnBatteries:     false,
			AllowHardTerminate:         true,
			StartWhenAvailable:         true,
			RunOnlyIfNetworkAvailable:  false,
			IdleSettings: IdleConfig{
				StopOnIdleEnd: false,
				RestartOnIdle: false,
			},
			AllowStartOnDemand: true,
			Enabled:            true,
			Hidden:             false,
			RunOnlyIfIdle:      false,
			WakeToRun:          opts.WakeToRun,
			ExecutionTimeLimit: execLimit,
			Priority:           7,
		},
		Actions: Actions{
			Context: "Author",
			Exec:    execAction,
		},
	}

	body, err := xml.MarshalIndent(task, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal task xml: %w", err)
	}

	utf8Doc := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" + string(body) + "\n"
	utf16Body := "<?xml version=\"1.0\" encoding=\"UTF-16\"?>\n" + string(body) + "\n"

	return &Result{
		XML:      utf8Doc,
		UTF16LE:  encodeUTF16LEWithBOM(utf16Body),
		Warnings: warnings,
		Triggers: len(triggers.LogonTriggers) + len(triggers.CalendarTriggers),
	}, nil
}

func validateJobName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return fmt.Errorf("job name %q is invalid", name)
	}
	for _, r := range trimmed {
		if strings.ContainsRune(`\/:*?"<>|`, r) {
			return fmt.Errorf("job name %q contains invalid Windows task name character %q", name, r)
		}
	}
	return nil
}

func buildTriggers(e *cronexpr.Expression, base time.Time) (Triggers, []string, error) {
	var t Triggers
	var warnings []string

	if e.IsLogon {
		t.LogonTriggers = append(t.LogonTriggers, LogonTrigger{Enabled: true})
		return t, warnings, nil
	}

	// Fast path: pure minute interval "*/N * * * *" where N divides 60 evenly.
	// Non-divisors of 60 (e.g. */35) reset every hour in cron and must NOT be
	// compressed into a cross-hour PT<N>M repetition.
	if e.Minutes.Step > 0 && 60%e.Minutes.Step == 0 && e.Minutes.RangeLow == 0 && e.Minutes.RangeHigh == 59 &&
		e.Hours.Wildcard && e.DOM.Wildcard && e.Months.Wildcard && e.DOW.Wildcard {
		t.CalendarTriggers = append(t.CalendarTriggers, CalendarTrigger{
			StartBoundary: formatBoundary(base, 0, 0),
			Enabled:       true,
			Repetition: &Repetition{
				Interval:          fmt.Sprintf("PT%dM", e.Minutes.Step),
				Duration:          "PT23H59M",
				StopAtDurationEnd: false,
			},
			ScheduleByDay: &ScheduleByDay{DaysInterval: 1},
		})
		return t, warnings, nil
	}

	// Fast path: pure hour interval "M */H * * *"
	if len(e.Minutes.List) == 1 && e.Hours.Step > 0 && e.Hours.RangeLow == 0 && e.Hours.RangeHigh == 23 &&
		e.DOM.Wildcard && e.Months.Wildcard && e.DOW.Wildcard {
		t.CalendarTriggers = append(t.CalendarTriggers, CalendarTrigger{
			StartBoundary: formatBoundary(base, 0, e.Minutes.List[0]),
			Enabled:       true,
			Repetition: &Repetition{
				Interval:          fmt.Sprintf("PT%dH", e.Hours.Step),
				Duration:          "PT23H59M",
				StopAtDurationEnd: false,
			},
			ScheduleByDay: &ScheduleByDay{DaysInterval: 1},
		})
		return t, warnings, nil
	}

	// Helper to determine repetition inside a single daily/weekly/monthly window.
	type fireWindow struct {
		hour       int
		minute     int
		repetition *Repetition
	}

	var windows []fireWindow
	if e.Minutes.Step > 0 && e.Minutes.RangeLow == 0 && e.Minutes.RangeHigh == 59 &&
		(e.Hours.Wildcard || (e.Hours.IsRange && e.Hours.Step == 0)) {
		startHour := 0
		spanHours := 24
		if !e.Hours.Wildcard {
			startHour = e.Hours.RangeLow
			spanHours = e.Hours.RangeHigh - e.Hours.RangeLow + 1
		}
		// Subtract 1 minute (e.g. PT9H59M for 09:00..18:59) so Task Scheduler never fires at the next hour boundary.
		dur := "PT59M"
		if spanHours > 1 {
			dur = fmt.Sprintf("PT%dH59M", spanHours-1)
		}
		if 60%e.Minutes.Step == 0 {
			// Compact form: e.g. "*/15 9-18 * * 1-5" -> 1 trigger with Repetition Duration.
			windows = append(windows, fireWindow{
				hour:   startHour,
				minute: 0,
				repetition: &Repetition{
					Interval:          fmt.Sprintf("PT%dM", e.Minutes.Step),
					Duration:          dur,
					StopAtDurationEnd: false,
				},
			})
		} else {
			// Non-divisor of 60 (e.g. */35): emit one hourly PT1H trigger per minute offset
			// so the hourly reset matches cronexpr.Next exactly.
			for _, m := range e.Minutes.List {
				windows = append(windows, fireWindow{
					hour:   startHour,
					minute: m,
					repetition: &Repetition{
						Interval:          "PT1H",
						Duration:          dur,
						StopAtDurationEnd: false,
					},
				})
			}
		}
	} else {
		for _, h := range e.Hours.List {
			for _, m := range e.Minutes.List {
				windows = append(windows, fireWindow{hour: h, minute: m})
			}
		}
	}

	hasDOM := !e.DOM.Wildcard
	hasDOW := !e.DOW.Wildcard
	hasMonths := !e.Months.Wildcard

	if hasDOM && hasDOW {
		warnings = append(warnings,
			"Both day-of-month and day-of-week are restricted; compiled into separate monthly and weekly trigger groups to preserve Unix cron OR semantics.")
	}

	// Add daily triggers when neither DOM nor DOW is restricted and months are all.
	if !hasDOM && !hasDOW && !hasMonths {
		for _, w := range windows {
			t.CalendarTriggers = append(t.CalendarTriggers, CalendarTrigger{
				StartBoundary: formatBoundary(base, w.hour, w.minute),
				Enabled:       true,
				Repetition:    w.repetition,
				ScheduleByDay: &ScheduleByDay{DaysInterval: 1},
			})
		}
	}

	// Add monthly triggers when DOM or Months is restricted.
	if hasDOM || (hasMonths && !hasDOW) {
		days := e.DOM.List
		if e.DOM.Wildcard {
			days = make([]int, 31)
			for i := 0; i < 31; i++ {
				days[i] = i + 1
			}
		}
		months := buildMonthsStruct(e.Months.List)
		for _, w := range windows {
			t.CalendarTriggers = append(t.CalendarTriggers, CalendarTrigger{
				StartBoundary: formatBoundary(base, w.hour, w.minute),
				Enabled:       true,
				Repetition:    w.repetition,
				ScheduleByMonth: &ScheduleByMonth{
					DaysOfMonth: DaysOfMonth{Days: days},
					Months:      months,
				},
			})
		}
	}

	// Add weekly or month-day-of-week triggers when DOW is restricted.
	if hasDOW {
		dow := buildDaysOfWeekStruct(e.DOW.List)
		if hasMonths {
			months := buildMonthsStruct(e.Months.List)
			weeks := Weeks{Week: []string{"1", "2", "3", "4", "Last"}}
			for _, w := range windows {
				t.CalendarTriggers = append(t.CalendarTriggers, CalendarTrigger{
					StartBoundary: formatBoundary(base, w.hour, w.minute),
					Enabled:       true,
					Repetition:    w.repetition,
					ScheduleByMonthDayOfWeek: &ScheduleByMonthDayOfWeek{
						Weeks:      weeks,
						DaysOfWeek: dow,
						Months:     months,
					},
				})
			}
		} else {
			for _, w := range windows {
				t.CalendarTriggers = append(t.CalendarTriggers, CalendarTrigger{
					StartBoundary: formatBoundary(base, w.hour, w.minute),
					Enabled:       true,
					Repetition:    w.repetition,
					ScheduleByWeek: &ScheduleByWeek{
						DaysOfWeek:    dow,
						WeeksInterval: 1,
					},
				})
			}
		}
	}

	if len(t.CalendarTriggers) > maxTriggers {
		return Triggers{}, nil, fmt.Errorf(
			"schedule %q expands to %d Task Scheduler triggers (exceeds safe limit %d); simplify the cron expression or use a step interval",
			e.Original, len(t.CalendarTriggers), maxTriggers)
	}

	return t, warnings, nil
}

func buildExecAction(opts Options) ExecAction {
	if opts.Raw {
		return ExecAction{
			Command:          opts.Command,
			Arguments:        joinWindowsArgs(opts.Args),
			WorkingDirectory: opts.Cwd,
		}
	}

	bin := opts.WincronBinary
	if bin == "" {
		bin = "wincron.exe"
	} else {
		bin = filepath.Clean(bin)
	}

	args := []string{"exec", "--job", opts.Name}
	if opts.Cwd != "" {
		args = append(args, "--cwd", opts.Cwd)
	}
	if opts.Timeout > 0 {
		args = append(args, "--timeout", opts.Timeout.String())
	}
	if opts.LogDir != "" {
		args = append(args, "--log-dir", opts.LogDir)
	}
	if opts.MaxLogBytes > 0 {
		args = append(args, "--max-log-bytes", fmt.Sprintf("%d", opts.MaxLogBytes))
	}
	args = append(args, "--", opts.Command)
	args = append(args, opts.Args...)

	return ExecAction{
		Command:          bin,
		Arguments:        joinWindowsArgs(args),
		WorkingDirectory: opts.Cwd,
	}
}

func buildDaysOfWeekStruct(days []int) DaysOfWeek {
	var d DaysOfWeek
	empty := &struct{}{}
	for _, day := range days {
		switch day {
		case 0:
			d.Sunday = empty
		case 1:
			d.Monday = empty
		case 2:
			d.Tuesday = empty
		case 3:
			d.Wednesday = empty
		case 4:
			d.Thursday = empty
		case 5:
			d.Friday = empty
		case 6:
			d.Saturday = empty
		}
	}
	return d
}

func buildMonthsStruct(months []int) Months {
	var m Months
	empty := &struct{}{}
	for _, mon := range months {
		switch mon {
		case 1:
			m.January = empty
		case 2:
			m.February = empty
		case 3:
			m.March = empty
		case 4:
			m.April = empty
		case 5:
			m.May = empty
		case 6:
			m.June = empty
		case 7:
			m.July = empty
		case 8:
			m.August = empty
		case 9:
			m.September = empty
		case 10:
			m.October = empty
		case 11:
			m.November = empty
		case 12:
			m.December = empty
		}
	}
	return m
}

func formatBoundary(base time.Time, hour, minute int) string {
	t := time.Date(base.Year(), base.Month(), base.Day(), hour, minute, 0, 0, base.Location())
	return t.Format("2006-01-02T15:04:05")
}

func formatISODurationCeil(d time.Duration) string {
	if d <= 0 {
		return "PT1H"
	}
	totalSec := int64(math.Ceil(d.Seconds()))
	if totalSec <= 0 {
		return "PT1S"
	}
	hours := totalSec / 3600
	mins := (totalSec % 3600) / 60
	secs := totalSec % 60

	var b strings.Builder
	b.WriteString("PT")
	if hours > 0 {
		fmt.Fprintf(&b, "%dH", hours)
	}
	if mins > 0 {
		fmt.Fprintf(&b, "%dM", mins)
	}
	if secs > 0 || (hours == 0 && mins == 0) {
		fmt.Fprintf(&b, "%dS", secs)
	}
	return b.String()
}

// joinWindowsArgs quotes arguments safely for Windows CommandLineToArgvW.
func joinWindowsArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = quoteWindowsArg(a)
	}
	return strings.Join(quoted, " ")
}

func quoteWindowsArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\n\v\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	bs := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			bs++
		case '"':
			b.WriteString(strings.Repeat(`\`, bs*2+1))
			b.WriteByte('"')
			bs = 0
		default:
			if bs > 0 {
				b.WriteString(strings.Repeat(`\`, bs))
				bs = 0
			}
			b.WriteByte(s[i])
		}
	}
	if bs > 0 {
		b.WriteString(strings.Repeat(`\`, bs*2))
	}
	b.WriteByte('"')
	return b.String()
}

func encodeUTF16LEWithBOM(s string) []byte {
	runes := utf16.Encode([]rune(s))
	buf := bytes.NewBuffer(make([]byte, 0, 2+len(runes)*2))
	buf.Write([]byte{0xFF, 0xFE}) // UTF-16LE BOM
	for _, r := range runes {
		_ = binary.Write(buf, binary.LittleEndian, r)
	}
	return buf.Bytes()
}

// DecodeXMLText decodes a UTF-16LE (with BOM) or UTF-8 Task Scheduler XML payload to a UTF-8 string.
func DecodeXMLText(raw []byte) string {
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		data := raw[2:]
		n := len(data) / 2
		u16 := make([]uint16, n)
		for i := 0; i < n; i++ {
			u16[i] = binary.LittleEndian.Uint16(data[i*2:])
		}
		return string(utf16.Decode(u16))
	}
	return string(raw)
}

func parseTaskXML(raw []byte) (Task, error) {
	text := strings.TrimSpace(DecodeXMLText(raw))
	// Go's encoding/xml rejects encoding="UTF-16" without a custom CharsetReader even after decoding to UTF-8.
	if strings.HasPrefix(text, "<?xml") {
		if end := strings.Index(text, "?>"); end != -1 {
			text = strings.TrimSpace(text[end+2:])
		}
	}
	var t Task
	if err := xml.Unmarshal([]byte(text), &t); err != nil {
		return Task{}, err
	}
	return t, nil
}

func normalizeBoundaryTimeOfDay(sb string) string {
	s := strings.TrimSpace(sb)
	idx := strings.IndexByte(s, 'T')
	if idx == -1 {
		return s
	}
	tod := s[idx+1:]
	if dot := strings.IndexByte(tod, '.'); dot != -1 {
		tod = tod[:dot]
	}
	if z := strings.IndexAny(tod, "Z+-"); z != -1 {
		tod = tod[:z]
	}
	return tod
}

func normalizeTaskForComparison(t Task) Task {
	t.XMLName = xml.Name{}
	t.RegistrationInfo.Author = strings.TrimSpace(t.RegistrationInfo.Author)
	t.RegistrationInfo.Description = strings.TrimSpace(t.RegistrationInfo.Description)
	t.RegistrationInfo.URI = strings.TrimSpace(t.RegistrationInfo.URI)
	for i := range t.Triggers.CalendarTriggers {
		t.Triggers.CalendarTriggers[i].StartBoundary = normalizeBoundaryTimeOfDay(t.Triggers.CalendarTriggers[i].StartBoundary)
	}
	return t
}

// EquivalentManagedXML compares two Task Scheduler XML documents semantically,
// ignoring XML declaration/indentation formatting differences and date-only drift
// in CalendarTrigger StartBoundary values.
func EquivalentManagedXML(existingXML, desiredXML []byte) bool {
	existing, err := parseTaskXML(existingXML)
	if err != nil {
		return false
	}
	desired, err := parseTaskXML(desiredXML)
	if err != nil {
		return false
	}
	return reflect.DeepEqual(
		normalizeTaskForComparison(existing),
		normalizeTaskForComparison(desired),
	)
}

// MonthTag returns the XML element name for month index 1..12.
func MonthTag(m int) string {
	if m < 1 || m > 12 {
		return ""
	}
	return xmlMonthTags[m]
}

// DayTag returns the XML element name for day-of-week index 0..6 (Sunday..Saturday).
func DayTag(d int) string {
	if d < 0 || d > 6 {
		return ""
	}
	return xmlDayTags[d]
}
