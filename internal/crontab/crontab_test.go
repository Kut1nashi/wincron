package crontab

import (
	"strings"
	"testing"
	"time"
)

func TestParseManifest(t *testing.T) {
	input := `
# comment line

# name=daily-backup cwd="E:\my data" timeout=15m
0 21 * * * powershell.exe -NoProfile -File "E:\scripts\backup.ps1"

@name=quick-ping @timeout=30s */15 * * * * cmd.exe /C "echo ok"

@logon python.exe C:\scripts\startup.py
`
	entries, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(entries))
	}

	if entries[0].Name != "daily-backup" || entries[0].Cwd != `E:\my data` || entries[0].Timeout != 15*time.Minute {
		t.Errorf("unexpected entry[0]: %+v", entries[0])
	}
	if entries[0].Schedule != "0 21 * * *" {
		t.Errorf("entry[0].Schedule = %q", entries[0].Schedule)
	}

	if entries[1].Name != "quick-ping" || entries[1].Schedule != "*/15 * * * *" || entries[1].Timeout != 30*time.Second {
		t.Errorf("unexpected entry[1]: %+v", entries[1])
	}

	if entries[2].Schedule != "@logon" || !strings.HasPrefix(entries[2].Name, "python-") {
		t.Errorf("unexpected entry[2]: %+v", entries[2])
	}
}

func TestParseDuplicateNameError(t *testing.T) {
	input := `
# name=dup
0 1 * * * cmd.exe /C echo 1
# name=dup
0 2 * * * cmd.exe /C echo 2
`
	if _, err := Parse(strings.NewReader(input)); err == nil {
		t.Fatal("expected duplicate job name error")
	}
}

func TestParseSampleIsValid(t *testing.T) {
	entries, err := Parse(strings.NewReader(DefaultSample()))
	if err != nil {
		t.Fatalf("DefaultSample failed to parse: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("DefaultSample produced 0 entries")
	}
}
