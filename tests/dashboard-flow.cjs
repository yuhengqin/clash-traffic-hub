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

async function openPage(browser, origin, width, height, mock, reducedMotion = "reduce", touch = width < 768) {
  const phone = width < 768
  const page = await browser.newPage({
    viewport: { width, height }, isMobile: phone, hasTouch: touch, timezoneId: "UTC", colorScheme: "light",
    reducedMotion, locale: "zh-CN",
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
  if (phone) {
    await page.locator("#rankingSearch").fill("")
    assert.equal(await page.evaluate(() => document.activeElement.id), "rankingSearch")
    assert.equal(await page.locator(".clear-query:visible, .search-toggle:visible").count(), 1)
    await page.click(".search-toggle")
    assert.equal(await page.locator("#rankingSearch").isVisible(), false)
  }
  await page.click('[data-mode="summary"]')
  await ready(page)
  assert.equal(await page.locator('[data-dimension="process"]').getAttribute("aria-pressed"), "true")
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
  const legend = key => page.locator('[data-series="' + key + '"]')
  const mode = name => page.locator(".trend-mode").getByText(name, { exact: true })
  const height = (await chart.boundingBox()).height
  const peakLabel = await page.locator(".peak-text").innerText()
  const bucket = page.getByLabel("时间粒度", { exact: true })
  assert.equal(await legend("total").getAttribute("aria-pressed"), "true")
  await legend("upload").click()
  assert.equal(await legend("upload").getAttribute("aria-pressed"), "true")
  assert.notEqual(await page.locator(".peak-text").innerText(), peakLabel)
  await mode("构成").click()
  assert.equal(await legend("total").count(), 0)
  assert.equal(await page.locator(".peak-text").innerText(), peakLabel)
  assert.ok(await page.locator(".trend-bar i").count() > 0)
  await page.click(".expand-trend")
  const dialog = page.getByRole("dialog")
  assert.ok(await dialog.locator("#trendChartWrap").isVisible())
  assert.ok((await chart.boundingBox()).height > height)
  assert.equal(await dialog.evaluate(el => el.scrollWidth > el.clientWidth), false)
  await mode("趋势").click()
  assert.equal(await legend("upload").getAttribute("aria-pressed"), "true")
  await page.keyboard.press("Escape")
  await dialog.waitFor({ state: "detached" })
  assert.equal(await page.evaluate(() => document.activeElement.matches(".expand-trend")), true)
  assert.equal(await chart.count(), 1)
  assert.equal(await legend("upload").getAttribute("aria-pressed"), "true")
  await legend("upload").click()
  assert.equal(await page.locator(".legend [aria-pressed=true]").innerText(), "全部")
  await legend("total").click()
  await page.click(".expand-trend")
  await bucket.selectOption(String(60 * minute))
  await ready(page)
  assert.equal(+trend().get("bucket"), 60 * minute)
  await dialog.getByRole("button", { name: "关闭", exact: true }).click()
  await dialog.waitFor({ state: "detached" })
  assert.equal(await bucket.inputValue(), String(60 * minute))
  await bucket.selectOption("0")
  await ready(page)
  assert.equal(+trend().get("bucket"), 5 * minute)
  if (phone) {
    await chart.tap({ position: { x: 180, y: 78 } })
    await page.locator("#trendTooltip").waitFor()
    await chart.tap({ position: { x: 180, y: 78 } })
    await page.locator("#trendTooltip").waitFor({ state: "detached" })
    await chart.tap({ position: { x: 180, y: 78 } })
    await page.getByText("放大附近", { exact: true }).tap()
    await ready(page)
    assert.equal(+trend().get("end") - +trend().get("start") + 1, 60 * minute)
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
  const peak = await page.locator(".peak").getAttribute("aria-label")
  const hm = peak.match(/(\d\d):(\d\d)–/)
  const peakStart = start + (+hm[1] * 60 + +hm[2]) * minute
  if (phone) await page.locator(".peak").tap()
  else await page.click(".peak")
  await ready(page)
  assert.equal(+trend().get("start"), peakStart)
  assert.equal(+trend().get("end") + 1, peakStart + 5 * minute)
  assert.ok((await page.locator(".scope").innerText()).includes(peakLabel.split("　")[0] + "（5 分钟）"))
  const ranking = queries.filter(u => u.pathname.endsWith("aggregate")).at(-1).searchParams
  assert.equal(ranking.get("start"), trend().get("start"))
  assert.equal(ranking.get("end"), trend().get("end"))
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

async function checkTrendFocus(browser, origin) {
  // 上传峰值与总量峰值故意错开。中间一段的三条线水平分离，便于直接点击曲线。
  const { page, queries, done } = await openPage(browser, origin, 1280, 850, async page => {
    await page.route("**/api/traffic/trend?*", route => {
      const params = new URL(route.request().url()).searchParams
      if (+params.get("bucket") !== 5 * minute) return route.continue()
      const rows = Array.from({ length: 12 }, (_, i) => ({
        timestamp: start + i * 5 * minute, coverage: "observed",
        upload: (i === 3 ? 150 : 50) * scale, download: (i === 9 ? 250 : 100) * scale,
      }))
      return route.fulfill({ json: rows })
    })
  })
  await ready(page)
  const plot = page.locator(".trend-slots")
  const chart = page.locator("#trendChartWrap")
  assert.match(await page.locator(".peak").innerText(), /00:45–00:50/)
  await page.locator(".legend").getByText("全部", { exact: true }).click()
  const box = await plot.boundingBox()
  await page.mouse.click(box.x + box.width / 2, box.y + box.height * 5 / 6)
  assert.equal(await page.locator(".legend [aria-pressed=true]").innerText(), "上传")
  assert.match(await page.locator(".peak").innerText(), /00:15–00:20.*150.00 MB/)
  await chart.click({ position: { x: 140, y: 110 } })
  const tip = await page.locator("#trendTooltip").innerText()
  assert.match(tip, /上传/)
  assert.doesNotMatch(tip, /下载/)
  assert.match(tip, /平均速率/)
  await page.click(".expand-trend")
  await page.locator("dialog #trendTooltip").waitFor()
  await page.locator("dialog .peak").click()
  await page.locator("dialog").waitFor({ state: "detached" })
  await ready(page)
  const rank = queries.filter(u => u.pathname.endsWith("aggregate")).at(-1).searchParams
  assert.equal(+rank.get("start"), start + 15 * minute)
  assert.equal(+rank.get("end") + 1, start + 20 * minute)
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
    assert.equal(await page.evaluate(() => document.activeElement.innerText), "取消")
    await page.keyboard.press("Enter")
    await page.locator("#clearConfirmBtn").waitFor({ state: "detached" })
    await page.fill("#retentionDays", "3")
    await page.click("#settingsForm button[type=submit]")
    await page.getByText("缩短期限并保存", { exact: true }).waitFor()
    assert.match(await confirm.innerText(), /7 天缩短到 3 天/)
    await page.keyboard.press("Escape")
    await page.locator("dialog").nth(1).waitFor({ state: "detached" })
    assert.equal(await page.locator("#retentionDays").inputValue(), "3")
    await page.fill("#retentionDays", "25")
    await page.route("**/api/settings", route => route.fulfill({ status: 500, json: { error: "测试保存失败" } }))
    await page.locator("#settingsForm button[type=submit]").click()
    await page.locator("#settingsForm [role=alert]").waitFor()
    assert.equal(await page.locator("#retentionDays").inputValue(), "25")
    await page.keyboard.press("Escape")
    await page.locator("dialog").waitFor({ state: "detached" })
    assert.ok(!queries.some(url => url.pathname.endsWith("/logs")))
  }
  await done()
}

async function checkAgent(browser, origin) {
  const config = { enabled: false, restoreEnabled: false, thresholdBytesPerMinute: 500 * scale, cooldownSeconds: 0, restoreQuietMinutes: 0,
    groupTargets: [{ groupName: "暂时离线", targetProxy: "C", enabled: false }] }
  let saved = null
  let firstRun = true, groupsFail = false, submitted, writes = 0, switchWrites = 0
  const pending = Promise.withResolvers()
  const { page, done } = await openPage(browser, origin, 390, 844, async page => {
    await page.route("**/api/devices*", route => route.fulfill({ json: {
      hubMode: false, localDeviceId: "local", devices: [{ deviceId: "local", isLocal: true }],
      localControls: true, retentionDays: 30, domainGroupingEnabled: true, samplingStatus: firstRun ? "unconfigured" : "denied",
    } }))
    await page.route("**/api/settings", route => {
      if (route.request().method() === "PUT") {
        submitted = route.request().postDataJSON()
        writes++
        firstRun = !submitted.mihomo.url
        return route.abort("failed")
      }
      return route.fulfill({ json: submitted || { mihomo: { url: "", secret: "" }, filterDirectTraffic: false, domainGroupingEnabled: true, retentionDays: 30 } })
    })
    await page.route("**/api/auto-switch/settings", route => {
      if (route.request().method() === "PUT") {
        saved = route.request().postDataJSON()
        if (++switchWrites === 1) return route.abort("failed")
      }
      return route.fulfill({ json: saved || config })
    })
    await page.route("**/api/auto-switch/groups", async route => {
      await pending.promise
      if (groupsFail) return route.fulfill({ status: 500, json: {} })
      await route.fulfill({ json: [{ name: "自动选择", type: "select", now: "A", all: ["A", "B"] }] })
    })
    await page.route("**/api/auto-switch/events", route => route.fulfill({ status: 503, json: {} }))
  })
  const dialog = page.locator("dialog").last()
  await page.waitForSelector("#settingsUrl")
  assert.match(await dialog.innerText(), /连接 Mihomo/)
  assert.equal(await page.locator("#clearTrafficBtn").count(), 0)
  assert.equal(await page.locator("#retentionDays").count(), 0)
  await page.keyboard.press("Escape")
  await dialog.waitFor({ state: "detached" })
  assert.equal(await page.locator("#dataSource").count(), 0)
  await page.reload()
  await page.click("#settingsBtn")
  await page.fill("#retentionDays", "40")
  await page.fill("#hourlyDays", "45")
  await page.click("#settingsForm button[type=submit]")
  await dialog.waitFor({ state: "detached" })
  assert.equal(submitted.preferencesOnly, true)
  assert.equal(writes, 1)
  await page.getByRole("button", { name: "连接 Mihomo" }).click()
  await page.fill("#settingsUrl", "not-an-address")
  await page.click("#settingsForm button[type=submit]")
  await page.locator("#urlError").waitFor()
  assert.ok(firstRun)
  await page.fill("#settingsUrl", "9090")
  await page.click("#settingsForm button[type=submit]")
  await page.getByText(/Mihomo 拒绝访问/).waitFor()
  assert.equal(writes, 2)
  assert.equal(submitted.mihomo.url, "http://127.0.0.1:9090")
  await page.getByRole("button", { name: "检查设置" }).click()
  await page.click("#clearTrafficBtn")
  assert.match(await dialog.innerText(), /尚未上报/)
  await dialog.getByText("取消", { exact: true }).click()
  await page.locator("#clearConfirmBtn").waitFor({ state: "detached" })
  await page.keyboard.press("Escape")
  await page.click("#autoSwitchBtn")
  await page.getByText("触发记录读取失败", { exact: false }).first().waitFor()
  assert.equal(await page.locator("#autoRestoreQuietMinutes").count(), 0)
  const toggle = page.getByText("启用自动切换", { exact: true })
  await toggle.click()
  assert.equal(await page.locator("#autoSwitchThreshold").inputValue(), "500")
  assert.equal(await page.locator("#autoSwitchCooldown").inputValue(), "0")
  await page.fill("#autoSwitchThreshold", "222")
  pending.resolve()
  await page.getByText("自动选择", { exact: true }).click()
  await page.locator(".group select").selectOption("B")
  const saveRect = await page.locator("#autoSwitchForm button[type=submit]").boundingBox()
  assert.ok(saveRect.y >= 0 && saveRect.y + saveRect.height <= 844)
  assert.equal(await page.locator("#autoSwitchThreshold").inputValue(), "222")
  await page.getByText("刷新策略组", { exact: true }).click()
  await page.locator("#autoSwitchForm button[type=submit]:enabled").waitFor()
  assert.equal(await page.locator(".group select").inputValue(), "B")
  assert.equal(await page.locator("#autoSwitchThreshold").inputValue(), "222")
  await page.click("#autoSwitchForm button[type=submit]")
  await page.locator("dialog").waitFor({ state: "detached" })
  assert.equal(saved.groupTargets.find(item => item.groupName === "自动选择").targetProxy, "B")
  assert.equal(saved.thresholdBytesPerMinute, 222 * scale)
  assert.equal(switchWrites, 1)
  assert.equal(saved.cooldownSeconds, 0)
  assert.deepEqual(saved.groupTargets[0], config.groupTargets[0])
  groupsFail = true
  const previous = saved
  await page.click("#autoSwitchBtn")
  await page.getByText(/无法更新策略组/).waitFor()
  await toggle.click()
  await page.click("#autoSwitchForm button[type=submit]")
  await dialog.waitFor({ state: "detached" })
  assert.deepEqual(saved, { ...previous, enabled: false })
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
  assert.equal(await page.locator("tbody tr").count(), 20)
  assert.match(await page.locator(".other").innerText(), /其他 35 项/)
  const tail = Array.from({length:35},(_,i) => 180-i).reduce((a,b)=>a+b)
  assert.match(await page.locator(".other").innerText(), new RegExp((tail/1024).toFixed(2) + " KB"))
  await page.click(".search-toggle")
  await page.fill("#rankingSearch","cache-46")
  assert.equal(await page.locator("tbody tr").count(),1)
  await page.locator('[data-label="cache-46.example.org"]').click()
  await page.locator('[data-layer="secondary"] .empty').waitFor()
  await page.click(".back")
  await ready(page)
  assert.equal(await page.locator("#rankingSearch").inputValue(),"cache-46")
  await page.fill("#rankingSearch","")
  await page.click(".search-toggle")
  if (process.env.DASHBOARD_SHOTS) await page.locator(".other").screenshot({ path: ".codex/other.png" })
  await page.click(".other")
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
    json: [{ timestamp: start - 86400000, upload: 0, download: 0, archived: true, noDetails: true }],
  }))
  await page.click("#refreshBtn")
  await page.getByText("切换到汇总", { exact: true }).click()
  await ready(page)
  assert.equal(await page.locator('[data-mode="summary"]').getAttribute("aria-pressed"), "true")
  await done()
}

