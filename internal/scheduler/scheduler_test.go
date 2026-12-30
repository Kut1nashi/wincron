package scheduler

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Kut1nashi/wincron/internal/crontab"
	"github.com/Kut1nashi/wincron/internal/taskxml"
)

func TestSyncDryRunAndPruneWithMemoryBackend(t *testing.T) {
	backend := NewMemoryBackend()
	entries := []crontab.Entry{
		{Name: "job-a", Schedule: "0 9 * * *", Command: "cmd.exe", Args: []string{"/C", "echo a"}},
		{Name: "job-b", Schedule: "*/15 * * * *", Command: "cmd.exe", Args: []string{"/C", "echo b"}},
	}

	// 1. Dry-run should plan 2 creates and leave backend untouched.
	dryRes, err := Sync(backend, entries, SyncOptions{DryRun: true, WincronBinary: "wincron.exe"})
	if err != nil {
		t.Fatalf("dry-run sync failed: %v", err)
	}
	if len(dryRes.Actions) != 2 || dryRes.Actions[0].Action != "create" || dryRes.Actions[1].Action != "create" {
		t.Fatalf("unexpected dry-run actions: %+v", dryRes.Actions)
	}
	list, _ := backend.List()
	if len(list) != 0 {
		t.Fatalf("dry-run mutated backend: got %d tasks", len(list))
	}

	// 2. Real sync creates both tasks.
	res, err := Sync(backend, entries, SyncOptions{WincronBinary: "wincron.exe"})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if len(res.Actions) != 2 {
		t.Fatalf("expected 2 actions, got %d", len(res.Actions))
	}
	list, _ = backend.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 tasks in backend, got %d", len(list))
	}

	// 3. Re-sync with identical entries yields unchanged.
	res2, err := Sync(backend, entries, SyncOptions{WincronBinary: "wincron.exe"})
	if err != nil {
		t.Fatalf("re-sync failed: %v", err)
	}
	for _, a := range res2.Actions {
		if a.Action != "unchanged" {
			t.Errorf("expected unchanged for %s, got %s", a.Name, a.Action)
		}
	}

	// 4. Modify job-a and remove job-b with --prune.
	entriesMod := []crontab.Entry{
		{Name: "job-a", Schedule: "0 10 * * *", Command: "cmd.exe", Args: []string{"/C", "echo a"}},
	}
	res3, err := Sync(backend, entriesMod, SyncOptions{Prune: true, WincronBinary: "wincron.exe"})
	if err != nil {
		t.Fatalf("prune sync failed: %v", err)
	}
	got := make(map[string]string)
	for _, a := range res3.Actions {
		got[a.Name] = a.Action
	}
	if got["job-a"] != "update" {
		t.Errorf("job-a action = %q, want update", got["job-a"])
	}
	if got["job-b"] != "prune" {
		t.Errorf("job-b action = %q, want prune", got["job-b"])
	}
	list, _ = backend.List()
	if len(list) != 1 || list[0].Name != "job-a" {
		t.Fatalf("unexpected tasks after prune: %+v", list)
	}
}

func TestWC06SyncNoPartialApplyOnLateCompileError(t *testing.T) {
	backend := NewMemoryBackend()
	entries := []crontab.Entry{
		{Name: "good-job", Schedule: "0 9 * * *", Command: "cmd.exe"},
		{Name: "bad-job", Schedule: "not-a-cron", Command: "cmd.exe"},
	}

	_, err := Sync(backend, entries, SyncOptions{WincronBinary: "wincron.exe"})
	if err == nil {
		t.Fatal("expected error for invalid schedule in second entry")
	}

	list, _ := backend.List()
	if len(list) != 0 {
		t.Fatalf("expected zero writes on compile failure, got %d tasks: %+v", len(list), list)
	}
}

func TestWC06SyncPruneSkipsUnmanagedAndSubfolderTasks(t *testing.T) {
	backend := NewMemoryBackend()

	manualXML := []byte(`<?xml version="1.0" encoding="UTF-8"?><Task><RegistrationInfo><Author>manual-user</Author><Description>custom task</Description></RegistrationInfo></Task>`)
	if err := backend.CreateOrUpdate("manual-task", manualXML); err != nil {
		t.Fatalf("seed manual-task: %v", err)
	}
	subXML := []byte(`<?xml version="1.0" encoding="UTF-8"?><Task><RegistrationInfo><Author>wincron</Author><Description>wincron [0 9 * * *]</Description></RegistrationInfo></Task>`)
	if err := backend.CreateOrUpdate(`sub\nested-task`, subXML); err != nil {
		t.Fatalf("seed sub\\nested-task: %v", err)
	}

	entries := []crontab.Entry{
		{Name: "managed-job", Schedule: "0 9 * * *", Command: "cmd.exe"},
	}
	res, err := Sync(backend, entries, SyncOptions{Prune: true, WincronBinary: "wincron.exe"})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}

	actions := make(map[string]SyncAction)
	for _, a := range res.Actions {
		actions[a.Name] = a
	}
	if got := actions["manual-task"]; got.Action != "skip-unmanaged" || len(got.Warnings) == 0 {
		t.Errorf("expected skip-unmanaged with warning for manual-task, got %+v", got)
	}
	if _, seen := actions[`sub\nested-task`]; seen {
		t.Errorf("subfolder task should not be included in prune actions")
	}

	// Both manual-task and sub\nested-task must still exist alongside managed-job.
	list, _ := backend.List()
	names := make(map[string]bool)
	for _, info := range list {
		names[info.Name] = true
	}
	for _, want := range []string{"managed-job", "manual-task", `sub\nested-task`} {
		if !names[want] {
			t.Errorf("expected task %q to remain after prune; got %+v", want, list)
		}
	}
}

