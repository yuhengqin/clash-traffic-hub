// 真实写入仅发往本脚本启动的临时 Hub。浏览器内设置、自动切换和失败场景由路由拦截模拟。
const assert = require("node:assert/strict")
const { execFileSync, spawn } = require("node:child_process")
const { once } = require("node:events")
const fs = require("node:fs")
const net = require("node:net")
const os = require("node:os")
const path = require("node:path")
const { chromium } = require("playwright")
const { checkDashboard } = require("./dashboard-smoke.cjs")

const minute = 60000
const now = new Date()
now.setUTCHours(16, 32, 8, 0)
if (+now > Date.now()) now.setUTCDate(now.getUTCDate() - 1)
const start = +now - (16 * 60 + 32) * minute - 8000
const scale = 1024 ** 2
const devices = [["mac", "MacBook Pro", 21.84], ["windows", "Windows", 9.90], ["nas", "Home NAS", 5.06], ["linux", "Linux Mini", 1.62]]

async function seed(origin) {
  const { hubId, protocolVersion } = await (await fetch(origin + "/api/time")).json()
  let seed = 421
  const random = () => (seed = seed * 16807 % 2147483647) / 2147483647
  for (const [id, displayName, gb] of devices) {
    const samples = Array.from({ length: 199 }, (_, i) => {
      const hour = i / 12
      const spike = (center, width) => Math.exp(-((hour - center) ** 2) / width)
      const burst = .05 + spike(1.5, .2) * .16 + spike(6, .08) * .52 + spike(7, .12) * .3 +
        spike(8.2, .2) * .24 + spike(9.1, .02) * .8 + spike(10, .4) * .21 + spike(11.42, .08) * .75 +
        spike(12, .06) * .28 + spike(14, .25) * .32 + spike(15, .07) * .55 + (hour > 6 ? .07 : 0)
      return i === 137 ? 1.24 : burst * (.47 + random())
    })
    const factor = gb * scale * 1024 / samples.reduce((a, b) => a + b)
    const buckets = samples.map((value, i) => {
      const bucketStart = start + i * 5 * minute
      const total = Math.round(value * factor)
      const upload = Math.round(total * (.06 + random() * .15))
      const channel = i % 4
      return {
        bucketStart, bucketEnd: bucketStart + minute, agentBucketStart: bucketStart, upload, download: total - upload,
        sourceIP: "192.0.2.10", destinationIP: "198.51.100.24", process: ["Browser", "git", "Code", "curl"][channel],
        host: ["cdn.example.org", "objects.example.net", "registry.example.com", "files.example.org"][channel],
        chains: JSON.stringify(["自动选择", "香港 01"]), ruleGroup: "MATCH", outbound: "香港 01", count: 1,
      }
    })
    const response = await fetch(origin + "/api/ingest/buckets", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        protocolVersion, hubId, deviceId: id, displayName, epoch: "0123456789abcdef0123456789abcdef",
        clientSentAtMs: Date.now(), buckets,
      }),
    })
    assert.equal(response.status, 200)
    assert.equal((await response.json()).accepted, buckets.length)
  }
}

async function launchHub(dir) {
  const bin = path.join(dir, "hub")
  execFileSync("go", ["build", "-o", bin, "."], { env: { ...process.env, CGO_ENABLED: "1" } })
  const probe = net.createServer().listen(0, "127.0.0.1")
  await once(probe, "listening")
  const address = "127.0.0.1:" + probe.address().port
  await new Promise(resolve => probe.close(resolve))
  const server = spawn(bin, [], { cwd: dir, env: {
    PATH: process.env.PATH, TRAFFIC_MONITOR_LISTEN: address, TRAFFIC_MONITOR_HUB_MODE: "1",
    TRAFFIC_MONITOR_LAN_HOST: "hub.test",
  } })
  await new Promise((resolve, reject) => {
    const limit = setTimeout(() => { server.kill("SIGINT"); reject(Error("测试 Hub 启动超时")) }, 15000)
    server.once("error", reject)
    server.once("exit", code => { clearTimeout(limit); reject(Error("测试 Hub 退出 " + code)) })
    server.stderr.on("data", buf => {
      if (buf.toString().includes("listening on " + address)) {
        clearTimeout(limit)
        resolve()
      }
    })
  })
  return { server, origin: "http://" + address }
}