async function checkMotionAndHistory(browser, origin) {
  const { page, done } = await openPage(browser, origin, 1366, 768, null, "no-preference")
  await ready(page)
  await page.fill("#rankingSearch", "Mac")
  await page.click('[data-label="mac"]')
  await ready(page, "secondary")
  await page.click('[data-range="7d"]')
  await ready(page, "secondary")
  await page.click("#clearFocusBtn")
  await ready(page)
  await page.click("#undoBtn")
  await ready(page, "secondary")
  assert.equal(await page.evaluate(() => history.state.depth), 1)
  await page.click(".back")
  await ready(page)
  await page.locator('[data-range="7d"][aria-pressed=true]').waitFor()
  await page.click("#clearFiltersBtn")
  await ready(page)
  await page.getByRole("button", { name: "撤销" }).click()
  await ready(page)
  assert.equal(await page.locator("#rankingSearch").inputValue(), "Mac")
  assert.equal(await page.locator('[data-range="7d"]').getAttribute("aria-pressed"), "true")
  await page.click('[data-range="today"]')
  await ready(page)
  await page.click('[data-label="mac"]')
  await ready(page, "secondary")

  // 明细慢响应时保留同一范围的趋势，用户可立刻返回，迟到的响应不能跳回明细。
  const delayed = Promise.withResolvers()
  await page.route("**/api/traffic/details?*", async route => {
    await delayed.promise
    await route.fulfill({ json: [] })
  })
  await page.locator("tbody .name").first().click()
  await page.locator('[data-layer="details"][aria-busy=true]').waitFor()
  assert.equal(await page.locator("#totalValue").innerText(), "21.84 GB")
  assert.ok(await page.locator("#trendChart svg").isVisible())
  await page.click(".back")
  delayed.resolve()
  await ready(page, "secondary")
  await page.click(".back")
  await ready(page)

  // 在过渡尚未结束时反向操作，结果和焦点仍然正确。
  await page.evaluate(() => {
    for (const mode of ["summary", "detail", "summary", "detail"]) document.querySelector('[data-mode="' + mode + '"]').click()
  })
  await ready(page)
  await page.locator('[data-mode=detail][aria-pressed=true]').waitFor()
  await page.click("#rangeMenuBtn")
  await page.waitForFunction(() => document.querySelector("dialog")?.getAnimations().some(a => a.transitionProperty === "opacity"))
  await page.keyboard.press("Escape")
  await page.locator("dialog").waitFor({ state: "detached" })
  assert.equal(await page.evaluate(() => document.activeElement.id), "rangeMenuBtn")
  await page.emulateMedia({ reducedMotion: "reduce", colorScheme: "dark" })
  await page.click("#rangeMenuBtn")
  assert.equal(await page.locator("dialog").evaluate(el => getComputedStyle(el).opacity), "1")
  assert.equal(await page.evaluate(() => document.getAnimations().length), 0)
  await page.fill("#start", "2090-02-02T11:00")
  await page.fill("#end", "2090-02-02T11:30")
  await page.click("#rangeForm button[type=submit]")
  await page.getByText("回到今天", { exact: true }).click()
  await ready(page)
  await page.click('[data-dimension="process"]')
  await ready(page)
  await page.locator(".copy").first().click()
  await page.locator(".copy.copied").waitFor()
  assert.equal(await page.locator(".explorer").getAttribute("data-layer"), "ranking")
  await done()
}

