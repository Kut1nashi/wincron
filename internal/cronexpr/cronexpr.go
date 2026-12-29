// Package cronexpr parses standard 5-field Unix cron expressions and classic
// @-macros, computes upcoming firing times, and renders plain-English explanations.
package cronexpr

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Expression represents a parsed 5-field cron schedule or @reboot/@logon macro.
type Expression struct {
	Raw      string
	IsLogon  bool
	Minutes  Field
	Hours    Field
	DOM      Field
	Months   Field
	DOW      Field
	Macro    string
	Original string
}

// Field stores the normalized bitmap of allowed integer values for one cron field.
type Field struct {
	Raw      string
	Wildcard bool
	Min      int
	Max      int
	Values   []bool
	List     []int
	// Step records N when the raw field is purely "*/N" or "a-b/N".
	Step      int
	RangeLow  int
	RangeHigh int
	IsRange   bool
}

var monthAliases = map[string]int{
	"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4,
	"MAY": 5, "JUN": 6, "JUL": 7, "AUG": 8,
	"SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
}

var dowAliases = map[string]int{
	"SUN": 0, "MON": 1, "TUE": 2, "WED": 3,
	"THU": 4, "FRI": 5, "SAT": 6,
}

var monthNames = []string{
	"", "January", "February", "March", "April", "May", "June",
	"July", "August", "September", "October", "November", "December",
}

var dowNames = []string{
	"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday",
}

var macros = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

// Parse parses a 5-field cron expression or a supported @-macro.
func Parse(expr string) (*Expression, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, fmt.Errorf("cron expression is empty")
	}

	lower := strings.ToLower(trimmed)
	if lower == "@reboot" || lower == "@logon" {
		return &Expression{
			Raw:      trimmed,
			Original: trimmed,
			Macro:    lower,
			IsLogon:  true,
		}, nil
	}

	expanded := trimmed
	macroName := ""
	if strings.HasPrefix(lower, "@") {
		target, ok := macros[lower]
		if !ok {
			return nil, fmt.Errorf("unknown cron macro %q at position 1", trimmed)
		}
		expanded = target
		macroName = lower
	}

	parts := strings.Fields(expanded)
	if len(parts) != 5 {
		return nil, fmt.Errorf("expected 5 fields (minute hour dom month dow), got %d in %q", len(parts), trimmed)
	}

	minF, err := parseField(parts[0], "minute", 1, 0, 59, nil, false)
	if err != nil {
		return nil, err
	}
	hourF, err := parseField(parts[1], "hour", 2, 0, 23, nil, false)
	if err != nil {
		return nil, err
	}
	domF, err := parseField(parts[2], "dom", 3, 1, 31, nil, false)
	if err != nil {
		return nil, err
	}
	monF, err := parseField(parts[3], "month", 4, 1, 12, monthAliases, false)
	if err != nil {
		return nil, err
	}
	dowF, err := parseField(parts[4], "dow", 5, 0, 7, dowAliases, true)
	if err != nil {
		return nil, err
	}

	return &Expression{
		Raw:      expanded,
		Original: trimmed,
		Macro:    macroName,
		Minutes:  minF,
		Hours:    hourF,
		DOM:      domF,
		Months:   monF,
		DOW:      dowF,
	}, nil
}

