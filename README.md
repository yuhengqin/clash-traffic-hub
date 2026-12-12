<div align="center">
  <img src="web/favicon.svg" width="72" height="72" alt="" />
  <h1>Clash Traffic Hub</h1>
  <p><strong>在一个看板里，查清每台设备的 Clash / Mihomo 流量用在了哪里。</strong></p>
  <p>
    <a href="https://github.com/yuhengqin/clash-traffic-hub/releases/latest"><img alt="下载最新版本" src="https://img.shields.io/github/v/release/yuhengqin/clash-traffic-hub?label=release&amp;style=flat-square" /></a>
    <a href="https://github.com/yuhengqin/clash-traffic-hub/stargazers"><img alt="GitHub Stars" src="https://img.shields.io/github/stars/yuhengqin/clash-traffic-hub?style=flat-square" /></a>
    <a href="./LICENSE"><img alt="MIT License" src="https://img.shields.io/badge/license-MIT-16855b?style=flat-square" /></a>
  </p>
  <p>
    <a href="#快速开始">快速开始</a> ·
    <a href="#多设备汇总">多设备</a> ·
    <a href="./README.docker.md">Docker</a> ·
    <a href="#常用配置">配置</a>
  </p>
</div>

Clash Traffic Hub 是一个轻量、自托管的流量分析工具。单机运行只需一个程序，内置 Web 看板，数据保存在本机 SQLite。多台设备可以各自采集，把统计结果发到同一个局域网看板，断网后自动补传。

![多设备看板示例，左侧按设备排行，中间列出所选设备访问的主机，右侧显示应用和代理链路](./readmeImg/image.png)

*截图使用模拟数据。*

## 可以查什么

- **哪台设备用量最大？** 在「全部设备」查看排行和流量占比。点击设备，上传、下载、总量和走势会一起切换。点「查看全部」返回。
- **哪个应用在下载？** 在「细节」中切到「应用」，选择应用和目标主机，查看连接使用的节点和代理链。应用名称取决于 Mihomo 提供的进程信息。
- **哪些流量走了代理？** 按主机、代理或规则查看用量。开启「过滤 DIRECT 直连流量」后，新匹配的直连流量不再计入，已有记录不变。
- **流量从什么时候开始增长？** 选择日期范围，在「细节」和「汇总」之间切换。汇总适合看长期变化，应用排行和连接明细仅在细节模式提供。

## 快速开始