async function checkClearOutcome(browser, origin) {
  let calls = 0
  const { page, done } = await openPage(browser, origin, 320, 640, async page => {
    await page.route("**/api/traffic/logs*", route => {
      assert.equal(route.request().method(), "DELETE")
      assert.equal(new URL(route.request().url()).search, "")
      calls++
      return calls === 1 ? route.abort("failed") : route.fulfill({ json: { ok: true } })
    })
  })
  await ready(page)
  await page.selectOption("#dataSource", "local")
  await page.click("#settingsBtn")
  await page.click("#clearTrafficBtn")
  await page.click("#clearConfirmBtn")
  await page.locator("dialog").last().getByText(/未能确认是否已清除/).waitFor()
  assert.equal(calls, 1)
  assert.equal(await page.locator("#clearConfirmBtn").count(), 0)
  assert.ok(await page.getByRole("button", { name: "返回看板核对" }).isVisible())
  await page.keyboard.press("Escape")
  await page.locator("dialog").nth(1).waitFor({ state: "detached" })
  assert.ok(await page.locator("#clearTrafficBtn").isDisabled())
  await page.keyboard.press("Escape")
  await page.locator("dialog").waitFor({ state: "detached" })
  await page.click("#refreshBtn")
  await page.click("#settingsBtn")
  await page.fill("#retentionDays", "45")
  await page.click("#clearTrafficBtn")
  await page.locator("#clearConfirmBtn").evaluate(el => { el.click(); el.click() })
  await page.getByText(/已清除流量记录/).waitFor()
  assert.equal(calls, 2)
  assert.equal(await page.locator("#retentionDays").inputValue(), "45")
  assert.equal(await page.evaluate(() => Array.from(document.querySelectorAll("dialog")).some(d => d.scrollWidth > d.clientWidth)), false)
  await done()
}

