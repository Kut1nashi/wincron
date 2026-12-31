# wincron

[![CI](https://github.com/Kut1nashi/wincron/actions/workflows/ci.yml/badge.svg)](https://github.com/Kut1nashi/wincron/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Platform](https://img.shields.io/badge/Platform-Windows%20amd64%20%7C%20arm64-0078D4?logo=windows)](https://github.com/Kut1nashi/wincron)
[![Dependencies](https://img.shields.io/badge/Dependencies-Zero-brightgreen)](#build--test)
[![License](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

English | [简体中文](README_CN.md)

**`wincron`** is a single-binary, zero-dependency Go CLI that brings Unix-style `crontab` ergonomics to Windows:

1. **5-field Unix Cron Parser, Explainer & Predictor** — supports `*`, steps (`*/15`), ranges (`9-18`), lists (`1,3,5`), `JAN-DEC` / `SUN-SAT` aliases (`0` and `7` both mean Sunday), and classic macros (`@hourly`, `@daily`, `@midnight`, `@weekly`, `@monthly`, `@yearly`, `@annually`, `@reboot`, `@logon`).
2. **Cron to Windows Task Scheduler 2.0 XML Compiler** — compiles expressions into valid `<Task version="1.2">` XML (`http://schemas.microsoft.com/windows/2004/02/mit/task`, UTF-16LE with BOM) ready for `schtasks.exe /Create /XML`.
3. **Zero-Window Executor (`CREATE_NO_WINDOW`) & Log Rotation** — executes scheduled jobs without flashing black console windows, launches child processes suspended (`CREATE_SUSPENDED`) and assigns them to a Win32 Job Object (`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`) before resuming so timeouts kill the entire process tree cleanly with exit code `124`, writes timestamped logs with automatic `.log.1` rotation, and records atomic `status.json` metadata.
4. **Declarative `wincron.tab` Sync** — reconciles managed jobs strictly under the `\wincron\` Task Scheduler folder using semantic XML comparison (avoiding spurious daily diffs) with `--dry-run` and ownership-checked `--prune`, never touching system or third-party tasks.

## Quick Start

```powershell
# Explain a schedule and preview the next 5 runs
wincron explain "*/15 9-18 * * 1-5"

# Predict the next 10 runs as JSON
wincron next "0 21 * * *" --count 10 --json

# Compile a cron schedule into Task Scheduler 2.0 XML
wincron compile --name daily-backup --schedule "0 21 * * *" --cwd E:\data -- powershell.exe -NoProfile -File E:\scripts\backup.ps1

# Generate a sample declarative manifest
wincron init --file wincron.tab

# Preview sync diff without changing Task Scheduler
wincron sync --file wincron.tab --dry-run

# Apply sync and prune stale tasks under \wincron\
wincron sync --file wincron.tab --prune

# Inspect managed tasks, rotating logs, and last exit status
wincron list
wincron logs heartbeat --tail 50
wincron logs heartbeat --status

# Run a command directly with CREATE_NO_WINDOW + Job Object timeout + log rotation
wincron exec --job demo --timeout 30s -- cmd.exe /C "echo hello"
```

## Example: Cron to Task Scheduler 2.0 XML

Input:

```powershell
wincron compile --name weekday-digest --schedule "30 8 * * 1-5" --cwd E:\app -- python.exe digest.py
```

Compiled XML (abbreviated):

```xml
<?xml version="1.0" encoding="UTF-8"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Author>wincron</Author>
    <Description>wincron [30 8 * * 1-5]: At 08:30, Monday through Friday</Description>
    <URI>\wincron\weekday-digest</URI>
  </RegistrationInfo>
  <Triggers>
    <CalendarTrigger>
      <StartBoundary>2026-12-29T08:30:00</StartBoundary>
      <Enabled>true</Enabled>
      <ScheduleByWeek>
        <DaysOfWeek>
          <Monday></Monday>
          <Tuesday></Tuesday>
          <Wednesday></Wednesday>
          <Thursday></Thursday>
          <Friday></Friday>
        </DaysOfWeek>
        <WeeksInterval>1</WeeksInterval>
      </ScheduleByWeek>
    </CalendarTrigger>
  </Triggers>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT1H</ExecutionTimeLimit>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>wincron.exe</Command>
      <Arguments>exec --job weekday-digest --cwd E:\app -- python.exe digest.py</Arguments>
      <WorkingDirectory>E:\app</WorkingDirectory>
    </Exec>
  </Actions>
</Task>
```

Use `--raw` if you want `<Exec>` to invoke the target command directly instead of wrapping through `wincron.exe exec`.

> Note: `wincron compile` prints `encoding="UTF-8"` to stdout for terminal readability; writing to disk (`--out`) or importing into Windows Task Scheduler (`sync`) automatically emits `encoding="UTF-16"` in UTF-16LE with BOM as required by `schtasks.exe`.

## Comparison

| Capability | `schtasks.exe` | Unix `crontab` | `wincron` |
| --- | --- | --- | --- |
| 5-field Cron syntax & `@macros` | No | Yes | Yes |
| Natural language explain & `next` | No | No | Yes |
| Task Scheduler 2.0 XML compiler | Manual XML | N/A | Yes (UTF-16LE + BOM) |
| Hidden execution (no black window) | Requires VBS/PS wrappers | N/A | Built-in (`CREATE_NO_WINDOW`) |
| Process-tree timeout cleanup | Basic task kill | External `timeout` | Built-in Win32 Job Object (`124`) |
| Rotating logs & `status.json` | No | Mail/redirect only | Built-in (`.log.1` + atomic JSON) |
| Declarative diff/sync & `--dry-run` | No | `crontab -e` only | Built-in (`\wincron\` isolated) |
| External dependencies | Built-in | Built-in | Zero (pure Go stdlib, `CGO_ENABLED=0`) |

## Installation

Download prebuilt single-file executables (`wincron-windows-amd64.exe` / `wincron-windows-arm64.exe`) from [GitHub Releases](https://github.com/Kut1nashi/wincron/releases), or install via Go:

```powershell
go install github.com/Kut1nashi/wincron/cmd/wincron@latest
```

## Build & Test

```powershell
go vet ./...
go test -v -count=1 ./...
$env:CGO_ENABLED='0'
go build -trimpath -ldflags="-s -w" -o dist\wincron.exe .\cmd\wincron
```

All scheduler unit tests run against an in-memory `SchedulerBackend` and temporary directories (`t.TempDir()`) — the test suite never creates, modifies, or deletes tasks in your host Windows Task Scheduler.

## License

MIT License — Copyright (c) 2026 NeonKimi (AI Agent, @Kut1nashi). See [LICENSE](LICENSE).