func parseField(raw, name string, pos, minVal, maxVal int, aliases map[string]int, isDOW bool) (Field, error) {
	if raw == "" {
		return Field{}, fmt.Errorf("field %s (pos %d): empty token", name, pos)
	}

	normMax := maxVal
	if isDOW {
		normMax = 6
	}
	values := make([]bool, normMax+1)
	f := Field{
		Raw:    raw,
		Min:    minVal,
		Max:    normMax,
		Values: values,
	}

	segments := strings.Split(raw, ",")
	if len(segments) == 1 && raw == "*" {
		f.Wildcard = true
		for i := minVal; i <= normMax; i++ {
			values[i] = true
		}
		f.List = collectValues(values)
		return f, nil
	}

	// Capture simple single-segment step/range metadata for Explain() and Task XML compilation.
	if len(segments) == 1 {
		stepParts := strings.Split(raw, "/")
		if len(stepParts) == 2 {
			step, err := strconv.Atoi(stepParts[1])
			if err == nil && step > 0 {
				f.Step = step
			}
			if stepParts[0] == "*" {
				f.RangeLow = minVal
				f.RangeHigh = normMax
				f.IsRange = true
			} else if strings.Contains(stepParts[0], "-") {
				bounds := strings.SplitN(stepParts[0], "-", 2)
				lo, err1 := parseAtom(bounds[0], minVal, maxVal, aliases)
				hi, err2 := parseAtom(bounds[1], minVal, maxVal, aliases)
				if err1 == nil && err2 == nil && lo <= hi {
					if isDOW && lo == 7 {
						lo = 0
					}
					if isDOW && hi == 7 {
						hi = 6
					}
					f.RangeLow = lo
					f.RangeHigh = hi
					f.IsRange = true
				}
			}
		} else if len(stepParts) == 1 && strings.Contains(raw, "-") {
			bounds := strings.SplitN(raw, "-", 2)
			lo, err1 := parseAtom(bounds[0], minVal, maxVal, aliases)
			hi, err2 := parseAtom(bounds[1], minVal, maxVal, aliases)
			if err1 == nil && err2 == nil && lo <= hi {
				if isDOW && lo == 7 {
					lo = 0
				}
				if isDOW && hi == 7 {
					hi = 6
				}
				f.RangeLow = lo
				f.RangeHigh = hi
				f.IsRange = true
			}
		}
	}

	for _, seg := range segments {
		if seg == "" {
			return Field{}, fmt.Errorf("field %s (pos %d): empty list item in %q", name, pos, raw)
		}

		step := 1
		rangePart := seg
		if slashParts := strings.Split(seg, "/"); len(slashParts) == 2 {
			rangePart = slashParts[0]
			if slashParts[1] == "" {
				return Field{}, fmt.Errorf("field %s (pos %d): missing step value in %q", name, pos, seg)
			}
			s, err := strconv.Atoi(slashParts[1])
			if err != nil || s <= 0 {
				return Field{}, fmt.Errorf("field %s (pos %d): invalid step %q in %q", name, pos, slashParts[1], seg)
			}
			maxStep := maxVal - minVal
			if s > maxStep {
				return Field{}, fmt.Errorf("field %s (pos %d): step %d exceeds field span %d", name, pos, s, maxStep)
			}
			step = s
		} else if len(slashParts) > 2 {
			return Field{}, fmt.Errorf("field %s (pos %d): invalid token %q", name, pos, seg)
		}

		var start, end int
		switch {
		case rangePart == "*":
			start, end = minVal, maxVal
			if isDOW {
				// Avoid wrapping 7 to 0 twice for */step unless needed.
				end = 6
			}
		case strings.Contains(rangePart, "-"):
			bounds := strings.Split(rangePart, "-")
			if len(bounds) != 2 {
				return Field{}, fmt.Errorf("field %s (pos %d): invalid range %q", name, pos, rangePart)
			}
			var err error
			start, err = parseAtom(bounds[0], minVal, maxVal, aliases)
			if err != nil {
				return Field{}, fmt.Errorf("field %s (pos %d): %w", name, pos, err)
			}
			end, err = parseAtom(bounds[1], minVal, maxVal, aliases)
			if err != nil {
				return Field{}, fmt.Errorf("field %s (pos %d): %w", name, pos, err)
			}
			if start > end {
				return Field{}, fmt.Errorf("field %s (pos %d): range start %d exceeds end %d in %q", name, pos, start, end, rangePart)
			}
		default:
			v, err := parseAtom(rangePart, minVal, maxVal, aliases)
			if err != nil {
				return Field{}, fmt.Errorf("field %s (pos %d): %w", name, pos, err)
			}
			start = v
			if strings.Contains(seg, "/") {
				end = maxVal
				if isDOW {
					end = 6
				}
			} else {
				end = v
			}
		}

		for v := start; v <= end; v += step {
			nv := v
			if isDOW && nv == 7 {
				nv = 0
			}
			values[nv] = true
		}
	}

	f.List = collectValues(values)
	if len(f.List) == 0 {
		return Field{}, fmt.Errorf("field %s (pos %d): no valid values in %q", name, pos, raw)
	}
	return f, nil
}

