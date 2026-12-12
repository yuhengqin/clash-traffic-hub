# 用 Docker 运行 Clash Traffic Hub

在常开的主机上从源码构建 Hub。容器提供看板和 SQLite，其他设备按 [Agent 启动说明](./README.md#多设备汇总)采集并上报。如果只统计一台电脑的流量，可直接[运行本机程序](./README.md#快速开始)。

> 默认映射宿主机端口 `8080`。能访问 Hub 的局域网设备可以查看流量明细和提交统计，只在受信任的私网开放该端口。

**升级到 v2.8.0 前**请先看[升级须知](./README.md#升级到-v280)。如果当前容器来自 v2.7.1 或更早的发行版，请先正常退出并备份旧目录、原镜像和 `.env`，在新的工作目录中使用空的 `./data` 启动，同时更新所有 Agent。旧数据库不能直接挂给新版容器。版本 4 数据库可继续使用。

构建镜像时由 Node.js 阶段生成看板，最终镜像仅运行内嵌看板的 Go 服务，宿主机无需安装 Node.js。

## 使用 Docker Compose

在安装了 Docker 和 Compose 的主机上，进入仓库根目录。确保 `./data` 由这个 Hub 独占。首次部署时，如果只接收上报，可以直接使用示例配置。

```bash
cp -n .env.example .env
docker compose up -d --build
docker compose ps
```

1. 在宿主机访问[健康检查](http://127.0.0.1:8080/health)，应返回 `{"status":"ok"}`。打开[看板](http://127.0.0.1:8080/)。
2. 假设宿主机的私网地址为 `192.168.1.10`，在每台 Agent 上设置 `TRAFFIC_MONITOR_UPLOAD_URL=http://192.168.1.10:8080`，并给每台设备设置不同的 `TRAFFIC_MONITOR_DEVICE_ID`。默认 Hub 已使用 `hub`。
3. 在看板「数据来源」中确认 Agent 出现。在该设备上产生持续流量，选择它并确认总量增长。只有心跳时也会显示在线。

## 配置和更新

[Compose 文件](./docker-compose.yml)读取仓库根目录的 `.env`，示例见 [`.env.example`](./.env.example)。更改配置后执行 `docker compose up -d`。使用版本 4 数据库的同版本更新，保留 `.env` 和 `./data`，执行 `docker compose up -d --build` 重新构建。

| 需要调整的内容 | 做法 |
| --- | --- |
| 看板端口 | 只换宿主机端口时，修改 `ports` 映射左侧的端口，并同步调整 Agent 的上报地址。容器监听地址保持 `:8080`，健康检查也使用容器内的 `8080`。 |
| 访问地址 | `TRAFFIC_MONITOR_LAN_HOST` 留空时可使用私网 IP。指定主机名或 IP 后，局域网浏览器和 Agent 都要用该地址，否则可能返回 403。变量值不包含协议或端口。 |
| 仅接收上报 | 新建数据库时将 `MIHOMO_URL` 和 `MIHOMO_SECRET` 留空。已有数据库会沿用保存的值，清空环境变量不会删除这些设置。 |
| 同时采集 | 填写容器内可访问的控制器地址和密钥。同一 Docker 网络中的服务名为 `mihomo` 时可用 `http://mihomo:9090`。容器内的 `127.0.0.1` 指向容器自身。 |
| 数据持久化 | 宿主机的 `./data` 挂载至容器的 `/data`。不要让其他容器或本机程序共用该目录。备份时保护好其中的控制器设置和流量明细。 |

通过端口映射访问时，即使用宿主机的 `127.0.0.1`，容器也可能将请求识别为局域网访问，此时看板会隐藏本机控制项。需要排查启动或采集问题时，运行 `docker compose logs --tail=100 traffic-monitor`。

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

[配置项](./README.md#常用配置) · [数据存储与保留](./README.md#数据存储与保留) · [常见问题](./README.md#常见问题)
