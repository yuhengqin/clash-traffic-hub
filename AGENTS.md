# AGENTS.md

## Repository Scope

These instructions apply to the entire repository. If a deeper directory later gets its own `AGENTS.md` or `AGENTS.override.md`, that file should narrow or override these rules for work in that subtree.

## Project Overview

- `traffic-monitor` is a Go service that polls Mihomo `/connections`, aggregates traffic into SQLite, and serves an embedded web UI.
- The single Go binary supports a multi-device **Hub + Push Agent** architecture: each device runs an independent collector with its own local SQLite buffer, and Agents periodically push completed 1-minute buckets (`POST /api/ingest/buckets`) to a central Hub (`TRAFFIC_MONITOR_HUB_MODE=true`) that serves a unified LAN dashboard (`全部设备` and per-device views). Legacy single-remote proxy (`X-Traffic-Source: lenovo`) and `gateway.py` are preserved only for backward compatibility.
- The Go backend embeds `web/`; changes to `web/` require rebuilding the Go binary. The legacy Python gateway serves the same assets from disk.
- There is no frontend build step in this repository. The UI is plain static assets under `web/` embedded by Go.

## Important Files

- `main.go`: application entrypoint, HTTP routes, SQLite opening, Mihomo integration, auto-switch/restore, embedded asset serving, and compile-time default injection (`defaultDeviceID`, `defaultUploadURL`).
- `hub_storage.go`: SQLite `user_version = 2` schema migration (`device_id`, `sync_ver`, `devices`, `agent_bucket_times`), per-device summary backfill/rebuild, and device filtering helpers.
- `hub_sync.go`: multi-device endpoints (`/api/devices`, `/api/time`, `/api/ingest/buckets`), monotonic `MAX` idempotent upsert, Agent catch-up uploader (`runUploader`), and RTT clock-offset alignment.
- `platform_headless.go` / `platform_windows.go`: platform entrypoints (headless service on Linux/macOS/Docker; single-instance system tray and HKCU Run autostart on Windows).
- `main_test.go`, `hub_sync_test.go`, `local_security_test.go`, `unified_proxy_test.go`, `platform_windows_test.go`: automated test coverage for backend logic, multi-device sync/migration, LAN security, remote proxy compatibility, Windows tray lifecycle, and HTML/script assertions.
- `web/index.html`, `web/styles.css`, `web/app.js`: embedded UI structure, styling, dynamic device selector, and API calls.
- `gateway.py` / `test_gateway.py`: legacy loopback-only dashboard and source switcher; proxies local API requests and read-only Lenovo traffic requests.
- `README.md`: user-facing behavior and operational expectations. Update when behavior materially changes.

## Working Agreements

- Keep changes surgical. Do not refactor unrelated areas while fixing one issue.
- Preserve independent per-device Go collectors, embedded static frontend, and local SQLite persistence; never start a second collector against an existing database. Agents push to the central Hub while keeping Mihomo configuration and auto-switch controls local to each device. The Python gateway is legacy and not required.
- `main.go` supports injecting `defaultDeviceID` and `defaultUploadURL` via `-ldflags -X` at build time; runtime environment variables (`TRAFFIC_MONITOR_DEVICE_ID`, `TRAFFIC_MONITOR_UPLOAD_URL`) still override compiled defaults.
- Prefer extending existing patterns in `main.go`, `hub_storage.go`, `hub_sync.go`, and the current frontend files over introducing new layers or frameworks.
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
- Run `python -m unittest test_gateway` for gateway changes and `node --check web/app.js` for JavaScript changes. Go SQLite builds require CGO and a C compiler.
- If you change HTTP handlers, persistence rules, multi-device sync, or auto-switch behavior, add or update tests in `main_test.go`, `hub_sync_test.go`, `local_security_test.go`, or `unified_proxy_test.go`.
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

