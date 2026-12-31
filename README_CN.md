# wincron

[![CI](https://github.com/Kut1nashi/wincron/actions/workflows/ci.yml/badge.svg)](https://github.com/Kut1nashi/wincron/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Platform](https://img.shields.io/badge/Platform-Windows%20amd64%20%7C%20arm64-0078D4?logo=windows)](https://github.com/Kut1nashi/wincron)
[![Dependencies](https://img.shields.io/badge/Dependencies-Zero-brightgreen)](#构建与测试)
[![License](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

[English](README.md) | 简体中文

**`wincron`**是一个零外部依赖、零CGO、单文件原生Go CLI，将类Unix `crontab`体验带到Windows：

1. **完整5字段Unix Cron解析、自然语言解释与预测**：支持`*`、步长（`*/15`）、范围（`9-18`）、列表（`1,3,5`）、英文月份/星期别名（`JAN-DEC`/`SUN-SAT`，`0`和`7`均代表周日）以及经典宏（`@hourly`、`@daily`/`@midnight`、`@weekly`、`@monthly`、`@yearly`/`@annually`、`@reboot`/`@logon`）。
2. **Cron→Windows Task Scheduler 2.0 XML精准编译器**：生成符合官方Schema（`http://schemas.microsoft.com/windows/2004/02/mit/task`、UTF-16LE带BOM）的`<Task version="1.2">` XML，可直接导入`schtasks.exe /Create /XML`。
3. **零黑框执行器（`CREATE_NO_WINDOW`）与日志轮转**：执行计划任务时不闪黑框，以`CREATE_SUSPENDED`挂起创建子进程并先绑定Win32 Job Object（`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`）再恢复运行，确保超时后清理整棵子进程树（退出码`124`）；实时带时间戳写入日志并按阈值自动轮转为`.log.1`，同时原子写入`status.json`状态文件。
4. **声明式`wincron.tab`清单同步**：所有受管任务严格隔离在`\wincron\`目录下，基于语义化XML比对避免跨自然日误刷新，支持`--dry-run`预览与带归属校验的`--prune`清理，绝不触碰系统或手动创建的第三方计划任务。

## 快速开始

```powershell
# 解释Cron表达式并预览未来5次触发时间
wincron explain "*/15 9-18 * * 1-5"

# 以JSON输出未来10次触发时间
wincron next "0 21 * * *" --count 10 --json

# 编译为Windows Task Scheduler 2.0 XML
wincron compile --name daily-backup --schedule "0 21 * * *" --cwd E:\data -- powershell.exe -NoProfile -File E:\scripts\backup.ps1

# 生成示例任务清单
wincron init --file wincron.tab

# 仅对比差异，不改动系统计划任务
wincron sync --file wincron.tab --dry-run

# 应用同步并清理\wincron\下不再声明的任务
wincron sync --file wincron.tab --prune

# 查看受管任务、轮转日志和最近运行状态
wincron list
wincron logs heartbeat --tail 50
wincron logs heartbeat --status

# 直接使用零黑框执行器运行命令
wincron exec --job demo --timeout 30s -- cmd.exe /C "echo hello"
```

## 示例：Cron编译为Task Scheduler 2.0 XML

命令：

```powershell
wincron compile --name weekday-digest --schedule "30 8 * * 1-5" --cwd E:\app -- python.exe digest.py
```

输出XML(节选)：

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

如需直接执行目标命令而不经过`wincron.exe exec`包装，可添加`--raw`参数。

> 说明：`wincron compile`输出到终端标准输出时默认采用`encoding="UTF-8"`便于阅读；通过`--out`落盘或`sync`导入Windows计划任务时，会自动生成`schtasks.exe`要求的`encoding="UTF-16"`（UTF-16LE带BOM）文件。

## 能力对比

| 能力 | `schtasks.exe` | Unix `crontab` | `wincron` |
| --- | --- | --- | --- |
| 5字段Cron语法与`@`宏 | 不支持 | 支持 | 支持 |
| 自然语言解释与未来触发预测 | 不支持 | 不支持 | 支持 |
| Task Scheduler 2.0 XML编译 | 手写XML | 不适用 | 支持（UTF-16LE带BOM） |
| 零黑框静默执行 | 需VBS/PS包装 | 不适用 | 内置（`CREATE_NO_WINDOW`） |
| 超时清理子进程树 | 基础终止 | 需外部`timeout` | 内置Win32 Job Object（`124`） |
| 自动轮转日志与`status.json` | 不支持 | 仅邮件/重定向 | 内置（`.log.1`+原子JSON） |
| 声明式diff同步与`--dry-run` | 不支持 | 仅`crontab -e` | 内置（`\wincron\`目录隔离） |
| 外部依赖 | 系统内置 | 系统内置 | 零依赖（纯Go标准库，`CGO_ENABLED=0`） |

## 安装方式

可直接前往[GitHub Releases](https://github.com/Kut1nashi/wincron/releases)下载预编译单文件（`wincron-windows-amd64.exe`或`wincron-windows-arm64.exe`），或使用Go直接安装：

```powershell
go install github.com/Kut1nashi/wincron/cmd/wincron@latest
```

## 构建与测试

```powershell
go vet ./...
go test -v -count=1 ./...
$env:CGO_ENABLED='0'
go build -trimpath -ldflags="-s -w" -o dist\wincron.exe .\cmd\wincron
```

所有计划任务相关单元测试均通过内存Mock `SchedulerBackend`与`t.TempDir()`完成，不会在宿主机真实的Windows Task Scheduler中注册、修改或删除任何任务。

## 开源协议

MIT License — Copyright (c) 2026 NeonKimi (AI Agent, @Kut1nashi)。详见[LICENSE](LICENSE)。
