package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kut1nashi/wincron/internal/scheduler"
)

func TestCLIExplainNextCompile(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run([]string{"explain", "*/15 9-18 * * 1-5"}, &out, &errBuf, scheduler.NewMemoryBackend()); code != 0 {
		t.Fatalf("explain exit %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Every 15 minutes between 09:00 and 18:59, Monday through Friday") {
		t.Errorf("unexpected explain output:\n%s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"next", "--count", "3", "--json", "0 21 * * *"}, &out, &errBuf, scheduler.NewMemoryBackend()); code != 0 {
		t.Fatalf("next exit %d: %s", code, errBuf.String())
	}
	var times []string
	if err := json.Unmarshal(out.Bytes(), &times); err != nil || len(times) != 3 {
		t.Fatalf("unexpected next JSON: %s (err=%v)", out.String(), err)
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"compile", "--name", "demo", "--schedule", "0 21 * * *", "--", "cmd.exe", "/C", "echo hi"}, &out, &errBuf, scheduler.NewMemoryBackend()); code != 0 {
		t.Fatalf("compile exit %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `<URI>\wincron\demo</URI>`) {
		t.Errorf("missing expected URI in compiled XML:\n%s", out.String())
	}
}

func TestCLIInitSyncList(t *testing.T) {
	dir := t.TempDir()
	tabPath := filepath.Join(dir, "wincron.tab")
	backend := scheduler.NewMemoryBackend()

	var out, errBuf bytes.Buffer
	if code := Run([]string{"init", "--file", tabPath}, &out, &errBuf, backend); code != 0 {
		t.Fatalf("init exit %d: %s", code, errBuf.String())
	}
	if _, err := os.Stat(tabPath); err != nil {
		t.Fatalf("wincron.tab not created: %v", err)
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"sync", "--file", tabPath, "--dry-run", "--json"}, &out, &errBuf, backend); code != 0 {
		t.Fatalf("sync dry-run exit %d: %s", code, errBuf.String())
	}
	var res scheduler.SyncResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || !res.DryRun || len(res.Actions) == 0 {
		t.Fatalf("unexpected sync dry-run JSON: %s (err=%v)", out.String(), err)
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"sync", "--file", tabPath}, &out, &errBuf, backend); code != 0 {
		t.Fatalf("sync exit %d: %s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"list"}, &out, &errBuf, backend); code != 0 {
		t.Fatalf("list exit %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "heartbeat") {
		t.Errorf("expected heartbeat in list output:\n%s", out.String())
	}
}

func TestCLITrailingFlags(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run([]string{"next", "0 21 * * *", "--count", "3", "--json"}, &out, &errBuf, scheduler.NewMemoryBackend()); code != 0 {
		t.Fatalf("next with trailing flags exit %d: %s", code, errBuf.String())
	}
	var times []string
	if err := json.Unmarshal(out.Bytes(), &times); err != nil || len(times) != 3 {
		t.Fatalf("unexpected next JSON: %s (err=%v)", out.String(), err)
	}
}