- **Central Hub — Lenovo (`lenovo_r720`, `192.168.0.105`, Ubuntu 22.04, 24/7)**: Runs `traffic-monitor-lan.service` as a systemd user service in `~/.local/share/traffic-monitor-lan`, listening on `0.0.0.0:18080` with `TRAFFIC_MONITOR_HUB_MODE=true`, `TRAFFIC_MONITOR_DEVICE_ID=lenovo`, `TRAFFIC_MONITOR_LAN_HOST=192.168.0.105`, `MIHOMO_URL=http://127.0.0.1:9090`, and `credentials.env`. Serves the unified LAN dashboard at `http://192.168.0.105:18080/` and stores SQLite (`user_version = 2`) in `~/.local/share/traffic-monitor-lan/data/traffic_monitor.db` (verified on 2026-12-12 with `lenovo`: 76,339, `mac`: 3,120, `windows`: 349,056 minute buckets plus daily summaries; pre-hub backup at `~/.local/share/traffic-monitor-lan/backup-20261211/`). Over LAN, Hub mode allows static UI, `/health`, `/api/time`, `/api/devices`, `/api/traffic/*` (GET), `POST /api/ingest/buckets`, and `PUT` on `/api/settings/domain-grouping` & `/api/settings/retention`; non-loopback `GET /api/settings/mihomo` redacts `secret`, and sensitive control endpoints (`PUT /api/settings/mihomo`, `PUT /api/settings/direct-traffic-filter`, `PUT /api/auto-switch/settings`, `DELETE /api/traffic/logs`) remain loopback-only (`403` over LAN).
- **Mac Agent (`/Users/laoq/Project/clash-traffic-monitor`, Apple Silicon macOS)**: Runs `./traffic-monitor` listening on `127.0.0.1:18080` against local FlClash (`external-controller` at `127.0.0.1:9090` with empty secret; mixed proxy on `7890`), launched with `TRAFFIC_MONITOR_DEVICE_ID=mac`, `TRAFFIC_MONITOR_UPLOAD_URL=http://192.168.0.105:18080`, `TRAFFIC_MONITOR_UPLOAD_INTERVAL=30s`, and `filter_direct_traffic=true`. Uses isolated local SQLite `./data/traffic_monitor.db` (pre-separation Windows DB backup at `./data/windows-backup-20261211/`). Currently started manually in the background (`launchd` autostart has not yet been configured).
- **Windows Agent (`D:\chat\clash-traffic-monitor`)**: Runs the compiled GUI tray binary (`traffic-monitor-windows-amd64.exe` with embedded `defaultDeviceID=windows` and `defaultUploadURL=http://192.168.0.105:18080`, requiring no runtime env vars), serving its local control UI on `127.0.0.1:18081` with database/logs in `data\` and current-user `TrafficMonitor` Run autostart. Verified on 2026-12-12 running and syncing historical and live traffic into Lenovo. Pre-migration backup remains in `unified-backup-20261108-195352/`.
- **Sync, Controls & Operational Notes**: All collectors poll Mihomo every 5 seconds and filter `DIRECT` traffic in current deployments. Uploaders flush completed 1-minute buckets before each upload cycle (independent of the 10-minute idle flush), track acknowledged `sync_ver` via `upload_last_synced_ver` with `30s -> 5m` backoff on outage, align timestamps to nearest minute via `GET /api/time` when clock drift exceeds ±15s (using `agent_bucket_times` on the Hub to prevent retry splitting), and ingest via monotonic `MAX` upsert plus immediate historical-day `traffic_summary` rebuilds. Local settings and auto-switch controls stay disabled on the Hub UI over LAN and must be adjusted on each device's loopback dashboard. If Lenovo's IP changes, update `TRAFFIC_MONITOR_LAN_HOST` on Lenovo, `TRAFFIC_MONITOR_UPLOAD_URL` on Mac, and either set `TRAFFIC_MONITOR_UPLOAD_URL` or rebuild the Windows EXE. Never expose controller secrets, credentials files, databases, or browsing history in commits or logs; note that changes in source do not auto-update running binaries on Mac, Windows, or Lenovo.