async function checkDeviceRecovery(browser, origin) {
  const { page, done } = await openPage(browser, origin, 1024, 768)
  await ready(page)
  await page.selectOption("#dataSource", "mac")
  await ready(page)
  await page.route("**/api/devices*", async route => {
    const response = await route.fetch()
    const catalog = await response.json()
    catalog.devices = catalog.devices.filter(item => item.deviceId !== "mac")
    await route.fulfill({ response, json: catalog })
  })
  await page.click("#refreshBtn")
  await page.getByText(/所选设备暂不可用/).waitFor()
  assert.equal(await page.locator("#dataSource").inputValue(), "mac")
  await page.click("#allDevicesBtn")
  await ready(page)
  await page.locator(".notice.error").waitFor({ state: "detached" })
  assert.equal(await page.locator("#dataSource").inputValue(), "all")
  await done()
}

async function checkHybridInput(browser, origin) {
  const { page, done } = await openPage(browser, origin, 1366, 768, null, "no-preference", true)
  await ready(page)
  assert.ok(await page.locator('[data-range="today"]').isVisible())
  assert.ok(await page.locator("#lastRefresh").isVisible())
  await page.click(".peak")
  await ready(page)
  await page.click("#restoreRangeBtn")
  await ready(page)
  await page.click('[data-label="mac"]')
  await ready(page, "secondary")
  await page.locator("tbody .name").first().click()
  await ready(page, "details")
  await page.click('[data-mode="summary"]')
  await ready(page, "secondary")
  await page.waitForFunction(() => history.state.depth === 1)
  await page.goBack()
  await ready(page)
  await done()
}

