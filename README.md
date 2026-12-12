# <img src="./web/favicon.svg" width="32" height="32" alt=""> Clash Traffic Hub

在一个看板里查看多台设备的 Clash / Mihomo 流量。先找出用量最大的设备，再按应用、目标主机、代理或规则追查流量去向。

[快速开始](#快速开始) · [多设备汇总](#多设备汇总) · [Docker](./README.docker.md) · [配置](#常用配置) · [排障](#常见问题)

单机只需一个程序，内置 Web 看板，数据保存在本机 SQLite。多设备使用时，每台 **Agent** 独立采集并保存流量，主动上报给常开的 **Hub**，断网后自动补传。Hub 也能采集自己的流量。

![看板示例，左侧是设备排行，中间是访问主机，右侧是应用和代理链路](./readmeImg/image.png)

*截图使用模拟数据。*

## 快速开始

在要采集流量的设备上运行 Clash / Mihomo，启用外部控制器（External Controller）。只用来接收上报的 Hub 无需安装 Mihomo。

### 构建程序

需要 Go 1.21 或更高版本和 C 编译器，SQLite 依赖 CGO。在仓库根目录执行对应平台的命令，看板会一起编入程序。

**macOS / Linux**

```bash
CGO_ENABLED=1 go build -o traffic-monitor .
```

**Windows x64** 在 PowerShell 中使用 MinGW-w64，确保 `gcc` 在 PATH 中。

```powershell
$env:CGO_ENABLED = "1"
$env:CC = "gcc"
go build -ldflags="-H=windowsgui" -o traffic-monitor-windows-amd64.exe .
```

也可以在 GitHub Actions 手动运行 [Clash Traffic Hub Build](https://github.com/yuhengqin/clash-traffic-hub/actions/workflows/build.yml)，从该次运行的 Artifacts 下载对应平台的程序。macOS / Linux 解压后将程序重命名为 `traffic-monitor`，执行 `chmod +x ./traffic-monitor`。

### 启动并验证采集

将程序放在固定、可写的目录。**每个实例独占一个数据库。** 多设备部署请先按[对应角色](#多设备汇总)设置启动参数。

| 平台 | 单机启动 | 本机看板 | 数据位置 |
| --- | --- | --- | --- |
| macOS / Linux | 在运行目录执行 `./traffic-monitor` | [127.0.0.1:18080](http://127.0.0.1:18080/) | 当前工作目录下的 `data/` |
| Windows | 双击 EXE，右键托盘图标，选择「打开统计页」 | [127.0.0.1:18081](http://127.0.0.1:18081/) | EXE 旁的 `data` 文件夹 |

1. 打开本机看板，在「连接 Mihomo」中填写控制器根地址，例如 `http://127.0.0.1:9090`。使用控制器端口，勿填代理端口或追加 `/connections`。控制器未设置密钥时，Secret 留空。
2. 保存后，启动一次持续 30 秒以上的下载，再点「刷新」。默认每 15 秒采样一次，首次有效采样建立基线，后续才统计增量。
3. 在「细节」中选择「应用」，依次点击应用和访问主机，查看上传、下载及代理链。应用名称取决于 Mihomo 提供的进程信息。

正常退出时，macOS / Linux 在前台按 `Ctrl+C`，Windows 在托盘选择「退出」。同一 Windows 登录会话内重复启动只会打开已有看板。

## 多设备汇总

各设备使用同一版本的程序，分别保留自己的数据目录和固定、唯一的设备 ID。以下用 `192.168.1.10` 代表 Hub 的私网 IP，请替换成实际地址。

> **只在受信任的私网中开放 Hub。** 局域网内能访问 Hub 的设备可以查询应用、主机、IP 和代理链等明细，也可以提交统计。不要将端口转发到公网。设置写入、自动切换和清除流量只允许本机操作。

### 1. 启动 Hub

在常开的 macOS / Linux 设备上执行，或按 [Docker 指南](./README.docker.md)部署。新建的 Hub 可以将 Mihomo 地址和密钥都留空。

```bash
TRAFFIC_MONITOR_DEVICE_ID=hub \
TRAFFIC_MONITOR_HUB_MODE=true \
TRAFFIC_MONITOR_LISTEN=:18080 \
TRAFFIC_MONITOR_LAN_HOST=192.168.1.10 \
./traffic-monitor
```

从另一台设备访问 `http://192.168.1.10:18080/health`，应看到 `{"status":"ok"}`。看板地址为 `http://192.168.1.10:18080/`。使用 Docker 默认配置时，访问和上报端口都换成 `8080`。

### 2. 启动 Agent

在每台采集设备上选用相应命令。已运行的实例请先正常退出。上报地址填 Hub 根地址，采集地址仍在各自的本机看板配置。

**macOS / Linux**

```bash
TRAFFIC_MONITOR_DEVICE_ID=mac \
TRAFFIC_MONITOR_UPLOAD_URL=http://192.168.1.10:18080 \
./traffic-monitor
```

**Windows PowerShell**

```powershell
$env:TRAFFIC_MONITOR_DEVICE_ID = "windows"
$env:TRAFFIC_MONITOR_UPLOAD_URL = "http://192.168.1.10:18080"
.\traffic-monitor-windows-amd64.exe
```

以上环境变量只在本次命令或当前终端会话生效。要随系统启动并持续上报，请在用户或服务的启动环境里保留设备 ID 和上报地址。Windows 托盘的「开机自动启动」只保存程序路径，移动 EXE 后需重新勾选。

### 3. 确认上报

在 Hub 看板的「数据来源」选择「全部设备」。新 Agent 首次成功发送心跳或流量后才会出现。**「在线」只表示 Agent 最近联系过 Hub**。默认超过 5 分钟未联系会显示「离线或休眠」。

在 Agent 上产生持续流量，先确认本机看板的总量增长，再到 Hub 选择该设备和「今天」，确认总量也在增长。悬停在设备状态上可查看最近一次带流量的上报时间。

<details>
<summary>刷新频率、断网补传与重复上报</summary>

- 页面可见时，看板通常每 10 秒刷新。时间范围包含当前时刻，且选择「全部设备」或任一 Agent 时，Hub 会唤醒等待中的 Agent。有新流量时，Agent 可以在每次采样后上报当前分钟的累计值。
- 隐藏页面、只查历史或只看 Hub 本机时，页面停止请求加速。最后一次请求 25 秒后，Hub 的加速状态过期。后台默认每 2 分钟上报一次，空闲时发送心跳。离线判定取 5 分钟和「心跳间隔 × 2 + 30 秒」中的较大值。
- Hub 不可达时，Agent 保留未确认的记录，恢复后分批补传。首次连接或改用新建的 Hub 数据库时，Agent 会重传本机仍保留的分钟记录，每批最多 500 条。
- 重复或乱序到达的同一条记录按累计值取最大值。不同原始分钟即使校时后重合也分别计量，不同规则的流量也分开统计。Hub 在后台补建日汇总，期间查询可直接使用分钟记录。

</details>

## 常用配置

直接运行程序时读取启动环境，不自动加载 `.env`。下表列出本机构建的默认值。Docker Compose 则读取仓库根目录的 `.env`，示例见 [`.env.example`](./.env.example)。

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `MIHOMO_URL` | 未设置 | 本机采集器可访问的控制器根地址 |
| `MIHOMO_SECRET` | 未设置 | 控制器密钥 |
| `TRAFFIC_MONITOR_LISTEN` | `127.0.0.1:18080`，Windows 为 `127.0.0.1:18081` | 看板监听地址，局域网访问需绑定可达的网络接口 |
| `TRAFFIC_MONITOR_DEVICE_ID` | `local` | 用小写字母、数字、下划线和短横线，`all` 保留给全部设备 |
| `TRAFFIC_MONITOR_HUB_MODE` | `false` | 设为 `true` 接收上报并允许局域网查询，监听地址需另设 |
| `TRAFFIC_MONITOR_LAN_HOST` | 未设置 | 留空时允许通过私网 IP 访问。指定后，局域网浏览器和 Agent 都要使用该主机名或 IP。填写时不带协议和端口 |
| `TRAFFIC_MONITOR_UPLOAD_URL` | 未设置 | 设为 Hub 根地址后启用上报，包含协议和端口 |
| `TRAFFIC_MONITOR_POLL_INTERVAL` | `15s` | 采样间隔，须在 `5s` 至 `1m` 之间，格式或范围错误会阻止启动 |
| `TRAFFIC_MONITOR_UPLOAD_INTERVAL` | `2m` | 后台上报和心跳间隔，限制在 `10s` 至 `10m`。超出范围取最近的边界，格式无效时使用默认值 |

启动时，非空的 `MIHOMO_URL` 和 `MIHOMO_SECRET` 会分别覆盖并保存对应设置。移除环境变量后，程序会沿用数据库中保存的值。要清空密钥，先移除启动环境中的密钥，再在本机「设置」中留空保存。请妥善保管 `.env` 和数据目录。

## 看板与统计

- **点击排行中的一项**，走势和用量会跟随筛选。点「查看全部」取消筛选。Mihomo 未提供规则的流量仍计入总量，在「规则」排行中隐藏。
- **按浏览器本地时间查询**。「7 天」包含今天，自定义范围包含结束时间所在的整分钟。「汇总」适合查看长期走势，应用排行和连接明细仅在「细节」提供。
- **域名分组默认开启，直连过滤默认关闭**。开启「过滤 DIRECT 直连流量」后，该设备新采集的直连流量不再计入统计，也不参与自动切换。已有记录保持不变。

### 自动切换节点

在采集设备的本机看板打开「自动切换」，启用策略组，选择目标节点，填写流量阈值和冷却时间。支持 `select` 和 `fallback` 策略组。

每条连接归入代理链中首个已启用的策略组。同一主机在同一策略组内的上传和下载合计达到阈值，且已过冷却期时，就会触发切换。每个自然分钟重新累计，整台设备每分钟最多触发一次。目标为另一个已启用的策略组时，可继续按配置切换。

开启「自动恢复原节点」后，达到恢复时间会在后续有效采样时尝试恢复。再次触发会重新计时，恢复前发现节点已被手动更改则取消恢复。执行结果见「最近触发记录」。

## 数据存储与保留

数据文件为运行目录下的 `data/traffic_monitor.db`，Windows 以 EXE 所在目录为准，Docker 使用 `/data/traffic_monitor.db`。首次启动使用空目录。日常更新时正常退出，备份整个数据目录，保留设备 ID 和启动配置。

- **采集器按分钟累计**，看板可以读取尚在内存中的数据。通常每 10 分钟写入已结束的分钟，Agent 在上报前还会写入当前分钟。正常退出会写入剩余记录，强制结束可能丢失尚未写入的流量。
- **明细默认保留 30 天**，可在「设置」中调整为 1 至 365 天。日汇总保留期为该值的 4 倍。为处理补传，Hub 按日汇总的期限保留完整 UTC 日的分钟记录，默认约 120 天。Agent 会保留未获确认的记录。
- **清除流量只影响当前数据库**。清除 Agent 上的流量不会删除 Hub 的副本，也不会从 Hub 下载历史。清除 Hub 上的流量后，Agent 未确认或仍在更新的分钟可能再次出现。

## 常见问题

| 现象 | 检查方法 |
| --- | --- |
| 看板能打开，但流量一直为零 | 检查控制器地址、密钥和直连过滤，用持续下载跨过两次有效采样。macOS / Linux 查看终端输出，Windows 查看程序旁的 `data\traffic-monitor.log`。 |
| 统计比实际流量少 | 在两次采样之间建立又关闭的短连接，以及连接关闭前的最后一段流量可能漏记。可缩短采样间隔。遇到不完整快照时，程序保留上次有效计数并跳过本次切换和恢复判断。 |
| 局域网访问返回 403 | 确认 Hub 模式已开启，客户端在受信任的私网内，访问地址与 `TRAFFIC_MONITOR_LAN_HOST` 匹配。 |
| 找不到「设置」或「自动切换」 | 在目标设备上通过 `127.0.0.1` 打开看板，选择该设备自身作为数据来源。自动切换还需配置 Mihomo。 |
| Hub 看不到 Agent | 从 Agent 访问 Hub 的 `/health`，再检查 `/api/time` 返回的 `protocolVersion` 是否为 `4`。核对上报地址和端口，确保设备 ID 与 Hub 和其他 Agent 都不同。 |
| 早期记录无法按小时查看 | 分钟记录过期后只剩整日汇总。扩大范围以包含完整的 UTC 日期，或改查近期数据。 |

## 来源与许可

基于 [zhf883680/clash-traffic-monitor](https://github.com/zhf883680/clash-traffic-monitor) 开发，保留原作者的 [MIT 许可与版权声明](./LICENSE)。感谢 [metacubexd](https://github.com/MetaCubeX/metacubexd)、[Neko Master](https://github.com/foru17/neko-master) 和 [Linux DO](https://linux.do) 社区。