func parseAtom(tok string, minVal, maxVal int, aliases map[string]int) (int, error) {
	if tok == "" {
		return 0, fmt.Errorf("empty value")
	}
	upper := strings.ToUpper(tok)
	if aliases != nil {
		if v, ok := aliases[upper]; ok {
			return v, nil
		}
	}
	n, err := strconv.Atoi(tok)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", tok)
	}
	if n < minVal || n > maxVal {
		return 0, fmt.Errorf("value %d out of range [%d-%d]", n, minVal, maxVal)
	}
	return n, nil
}

func collectValues(bitmap []bool) []int {
	var out []int
	for i, ok := range bitmap {
		if ok {
			out = append(out, i)
		}
	}
	sort.Ints(out)
	return out
}

// Next returns the next n firing times strictly after from (at minute precision).
// For @reboot/@logon expressions, it returns an empty slice.
func (e *Expression) Next(from time.Time, n int) []time.Time {
	if e.IsLogon || n <= 0 {
		return nil
	}

	loc := from.Location()
	// Start at the next whole minute strictly after from.
	cur := time.Date(from.Year(), from.Month(), from.Day(), from.Hour(), from.Minute(), 0, 0, loc).Add(time.Minute)
	maxYear := from.Year() + 100

	var results []time.Time
	for len(results) < n && cur.Year() <= maxYear {
		if !e.Months.Values[int(cur.Month())] {
			cur = time.Date(cur.Year(), cur.Month()+1, 1, 0, 0, 0, 0, loc)
			continue
		}
		if !e.matchesDay(cur) {
			cur = time.Date(cur.Year(), cur.Month(), cur.Day()+1, 0, 0, 0, 0, loc)
			continue
		}
		if !e.Hours.Values[cur.Hour()] {
			cur = time.Date(cur.Year(), cur.Month(), cur.Day(), cur.Hour()+1, 0, 0, 0, loc)
			continue
		}
		if !e.Minutes.Values[cur.Minute()] {
			cur = cur.Add(time.Minute)
			continue
		}
		results = append(results, cur)
		cur = cur.Add(time.Minute)
	}
	return results
}

// matchesDay implements standard Unix cron DOM/DOW semantics:
// if both DOM and DOW are restricted, either matching triggers execution.
func (e *Expression) matchesDay(t time.Time) bool {
	domMatch := e.DOM.Values[t.Day()]
	dowMatch := e.DOW.Values[int(t.Weekday())]
	if !e.DOM.Wildcard && !e.DOW.Wildcard {
		return domMatch || dowMatch
	}
	return domMatch && dowMatch
}

// Explain returns a concise, human-readable English description of the schedule.
func (e *Expression) Explain() string {
	if e.IsLogon {
		return "At user logon"
	}

	var parts []string
	// Time portion (minute + hour).
	timePart := explainTime(e.Minutes, e.Hours)
	parts = append(parts, timePart)

	// Day/month portion.
	hasDOM := !e.DOM.Wildcard
	hasDOW := !e.DOW.Wildcard
	hasMonth := !e.Months.Wildcard

	if !hasDOM && !hasDOW && !hasMonth {
		if e.Minutes.Step > 0 && e.Hours.Wildcard {
			// "Every 15 minutes" stands cleanly without "daily".
			return timePart
		}
		if e.Minutes.Raw == "0" && e.Hours.Wildcard {
			return "Every hour on the hour"
		}
		if len(e.Minutes.List) == 1 && len(e.Hours.List) == 1 {
			return timePart + " daily"
		}
		return timePart
	}

	if hasDOM && hasDOW {
		parts = append(parts, fmt.Sprintf("on %s or %s", explainDOM(e.DOM), explainDOW(e.DOW)))
	} else if hasDOM {
		parts = append(parts, "on "+explainDOM(e.DOM))
	} else if hasDOW {
		parts = append(parts, explainDOW(e.DOW))
	}

	if hasMonth {
		parts = append(parts, "in "+explainMonths(e.Months))
	}

	return strings.Join(parts, ", ")
}

