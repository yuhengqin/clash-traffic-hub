# 用 Docker 运行 Clash Traffic Hub

在常开的主机上从源码构建 Hub。容器提供看板和 SQLite，其他设备按 [Agent 启动说明](./README.md#2-启动-agent)采集并上报。如果只统计一台电脑的流量，可直接[运行本机程序](./README.md#快速开始)。

> 默认映射宿主机端口 `8080`。未启用令牌验证时，能访问 Hub 的局域网设备可以查看流量明细和提交统计，只在受信任的私网开放该端口。

首次部署请准备与 Agent 相同的协议 5 开发版源码，在源码根目录选择 [Docker Compose](#使用-docker-compose) 或 [docker run](#使用-docker-run) 启动。镜像构建时会自动打包看板，宿主机无需安装 Node.js。已有容器请先看[升级步骤](#升级已有实例)。

## 使用 Docker Compose

在安装了 Docker 和 Compose 的主机上，确保 `./data` 由这个 Hub 独占。首次部署时，如果只接收上报，可以直接使用示例配置。

```bash
cp -n .env.example .env
docker compose up -d --build
docker compose ps
```

## 验证部署

以下示例使用默认宿主机端口 `8080`，请按实际映射替换。

1. 在宿主机访问[健康检查](http://127.0.0.1:8080/health)，应返回 `{"status":"ok"}`。打开[看板](http://127.0.0.1:8080/)，确认页脚显示协议 5，访问 `/api/time` 检查 `protocolVersion` 为 `5`。**保留原库升级时，先核对一段已知的历史流量。** 若记录缺失，先检查挂载路径，再启动 Agent。
2. 在 Agent 所在设备上访问 `http://192.168.1.10:8080/health`，应得到相同结果。将示例 IP 换成宿主机的私网 IP。如果设置了 `TRAFFIC_MONITOR_LAN_HOST`，请使用指定的主机名或 IP。
3. 将上一步验证过的地址去掉 `/health`，作为 Agent 的上报地址，例如 `TRAFFIC_MONITOR_UPLOAD_URL=http://192.168.1.10:8080`。每台设备的 `TRAFFIC_MONITOR_DEVICE_ID` 必须唯一，默认 Hub 已使用 `hub`。
4. [启动 Agent](./README.md#2-启动-agent) 后，在 Hub 看板「数据来源」中选择该设备。在 Agent 上产生持续流量，按[确认上报](./README.md#3-确认上报)核对总量增长和最近流量上报时间。仅收到心跳也会显示在线。

## 升级已有实例

先阅读[升级须知](./README.md#升级须知)，准备与 Agent 匹配的开发版源码。下面以默认容器名和挂载路径为例。

1. 确认旧容器的 `/data` 已挂载到宿主机，记下实际路径和端口映射。要沿用原库时，记下一台设备在某个完整日期的流量，供升级后核对。让各 Agent 完成上报后正常退出，再按下表停止 Hub。
2. 备份完整的数据目录、`.env`、部署配置和旧镜像。重新构建会复用 `clash-traffic-hub:local` 标签。
3. **停止的容器仍占用 `traffic-monitor` 这个名称。** 确认备份后，按原启动方式释放容器名，保留宿主机上的数据目录。

| 原启动方式 | 备份前停止 Hub | 备份后释放容器名 |
| --- | --- | --- |
| Docker Compose | 在旧目录执行 `docker compose stop` | 在旧目录执行 `docker compose down`。原目录继续使用同一 Compose 项目时可跳过 |
| `docker run` | `docker stop traffic-monitor` | `docker rm traffic-monitor` |

按原版本准备新版源码和数据，核对设备 ID、访问地址及端口映射。同步更新所有 Agent，待 Hub 验证通过后再启动它们。

| 原版本 | 新版启动目录 |
| --- | --- |
| 已使用版本 5 数据库的开发版 | 可在原目录更新源码，保留 `.env` 和 `./data`。若解压到新目录，请将原 `.env` 和停机后的完整数据目录复制到新版源码根目录，确认数据库位于 `./data/traffic_monitor.db`。 |
| v2.9.0、v2.8.0 或更早的发行版 | 将源码解压到新目录，执行 `cp -n .env.example .env`，参照原配置填写 `.env`，使用空的 `./data`。不要挂载旧库。各 Agent 也须使用新的空数据目录。 |

在新版源码根目录执行 `docker compose up -d --build`，或按下方 [docker run](#使用-docker-run) 步骤重新构建和启动。沿用版本 5 数据库时，首次启动会自动补建设备索引和用量合计。等待健康检查通过后，按[验证部署](#验证部署)检查版本、历史记录和上报。

需要回退时，先停止 Agent 和新版 Hub，另存新版数据。在新版目录执行 `docker compose down`，或用 `docker rm traffic-monitor` 移除已停止的 `docker run` 容器。再恢复原镜像、配置和匹配的数据目录，按原方式启动 Hub 和对应版本的 Agent。

## 配置和更新

[Compose 文件](./docker-compose.yml)读取仓库根目录的 `.env`，示例见 [`.env.example`](./.env.example)。仅更改配置时执行 `docker compose up -d`。更新程序时请按[升级步骤](#升级已有实例)先更新源码再重新构建。

| 需要调整的内容 | 做法 |
| --- | --- |
| 看板端口 | 只换宿主机端口时，修改 `ports` 映射左侧的端口，并同步调整 Agent 的上报地址。容器监听地址保持 `:8080`，健康检查也使用容器内的 `8080`。 |
| 访问地址 | `TRAFFIC_MONITOR_LAN_HOST` 留空时可使用私网 IP。指定主机名或 IP 后，局域网浏览器和 Agent 都要用该地址，否则可能返回 403。变量值不包含协议或端口。 |
| 仅接收上报 | 新建数据库时将 `MIHOMO_URL` 和 `MIHOMO_SECRET` 留空。已有数据库会沿用保存的值，清空环境变量不会删除这些设置。 |
| 同时采集 | 填写容器内可访问的控制器地址和密钥。同一 Docker 网络中的服务名为 `mihomo` 时可用 `http://mihomo:9090`。容器内的 `127.0.0.1` 指向容器自身。 |
| 数据持久化 | 宿主机的 `./data` 挂载至容器的 `/data`。不要让其他容器或本机程序共用该目录。备份时保护好其中的控制器设置和流量明细。 |

通过端口映射访问时，即使用宿主机的 `127.0.0.1`，容器也可能将请求识别为局域网访问，此时看板会隐藏本机控制项。需要排查启动或采集问题时，运行 `docker compose logs --tail=100 traffic-monitor`。

### 可选的自动备份

在 `.env` 中设置 `TRAFFIC_MONITOR_BACKUP_DIR=/data/backups` 可将自动副本保存在已有挂载下。若要分盘保存，在 Compose 的 `volumes` 增加独立目录挂载，再将变量改为对应的容器内绝对路径。目标文件系统需要支持硬链接。启动后检查宿主机备份目录，应有带 UTC 日期和摘要的数据库副本。镜像内可用 `/root/traffic-monitor-enhanced verify-backup <副本文件>` 校验，提示检查通过才表示可读。副本包含敏感配置，轮换与离线恢复流程见[自动备份与恢复](./README.md#自动备份与恢复)。

### 可选的 HTTPS

启用[设备授权](./README.md#可选的-https-和设备授权)时，把宿主机的证书和授权目录以只读方式单独挂载到容器，`.env` 中填写容器内路径。不要把私钥复制到项目目录或打包进镜像。同步把健康检查地址改为与证书匹配的 HTTPS 地址，确保容器信任签发机构。官方示例中的 HTTP 探针只适用于默认配置。启动后 `docker compose ps` 应显示 healthy，局域网无凭据请求 `/api/devices` 应返回 401。

## 使用 docker run

如果不使用 Compose，在仓库根目录执行以下命令。两种方式任选一种。

```bash
cp -n .env.example .env
mkdir -p data
docker build -t clash-traffic-hub:local .
docker run -d --name traffic-monitor --restart unless-stopped \
  --env-file .env -p 8080:8080 \
  -v "$(pwd)/data:/data" clash-traffic-hub:local
```

启动后按[验证部署](#验证部署)检查版本和上报。

[配置项](./README.md#常用配置) · [数据存储与保留](./README.md#数据存储与保留) · [常见问题](./README.md#常见问题)
