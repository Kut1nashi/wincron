package runner

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExecSuccessAndStatus(t *testing.T) {
	dir := t.TempDir()
	st, err := Exec(ExecOptions{
		Job:     "hello",
		Command: "cmd.exe",
		Args:    []string{"/C", "echo hello-wincron && echo err-line 1>&2"},
		LogDir:  dir,
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
	if st.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0 (err=%s)", st.ExitCode, st.Error)
	}
	if st.TimedOut {
		t.Fatalf("unexpected TimedOut=true")
	}

	logData, err := os.ReadFile(filepath.Join(dir, "hello.log"))
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	logStr := string(logData)
	if !strings.Contains(logStr, "[STDOUT] hello-wincron") {
		t.Errorf("missing stdout line in log:\n%s", logStr)
	}
	if !strings.Contains(logStr, "[STDERR] err-line") {
		t.Errorf("missing stderr line in log:\n%s", logStr)
	}

	readSt, err := ReadStatus(dir, "hello")
	if err != nil {
		t.Fatalf("ReadStatus: %v", err)
	}
	if readSt.Job != "hello" || readSt.ExitCode != 0 {
		t.Errorf("unexpected status: %+v", readSt)
	}
}

func TestExecLogRotation(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 6; i++ {
		_, err := Exec(ExecOptions{
			Job:         "rotate-job",
			Command:     "cmd.exe",
			Args:        []string{"/C", "echo 0123456789abcdefghijklmnopqrstuvwxyz0123456789"},
			LogDir:      dir,
			MaxLogBytes: 200,
			Timeout:     10 * time.Second,
		})
		if err != nil {
			t.Fatalf("Exec #%d failed: %v", i, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "rotate-job.log.1")); err != nil {
		t.Fatalf("expected rotated backup log.1 to exist: %v", err)
	}
}

func TestExecTimeoutReturns124(t *testing.T) {
	dir := t.TempDir()
	start := time.Now()
	st, err := Exec(ExecOptions{
		Job:     "slow-job",
		Command: "cmd.exe",
		Args:    []string{"/C", "ping -n 15 127.0.0.1 >nul"},
		LogDir:  dir,
		Timeout: 1 * time.Second,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Exec returned unexpected error: %v", err)
	}
	if !st.TimedOut {
		t.Fatalf("expected TimedOut=true")
	}
	if st.ExitCode != TimeoutExitCode {
		t.Fatalf("ExitCode = %d, want %d", st.ExitCode, TimeoutExitCode)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("timeout took too long to kill process tree: %v", elapsed)
	}
}

func TestWC03StreamLinesLargeLineNoDeadlock(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "huge.log")
	logger, err := newRotatingLogger(logPath, 10*1024*1024)
	if err != nil {
		t.Fatalf("newRotatingLogger: %v", err)
	}
	defer logger.Close()

	pr, pw := io.Pipe()
	var wg sync.WaitGroup
	wg.Add(1)
	go streamLines(&wg, pr, "STDOUT", logger)

	done := make(chan struct{})
	go func() {
		defer close(done)
		big := strings.Repeat("A", 1536*1024) + "\n" // 1.5 MiB single line
		if _, err := io.WriteString(pw, big); err != nil {
			t.Errorf("write big line: %v", err)
		}
		// Sentinel trailer without trailing newline.
		if _, err := io.WriteString(pw, "SENTINEL_TRAILER_EOF"); err != nil {
			t.Errorf("write trailer: %v", err)
		}
		_ = pw.Close()
		wg.Wait()
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("streamLines deadlocked on >1.5 MiB single line")
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "...[truncated chunk]") {
		t.Errorf("expected truncated chunk marker in log")
	}
	if !strings.Contains(content, "...[continued chunk]") {
		t.Errorf("expected continued chunk marker in log")
	}
	if !strings.Contains(content, "SENTINEL_TRAILER_EOF") {
		t.Errorf("expected sentinel trailer without newline to be logged")
	}
}
