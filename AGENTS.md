# Clash Traffic Hub 开发约定

适用于整个仓库。子目录有更具体的 `AGENTS.md` 或 `AGENTS.override.md` 时，按该目录的约定执行。安装、配置和数据保留见 [README](./README.md)，容器部署见 [Docker 指南](./README.docker.md)。

## 开发与验证

从仓库根目录运行。Go 版本见 [go.mod](./go.mod)，SQLite 需要启用 CGO 并安装 C 编译器。看板使用 Vue 3、TypeScript、Naive UI 和 ECharts。使用 Node.js 22.18+（CI 使用 24）和 npm 安装锁定依赖。先由 Vite 生成 `web/dist/`，再测试、构建 Go 程序。仅将构建产物嵌入程序，不提交生成目录。

```bash
npm ci --ignore-scripts
npm run typecheck
npm test
npm run build
go test ./...
go vet ./...
CGO_ENABLED=1 go build -o traffic-monitor .
```

- 调整看板时，先用 [本机热更新预览](./README.md#本机热更新预览) 查看效果。复用已运行的预览，或在本机服务已监听 `127.0.0.1:18080` 时用 `npm run dev` 启动。预览地址为 `http://127.0.0.1:5173/`，只转发读取请求。可先让用户查看页面，再完成交付检查。写入测试使用隔离实例。
- 设计、调整或审查看板入口、导航、详情和浮层时，先读[看板交互设计约定](./docs/interaction-guidelines.md)中对应的任务与验收场景。该文档记录目标方案，当前行为以代码和 README 为准，只实施本次受托的部分。
- 代码改动后运行全量 Go 测试。改动 HTTP、持久化、同步或自动切换时，在对应包补正常、失败和边界用例。涉及共享状态、后台任务或退出流程时，加跑 `go test -race ./...`。
- 改动 JavaScript 后运行 `node --check web/app.js`。修改 `web/` 后执行 `npm run build` 并重新构建 Go 程序，用新二进制检查受影响的交互、桌面和手机布局。涉及权限或设备选择时，分别验证本机、局域网、全部设备和单设备视图。
- 在非容器 macOS / Linux 上可用 `npm exec -- playwright install --only-shell chromium` 安装测试浏览器，`npm run test:dashboard` 会构建 Go 程序并在独立临时目录中启动测试 Hub，验证浏览器交互、备份与隔离恢复。它还会启动独立模拟控制器和两台 Agent 进程，核对采集、上报、倍率计费及 Hub 重启后的读数。
- 手动联调使用临时工作目录、独立端口和模拟数据。macOS / Linux 从工作目录读取 `data/`，Windows 从 EXE 旁读取，Docker 使用 `/data`。**禁止用现有数据库启动第二个采集器。** 检查启动环境，避免测试进程连接真实控制器或向实际 Hub 上报。
- 仅改文档时，核对引用路径、章节锚点、命令、环境变量和默认值。涉及启动或部署的示例要说明成功的判据。

## 代码入口

下表中省略目录的 Go 文件均位于 `internal/monitor/`。

| 任务 | 入口 |
| --- | --- |
| 资源嵌入、编译默认值 | `./main.go` |
| 启动、退出、环境变量、Windows 托盘 | `application.go`、`config.go`、`platform_*.go` |
| Mihomo 采集、分钟累计、切换与恢复 | `mihomo.go`、`collector.go`、`buffer.go`、`autoswitch.go`、`replay.go`、`restore.go`、`switch_store.go` |
| HTTP 权限、设备与设置 | `routes.go`、`access.go`、`devices.go`、`diagnostics.go`、`settings.go`、`settings_api.go` |
| 看板查询 | `traffic_api.go`、`query.go`、`details.go`、`summary.go`、`trend.go`、`billing.go` |
| 对账、交叉分析与洞察 | `meter.go`、`explore.go`、`walk.go`、`filters.go`、`insights.go`，读快照见 `traffic_snapshot.go` |
| 订阅、独立套餐与费率 | `providers.go`、`flclash.go`、`subscriptions.go`、`subscription_usage.go`、`subscription_sources.go`，归档切分见 `internal/storage/billing.go` |
| 在线备份与离线恢复 | `backup.go`、`offline.go`，生命周期见 `application.go` |
| Agent 上报和 Hub 接收 | `uploader.go`、`watch.go`、`ingest.go`，两端共用 `internal/replication/` 的协议、校时和在线判定 |
| SQLite 初始化、分级汇总与过期清理 | `internal/storage/` 下的 `database.go`、`schema.sql`、`meter.go`、`summary.go`、`retention.go`，调度见 `maintenance.go` |
| 看板结构、样式与交互 | `web/index.html`、`web/app.js`、`web/App.vue`，业务逻辑在 `web/core/`，组件和设置在 `web/components/` 与 `web/features/`，样式在 `web/styles/`。检查见 `dashboard_test.go` 和 `tests/` |

## 必须保持的行为

- **各设备独立采集，只控制自己的 Mihomo**。首个有效快照建立基线，无效快照不能推进基线、触发切换或恢复。切换控制器后丢弃旧请求的结果。切换、跳过和失败都应可追踪。
- **在 `routes.go` 校验权限**。非 Hub 仅限回环访问。Hub 在局域网允许看板查询和 `POST /api/ingest/buckets`。设置写入、自动切换接口和清除流量仅限本机。远程读取单项 Mihomo 设置时隐藏密钥。相关测试见 `local_security_test.go` 和 `TestHubModeLANSecurity`。
- **Hub 与 Agent 同步更新**。当前数据库和上报协议均为版本 5。只初始化空库，按当前版本维护，不为历史版本增加迁移或协议兼容分支。
- **重复上报不能重复计量**。Agent 上报包括当前分钟的累计值，仅在确认响应的摘要、协议、Hub、代次和条数与批次匹配后推进游标。Hub 按设备、`epoch` 和原始分钟固定首次校时结果，保留规则等维度，对同一条记录的上传量、下载量和次数分别取最大值。
- 对账只记录可以确认的计数和差额，不能将差额分给应用或套餐。代理链路和订阅来源参与路径标识。对照期数据不足、补传未结束、计数器重置或采样中断时暂停相关推断。历史规则按校时后的分钟选取。
- **区分心跳和流量上报**，分别维护最近联系和最近流量上报时间。Hub 看板可见、查询包含当前时刻且选择全部设备或某台 Agent 时，`GET /api/devices?live=1` 唤醒等待中的 Agent。相关回归测试见 `sync_regression_test.go`。
- **查询不能重复计入内存和 SQLite 中的同一笔流量**。Hub 在同一事务更新收据、覆盖标记、仍保留的分钟和分级汇总，提交后确认上报。归档补传只加各计数器的差额。禁止用残存明细重建归档。同时需要 `maintenanceMu` 和 `trafficMu` 时，按此顺序获取。

### 存储和查询契约

- `retention` 的分钟、小时、日下界只前进。查询用 `selectRange` 分解不重叠区间，优先使用足够精确的最大粒度。按设备保留有效采样的分钟位图。趋势返回 `coverage`、`precision`、`noDetails` 和不可拆分边界 `inexact`。仅完整且不能定位到刻度的汇总使用 `archivedUpload`、`archivedDownload`。
- `GET /api/devices` 提供账期边界和保留策略。`GET /api/traffic/plan?period=current|previous` 覆盖全部设备，未配置时返回 `null`。本机 `PUT /api/settings` 的 `plan` 包含 `quotaBytes`、`resetDay`、`timeZone` 和 `include`，省略保留原设置，显式 `null` 取消。保留设置为 `retentionDays`、`hourlyDays`、`dailyDays`，缩短需 `confirmShortening: true`。单项保留接口使用 `days` 表示分钟层。
- 在包含基线历史的检出目录运行 `sh tests/benchmark.sh`。脚本将历史基线 `c46cb2b`、改造前的版本 5 提交 `378f9d2` 和当前提交导出至临时目录，分别向隔离 Hub 写入 62 天、两台设备、每分钟一条的模拟数据，执行维护和 VACUUM，核对 30 天主机排行与趋势总量，预热一次后报告四十轮均值与 P95。统计包括写入耗时和 SQLite 页大小，不含 WAL。不要使用真实数据库做基准。
- `go test ./internal/monitor -run 'TestYearReplay|TestCrashAfterAcknowledgement' -count=1 -v` 在临时目录模拟全年稀疏流量、补传与确认后异常退出。可用 `CTH_REPLAY_SEED=42` 指定可复现序列。

## 修改与交付

- 在测试目录使用内置 `verify-backup` 和 `restore-backup` 做离线验收。恢复只写新目录，按设备和发送版本保留历史代次（`internal/storage/upload_epochs.go`）及去重收据，新采集另用新代次，重置中心标识、上游绑定与待执行的节点恢复任务。备份过程的 SQLite 复制与维护串行，采集不等待维护锁。禁止将副本、测试数据库或凭据提交至仓库。
- 改动聚焦当前任务，复用现有包和响应模式。看板保持紧凑，优先用 HTML 和 CSS 解决布局问题。未经明确要求不引入额外生产依赖或更换前端构建工具。
- 用户可见行为变化时同步更新 README。改动容器配置时一并核对 `.env.example`、`docker-compose.yml`、`Dockerfile` 和 Docker 指南。按用户可见结果组织提交，排除无关改动、凭据、数据库和真实流量记录。
- 发布流程见 [build.yml](./.github/workflows/build.yml) 和 [release.yml](./.github/workflows/release.yml)。发布前同步更新 [看板页脚](./web/index.html) 和 [TestDashboardEntryPoint](./internal/monitor/dashboard_test.go) 中的版本号，确保两处都与带 `v` 前缀的 Git 标签一致。重新构建看板后运行 Go 测试。部署状态以目标实例为准，个人地址、凭据和机器快照不写入仓库。

### 从 macOS 交叉构建 Windows 托盘版

需要 MinGW-w64。下面用示例地址演示如何嵌入设备 ID 和上报地址。运行时的非空环境变量 `TRAFFIC_MONITOR_DEVICE_ID` 和 `TRAFFIC_MONITOR_UPLOAD_URL` 优先。

```bash
CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc \
  go build -ldflags="-s -w -H=windowsgui -X main.defaultDeviceID=windows -X main.defaultUploadURL=http://192.168.1.10:18080" \
  -o traffic-monitor-windows-amd64.exe .
```