type failingGetXMLBackend struct {
	*MemoryBackend
	failName string
}

func (f *failingGetXMLBackend) GetXML(name string) ([]byte, error) {
	if name == f.failName {
		return nil, errors.New("simulated GetXML failure")
	}
	return f.MemoryBackend.GetXML(name)
}

func TestWC06SyncPropagatesGetXMLError(t *testing.T) {
	base := NewMemoryBackend()
	_ = base.CreateOrUpdate("job-a", []byte("existing"))
	backend := &failingGetXMLBackend{MemoryBackend: base, failName: "job-a"}

	entries := []crontab.Entry{
		{Name: "job-a", Schedule: "0 9 * * *", Command: "cmd.exe"},
	}
	_, err := Sync(backend, entries, SyncOptions{WincronBinary: "wincron.exe"})
	if err == nil {
		t.Fatal("expected GetXML error to be propagated")
	}
}

func TestWC07SyncCrossDayIdempotentAndDetectsChanges(t *testing.T) {
	backend := NewMemoryBackend()
	day1 := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)

	compiledDay1, err := taskxml.Compile(taskxml.Options{
		Name:          "daily-job",
		Schedule:      "30 8 * * 1-5",
		Command:       "cmd.exe",
		Args:          []string{"/C", "echo ok"},
		Timeout:       5 * time.Minute,
		WincronBinary: "wincron.exe",
		StartBoundary: day1,
	})
	if err != nil {
		t.Fatalf("Compile day1: %v", err)
	}
	if err := backend.CreateOrUpdate("daily-job", compiledDay1.UTF16LE); err != nil {
		t.Fatalf("seed day1 task: %v", err)
	}

	// Sync today with identical config should report unchanged despite different StartBoundary date.
	entriesSame := []crontab.Entry{
		{Name: "daily-job", Schedule: "30 8 * * 1-5", Command: "cmd.exe", Args: []string{"/C", "echo ok"}, Timeout: 5 * time.Minute},
	}
	resSame, err := Sync(backend, entriesSame, SyncOptions{DryRun: true, WincronBinary: "wincron.exe"})
	if err != nil {
		t.Fatalf("sync same failed: %v", err)
	}
	if len(resSame.Actions) != 1 || resSame.Actions[0].Action != "unchanged" {
		t.Fatalf("expected unchanged across days, got %+v", resSame.Actions)
	}

	// Reformatted UTF-8 XML indentation should also report unchanged.
	reformatted := strings.ReplaceAll(compiledDay1.XML, "  ", "    ")
	if err := backend.CreateOrUpdate("daily-job", []byte(reformatted)); err != nil {
		t.Fatalf("seed reformatted task: %v", err)
	}
	resRefmt, err := Sync(backend, entriesSame, SyncOptions{DryRun: true, WincronBinary: "wincron.exe"})
	if err != nil {
		t.Fatalf("sync reformatted failed: %v", err)
	}
	if len(resRefmt.Actions) != 1 || resRefmt.Actions[0].Action != "unchanged" {
		t.Fatalf("expected unchanged for reformatted XML, got %+v", resRefmt.Actions)
	}

	// Changing time, command, or timeout must trigger update.
	changedCases := []struct {
		name  string
		entry crontab.Entry
	}{
		{"time", crontab.Entry{Name: "daily-job", Schedule: "0 9 * * 1-5", Command: "cmd.exe", Args: []string{"/C", "echo ok"}, Timeout: 5 * time.Minute}},
		{"command", crontab.Entry{Name: "daily-job", Schedule: "30 8 * * 1-5", Command: "pwsh.exe", Args: []string{"/C", "echo ok"}, Timeout: 5 * time.Minute}},
		{"timeout", crontab.Entry{Name: "daily-job", Schedule: "30 8 * * 1-5", Command: "cmd.exe", Args: []string{"/C", "echo ok"}, Timeout: 10 * time.Minute}},
		{"cron", crontab.Entry{Name: "daily-job", Schedule: "30 8 * * *", Command: "cmd.exe", Args: []string{"/C", "echo ok"}, Timeout: 5 * time.Minute}},
	}
	for _, tc := range changedCases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Sync(backend, []crontab.Entry{tc.entry}, SyncOptions{DryRun: true, WincronBinary: "wincron.exe"})
			if err != nil {
				t.Fatalf("sync %s failed: %v", tc.name, err)
			}
			if len(res.Actions) != 1 || res.Actions[0].Action != "update" {
				t.Fatalf("expected update for %s change, got %+v", tc.name, res.Actions)
			}
		})
	}
}
