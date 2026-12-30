// Package runner executes scheduled commands without spawning console windows,
// streams timestamped stdout/stderr into rotating log files, enforces timeouts
// via process-tree cleanup, and records atomic status metadata.
package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultMaxLogBytes is the default log rotation threshold (2 MiB).
	DefaultMaxLogBytes int64 = 2 * 1024 * 1024
	// TimeoutExitCode matches the conventional GNU timeout exit status.
	TimeoutExitCode = 124
)

// ExecOptions configures a single command execution.
type ExecOptions struct {
	Job         string
	Command     string
	Args        []string
	Cwd         string
	Timeout     time.Duration
	LogDir      string
	MaxLogBytes int64
}

// Status is atomically written to <log-dir>/<job>.status.json after every run.
type Status struct {
	Job        string   `json:"job"`
	Command    string   `json:"command"`
	Args       []string `json:"args,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	LastRun    string   `json:"last_run"`
	DurationMs int64    `json:"duration_ms"`
	ExitCode   int      `json:"exit_code"`
	TimedOut   bool     `json:"timed_out"`
	Error      string   `json:"error,omitempty"`
	LogFile    string   `json:"log_file"`
}

// DefaultLogDir returns the default per-user log directory for wincron.
func DefaultLogDir() string {
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, "wincron", "logs")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".wincron", "logs")
	}
	return filepath.Join(home, ".wincron", "logs")
}

// ValidateJobName rejects empty names, traversal segments, and invalid Windows filename chars.
func ValidateJobName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return fmt.Errorf("invalid job name %q", name)
	}
	for _, r := range trimmed {
		if strings.ContainsRune(`\/:*?"<>|`, r) {
			return fmt.Errorf("job name %q contains invalid character %q", name, r)
		}
	}
	return nil
}

// Exec runs the configured command with hidden window flags (on Windows),
// rotating timestamped logging, and process-tree timeout enforcement.
func Exec(opts ExecOptions) (*Status, error) {
	if err := ValidateJobName(opts.Job); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.Command) == "" {
		return nil, fmt.Errorf("command is required")
	}
	logDir := opts.LogDir
	if logDir == "" {
		logDir = DefaultLogDir()
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return nil, fmt.Errorf("create log dir %q: %w", logDir, err)
	}
	maxBytes := opts.MaxLogBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLogBytes
	}

	logPath := filepath.Join(logDir, opts.Job+".log")
	statusPath := filepath.Join(logDir, opts.Job+".status.json")

	logger, err := newRotatingLogger(logPath, maxBytes)
	if err != nil {
		return nil, err
	}
	defer logger.Close()

	start := time.Now().UTC()
	status := &Status{
		Job:     opts.Job,
		Command: opts.Command,
		Args:    opts.Args,
		Cwd:     opts.Cwd,
		LastRun: start.Format(time.RFC3339),
		LogFile: logPath,
	}

	logger.WriteLine("WINCRON", fmt.Sprintf("start cmd=%q args=%q cwd=%q timeout=%s", opts.Command, opts.Args, opts.Cwd, opts.Timeout))

	ctx := context.Background()
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	cmd := exec.Command(opts.Command, opts.Args...)
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	configureHiddenProc(cmd)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		status.ExitCode = 1
		status.Error = err.Error()
		_ = writeStatusAtomic(statusPath, status)
		return status, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		status.ExitCode = 1
		status.Error = err.Error()
		_ = writeStatusAtomic(statusPath, status)
		return status, err
	}

	if err := cmd.Start(); err != nil {
		status.DurationMs = time.Since(start).Milliseconds()
		status.ExitCode = 127
		status.Error = err.Error()
		logger.WriteLine("WINCRON", fmt.Sprintf("start failed: %v", err))
		_ = writeStatusAtomic(statusPath, status)
		return status, err
	}

	// Attach child process to a Win32 Job Object so closing it terminates the whole tree.
	killer, jobErr := attachProcessTree(cmd)
	if jobErr != nil {
		logger.WriteLine("WINCRON", fmt.Sprintf("warning: job object attach failed: %v", jobErr))
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go streamLines(&wg, stdoutPipe, "STDOUT", logger)
	go streamLines(&wg, stderrPipe, "STDERR", logger)

	waitCh := make(chan error, 1)
	go func() {
		wg.Wait()
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	select {
	case waitErr = <-waitCh:
		// Normal completion before timeout.
		if killer != nil {
			_ = killer.Close()
		}
	case <-ctx.Done():
		status.TimedOut = true
		status.ExitCode = TimeoutExitCode
		status.Error = fmt.Sprintf("timed out after %s", opts.Timeout)
		logger.WriteLine("WINCRON", status.Error)
		if killer != nil {
			_ = killer.Terminate()
			_ = killer.Close()
		} else if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		// Give pipes a brief moment to drain after forced termination.
		select {
		case <-waitCh:
		case <-time.After(2 * time.Second):
		}
	}

	status.DurationMs = time.Since(start).Milliseconds()
	if !status.TimedOut && waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			status.ExitCode = exitErr.ExitCode()
		} else {
			status.ExitCode = 1
			status.Error = waitErr.Error()
		}
	}

	logger.WriteLine("WINCRON", fmt.Sprintf("exit code=%d timed_out=%v duration_ms=%d", status.ExitCode, status.TimedOut, status.DurationMs))
	if err := writeStatusAtomic(statusPath, status); err != nil {
		return status, err
	}
	return status, nil
}

