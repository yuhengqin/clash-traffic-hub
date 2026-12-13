import assert from "node:assert/strict"
import { once } from "node:events"
import { createServer as createHTTPServer } from "node:http"
import { resolve } from "node:path"
import { test } from "node:test"
import { createServer } from "vite"
import config from "../vite.config.js"

test("开发预览仅从回环地址读取看板，写操作不发往服务", async t => {
  const { server } = config
  assert.equal(server.host, "127.0.0.1")
  assert.equal(server.cors, false)
  const requests = []
  const hub = createHTTPServer((req, res) => {
    requests.push([req.method, req.url, req.headers.host, req.headers.origin])
    res.end("ok")
  }).listen(0, server.host)
  await once(hub, "listening")
  t.after(() => hub.close())

  // 每个转发目标都替换成临时服务，测试不接触真实 Hub。
  const target = "http://127.0.0.1:" + hub.address().port
  const proxy = Object.fromEntries(Object.entries(server.proxy).map(([key, opts]) => [key, { ...opts, target }]))
  const dev = await createServer({
    configFile: false, root: config.root, logLevel: "silent",
    server: { ...server, proxy, port: 0, watch: null, hmr: false },
    optimizeDeps: { noDiscovery: true },
  })
  t.after(() => dev.close())
  await dev.listen()
  const host = "127.0.0.1:" + dev.httpServer.address().port
  const origin = "http://" + host
  const path = "/api/devices?live=1"
  assert.equal(await (await fetch(origin + path, { headers: { Origin: origin } })).text(), "ok")
  for (const [method, url] of [
    ["DELETE", "/api/traffic/logs"], ["PUT", "/api/settings"], ["POST", "/api/ingest/buckets"],
  ]) {
    const res = await fetch(origin + url, { method })
    assert.equal(res.status, 405)
    assert.match((await res.json()).error, /只读/)
  }
  assert.deepEqual(requests, [["GET", path, host, origin]])
  const outside = resolve("package.json").replaceAll("\\", "/")
  assert.equal((await fetch(origin + "/@fs/" + outside)).status, 403)
})