先在需要采集的设备上运行 Clash / Mihomo，确认能访问它的外部控制器（External Controller）。如果只想集中接收其他设备的统计，可以直接[部署 Hub](#多设备汇总)。

### 1. 下载并启动

从 [Releases](https://github.com/yuhengqin/clash-traffic-hub/releases/latest) 下载与你的系统匹配的文件。程序文件名沿用 `traffic-monitor`，方便原地升级。版本变化见[更新日志](./RELEASE_NOTES.md)。

| 系统 | 下载文件 | 默认看板地址 |
| --- | --- | --- |
| Windows x64 | `traffic-monitor-windows-amd64.exe` | [127.0.0.1:18081](http://127.0.0.1:18081/) |
| macOS Apple Silicon | `traffic-monitor-macos-arm64` | [127.0.0.1:18080](http://127.0.0.1:18080/) |
| Linux x86-64 | `traffic-monitor-linux-amd64` | [127.0.0.1:18080](http://127.0.0.1:18080/) |
| Linux ARM64 | `traffic-monitor-linux-arm64` | [127.0.0.1:18080](http://127.0.0.1:18080/) |
| Linux ARM64（musl，如部分 OpenWrt 设备） | `traffic-monitor-linux-arm64-musl` | [127.0.0.1:18080](http://127.0.0.1:18080/) |

**Windows** 双击运行，右键系统托盘中的 Clash Traffic Hub，选择「打开统计页」。可在托盘启用当前用户的「开机自动启动」。移动程序后需重新勾选。同一登录会话内再次运行会打开已有看板。

**macOS / Linux** 在准备长期存放数据的目录运行。以 macOS 为例，Linux 请将两行中的文件名换成上表对应的文件。

```bash
chmod +x ./traffic-monitor-macos-arm64
./traffic-monitor-macos-arm64
```

<details>
<summary>从源码构建</summary>

需要 Go 1.21 或更高版本和 C 编译器。SQLite 使用 CGO，看板随 Go 程序一起构建。

```bash
git clone https://github.com/yuhengqin/clash-traffic-hub.git
cd clash-traffic-hub
go test ./...
CGO_ENABLED=1 go build -o traffic-monitor .
./traffic-monitor
```

以上命令适用于 macOS 和 Linux。Windows 托盘版使用 `go build -ldflags="-H=windowsgui" -o traffic-monitor-windows-amd64.exe .`。

</details>

### 2. 连接 Mihomo

用本机浏览器打开上表中的地址。首次启动时填写 **Mihomo URL**（例如 `http://127.0.0.1:9090`）和 **Secret**。控制器没有设置密钥时可留空。这里要填控制器地址，代理端口不能用于采集。

保存后让应用产生一些网络流量，再点「刷新」。程序默认每 15 秒读取一次 `/connections`，以首次有效快照为起点统计之后的流量增量。快照不完整时保留上次有效计数，跳过本次自动切换和恢复判断。两次采样之间开始并结束的短连接，以及连接关闭前的最后一段流量可能漏记。采样间隔越长，越容易漏记，自动切换的触发也会相应推迟。

## 多设备汇总

多设备访问统一使用 Hub 看板。原有单机远程代理和 Python 网关已移除，构建与运行均无需 Python。从旧版切换前请先阅读[数据保留与升级](#数据保留与升级)。

选一台常开的设备运行 **Hub**，其余设备运行同一个程序作为 **Agent**。每台 Agent 只连接自己的 Mihomo，在本地按分钟累计。上报包含尚未结束的分钟，Hub 固定每个原始分钟首次校时后的时间。即使不同分钟校到同一时刻，或同一连接命中不同规则，也会分别统计。重复或乱序上报时，同一条记录的上传量、下载量和次数各自取最大值。Hub 也可以采集本机流量。

> **只在受信任的私网中使用 Hub。** 局域网内能访问 Hub 的设备可以查看流量明细和提交统计。上报内容包含应用、主机、IP 和代理链路等信息。不要把端口转发到公网。

### 1. 启动 Hub

以下命令适用于 macOS / Linux，假设程序已命名为 `traffic-monitor`。将示例地址 `192.168.1.10` 换成 Hub 的实际局域网 IP。也可以使用 [Docker 部署 Hub](./README.docker.md)。

```bash
TRAFFIC_MONITOR_DEVICE_ID=hub \
TRAFFIC_MONITOR_HUB_MODE=true \
TRAFFIC_MONITOR_LISTEN=:18080 \
TRAFFIC_MONITOR_LAN_HOST=192.168.1.10 \
./traffic-monitor
```

在同一局域网打开 `http://192.168.1.10:18080/`。如果 Hub 只负责汇总，首次运行无需配置 Mihomo。需要采集本机流量时，可在启动时传入 `MIHOMO_URL` 和 `MIHOMO_SECRET`。

### 2. 让其他设备上报

每台设备使用独立的数据目录和固定、唯一的设备 ID。已经运行的程序请先正常退出，再带上以下环境变量重新启动。不要让两个实例共用同一个数据库。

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

这些命令只为本次运行或当前终端会话设置变量。需要随系统启动时继续上报，请把设备 ID 和 Hub 地址写入对应用户或服务的启动环境。Windows 托盘的自启动项只保存程序路径。

### 3. 确认设备已连接

在各台 Agent 的本机看板完成 Mihomo 设置。打开 Hub 的「数据来源」选择「全部设备」或单台设备。设备名称旁显示同步状态和最近联系时间。悬停可查看最近一次带有流量的上报时间。

- **查看当前流量**时，看板每 10 秒刷新，Hub 立即唤醒处于等待中的 Agent。有新增流量时，每次采样后就能上报。按默认设置，持续连接的流量从产生到显示通常在一个采样周期和一个刷新周期内，约 0 至 25 秒，另加网络和处理耗时。
- **无人查看**时，Agent 通过 `GET /api/time` 长轮询等待唤醒，默认每 2 分钟打包上报一次，没有新增流量时只发心跳。页面隐藏或只查看历史日期时停止续期，Hub 在 25 秒后结束加速。已设置的上报间隔仍然生效。
- **在线状态**由 Hub 根据最近一次成功接收数据或心跳的时间判断。没有联系记录时显示「等待上报」。默认超过 5 分钟未联系显示「离线或休眠」，保留历史数据，重新上报后恢复在线。自定义心跳较长时，超时取 5 分钟和两倍心跳间隔加 30 秒中的较大值。在线仅表示 Agent 最近联系过 Hub，无法据此判断 Mihomo 是否运行。
- Hub 暂时不可达时，Agent 把未确认的记录保存在本机，恢复连接后分批补传。重复上报同一条记录不会重复累计。Hub 写入分钟记录后即可确认，随后在后台按设备逐日补建汇总。补建期间查询会读取缺少汇总的分钟记录，重启后自动续建。
- 修改设置时，请在对应设备上用 `127.0.0.1` 打开本机看板，选择本机作为数据来源。域名分组和保留天数也只允许本机修改。局域网仍可查看统计和提交上报，限受信任的私网使用。

## 常用配置

直接运行二进制时，程序读取启动环境，**不会自动加载 `.env`**。Docker Compose 使用项目目录下的 `.env`。

| 环境变量 | 默认值 | 用途 |
| --- | --- | --- |
| `MIHOMO_URL` | 未设置 | 控制器基础地址，不带 `/connections` |
| `MIHOMO_SECRET` | 未设置 | 控制器密钥 |
| `TRAFFIC_MONITOR_LISTEN` | `127.0.0.1:18080`，Windows 为 `127.0.0.1:18081` | 看板监听地址 |
| `TRAFFIC_MONITOR_DEVICE_ID` | `local` | 使用小写字母、数字、下划线和短横线。`all` 保留给全部设备 |
| `TRAFFIC_MONITOR_HUB_MODE` | `false` | 设为 `true` 启用集中接收和局域网看板 |
| `TRAFFIC_MONITOR_LAN_HOST` | 未设置 | 访问 Hub 的主机名或 IP，不带协议和端口。留空可通过私网 IP 访问 |
| `TRAFFIC_MONITOR_UPLOAD_URL` | 未设置 | Agent 上报的 Hub 根地址，包含协议和端口 |
| `TRAFFIC_MONITOR_POLL_INTERVAL` | `15s` | Mihomo 采样间隔，可设为 `5s` 至 `1m` |
| `TRAFFIC_MONITOR_UPLOAD_INTERVAL` | `2m` | Agent 后台上报和空闲心跳间隔，限制在 `10s` 至 `10m`。查看当前流量时按采样更新 |

非空的 Mihomo 环境变量会覆盖并保存对应设置。移除变量或留空后，程序沿用数据库中已保存的值。请妥善保管 `.env` 和数据目录。

## 自动切换节点

在本机看板打开「自动切换」，选择策略组和目标节点，设置每分钟流量阈值及冷却时间。只有某个域名在一分钟内超过阈值，且该连接经过启用的策略组时，程序才会切换对应组。

- 支持 `select` 和 `fallback` 策略组。如果目标也是已启用的策略组，程序会继续按配置切换。
- 开启自动恢复后，达到设定的静默时间会尝试恢复原节点。再次触发会重新计时，手动切换节点则取消待恢复任务。
- 在「最近触发记录」查看触发域名、用量和执行结果。自动切换不会改写 Mihomo 规则。

## 数据保留与升级

| 运行方式 | SQLite 数据库位置 |
| --- | --- |
| macOS / Linux | 启动目录下的 `./data/traffic_monitor.db` |
| Windows | 程序旁的 `data\traffic_monitor.db`，日志也在该目录 |
| Docker | 容器内 `/data/traffic_monitor.db`，请持久化挂载 `/data` |

- **首次切换到数据库版本 4** 时，先退出所有旧 Agent，再停止旧 Hub。新版只接受空库或版本 4 的数据库。遇到旧库会停止启动并保留原数据，不会导入旧记录。Windows 只使用程序旁的数据库，启动时不会从工作目录复制旧库。
- **从零开始采集**时，所有设备都要使用新的空数据目录，沿用原设备 ID 和启动配置。空库不会继承保存在旧库中的控制器和其他设置，请在对应设备的本机看板重新配置。先启动新版 Hub，再启动新版 Agent。此后更新程序或重启时继续使用各自的版本 4 数据库，已有记录和设置会保留。
- **多设备同步**要求两端使用版本 4 的上报协议。Hub 拒收旧客户端的流量和心跳。新版 Agent 遇到旧 Hub 会保留数据并重试。首次绑定或换用新的 Hub 数据库时，Agent 按每批最多 500 条补传本机仍保留的新版分钟记录。已过期的本地明细无法通过补传恢复。
- **写入**以分钟为单位聚合。默认每 10 分钟写入已完成的记录。Agent 在上报前还会将当前分钟累计值写入本地，正常退出时会写入剩余记录并尝试上报。强制终止进程可能丢失最近尚未写入的数据。
- **清除本机数据**只影响当前数据库。Agent 清除后不会从 Hub 恢复旧明细，已上传的流量仍保留在 Hub。同一分钟内新产生的流量会单独累计。单独清除 Hub 不会清除 Agent 的本地记录，未确认的记录和仍在更新的分钟可能再次上报。
- **保留**天数在「设置」中调整，默认 30 天。日汇总保留时长为该值的 4 倍。Hub 为了接收补传，会按日汇总的保留范围整天保留分钟记录。Agent 在上报得到确认前会保留对应记录。
- **查询**按浏览器当地时间显示。「7 天」包含今天，自定义范围包含结束时间所在的整分钟。早期分钟记录过期后，完整日汇总仍可用于统计，无法精确绘制的部分会在看板中提示。

## 来源与许可

本项目基于 [zhf883680/clash-traffic-monitor](https://github.com/zhf883680/clash-traffic-monitor) 开发，保留原作者的 [MIT 许可与版权声明](./LICENSE)。本分支增加了多设备独立采集、集中汇总和断网补传，并支持按应用分析流量。

感谢 [metacubexd](https://github.com/MetaCubeX/metacubexd)、[Neko Master](https://github.com/foru17/neko-master) 和 [Linux DO](https://linux.do) 社区。