async function openPage(browser, origin, width, height, mock) {
  const phone = width < 768
  const page = await browser.newPage({
    viewport: { width, height }, isMobile: phone, hasTouch: phone, timezoneId: "UTC", colorScheme: "light",
    reducedMotion: "reduce", locale: "zh-CN",
  })
  const errors = []
  page.on("pageerror", error => errors.push(error.message))
  const queries = []
  page.on("request", request => {
    const url = new URL(request.url())
    if (url.pathname.startsWith("/api/")) queries.push(url)
    if (url.origin !== origin) errors.push("发现外部资源 " + url.hostname)
  })
  page.setDefaultTimeout(5000)
  await page.clock.setFixedTime(now)
  if (mock) await mock(page)
  await page.goto(origin)
  return { page, queries, async done() { await page.close(); assert.deepEqual(errors, []) } }
}

async function ready(page, layer = "ranking") {
  await page.locator('[data-layer="' + layer + '"] ' + (layer === "details" ? ".connection" : "tbody tr")).first().waitFor()
  await page.locator("#refreshBtn:enabled").waitFor()
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false)
}

async function checkAnalysis(browser, origin, width, height) {
  const { page, queries, done } = await openPage(browser, origin, width, height)
  const phone = width < 768
  await ready(page)
  assert.equal(await page.locator("#totalValue").innerText(), "38.42 GB")
  assert.equal(await page.locator("tbody tr").count(), 4)
  const first = await page.locator("tbody tr").first().boundingBox()
  assert.ok(first.y + first.height <= height, "首屏应至少显示一条完整排行")
  assert.ok(!queries.some(u => /substats|details/.test(u.pathname)))
  assert.ok(queries.some(u => u.searchParams.get("live") === "1"))
  assert.equal(await page.locator("#settingsBtn").count(), 0)
  await page.click(".theme")
  assert.equal(await page.locator("html").getAttribute("data-theme"), "dark")
  await page.click(".theme")
  await page.click("#deviceStatusSummary")
  await page.locator(".device-status").waitFor()
  await page.keyboard.press("Escape")
  await page.locator(".device-status").waitFor({ state: "hidden" })
  await page.locator('[data-label="mac"]').click()
  await ready(page, "secondary")
  assert.equal(await page.locator("#totalValue").innerText(), "21.84 GB")
  await page.click('[data-dimension="process"]')
  await ready(page)
  assert.equal(await page.locator("#dataSource").inputValue(), "mac")
  const lastQuery = queries.filter(u => u.pathname.endsWith("aggregate")).at(-1)
  assert.equal(lastQuery.searchParams.get("dimension"), "process")
  assert.equal(lastQuery.searchParams.get("device"), "mac")
  if (phone) await page.click(".search-toggle")
  await page.fill("#rankingSearch", "git")
  assert.equal(await page.locator("tbody tr").count(), 1)
  assert.equal(await page.locator("mark").innerText(), "git")
  assert.equal(await page.locator("#totalValue").innerText(), "21.84 GB")
  await page.click('[data-label="git"]')
  await ready(page, "secondary")
  await page.click('[data-label="objects.example.net"]')
  await ready(page, "details")
  assert.match(await page.locator(".connection").innerText(), /自动选择 → 香港 01/)
  const rect = await page.locator(".connection").boundingBox()
  assert.ok(phone ? rect.y < height / 2 : rect.y + rect.height <= height, JSON.stringify({ width, height, rect }))
  await page.click(".back")
  await ready(page, "secondary")
  assert.equal(await page.evaluate(() => document.activeElement.dataset.label), "objects.example.net")
  await page.goBack()
  await ready(page)
  assert.equal(await page.locator("#rankingSearch").inputValue(), "git")
  assert.equal(await page.evaluate(() => document.activeElement.dataset.label), "git")
  await page.click('[data-mode="summary"]')
  await ready(page)
  assert.equal(await page.locator('[data-dimension="host"]').getAttribute("aria-pressed"), "true")
  await page.locator("tbody button.name").first().click()
  await ready(page, "secondary")
  assert.equal(await page.locator("tbody button.name").count(), 0)
  assert.ok(!queries.some(u => u.pathname.endsWith("details") && u.searchParams.has("summary")))
  await done()
}