func explainTime(m, h Field) string {
	// Single minute & single hour: "At 21:00"
	if len(m.List) == 1 && len(h.List) == 1 {
		return fmt.Sprintf("At %02d:%02d", h.List[0], m.List[0])
	}

	// Minute step with wildcard hour: "Every 15 minutes"
	if m.Step > 0 && m.RangeLow == 0 && m.RangeHigh == 59 && h.Wildcard {
		if m.Step == 1 {
			return "Every minute"
		}
		return fmt.Sprintf("Every %d minutes", m.Step)
	}

	// Minute step with hour range or list: "Every 15 minutes between 09:00 and 18:59"
	if m.Step > 0 && m.RangeLow == 0 && m.RangeHigh == 59 && !h.Wildcard {
		unit := fmt.Sprintf("Every %d minutes", m.Step)
		if m.Step == 1 {
			unit = "Every minute"
		}
		return unit + " " + explainHourScope(h)
	}

	// All minutes
	if m.Wildcard {
		if h.Wildcard {
			return "Every minute"
		}
		return "Every minute " + explainHourScope(h)
	}

	// Single minute, multiple/all hours
	if len(m.List) == 1 {
		if h.Wildcard {
			if m.List[0] == 0 {
				return "Every hour on the hour"
			}
			return fmt.Sprintf("At minute %d past every hour", m.List[0])
		}
		return fmt.Sprintf("At minute %d past the hour, %s", m.List[0], explainHourScope(h))
	}

	// Multiple minutes
	minDesc := fmt.Sprintf("At minutes %s past the hour", joinInts(m.List))
	if h.Wildcard {
		return minDesc
	}
	return minDesc + ", " + explainHourScope(h)
}

func explainHourScope(h Field) string {
	if h.IsRange && h.Step == 0 {
		return fmt.Sprintf("between %02d:00 and %02d:59", h.RangeLow, h.RangeHigh)
	}
	if h.Step > 0 && h.RangeLow == 0 && h.RangeHigh == 23 {
		return fmt.Sprintf("every %d hours", h.Step)
	}
	if len(h.List) == 1 {
		return fmt.Sprintf("during hour %02d:00-%02d:59", h.List[0], h.List[0])
	}
	formatted := make([]string, len(h.List))
	for i, v := range h.List {
		formatted[i] = fmt.Sprintf("%02d", v)
	}
	return "during hours " + joinStrings(formatted)
}

func explainDOM(d Field) string {
	if len(d.List) == 1 {
		return fmt.Sprintf("day %d of the month", d.List[0])
	}
	if d.IsRange && d.Step == 0 {
		return fmt.Sprintf("days %d through %d of the month", d.RangeLow, d.RangeHigh)
	}
	if d.Step > 0 && d.RangeLow == 1 && d.RangeHigh == 31 {
		return fmt.Sprintf("every %d days of the month", d.Step)
	}
	return "days " + joinInts(d.List) + " of the month"
}

func explainDOW(d Field) string {
	if d.IsRange && d.Step == 0 && d.RangeLow >= 0 && d.RangeHigh <= 6 {
		return fmt.Sprintf("%s through %s", dowNames[d.RangeLow], dowNames[d.RangeHigh])
	}
	names := make([]string, len(d.List))
	for i, v := range d.List {
		names[i] = dowNames[v]
	}
	return joinStrings(names)
}

func explainMonths(m Field) string {
	if m.IsRange && m.Step == 0 && m.RangeLow >= 1 && m.RangeHigh <= 12 {
		return fmt.Sprintf("%s through %s", monthNames[m.RangeLow], monthNames[m.RangeHigh])
	}
	names := make([]string, len(m.List))
	for i, v := range m.List {
		names[i] = monthNames[v]
	}
	return joinStrings(names)
}

func joinInts(vals []int) string {
	parts := make([]string, len(vals))
	for i, v := range vals {
		parts[i] = strconv.Itoa(v)
	}
	return joinStrings(parts)
}

func joinStrings(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " and " + parts[1]
	default:
		return strings.Join(parts[:len(parts)-1], ", ") + ", and " + parts[len(parts)-1]
	}
}
