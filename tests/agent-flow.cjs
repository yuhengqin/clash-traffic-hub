// 只使用临时目录和回环地址。模拟的是控制器响应，Hub、Agent、SQLite 和上报协议都走真实入口。
const assert = require("node:assert/strict")
const { spawn } = require("node:child_process")
const { once } = require("node:events")
const fs = require("node:fs")
const http = require("node:http")
const net = require("node:net")
const path = require("node:path")
const { setTimeout: pause } = require("node:timers/promises")

async function serve(server) {
  server.listen(0, "127.0.0.1")
  await once(server, "listening")
  return "127.0.0.1:" + server.address().port
}
async function until(label, ready) {
  const deadline = Date.now() + 22000
  do {
    if (await ready()) return
    await pause(120)
  } while (Date.now() < deadline)
  throw new Error("等待超时 " + label)
}

async function checkAgentFlow(dir) {
  const bin = path.join(dir, "hub")
  const active = new Set()
  const start = Math.floor(Date.now() / 60000 - 5) * 60000
  const range = "?start=" + start + "&end=" + (start + 3600000)
  let transmit = false
  const unexpected = []
  const controller = http.createServer((req, res) => {
    const [, id, ...suffix] = req.url.split("/")
    const endpoint = suffix.join("/")
    res.setHeader("Content-Type", "application/json")
    if (req.method !== "GET" || !["east", "west"].includes(id) || !["connections", "providers/proxies"].includes(endpoint)) {
      unexpected.push(req.method + " " + req.url)
      res.writeHead(404).end("{}")
      return
    }
    if (endpoint === "providers/proxies") {
      res.end(JSON.stringify({ providers: { [id]: {
        proxies: [{ server: "not-for-export.invalid" }], subscriptionInfo: { Upload: 123, Download: 456, Total: 1000000 },
      } } }))
      return
    }
    const step = transmit ? 1 : 0
    const base = id === "east" ? 100 : 200
    const connection = (host, chains, providerChains, up, down) => ({
      id: host, metadata: { host, process: "browser", sourceIP: "192.0.2.1", destinationIP: "198.51.100.2" },
      upload: 10 + up * step, download: 20 + down * step, chains, providerChains, rule: "MATCH",
    })
    res.end(JSON.stringify({
      uploadTotal: 1000 + step * (base + 7 + 4 + 9), downloadTotal: 2000 + step * (base * 3 + 3 + 1 + 2),
      connections: [
        connection("cdn.test", ["shared", "group"], [id], base, base * 3),
        connection("local.test", ["DIRECT"], [], 7, 3),
        connection("other.test", [], [], 4, 1),
      ],
    }))
  })
  const base = "http://" + await serve(controller)
  async function launch(id, hub) {
    const cwd = path.join(dir, "live-" + id)
    fs.mkdirSync(cwd, { recursive: true })
    const probe = net.createServer()
    const address = await serve(probe)
    await new Promise(resolve => probe.close(resolve))
    const child = spawn(bin, [], { cwd, env: {
      PATH: process.env.PATH, TRAFFIC_MONITOR_LISTEN: address, TRAFFIC_MONITOR_DEVICE_ID: id,
      TRAFFIC_MONITOR_POLL_INTERVAL: "5s", TRAFFIC_MONITOR_UPLOAD_INTERVAL: "10s",
      ...(hub ? { MIHOMO_URL: base + "/" + id, TRAFFIC_MONITOR_UPLOAD_URL: hub.origin } : { TRAFFIC_MONITOR_HUB_MODE: "true" }),
    } })
    active.add(child)
    const origin = "http://" + address
    let logs = ""
    child.stderr.on("data", chunk => { logs = (logs + chunk).slice(-8192) })
    child.once("exit", () => active.delete(child))
    await until("启动 " + id, () => {
      if (child.exitCode != null || child.signalCode) throw Error("进程提前退出 " + id + " " + logs)
      return logs.includes("listening on " + address)
    })
    async function api(route, body) {
      const response = await fetch(origin + "/api/" + route, {
        signal: AbortSignal.timeout(3000),
        ...(body && { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) }),
      })
      const data = await response.json()
      assert.equal(response.status, 200, route + " " + (data.error ?? ""))
      return data
    }
    return { child, origin, api }
  }
  async function stop(child) {
    if (child.exitCode != null || child.signalCode) throw Error("进程已提前退出")
    const result = once(child, "exit")
    child.kill("SIGINT")
    const timer = setTimeout(() => child.kill("SIGKILL"), 18000)
    try { assert.deepEqual(await result, [0, null]) } finally { clearTimeout(timer) }
  }
  try {
    const hub = await launch("center")
    await hub.api("devices?live=1")
    const east = await launch("east", hub), west = await launch("west", hub)
    for (const a of [east, west]) {
      await until("建立采样基线", async () => ["baseline", "active"].includes((await a.api("devices")).samplingStatus))
      await a.api("settings/direct-traffic-filter", { enabled: a === east })
    }
    await hub.api("subscriptions", {
      name: "东区", active: true, revision: 0, quotaBytes: 1000000, since: start, resetDay: 0, timeZone: "UTC",
      include: ["shared"], providers: ["east"], rates: { shared: 1500 },
    })
    transmit = true
    await until("两端采集和确认", async () => {
      const catalog = await hub.api("devices?live=1")
      return catalog.devices.filter(d => d.lastUploadAt > 0).length === 2
    })
    async function verify(server) {
      const rows = await server.api("traffic/aggregate" + range + "&dimension=device")
      assert.deepEqual(Object.fromEntries(rows.map(r => [r.label, r.total])), { east: 405, west: 815 })
      const meter = await server.api("traffic/meter" + range)
      assert.equal(meter.devices.length, 2)
      for (const m of meter.devices) {
        assert.equal(m.filteredUp + m.filteredDown, m.deviceId === "east" ? 10 : 0)
        assert.equal(m.unknownUp + m.unknownDown, 5)
        assert.equal(m.residualUp + m.residualDown, 11)
      }
      const observed = await server.api("traffic/subscription-sources")
      assert.deepEqual(observed.devices.map(d => [d.device, d.bytes, d.unknownBytes, d.nodes[0].name, d.nodes[0].providers]),
        [["west", 800, 5, "shared", ["west"]], ["east", 400, 5, "shared", ["east"]]])
      const [plan] = await server.api("traffic/subscriptions")
      assert.equal(plan.rawBytes, 400)
      assert.equal(plan.usedBytes, 600)
      return plan
    }
    const plan = await verify(hub)
    assert.deepEqual(plan.reports.map(s => [s.device, s.usedBytes]), [["east", 579]])
    assert.ok(!JSON.stringify(await hub.api("subscriptions/providers")).includes("not-for-export"))
    const status = await hub.api("diagnostics")
    assert.ok(status.devices.filter(d => !d.isLocal).every(d => !d.pending && d.health?.queued === 0))
    for (const service of [east, west, hub]) await stop(service.child)
    const reopened = await launch("center")
    assert.equal((await verify(reopened)).reports, undefined)
    await stop(reopened.child)
    assert.deepEqual(unexpected, [])
    console.log("双 Agent 真进程采集、直连过滤、计量差额、同名节点计费与 Hub 重启通过")
  } finally {
    const results = await Promise.allSettled([...active].map(stop))
    controller.closeAllConnections()
    await new Promise(resolve => controller.close(resolve))
    if (results.some(r => r.status === "rejected")) throw new Error("测试进程未能正常退出")
  }
}
module.exports = { checkAgentFlow }