async function checkPlan(browser, origin, lan) {
  const { page, done } = await openPage(browser, origin, 1366, 768)
  await ready(page)
  await page.selectOption("#dataSource", "local")
  await page.click("#settingsBtn")
  await page.click("#enablePlan")
  await page.fill("#quota", "100")
  // 固定使用模拟流量所在日之前的日期，即使跨月也处于同一周期。
  await page.fill("#resetDay", String(new Date(start - 3*86400000).getUTCDate()))
  await page.fill("#planZone", "Bad/Zone")
  await page.fill("#planNames", "香港 01\n自动选择\n香港 01")
  await page.click("#settingsForm button[type=submit]")
  await page.getByText(/无法识别时区/).waitFor()
  await page.fill("#planZone", "UTC")
  await page.fill("#retentionDays", "6")
  await page.click("#settingsForm button[type=submit]")
  await page.getByText("缩短期限并保存", { exact: true }).click()
  await page.locator("dialog").first().waitFor({ state: "detached" })
  await page.locator(".plan progress").waitFor()
  await page.selectOption("#dataSource", "all")
  await ready(page)
  assert.match(await page.locator(".plan").innerText(), /38.42 GB/)
  const actual = await page.evaluate(async () => (await fetch("/api/settings")).json())
  assert.deepEqual(actual.plan.include, ["香港 01", "自动选择"])
  assert.equal(actual.retentionDays, 6)
  await page.reload()
  await ready(page)
  assert.equal(await page.locator('[data-range="current"]').getAttribute("aria-pressed"), "true")
  assert.match(await page.locator(".plan").innerText(), /剩余 61.58 GB/)
  await page.click(".theme")
  await page.locator(".plan progress").waitFor()
  if (process.env.DASHBOARD_SHOTS) await page.screenshot({ path: ".codex/plan-desktop.png" })
  await page.click('[data-range="previous"]')
  await page.getByText("上周期套餐").waitFor()
  await page.getByText(/该周期暂无可核对/).waitFor()
  assert.equal(await page.locator("#totalValue").innerText(), "—")
  await page.click('[data-range="30d"]')
  await ready(page)
  assert.equal(await page.locator("#totalValue").innerText(), "38.42 GB")
  await done()
  const phone = await openPage(browser, lan, 390, 844)
  await ready(phone.page)
  await phone.page.locator(".plan progress").waitFor()
  assert.equal(await phone.page.evaluate(async () => (await fetch("/api/settings", { method: "PUT", body: "{}" })).status), 403)
  assert.equal(await phone.page.locator("#settingsBtn").count(), 0)
  if (process.env.DASHBOARD_SHOTS) await phone.page.screenshot({ path: ".codex/plan-phone.png" })
  await phone.page.setViewportSize({width:320,height:700})
  await ready(phone.page)
  await phone.page.click("#rangeMenuBtn")
  await phone.page.locator("dialog").getByText("上周期", { exact: true }).click()
  await phone.page.getByText("上周期套餐").waitFor()
  await phone.done()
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
    await checkTrendFocus(browser, lan)
    console.log("趋势和构成切换、曲线聚焦、最大化、时段排行与鼠标、键盘和触摸缩放通过")
    await checkEdgeCases(browser, origin)
    console.log("长域名、翻页、排序、局部失败和归档提示通过")
    await checkPermissions(browser, origin)
    await checkPermissions(browser, lan)
    await checkAgent(browser, origin)
    console.log("本机和局域网访问、首次配置、保存失败、清除确认与策略组草稿通过")
    await checkMotionAndHistory(browser, origin)
    await checkClearOutcome(browser, origin)
    await checkDeviceRecovery(browser, origin)
    await checkHybridInput(browser, origin)
    await checkPlan(browser, origin, lan)
    console.log("套餐表单、保留确认、跨周期用量、LAN 只读和窄屏通过")
    console.log("跨层返回、撤销、慢响应、动效中断、减少动态和清除结果核对通过")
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