const maxLogChunkBytes = 64 * 1024

func streamLines(wg *sync.WaitGroup, r io.Reader, tag string, logger *rotatingLogger) {
	defer wg.Done()
	br := bufio.NewReaderSize(r, maxLogChunkBytes)
	var chunkBuf []byte
	truncated := false
	for {
		frag, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			chunkBuf = append(chunkBuf, frag...)
			if len(chunkBuf) >= maxLogChunkBytes {
				line := strings.TrimRight(string(chunkBuf), "\r\n")
				if !truncated {
					logger.WriteLine(tag, line+" ...[truncated chunk]")
					truncated = true
				} else {
					logger.WriteLine(tag, "...[continued chunk] "+line)
				}
				chunkBuf = chunkBuf[:0]
			}
			continue
		}

		if len(frag) > 0 || len(chunkBuf) > 0 {
			chunkBuf = append(chunkBuf, frag...)
			line := strings.TrimRight(string(chunkBuf), "\r\n")
			if truncated {
				logger.WriteLine(tag, "...[continued chunk] "+line)
				truncated = false
			} else {
				logger.WriteLine(tag, line)
			}
			chunkBuf = chunkBuf[:0]
		}

		if err != nil {
			if !errors.Is(err, io.EOF) {
				logger.WriteLine("WINCRON", fmt.Sprintf("read %s error: %v", strings.ToLower(tag), err))
			}
			return
		}
	}
}

type rotatingLogger struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	file     *os.File
	size     int64
}

func newRotatingLogger(path string, maxBytes int64) (*rotatingLogger, error) {
	l := &rotatingLogger{
		path:     path,
		maxBytes: maxBytes,
	}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *rotatingLogger) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open log %q: %w", l.path, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	l.file = f
	l.size = info.Size()
	return nil
}

func (l *rotatingLogger) rotateLocked() error {
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	backup := l.path + ".1"
	_ = os.Remove(backup)
	if err := os.Rename(l.path, backup); err != nil && !os.IsNotExist(err) {
		return err
	}
	return l.open()
}

func (l *rotatingLogger) WriteLine(tag, msg string) {
	ts := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	line := fmt.Sprintf("%s [%s] %s\n", ts, tag, msg)

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.file == nil {
		if err := l.open(); err != nil {
			return
		}
	}
	if l.size+int64(len(line)) > l.maxBytes && l.size > 0 {
		if err := l.rotateLocked(); err != nil {
			return
		}
	}
	n, _ := l.file.WriteString(line)
	l.size += int64(n)
}

func (l *rotatingLogger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

func writeStatusAtomic(path string, status *Status) error {
	data, err := json.MarshalIndent(status, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// On Windows, Rename fails if destination exists on older Go/filesystems; remove then rename.
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}

// ReadStatus reads <log-dir>/<job>.status.json.
func ReadStatus(logDir, job string) (*Status, error) {
	if err := ValidateJobName(job); err != nil {
		return nil, err
	}
	if logDir == "" {
		logDir = DefaultLogDir()
	}
	data, err := os.ReadFile(filepath.Join(logDir, job+".status.json"))
	if err != nil {
		return nil, err
	}
	var st Status
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// ReadTailLines returns the last n lines from <log-dir>/<job>.log.
func ReadTailLines(logDir, job string, n int) ([]string, error) {
	if err := ValidateJobName(job); err != nil {
		return nil, err
	}
	if logDir == "" {
		logDir = DefaultLogDir()
	}
	if n <= 0 {
		n = 50
	}
	data, err := os.ReadFile(filepath.Join(logDir, job+".log"))
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimRight(string(data), "\r\n")
	if trimmed == "" {
		return nil, nil
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	if len(lines) <= n {
		return lines, nil
	}
	return lines[len(lines)-n:], nil
}
