// Package scheduler abstracts Windows Task Scheduler operations behind
// SchedulerBackend so sync/diff/prune workflows remain strictly isolated under
// \wincron\ and fully testable in memory without touching the host scheduler.
package scheduler

import (
	"bytes"
	"encoding/binary"
	"encoding/csv"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/Kut1nashi/wincron/internal/crontab"
	"github.com/Kut1nashi/wincron/internal/runner"
	"github.com/Kut1nashi/wincron/internal/taskxml"
)

// TaskInfo describes a scheduled task under \wincron\.
type TaskInfo struct {
	Name   string `json:"name"`
	URI    string `json:"uri"`
	Status string `json:"status,omitempty"`
	XML    []byte `json:"-"`
}

// SchedulerBackend abstracts Task Scheduler CRUD operations.
type SchedulerBackend interface {
	List() ([]TaskInfo, error)
	GetXML(name string) ([]byte, error)
	CreateOrUpdate(name string, xmlUTF16LE []byte) error
	Delete(name string) error
	Run(name string) error
}

// SyncOptions controls declarative sync behavior.
type SyncOptions struct {
	DryRun        bool
	Prune         bool
	LogDir        string
	WincronBinary string
}

// SyncAction describes a single planned or applied change.
type SyncAction struct {
	Name     string   `json:"name"`
	Action   string   `json:"action"` // create, update, unchanged, prune
	Schedule string   `json:"schedule,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// SyncResult summarizes the outcome of a Sync operation.
type SyncResult struct {
	DryRun  bool         `json:"dry_run"`
	Actions []SyncAction `json:"actions"`
}

// Sync reconciles desired crontab entries with tasks managed under \wincron\.
func Sync(backend SchedulerBackend, entries []crontab.Entry, opts SyncOptions) (*SyncResult, error) {
	existingList, err := backend.List()
	if err != nil {
		return nil, fmt.Errorf("list managed tasks: %w", err)
	}
	existing := make(map[string]TaskInfo, len(existingList))
	for _, info := range existingList {
		existing[info.Name] = info
	}

	desired := make(map[string]bool, len(entries))
	type syncPlan struct {
		entry    crontab.Entry
		compiled *taskxml.Result
		action   string
	}

	// Phase 1: compile, validate, and diff all entries in memory before any writes.
	plans := make([]syncPlan, 0, len(entries))
	for _, e := range entries {
		desired[e.Name] = true
		compiled, err := taskxml.Compile(taskxml.Options{
			Name:          e.Name,
			Schedule:      e.Schedule,
			Command:       e.Command,
			Args:          e.Args,
			Cwd:           e.Cwd,
			Timeout:       e.Timeout,
			LogDir:        opts.LogDir,
			MaxLogBytes:   e.MaxLogBytes,
			Raw:           e.Raw,
			WakeToRun:     e.WakeToRun,
			WincronBinary: opts.WincronBinary,
		})
		if err != nil {
			return nil, fmt.Errorf("compile job %q: %w", e.Name, err)
		}

		_, exists := existing[e.Name]
		action := "create"
		if exists {
			curXML, err := backend.GetXML(e.Name)
			if err != nil {
				return nil, fmt.Errorf("read existing task %q: %w", e.Name, err)
			}
			if bytes.Equal(curXML, compiled.UTF16LE) {
				action = "unchanged"
			} else {
				action = "update"
			}
		}

		plans = append(plans, syncPlan{
			entry:    e,
			compiled: compiled,
			action:   action,
		})
	}

	res := &SyncResult{DryRun: opts.DryRun}

	// Phase 2: apply planned writes.
	for _, p := range plans {
		if !opts.DryRun && (p.action == "create" || p.action == "update") {
			if err := backend.CreateOrUpdate(p.entry.Name, p.compiled.UTF16LE); err != nil {
				return nil, fmt.Errorf("%s task %q: %w", p.action, p.entry.Name, err)
			}
		}

		res.Actions = append(res.Actions, SyncAction{
			Name:     p.entry.Name,
			Action:   p.action,
			Schedule: p.entry.Schedule,
			Warnings: p.compiled.Warnings,
		})
	}

	if opts.Prune {
		var toDelete []string
		for name := range existing {
			if !desired[name] && !strings.Contains(name, `\`) {
				toDelete = append(toDelete, name)
			}
		}
		sort.Strings(toDelete)
		for _, name := range toDelete {
			curXML, err := backend.GetXML(name)
			if err != nil {
				return nil, fmt.Errorf("read task %q before prune: %w", name, err)
			}
			if !isWincronManagedXML(curXML) {
				res.Actions = append(res.Actions, SyncAction{
					Name:     name,
					Action:   "skip-unmanaged",
					Warnings: []string{fmt.Sprintf("task %q under %s is not managed by wincron; skipped pruning", name, taskxml.TaskFolder)},
				})
				continue
			}
			if !opts.DryRun {
				if err := backend.Delete(name); err != nil {
					return nil, fmt.Errorf("prune task %q: %w", name, err)
				}
			}
			res.Actions = append(res.Actions, SyncAction{
				Name:   name,
				Action: "prune",
			})
		}
	}

	return res, nil
}

func isWincronManagedXML(raw []byte) bool {
	s := decodeXMLText(raw)
	return strings.Contains(s, "<Author>wincron</Author>") || strings.Contains(s, "<Description>wincron [")
}

func decodeXMLText(raw []byte) string {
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

// MemoryBackend is an in-memory SchedulerBackend for safe unit testing.
type MemoryBackend struct {
	mu    sync.Mutex
	tasks map[string]TaskInfo
}

// NewMemoryBackend creates an empty MemoryBackend.
func NewMemoryBackend() *MemoryBackend {
	return &MemoryBackend{
		tasks: make(map[string]TaskInfo),
	}
}

func (m *MemoryBackend) List() ([]TaskInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TaskInfo, 0, len(m.tasks))
	for _, info := range m.tasks {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MemoryBackend) GetXML(name string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.tasks[name]
	if !ok {
		return nil, fmt.Errorf("task %q not found", name)
	}
	cp := make([]byte, len(info.XML))
	copy(cp, info.XML)
	return cp, nil
}

func (m *MemoryBackend) CreateOrUpdate(name string, xmlUTF16LE []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]byte, len(xmlUTF16LE))
	copy(cp, xmlUTF16LE)
	m.tasks[name] = TaskInfo{
		Name:   name,
		URI:    taskxml.TaskFolder + name,
		Status: "Ready",
		XML:    cp,
	}
	return nil
}

func (m *MemoryBackend) Delete(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tasks, name)
	return nil
}

func (m *MemoryBackend) Run(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tasks[name]; !ok {
		return fmt.Errorf("task %q not found", name)
	}
	return nil
}

// SchtasksBackend invokes Windows schtasks.exe strictly scoped to \wincron\.
type SchtasksBackend struct{}

func (s *SchtasksBackend) List() ([]TaskInfo, error) {
	cmd := exec.Command("schtasks.exe", "/Query", "/FO", "CSV", "/NH")
	runner.ConfigureHiddenCmd(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}

	r := csv.NewReader(bytes.NewReader(out))
	r.LazyQuotes = true
	records, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("parse schtasks csv: %w", err)
	}

	var tasks []TaskInfo
	for _, rec := range records {
		if len(rec) < 3 {
			continue
		}
		uri := strings.TrimSpace(rec[0])
		if !strings.HasPrefix(strings.ToLower(uri), strings.ToLower(taskxml.TaskFolder)) {
			continue
		}
		name := uri[len(taskxml.TaskFolder):]
		if strings.Contains(name, `\`) {
			continue
		}
		tasks = append(tasks, TaskInfo{
			Name:   name,
			URI:    uri,
			Status: strings.TrimSpace(rec[2]),
		})
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Name < tasks[j].Name })
	return tasks, nil
}

func (s *SchtasksBackend) GetXML(name string) ([]byte, error) {
	cmd := exec.Command("schtasks.exe", "/Query", "/TN", taskxml.TaskFolder+name, "/XML")
	runner.ConfigureHiddenCmd(cmd)
	return cmd.Output()
}

func (s *SchtasksBackend) CreateOrUpdate(name string, xmlUTF16LE []byte) error {
	f, err := os.CreateTemp("", "wincron-*.xml")
	if err != nil {
		return err
	}
	tmpFile := f.Name()
	defer os.Remove(tmpFile)
	if _, err := f.Write(xmlUTF16LE); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	cmd := exec.Command("schtasks.exe", "/Create", "/TN", taskxml.TaskFolder+name, "/XML", tmpFile, "/F")
	runner.ConfigureHiddenCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks /Create failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *SchtasksBackend) Delete(name string) error {
	cmd := exec.Command("schtasks.exe", "/Delete", "/TN", taskxml.TaskFolder+name, "/F")
	runner.ConfigureHiddenCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks /Delete failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *SchtasksBackend) Run(name string) error {
	cmd := exec.Command("schtasks.exe", "/Run", "/TN", taskxml.TaskFolder+name)
	runner.ConfigureHiddenCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks /Run failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}
