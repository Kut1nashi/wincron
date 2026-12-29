package scheduler

import (
	"testing"

	"github.com/Kut1nashi/wincron/internal/crontab"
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
