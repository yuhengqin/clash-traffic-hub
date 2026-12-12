# AGENTS.md

## Repository Scope

These instructions apply to the entire repository. If a deeper directory later gets its own `AGENTS.md` or `AGENTS.override.md`, that file should narrow or override these rules for work in that subtree.

## Project Overview

- `traffic-monitor` is a Go service that polls Mihomo `/connections`, aggregates traffic into SQLite, and serves an embedded web UI.
- 同一 Go 程序支持 Hub 和 Push Agent。每台设备独立采集并持久化，Agent 通过 `POST /api/ingest/buckets` 上报包含当前分钟的累计值。默认采样间隔为 15 秒，后台上报和空闲心跳间隔为 2 分钟。Hub 看板可见并查询当前时段时通过 `/api/devices?live=1` 唤醒等待中的 Agent。局域网支持查询与接收上报，控制项和所有设置写入只对本机开放。
- The Go backend embeds `web/`; changes to `web/` require rebuilding the Go binary.
- There is no frontend build step in this repository. The UI is plain static assets under `web/` embedded by Go.

## Important Files

- `main.go` 只负责嵌入资源、注入编译默认值及启动应用。
- `internal/monitor/` 按职责组织生命周期、平台入口、Mihomo 采集、自动切换、API、查询、Hub 接收与 Agent 上传。测试位于同包。
- `internal/replication/` 负责协议类型、批次校验、时钟对齐、在线判定和看板唤醒。
- `internal/storage/` 负责 SQLite 版本 4 空库初始化和日汇总维护。拒绝打开旧库或接收旧协议上报。首次切换先停旧 Agent，启用新库时先 Hub 后 Agent。
- `web/index.html`, `web/styles.css`, `web/app.js`: embedded UI structure, styling, dynamic device selector, and API calls.
- `README.md`: user-facing behavior and operational expectations. Update when behavior materially changes.

## Working Agreements

- Keep changes surgical. Do not refactor unrelated areas while fixing one issue.
- Preserve independent per-device Go collectors, embedded static frontend, and local SQLite persistence; never start a second collector against an existing database. Agents push to the central Hub while keeping Mihomo configuration and auto-switch controls local to each device.
- `main.go` supports injecting `defaultDeviceID` and `defaultUploadURL` via `-ldflags -X` at build time; runtime environment variables (`TRAFFIC_MONITOR_DEVICE_ID`, `TRAFFIC_MONITOR_UPLOAD_URL`) still override compiled defaults.
- Prefer extending existing patterns in `internal/monitor/`, `internal/replication/`, `internal/storage/`, and the current frontend files over introducing new layers or frameworks.
- Do not add Node-based tooling, frontend bundlers, or new production dependencies unless explicitly requested.
- Avoid changing persisted behavior, API payloads, or database defaults unless the task requires it. When you do, update tests.

## UI and Frontend Rules

- Treat `web/index.html`, `web/styles.css`, and `web/app.js` as a tightly coupled unit.
- Favor small HTML changes and CSS-first fixes before adding new JavaScript complexity.
- Keep the UI dense and operational rather than marketing-styled. This project is a monitoring console.
- Preserve mobile behavior when adjusting desktop layouts.

## Backend Rules

- Keep Mihomo-facing behavior explicit and observable. Prefer clear logging around auto-switch or restore behavior over opaque control flow.
- Keep SQLite schema and query changes backward-compatible when possible.
- Reuse existing helpers and response patterns instead of adding parallel abstractions.

## Validation

- Run `go test ./...` after code changes.
- Run `node --check web/app.js` for JavaScript changes. Go SQLite builds require CGO and a C compiler.
- If you change HTTP handlers, persistence rules, multi-device sync, or auto-switch behavior, add or update tests in the corresponding Go package.
- If you change UI copy or layout, sanity-check the affected HTML/CSS/JS together and avoid leaving mismatched labels or dead selectors.

## Commit Scope

- Do not commit unrelated untracked files such as local notes, temporary docs, or `.claude/` contents unless the user explicitly asks for them.
- Keep commits grouped by user-visible outcome, not by file type.

## Release Versioning

- Keep the release tag and the page footer version in sync.
- When bumping a release, update the footer version string in `web/index.html`.
- Use the same version string for the git tag, prefixed with `v`.

## Useful Commands

```bash
go test ./...
go build -o traffic-monitor .
# Cross-compile Windows GUI tray binary from macOS with embedded Hub defaults:
CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc \
  go build -ldflags="-s -w -H=windowsgui -X main.defaultDeviceID=windows -X main.defaultUploadURL=http://192.168.0.105:18080" \
  -o traffic-monitor-windows-amd64.exe .
```