async function checkChart(browser, origin, phone) {
  const { page, queries, done } = await openPage(browser, origin, phone ? 390 : 1366, phone ? 844 : 768)
  await ready(page)
  const chart = page.locator("#trendChartWrap")
  const trend = () => queries.filter(u => u.pathname.endsWith("trend")).at(-1).searchParams
  if (phone) {
    await chart.tap({ position: { x: 180, y: 78 } })
    await page.locator("#trendTooltip").waitFor()
    await page.getByText("放大该时段", { exact: true }).tap()
  } else {
    const box = await chart.boundingBox()
    await page.mouse.move(box.x + 235, box.y + 64)
    await page.mouse.down()
    await page.mouse.move(box.x + 270, box.y + 60, { steps: 5 })
    await page.mouse.up()
  }
  await ready(page)
  await page.locator("#restoreRangeBtn").waitFor()
  assert.equal(+trend().get("bucket"), minute)
  await page.click("#restoreRangeBtn")
  await ready(page)
  assert.equal(+trend().get("start"), start)
  await chart.focus()
  await page.keyboard.press("ArrowRight")
  await page.keyboard.press("Shift+ArrowRight")
  await page.keyboard.press("Enter")
  await ready(page)
  assert.equal(+trend().get("end") - +trend().get("start") + 1, 10 * minute)
  await page.click("#restoreRangeBtn")
  await ready(page)
  await page.click('[data-series="total"]')
  assert.equal(await page.locator(".peak").count(), 0)
  await page.click('[data-series="total"]')
  if (phone) await page.getByText("放大至峰值时段", { exact: true }).tap()
  else await page.click(".peak")
  await ready(page)
  assert.equal(+trend().get("end") - +trend().get("start") + 1, 60 * minute)
  await page.click("#rangeMenuBtn")
  await page.fill("#start", now.toISOString().slice(0, 10) + "T11:00")
  await page.fill("#end", now.toISOString().slice(0, 10) + "T10:59")
  await page.click("#rangeForm button[type=submit]")
  await page.locator("#rangeForm [role=alert]").waitFor()
  await page.fill("#end", now.toISOString().slice(0, 10) + "T11:59")
  await page.click("#rangeForm button[type=submit]")
  await ready(page)
  assert.equal(+trend().get("bucket"), minute)
  assert.equal(+trend().get("end") - +trend().get("start") + 1, 60 * minute)
  await done()
}

async function checkPermissions(browser, origin) {
  const { page, queries, done } = await openPage(browser, origin, 1440, 900)
  await ready(page)
  await page.selectOption("#dataSource", "local")
  await page.locator("#refreshBtn:enabled").waitFor()
  if (origin.includes("hub.test")) {
    assert.ok(!queries.some(url => /settings|auto-switch/.test(url.pathname)))
    assert.equal(await page.locator("#settingsBtn").count(), 0)
    assert.equal(await page.evaluate(async () => (await fetch("/api/settings")).status), 403)
    await page.selectOption("#dataSource", "mac")
    await ready(page)
    assert.equal(await page.locator("#autoSwitchBtn").count(), 0)
  } else {
    await page.click("#settingsBtn")
    await page.click("#clearTrafficBtn")
    const confirm = page.locator("dialog").last()
    assert.match(await confirm.innerText(), /所有设备的流量明细/)
    await confirm.getByText("取消", { exact: true }).click()
    await page.fill("#retentionDays", "35")
    await page.route("**/api/settings", route => route.fulfill({ status: 500, json: { error: "测试保存失败" } }))
    await page.locator("#settingsForm button[type=submit]").click()
    await page.locator("#settingsForm [role=alert]").waitFor()
    assert.equal(await page.locator("#retentionDays").inputValue(), "35")
    await page.keyboard.press("Escape")
    await page.locator("dialog").waitFor({ state: "detached" })
    assert.ok(!queries.some(url => url.pathname.endsWith("/logs")))
  }
  await done()
}

