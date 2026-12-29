// Package crontab parses declarative wincron.tab manifests into structured job entries.
package crontab

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Kut1nashi/wincron/internal/cronexpr"
)

// Entry represents a single scheduled job declared in wincron.tab.
type Entry struct {
	Name        string
	Schedule    string
	Command     string
	Args        []string
	Cwd         string
	Timeout     time.Duration
	MaxLogBytes int64
	Raw         bool
	WakeToRun   bool
	Line        int
}

// ParseFile reads and parses a wincron.tab file.
func ParseFile(path string) ([]Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Parse(f)
}

// Parse reads a wincron.tab manifest from an io.Reader interface.
func Parse(r interface{ Read([]byte) (int, error) }) ([]Entry, error) {
	var entries []Entry
	seen := make(map[string]int)

	scanner := bufio.NewScanner(r)
	lineNo := 0
	var pendingMeta map[string]string

	for scanner.Scan() {
		lineNo++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			pendingMeta = nil
			continue
		}

		// Metadata comment right above a job line:
		// # name=daily-backup cwd=E:\data timeout=10m
		if strings.HasPrefix(raw, "#") {
			meta := parseMetaComment(strings.TrimSpace(strings.TrimPrefix(raw, "#")))
			if len(meta) > 0 {
				pendingMeta = meta
			}
			continue
		}

		entry, err := parseJobLine(raw, lineNo, pendingMeta)
		pendingMeta = nil
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		if prev, dup := seen[entry.Name]; dup {
			return nil, fmt.Errorf("line %d: duplicate job name %q (previously defined on line %d)", lineNo, entry.Name, prev)
		}
		seen[entry.Name] = lineNo
		entries = append(entries, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

func parseMetaComment(text string) map[string]string {
	tokens := splitQuoted(text)
	meta := make(map[string]string)
	for _, tok := range tokens {
		k, v, ok := strings.Cut(tok, "=")
		if !ok {
			return nil
		}
		switch strings.ToLower(k) {
		case "name", "cwd", "timeout", "raw", "wake", "max_log_bytes":
			meta[strings.ToLower(k)] = v
		default:
			return nil
		}
	}
	return meta
}

func parseJobLine(line string, lineNo int, meta map[string]string) (Entry, error) {
	tokens := splitQuoted(line)
	if len(tokens) == 0 {
		return Entry{}, fmt.Errorf("empty job line")
	}

	opts := make(map[string]string, len(meta))
	for k, v := range meta {
		opts[k] = v
	}

	idx := 0
	// Allow inline @key=value options before the schedule.
	for idx < len(tokens) && strings.HasPrefix(tokens[idx], "@") && strings.Contains(tokens[idx], "=") {
		kv := strings.TrimPrefix(tokens[idx], "@")
		k, v, _ := strings.Cut(kv, "=")
		opts[strings.ToLower(k)] = v
		idx++
	}
	if idx >= len(tokens) {
		return Entry{}, fmt.Errorf("missing cron schedule")
	}

	var schedule string
	if strings.HasPrefix(tokens[idx], "@") {
		schedule = tokens[idx]
		idx++
	} else {
		if idx+5 > len(tokens) {
			return Entry{}, fmt.Errorf("expected 5-field cron schedule or @macro")
		}
		schedule = strings.Join(tokens[idx:idx+5], " ")
		idx += 5
	}

	if _, err := cronexpr.Parse(schedule); err != nil {
		return Entry{}, fmt.Errorf("invalid cron schedule %q: %w", schedule, err)
	}

	if idx >= len(tokens) {
		return Entry{}, fmt.Errorf("missing command after schedule %q", schedule)
	}

	cmd := tokens[idx]
	args := tokens[idx+1:]

	name := opts["name"]
	if name == "" {
		name = deriveJobName(cmd, lineNo)
	}

	var timeout time.Duration
	if rawTimeout := opts["timeout"]; rawTimeout != "" {
		d, err := time.ParseDuration(rawTimeout)
		if err != nil {
			return Entry{}, fmt.Errorf("invalid timeout %q: %w", rawTimeout, err)
		}
		timeout = d
	}

	var maxLogBytes int64
	if rawMaxLog := opts["max_log_bytes"]; rawMaxLog != "" {
		v, err := strconv.ParseInt(rawMaxLog, 10, 64)
		if err != nil || v <= 0 {
			return Entry{}, fmt.Errorf("invalid max_log_bytes %q", rawMaxLog)
		}
		maxLogBytes = v
	}

	rawMode := strings.EqualFold(opts["raw"], "true") || opts["raw"] == "1"
	wake := strings.EqualFold(opts["wake"], "true") || opts["wake"] == "1"

	return Entry{
		Name:        name,
		Schedule:    schedule,
		Command:     cmd,
		Args:        args,
		Cwd:         opts["cwd"],
		Timeout:     timeout,
		MaxLogBytes: maxLogBytes,
		Raw:         rawMode,
		WakeToRun:   wake,
		Line:        lineNo,
	}, nil
}

func deriveJobName(cmd string, lineNo int) string {
	base := filepath.Base(cmd)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	var b strings.Builder
	for _, r := range strings.ToLower(base) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = "job"
	}
	return fmt.Sprintf("%s-%d", slug, lineNo)
}

// splitQuoted splits a line on whitespace while respecting single/double quotes.
func splitQuoted(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := byte(0)
	inToken := false

	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote != 0 {
			if c == inQuote {
				inQuote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			inToken = true
			continue
		}
		if c == ' ' || c == '\t' {
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		cur.WriteByte(c)
		inToken = true
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out
}

// DefaultSample returns a ready-to-edit wincron.tab example file.
func DefaultSample() string {
	return `# wincron.tab — Declarative Windows scheduled tasks (Unix crontab syntax)
# All jobs are isolated under Windows Task Scheduler folder \wincron\.
# Validate without modifying the system using: wincron sync --file wincron.tab --dry-run

# name=heartbeat timeout=1m
*/15 * * * * cmd.exe /C "echo wincron heartbeat"

# name=weekday-digest cwd=C:\temp timeout=10m
30 8 * * 1-5 powershell.exe -NoProfile -Command "Get-Date -Format o"

# name=startup-check timeout=2m
@logon cmd.exe /C "echo user logon check"
`
}
