// Package cli implements the wincron command-line interface.
package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Kut1nashi/wincron/internal/cronexpr"
	"github.com/Kut1nashi/wincron/internal/crontab"
	"github.com/Kut1nashi/wincron/internal/runner"
	"github.com/Kut1nashi/wincron/internal/scheduler"
	"github.com/Kut1nashi/wincron/internal/taskxml"
)

// Version is injected at build time via -ldflags.
var Version = "0.1.0"

// Run executes the CLI and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer, backend scheduler.SchedulerBackend) int {
	if backend == nil {
		backend = &scheduler.SchtasksBackend{}
	}
	if len(args) == 0 {
		printHelp(stdout)
		return 0
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "explain":
		return cmdExplain(rest, stdout, stderr)
	case "next":
		return cmdNext(rest, stdout, stderr)
	case "compile":
		return cmdCompile(rest, stdout, stderr)
	case "init":
		return cmdInit(rest, stdout, stderr)
	case "sync":
		return cmdSync(rest, stdout, stderr, backend)
	case "list":
		return cmdList(rest, stdout, stderr, backend)
	case "logs":
		return cmdLogs(rest, stdout, stderr)
	case "exec":
		return cmdExec(rest, stdout, stderr)
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "wincron %s\n", Version)
		return 0
	case "help", "--help", "-h":
		printHelp(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "wincron: unknown command %q\n\n", sub)
		printHelp(stderr)
		return 2
	}
}

func printHelp(w io.Writer) {
	fmt.Fprint(w, `wincron - Unix-style crontab CLI & Task Scheduler 2.0 XML compiler for Windows

Usage:
  wincron <command> [flags] [-- command args...]

Commands:
  explain "<expr>"       Explain a cron expression and preview the next 5 runs
  next "<expr>"          Print upcoming firing times (--count, --json)
  compile                Compile a cron schedule into Task Scheduler 2.0 XML
  init                   Generate a sample wincron.tab manifest
  sync                   Reconcile wincron.tab with \wincron\ tasks (--dry-run, --prune, --json)
  list                   List managed tasks under \wincron\ (--json)
  logs <job>             Inspect rotating job logs or status (--tail, --status)
  exec --job <name>      Run a command with CREATE_NO_WINDOW, Job Object timeout & log rotation
  version                Print version
  help                   Show this help
`)
}

func cmdExplain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: wincron explain \"<cron-expression>\"")
		return 2
	}
	raw := strings.Join(args, " ")
	expr, err := cronexpr.Parse(raw)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	fmt.Fprintf(stdout, "Expression : %s\n", expr.Original)
	fmt.Fprintf(stdout, "Description: %s\n", expr.Explain())
	if expr.IsLogon {
		fmt.Fprintln(stdout, "Next runs  : triggered at user logon")
		return 0
	}
	next := expr.Next(time.Now(), 5)
	if len(next) == 0 {
		fmt.Fprintln(stdout, "Next runs  : (none within 100 years)")
		return 0
	}
	fmt.Fprintln(stdout, "Next 5 runs:")
	for _, t := range next {
		fmt.Fprintf(stdout, "  - %s\n", t.Format("2006-01-02 15:04:05 Mon"))
	}
	return 0
}

func cmdNext(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("next", flag.ContinueOnError)
	fs.SetOutput(stderr)
	count := fs.Int("count", 10, "number of upcoming firing times")
	asJSON := fs.Bool("json", false, "output as JSON")
	if err := parseInterspersed(fs, args); err != nil {
		return 2
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "usage: wincron next \"<cron-expression>\" [--count 10] [--json]")
		return 2
	}
	raw := strings.Join(fs.Args(), " ")
	expr, err := cronexpr.Parse(raw)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	times := expr.Next(time.Now(), *count)
	if *asJSON {
		out := make([]string, 0, len(times))
		for _, t := range times {
			out = append(out, t.Format(time.RFC3339))
		}
		return writeJSON(stdout, stderr, out)
	}
	if expr.IsLogon {
		fmt.Fprintln(stdout, "At user logon")
		return 0
	}
	for _, t := range times {
		fmt.Fprintln(stdout, t.Format("2006-01-02 15:04:05 Mon"))
	}
	return 0
}

func cmdCompile(args []string, stdout, stderr io.Writer) int {
	flagArgs, cmdArgs := splitDoubleDash(args)
	fs := flag.NewFlagSet("compile", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "job name")
	schedule := fs.String("schedule", "", "5-field cron expression or @macro")
	cwd := fs.String("cwd", "", "working directory")
	timeoutStr := fs.String("timeout", "", "execution timeout duration (e.g. 10m)")
	logDir := fs.String("log-dir", "", "log directory for wincron exec")
	raw := fs.Bool("raw", false, "invoke command directly instead of wrapping with wincron exec")
	wake := fs.Bool("wake", false, "set WakeToRun=true")
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if len(cmdArgs) == 0 {
		fmt.Fprintln(stderr, "usage: wincron compile --name <job> --schedule \"<expr>\" [--cwd <dir>] [--raw] -- <cmd> [args...]")
		return 2
	}

	var timeout time.Duration
	if *timeoutStr != "" {
		d, err := time.ParseDuration(*timeoutStr)
		if err != nil {
			fmt.Fprintf(stderr, "error: invalid --timeout %q: %v\n", *timeoutStr, err)
			return 2
		}
		timeout = d
	}

	exePath, _ := os.Executable()
	res, err := taskxml.Compile(taskxml.Options{
		Name:          *name,
		Schedule:      *schedule,
		Command:       cmdArgs[0],
		Args:          cmdArgs[1:],
		Cwd:           *cwd,
		Timeout:       timeout,
		LogDir:        *logDir,
		Raw:           *raw,
		WakeToRun:     *wake,
		WincronBinary: exePath,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "warning: %s\n", w)
	}
	fmt.Fprint(stdout, res.XML)
	return 0
}

func cmdInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("file", "wincron.tab", "target manifest file path")
	force := fs.Bool("force", false, "overwrite existing file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*force {
		if _, err := os.Stat(*file); err == nil {
			fmt.Fprintf(stderr, "error: %s already exists (use --force to overwrite)\n", *file)
			return 1
		}
	}
	if err := os.WriteFile(*file, []byte(crontab.DefaultSample()), 0o644); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Created %s\n", *file)
	return 0
}

func cmdSync(args []string, stdout, stderr io.Writer, backend scheduler.SchedulerBackend) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("file", "wincron.tab", "path to wincron.tab")
	dryRun := fs.Bool("dry-run", false, "plan changes without modifying Task Scheduler")
	prune := fs.Bool("prune", false, "delete tasks under \\wincron\\ not present in the file")
	logDir := fs.String("log-dir", "", "default log directory")
	asJSON := fs.Bool("json", false, "output as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	entries, err := crontab.ParseFile(*file)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	exePath, _ := os.Executable()
	res, err := scheduler.Sync(backend, entries, scheduler.SyncOptions{
		DryRun:        *dryRun,
		Prune:         *prune,
		LogDir:        *logDir,
		WincronBinary: exePath,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, res)
	}

	mode := "applied"
	if res.DryRun {
		mode = "dry-run"
	}
	fmt.Fprintf(stdout, "Sync (%s): %d task(s)\n", mode, len(res.Actions))
	for _, a := range res.Actions {
		if a.Schedule != "" {
			fmt.Fprintf(stdout, "  [%-9s] %s (%s)\n", a.Action, a.Name, a.Schedule)
		} else {
			fmt.Fprintf(stdout, "  [%-9s] %s\n", a.Action, a.Name)
		}
		for _, w := range a.Warnings {
			fmt.Fprintf(stdout, "              warning: %s\n", w)
		}
	}
	return 0
}

func cmdList(args []string, stdout, stderr io.Writer, backend scheduler.SchedulerBackend) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "output as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	tasks, err := backend.List()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		return writeJSON(stdout, stderr, tasks)
	}
	if len(tasks) == 0 {
		fmt.Fprintln(stdout, "No managed tasks under \\wincron\\")
		return 0
	}
	for _, t := range tasks {
		fmt.Fprintf(stdout, "%-24s %-12s %s\n", t.Name, t.Status, t.URI)
	}
	return 0
}

func cmdLogs(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	tail := fs.Int("tail", 50, "number of log lines to display")
	showStatus := fs.Bool("status", false, "print last run status JSON")
	logDir := fs.String("log-dir", "", "log directory")
	if err := parseInterspersed(fs, args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: wincron logs <job> [--tail 50] [--status] [--log-dir <dir>]")
		return 2
	}
	job := fs.Arg(0)
	if *showStatus {
		st, err := runner.ReadStatus(*logDir, job)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		return writeJSON(stdout, stderr, st)
	}
	lines, err := runner.ReadTailLines(*logDir, job, *tail)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	for _, line := range lines {
		fmt.Fprintln(stdout, line)
	}
	return 0
}

func cmdExec(args []string, stdout, stderr io.Writer) int {
	flagArgs, cmdArgs := splitDoubleDash(args)
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	fs.SetOutput(stderr)
	job := fs.String("job", "", "job name")
	cwd := fs.String("cwd", "", "working directory")
	timeoutStr := fs.String("timeout", "", "timeout duration (e.g. 5m)")
	logDir := fs.String("log-dir", "", "log directory")
	maxBytes := fs.Int64("max-log-bytes", runner.DefaultMaxLogBytes, "rotate log after this many bytes")
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if *job == "" || len(cmdArgs) == 0 {
		fmt.Fprintln(stderr, "usage: wincron exec --job <name> [--cwd <dir>] [--timeout <dur>] [--log-dir <dir>] -- <cmd> [args...]")
		return 2
	}

	var timeout time.Duration
	if *timeoutStr != "" {
		d, err := time.ParseDuration(*timeoutStr)
		if err != nil {
			fmt.Fprintf(stderr, "error: invalid --timeout %q: %v\n", *timeoutStr, err)
			return 2
		}
		timeout = d
	}

	st, err := runner.Exec(runner.ExecOptions{
		Job:         *job,
		Command:     cmdArgs[0],
		Args:        cmdArgs[1:],
		Cwd:         *cwd,
		Timeout:     timeout,
		LogDir:      *logDir,
		MaxLogBytes: *maxBytes,
	})
	if err != nil && st == nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return st.ExitCode
}

func splitDoubleDash(args []string) (flags []string, cmd []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

// parseInterspersed parses Go flag.FlagSet flags even when they appear after
// positional arguments (e.g. `wincron next "0 21 * * *" --count 3 --json`).
func parseInterspersed(fs *flag.FlagSet, args []string) error {
	var flags, positional []string
	boolFlags := make(map[string]bool)
	fs.VisitAll(func(f *flag.Flag) {
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			boolFlags[f.Name] = true
		}
	})

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flags = append(flags, a)
			name := strings.TrimLeft(a, "-")
			if strings.Contains(name, "=") {
				continue
			}
			if !boolFlags[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positional = append(positional, a)
	}
	return fs.Parse(append(flags, positional...))
}

func writeJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}
