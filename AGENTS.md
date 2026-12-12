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

- 代码改动后运行全量 Go 测试。改动 HTTP、持久化、同步或自动切换时，在对应包补正常、失败和边界用例。涉及共享状态、后台任务或退出流程时，加跑 `go test -race ./...`。
- 改动 JavaScript 后运行 `node --check web/app.js`。修改 `web/` 后执行 `npm run build` 并重新构建 Go 程序，用新二进制检查受影响的交互、桌面和手机布局。涉及权限或设备选择时，分别验证本机、局域网、全部设备和单设备视图。
- 在非容器 macOS / Linux 上可用 `npm exec -- playwright install --only-shell chromium` 安装测试浏览器，`npm run test:dashboard` 会构建 Go 程序并在独立临时目录中启动测试 Hub，验证浏览器交互。
- 手动联调使用临时工作目录、独立端口和模拟数据。macOS / Linux 从工作目录读取 `data/`，Windows 从 EXE 旁读取，Docker 使用 `/data`。**禁止用现有数据库启动第二个采集器。** 检查启动环境，避免测试进程连接真实控制器或向实际 Hub 上报。
- 仅改文档时，核对引用路径、章节锚点、命令、环境变量和默认值。涉及启动或部署的示例要说明成功的判据。

## 代码入口

下表中省略目录的 Go 文件均位于 `internal/monitor/`。

| 任务 | 入口 |
| --- | --- |
| 资源嵌入、编译默认值 | `./main.go` |
| 启动、退出、环境变量、Windows 托盘 | `application.go`、`config.go`、`platform_*.go` |
| Mihomo 采集、分钟累计、切换与恢复 | `mihomo.go`、`collector.go`、`buffer.go`、`autoswitch.go`、`restore.go`、`switch_store.go` |
| HTTP 权限、设备与设置 | `routes.go`、`devices.go`、`settings.go`、`settings_api.go` |
| 看板查询 | `traffic_api.go`、`query.go`、`details.go`、`summary.go`、`trend.go` |
| Agent 上报和 Hub 接收 | `uploader.go`、`watch.go`、`ingest.go`，两端共用 `internal/replication/` 的协议、校时和在线判定 |
| SQLite 初始化、日汇总与过期清理 | `internal/storage/` 下的 `database.go`、`schema.sql`、`summary.go`，调度见 `maintenance.go` |
| 看板结构、样式与交互 | `web/index.html`、`web/app.js`、`web/App.vue`，业务逻辑在 `web/core/`，组件和设置在 `web/components/` 与 `web/features/`，样式在 `web/styles/`。检查见 `dashboard_test.go` 和 `tests/` |

## 必须保持的行为

- **各设备独立采集，只控制自己的 Mihomo**。首个有效快照建立基线，无效快照不能推进基线、触发切换或恢复。切换控制器后丢弃旧请求的结果。切换、跳过和失败都应可追踪。
- **在 `routes.go` 校验权限**。非 Hub 仅限回环访问。Hub 在局域网允许看板查询和 `POST /api/ingest/buckets`。设置写入、自动切换接口和清除流量仅限本机。远程读取单项 Mihomo 设置时隐藏密钥。相关测试见 `local_security_test.go` 和 `TestHubModeLANSecurity`。
- **Hub 与 Agent 同步更新**。当前数据库和上报协议均为版本 4。只初始化空库，按当前版本维护，不为历史版本增加迁移或协议兼容分支。
- **重复上报不能重复计量**。Agent 上报包括当前分钟的累计值，仅在确认响应与批次匹配后推进游标。Hub 按设备、`epoch` 和原始分钟固定首次校时结果，保留规则等维度，对同一条记录的上传量、下载量和次数分别取最大值。
- **区分心跳和流量上报**，分别维护最近联系和最近流量上报时间。Hub 看板可见、查询包含当前时刻且选择全部设备或某台 Agent 时，`GET /api/devices?live=1` 唤醒等待中的 Agent。相关回归测试见 `sync_regression_test.go`。
- **查询不能重复计入内存和 SQLite 中的同一笔流量**。Hub 在同一事务写入分钟记录并使受影响的日汇总失效，提交后确认上报，后台逐日补建。补建期间查询要能使用分钟记录。同时需要 `maintenanceMu` 和 `trafficMu` 时，按此顺序获取。

## 修改与交付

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