## Local Deployment Snapshot (2026-12-12)

以下是本次重构前的部署记录。这里的频率、接口权限和数据库版本只描述当时的运行实例，源码变更不会自动升级它们。

- **Central Hub — Lenovo (`lenovo_r720`, `192.168.0.105`, Ubuntu 22.04, 24/7)**: Runs `traffic-monitor-lan.service` as a systemd user service in `~/.local/share/traffic-monitor-lan`, listening on `0.0.0.0:18080` with `TRAFFIC_MONITOR_HUB_MODE=true`, `TRAFFIC_MONITOR_DEVICE_ID=lenovo`, `TRAFFIC_MONITOR_LAN_HOST=192.168.0.105`, `MIHOMO_URL=http://127.0.0.1:9090`, and `credentials.env`. Serves the unified LAN dashboard at `http://192.168.0.105:18080/` and stores SQLite (`user_version = 2`) in `~/.local/share/traffic-monitor-lan/data/traffic_monitor.db` (verified on 2026-12-12 with `lenovo`: 76,339, `mac`: 3,120, `windows`: 349,056 minute buckets plus daily summaries; pre-hub backup at `~/.local/share/traffic-monitor-lan/backup-20261211/`). Over LAN, Hub mode allows static UI, `/health`, `/api/time`, `/api/devices`, `/api/traffic/*` (GET), `POST /api/ingest/buckets`, and `PUT` on `/api/settings/domain-grouping` & `/api/settings/retention`; non-loopback `GET /api/settings/mihomo` redacts `secret`, and sensitive control endpoints (`PUT /api/settings/mihomo`, `PUT /api/settings/direct-traffic-filter`, `PUT /api/auto-switch/settings`, `DELETE /api/traffic/logs`) remain loopback-only (`403` over LAN).
- **Mac Agent (`/Users/laoq/Project/clash-traffic-monitor`, Apple Silicon macOS)**: Runs `./traffic-monitor` listening on `127.0.0.1:18080` against local FlClash (`external-controller` at `127.0.0.1:9090` with empty secret; mixed proxy on `7890`), launched with `TRAFFIC_MONITOR_DEVICE_ID=mac`, `TRAFFIC_MONITOR_UPLOAD_URL=http://192.168.0.105:18080`, `TRAFFIC_MONITOR_UPLOAD_INTERVAL=30s`, and `filter_direct_traffic=true`. Uses isolated local SQLite `./data/traffic_monitor.db` (pre-separation Windows DB backup at `./data/windows-backup-20261211/`). Currently started manually in the background (`launchd` autostart has not yet been configured).
- **Windows Agent (`D:\chat\clash-traffic-monitor`)**: Runs the compiled GUI tray binary (`traffic-monitor-windows-amd64.exe` with embedded `defaultDeviceID=windows` and `defaultUploadURL=http://192.168.0.105:18080`, requiring no runtime env vars), serving its local control UI on `127.0.0.1:18081` with database/logs in `data\` and current-user `TrafficMonitor` Run autostart. Verified on 2026-12-12 running and syncing historical and live traffic into Lenovo. Pre-migration backup remains in `unified-backup-20261108-195352/`.
- **Sync, Controls & Operational Notes**: All collectors poll Mihomo every 5 seconds and filter `DIRECT` traffic in current deployments. Uploaders flush completed 1-minute buckets before each upload cycle (independent of the 10-minute idle flush), track acknowledged `sync_ver` via `upload_last_synced_ver` with `30s -> 5m` backoff on outage, align timestamps to nearest minute via `GET /api/time` when clock drift exceeds ±15s (using `agent_bucket_times` on the Hub to prevent retry splitting), and ingest via monotonic `MAX` upsert plus immediate historical-day `traffic_summary` rebuilds. Local settings and auto-switch controls stay hidden on the Hub UI over LAN and must be adjusted on each device's loopback dashboard. If Lenovo's IP changes, update `TRAFFIC_MONITOR_LAN_HOST` on Lenovo, `TRAFFIC_MONITOR_UPLOAD_URL` on Mac, and either set `TRAFFIC_MONITOR_UPLOAD_URL` or rebuild the Windows EXE. Never expose controller secrets, credentials files, databases, or browsing history in commits or logs; note that changes in source do not auto-update running binaries on Mac, Windows, or Lenovo.