async function checkAgent(browser, origin) {
  const config = { enabled: false, restoreEnabled: false, thresholdBytesPerMinute: 0, cooldownSeconds: 0, restoreQuietMinutes: 0, groupTargets: [] }
  let saved = null
  const pending = Promise.withResolvers()
  const { page, done } = await openPage(browser, origin, 390, 844, async page => {
    await page.route("**/api/devices*", route => route.fulfill({ json: {
      hubMode: false, localDeviceId: "local", devices: [{ deviceId: "local", isLocal: true }],
      localControls: true, retentionDays: 30, domainGroupingEnabled: true,
    } }))
    await page.route("**/api/settings", route => route.fulfill({ json: route.request().method() === "PUT"
      ? { ok: true, url: "http://controller.test" }
      : { mihomo: { url: "", secret: "" }, filterDirectTraffic: false, domainGroupingEnabled: true, retentionDays: 30 } }))
    await page.route("**/api/auto-switch/settings", route => {
      if (route.request().method() === "PUT") saved = route.request().postDataJSON()
      return route.fulfill({ json: saved || config })
    })
    await page.route("**/api/auto-switch/groups", async route => {
      await pending.promise
      await route.fulfill({ json: [{ name: "自动选择", type: "select", now: "A", all: ["A", "B"] }] })
    })
    await page.route("**/api/auto-switch/events", route => route.fulfill({ json: [] }))
  })
  const dialog = page.locator("dialog").last()
  await page.waitForSelector("#settingsUrl")
  assert.match(await dialog.innerText(), /连接 Mihomo/)
  assert.equal(await page.locator("#clearTrafficBtn").count(), 0)
  await page.keyboard.press("Escape")
  assert.ok(await dialog.isVisible())
  await page.fill("#settingsUrl", "http://controller.test")
  await page.click("#settingsForm button[type=submit]")
  await page.click("#settingsBtn")
  await page.click("#clearTrafficBtn")
  assert.match(await dialog.innerText(), /尚未上报/)
  await dialog.getByText("取消", { exact: true }).click()
  await page.keyboard.press("Escape")
  await page.click("#autoSwitchBtn")
  await page.fill("#autoSwitchThreshold", "222")
  pending.resolve()
  await page.locator(".group select").selectOption("B")
  assert.equal(await page.locator("#autoSwitchThreshold").inputValue(), "222")
  await page.getByText("刷新策略组", { exact: true }).click()
  await page.locator("#autoSwitchForm button[type=submit]:enabled").waitFor()
  assert.equal(await page.locator(".group select").inputValue(), "B")
  assert.equal(await page.locator("#autoSwitchThreshold").inputValue(), "222")
  await page.click("#autoSwitchForm button[type=submit]")
  await page.locator("dialog").waitFor({ state: "detached" })
  assert.equal(saved.groupTargets[0].targetProxy, "B")
  assert.equal(saved.thresholdBytesPerMinute, 222 * scale)
  await done()
}

