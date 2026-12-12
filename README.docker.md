# 用 Docker 部署 Clash Traffic Hub

以下示例从本仓库构建镜像，运行一个接收其他设备上报的 Hub。容器内置看板和 SQLite，不需要另装数据库。只想统计一台电脑的流量时，可直接使用[本机程序](./README.md#快速开始)。

> 仅在受信任的私网部署。Compose 默认发布宿主机的 `8080` 端口，局域网内的设备可以查看流量明细和提交统计。不要把该端口映射到公网。

## Docker Compose

在安装了 Docker 和 Compose 的主机上执行以下命令。已有部署请先阅读[升级说明](./README.md#数据保留与升级)。

```bash
git clone https://github.com/yuhengqin/clash-traffic-hub.git
cd clash-traffic-hub
cp -n .env.example .env
docker compose up -d --build
docker compose ps
```

在宿主机打开 [http://127.0.0.1:8080/](http://127.0.0.1:8080/)，或在局域网中使用宿主机的私网 IP。假设宿主机地址为 `192.168.1.10`，请在[每台 Agent](./README.md#多设备汇总) 上把 `TRAFFIC_MONITOR_UPLOAD_URL` 设为 `http://192.168.1.10:8080`。

## 配置说明

- [配置示例](./.env.example) 默认启用 Hub 模式，在容器内监听 `:8080`。不要把容器内的监听地址改为 `127.0.0.1`，否则宿主机无法通过端口映射访问看板。
- 通过主机名访问时，在 `.env` 中把 `TRAFFIC_MONITOR_LAN_HOST` 设成该名称，不含协议和端口。使用私网 IP 时可以留空。
- 只接收 Agent 的数据时，保留空的 `MIHOMO_URL` 和 `MIHOMO_SECRET`。要让 Hub 同时采集流量，填写**容器内可访问**的控制器地址和密钥。例如同一 Docker 网络里的服务名为 `mihomo` 时，可使用 `http://mihomo:9090`。容器内的 `127.0.0.1` 指向容器自身。
- 通过端口映射访问时，容器可能将请求识别为非本机访问，此时看板隐藏本机控制项，仍能查看数据。修改 `.env` 后运行 `docker compose up -d` 使其生效。移除变量不会清除数据库里保存的连接信息。
- 宿主机的 `./data` 挂载到容器的 `/data`。保留此目录和设备 ID，避免与其他实例共用同一个数据库。

## 使用 docker run

如果不用 Compose，在本仓库根目录准备好 `.env` 后执行以下命令。两种方式任选一种即可。

```bash
cp -n .env.example .env
mkdir -p data
docker build -t clash-traffic-hub:local .
docker run -d --name traffic-monitor --restart unless-stopped \
  --env-file .env -p 8080:8080 \
  -v "$(pwd)/data:/data" clash-traffic-hub:local
```

## 确认服务与更新

访问 `http://127.0.0.1:8080/health` 返回 `{"status":"ok"}` 表示看板服务可用。打开「数据来源」确认 Agent 已经上报。若首页返回 403，检查 `TRAFFIC_MONITOR_HUB_MODE=true`、访问地址与 `TRAFFIC_MONITOR_LAN_HOST` 是否匹配。

首次切换到数据库版本 4 时，先退出所有旧 Agent，再停止旧容器。保留原来的 `.env`，为 `/data` 挂载一个新的空目录，并重新配置仅保存在旧库的设置。程序遇到旧库会拒绝启动，旧 Agent 也无法继续上报。先启动新版 Hub，再启动使用新库的新版 Agent。后续更新时继续挂载已有的版本 4 数据目录。使用 Compose 更新时执行以下命令。

```bash
git pull --ff-only
docker compose up -d --build
```

[返回项目首页](./README.md) · [查看配置项](./README.md#常用配置)