async function checkEdgeCases(browser, origin) {
  const { page, done } = await openPage(browser, origin, 390, 844)
  await ready(page)
  const long = "storage." + "cluster-".repeat(18) + "example.net"
  await page.route("**/api/traffic/aggregate?*", route => route.fulfill({
    json: Array.from({ length: 55 }, (_, i) => ({
      label: i === 51 ? long : "cache-" + i + ".example.org",
      upload: i, download: 200 - i * 2, total: 200 - i,
    })),
  }))
  await page.click('[data-dimension="host"]')
  await ready(page)
  await page.getByText("下一页", { exact: true }).click()
  await ready(page)
  await page.locator('[data-label="' + long + '"]').click()
  await page.locator('[data-layer="secondary"] .empty').waitFor()
  await page.click(".back")
  await ready(page)
  assert.equal(await page.evaluate(() => document.activeElement.dataset.label), long)
  assert.equal(await page.locator("tbody tr").count(), 5)
  await page.click(".sort")
  await page.getByText("上传从低到高", { exact: true }).click()
  assert.equal(await page.locator("tbody tr").count(), 50)
  assert.equal(await page.locator("tbody tr").first().locator("button.name").innerText(), "cache-0.example.org")
  await page.click(".search-toggle")
  await page.fill("#rankingSearch", "missing")
  await page.getByText("没有匹配的结果", { exact: false }).waitFor()
  await page.getByText("清除搜索", { exact: true }).click()
  await ready(page)
  const before = await page.locator("#totalValue").innerText()
  await page.route("**/api/traffic/trend?*", route => route.fulfill({ status: 500, json: { error: "测试读取失败" } }))
  await page.click("#refreshBtn")
  await page.locator(".notice.error").waitFor()
  assert.equal(await page.locator("#totalValue").innerText(), before)
  await page.click("#rangeMenuBtn")
  await page.locator("dialog").getByText("昨天", { exact: true }).click()
  await page.locator(".notice.error").waitFor()
  assert.equal(await page.locator("#totalValue").innerText(), "—")
  await page.unroute("**/api/traffic/trend?*")
  await page.route("**/api/traffic/trend?*", route => route.fulfill({
    json: [{ timestamp: start - 86400000, upload: 0, download: 0, archived: true }],
  }))
  await page.click("#refreshBtn")
  await page.getByText("切换到汇总", { exact: true }).click()
  await ready(page)
  assert.equal(await page.locator('[data-mode="summary"]').getAttribute("aria-pressed"), "true")
  await done()
}

async function main() {
  assert.ok(process.platform !== "win32" && !fs.existsSync("/.dockerenv"), "仅在非容器 macOS/Linux 中运行独立的测试 Hub")
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "traffic-dashboard-"))
  const { server, origin } = await launchHub(dir)
  const lan = origin.replace("127.0.0.1", "hub.test")
  let browser
  try {
    browser = await chromium.launch({ args: ["--host-resolver-rules=MAP hub.test 127.0.0.1", "--no-proxy-server"] })
    await checkDashboard(browser, origin, { width: 1440, height: 900 })
    await seed(origin)
    await checkDashboard(browser, origin, { width: 390, height: 844 })
    console.log("嵌入资源、缓存与隔离 Hub 上报通过")
    await checkAnalysis(browser, origin, 1366, 768)
    await checkAnalysis(browser, lan, 390, 844)
    console.log("桌面和手机筛选、逐层查询与返回通过")
    await checkChart(browser, origin, false)
    await checkChart(browser, lan, true)
    console.log("鼠标框选、键盘与触摸缩放、自定义时段通过")
    await checkEdgeCases(browser, origin)
    console.log("长域名、翻页、排序、局部失败和归档提示通过")
    await checkPermissions(browser, origin)
    await checkPermissions(browser, lan)
    await checkAgent(browser, origin)
    console.log("本机和局域网访问、首次配置、保存失败、清除确认与策略组草稿通过")
  } finally {
    await browser?.close()
    if (server.exitCode === null && server.signalCode === null) {
      const exited = once(server, "exit")
      server.kill("SIGINT")
      await exited
    }
    fs.rmSync(dir, { recursive: true, force: true })
  }
}
main().catch(error => { console.error(error); process.exitCode = 1 })
