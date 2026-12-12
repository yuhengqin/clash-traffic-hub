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
const { checkAgentFlow } = require("./agent-flow.cjs")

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
    if (id === "mac") buckets.push({
      bucketStart: start, agentBucketStart: start, bucketEnd: start + minute, observedOnly: true, ruleGroup: "unknown",
      meter: { samples: 3, controllerUp: 1024, controllerDown: 512, linkedUp: 2048, linkedDown: 4096 },
    })
    const response = await fetch(origin + "/api/ingest/buckets", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        protocolVersion, hubId, deviceId: id, displayName, epoch: "0123456789abcdef0123456789abcdef",
        providers: id === "mac" ? { fetched: Date.now(), items: [], flClash: {
          quotaBytes: 96 * 1024 ** 3, usedBytes: 15 * 1024 ** 3, updated: Date.now() - 10 * minute,
        } } : undefined,
        health: id === "mac" ? { sampling: "active", lastSample: +now - minute, pollMs: 15000, queued: 3, databaseBytes: 16777216, filterDirect: true } : undefined,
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
    TRAFFIC_MONITOR_LAN_HOST: "hub.test", TRAFFIC_MONITOR_BACKUP_DIR: path.join(dir, "backups"),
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
  await page.click("#deviceStatusSummary")
  if (origin.includes("127.0.0.1")) {
    await page.click("#diagnosticsBtn")
    await page.getByText(/已校验 .*的副本/).waitFor()
    await page.getByText("15 秒 · 过滤").waitFor()
    await page.getByText("3 条", { exact: true }).waitFor()
    await page.getByText("16.00 MB", { exact: true }).waitFor()
    assert.equal(await page.locator("dialog").evaluate(el => el.scrollWidth > el.clientWidth), false)
    if (process.env.DASHBOARD_SHOTS) await page.screenshot({ path: ".codex/diagnostics-" + width + ".png" })
    await page.keyboard.press("Escape")
    await page.locator("dialog").waitFor({ state: "hidden" })
    await page.click("#deviceStatusSummary")
  } else {
    assert.equal(await page.locator("#diagnosticsBtn").count(), 0)
    assert.equal(await page.evaluate(async () => (await fetch("/api/diagnostics")).status), 403)
  }
  await page.click("#meterBtn")
  await page.getByText("−4.50 KB", { exact: true }).waitFor()
  await page.getByText("这段时间没有对账记录。").first().waitFor()
  assert.equal(await page.locator("dialog").evaluate(el => el.scrollWidth > el.clientWidth), false)
  if (process.env.DASHBOARD_SHOTS) await page.screenshot({ path: ".codex/meter-" + width + ".png" })
  await page.keyboard.press("Escape")
  await page.locator("dialog").waitFor({ state: "hidden" })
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
  if (phone) {
    await chart.tap({ position: { x: 180, y: 78 } })
    await page.locator("#trendTooltip").waitFor()
    await chart.tap({ position: { x: 180, y: 78 } })
    await page.locator("#trendTooltip").waitFor({ state: "detached" })
    await chart.tap({ position: { x: 180, y: 78 } })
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
  await page.click(".replay summary")
  await page.getByText("仅观察，记录命中并暂停切换与恢复").click()
  await page.getByLabel("连续达标分钟数").fill("3")
  await page.click("#replaySwitch")
  await page.getByText("没有可回放的采样记录").waitFor()
  assert.equal(switchWrites, 0)
  assert.equal(await page.locator("dialog").evaluate(el => el.scrollWidth > el.clientWidth), false)
  if (process.env.DASHBOARD_SHOTS) await page.screenshot({path: ".codex/policy-phone.png"})
  await page.getByLabel("应用名称（可选）").fill("curl")
  assert.equal(await page.locator(".preview").count(), 0)
  assert.equal(await page.locator("#autoSwitchThreshold").inputValue(), "222")
  await page.click("#autoSwitchForm button[type=submit]")
  await page.locator("dialog").waitFor({ state: "detached" })
  assert.equal(saved.groupTargets.find(item => item.groupName === "自动选择").targetProxy, "B")
  assert.equal(saved.thresholdBytesPerMinute, 222 * scale)
  assert.equal(switchWrites, 1)
  assert.equal(saved.cooldownSeconds, 0)
  assert.equal(saved.observeOnly, true)
  assert.equal(saved.sustainedMinutes, 3)
  assert.equal(saved.process, "curl")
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

async function checkFocusHandoff(browser, origin) {
  const setting = origin + "/api/settings/domain-grouping"
  const previous = (await (await fetch(setting)).json()).enabled
  async function change(enabled) {
    const response = await fetch(setting, { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ enabled }) })
    assert.equal(response.status, 200)
  }
  try {
    for (const grouped of [true, false]) {
      await change(grouped)
      const { page, queries, done } = await openPage(browser, origin, 1280, 800)
      await ready(page)
      const focussed = page.waitForRequest(r => r.url().includes("traffic/insights?device=mac"))
      await page.locator('[data-label="mac"]').click()
      await ready(page, "secondary")
      await focussed
      await page.click("#insightsBtn")
      await page.locator("dialog").getByLabel("分析设备").waitFor()
      assert.equal(await page.locator("dialog").getByLabel("分析设备").inputValue(), "mac")
      await page.keyboard.press("Escape")
      await page.locator("dialog").waitFor({ state: "hidden" })
      await page.click('[data-dimension="host"]')
      await ready(page)
      const host = grouped ? "example.org" : "cdn.example.org"
      await page.locator('[data-label="' + host + '"]').click()
      await ready(page, "secondary")
      const expected = await page.locator("#totalValue").innerText()
      await page.click("#exploreBtn")
      await page.locator("#exploreTotal").waitFor()
      assert.equal(await page.locator("#exploreTotal").innerText(), expected)
      const spec = JSON.parse(queries.filter(q => q.pathname.endsWith("/explore")).at(-1).searchParams.get("spec"))
      assert.deepEqual(spec.conditions[0], { field: grouped ? "host" : "hostExact", values: [host], exclude: false })
      await done()
    }
  } finally { await change(previous) }
}

async function checkExplore(browser, origin, width) {
  const { page, queries, done } = await openPage(browser, origin, width, width > 760 ? 960 : 844)
  await ready(page)
  if (width < 760) await page.click(".theme")
  await page.click("#exploreBtn")
  const box = page.getByRole("dialog", { name: "流量分析" })
  const checkWidth = async () => assert.equal(await box.evaluate(el => el.scrollWidth > el.clientWidth), false)
  const total = box.locator("#exploreTotal")
  await total.waitFor()
  assert.equal(await total.innerText(), "38.42 GB")
  await checkWidth()
  assert.equal(await box.locator(".path").count(), 16)
  if (process.env.DASHBOARD_SHOTS) await page.screenshot({ path: ".codex/flow-" + width + ".png" })
  const pick = (selector, value) => box.getByLabel(selector, { exact: true }).selectOption(value)
  const add = async (names, group) => {
    await box.getByLabel("筛选值").fill(names)
    if (group) await box.getByLabel("分组名称").fill(group)
    await box.getByRole("button", { name: "添加" }).click()
    await total.waitFor()
  }
  await pick("筛选方式", "group")
  await add("git,Code", "开发工具")
  await box.getByText("开发工具", { exact: true }).waitFor()
  assert.equal(await total.innerText(), "38.42 GB")
  await pick("筛选方式", "include")
  await pick("筛选字段", "host")
  await add("example.org")
  assert.equal(await box.locator(".path").count(), 8)
  await checkWidth()
  await pick("筛选方式", "exclude")
  await pick("筛选字段", "process")
  await add("curl")
  assert.equal(await box.locator(".path").count(), 4)
  await box.getByText("Browser", { exact: true }).first().click()
  await total.waitFor()
  const last = () => queries.filter(u => u.pathname.endsWith("/explore")).at(-1).searchParams
  assert.equal(JSON.parse(last().get("spec")).conditions.length, 3)
  await box.getByText("清空条件").click()
  await total.waitFor()
  assert.equal(await total.innerText(), "38.42 GB")
  await box.getByText("流量日历").click()
  await box.locator(".calendar").waitFor()
  await checkWidth()
  assert.equal(await box.locator(".calendar button").count(), 56)
  if (process.env.DASHBOARD_SHOTS) await page.screenshot({ path: ".codex/calendar-" + width + ".png" })
  await box.getByRole("button", { name: new RegExp("^" + now.toISOString().slice(0,10)) }).click()
  await total.waitFor()
  assert.equal(+last().get("start"), start)
  await box.getByText("用量洞察").click()
  await box.getByText(/暂时没有可分析的设备/).waitFor()
  await page.route("**/api/traffic/insights?*", route => route.fulfill({ json: {
    end: +now, devices: 4, observed: 2, comparable: 1, weekly: 0, interrupted: 1, pending: 0,
    items: [{ kind: "newRoute", bytes: 310378496, reference: 5242880, device: "mac", process: "Browser",
      host: "cdn.example.org", outbound: "香港 01", start, end: start + 3600000 }],
  } }))
  await box.getByText("刷新", { exact: true }).click()
  await box.getByText("访问出口变化").waitFor()
  await box.getByText("查看时段").click()
  await total.waitFor()
  assert.equal(last().get("device"), "mac")
  assert.equal(+last().get("end"), start + 3600000 - 1)
  assert.deepEqual(JSON.parse(last().get("spec")).conditions.map(c => c.field), ["process", "hostExact", "outbound"])
  assert.equal(await box.locator(".path").count(), 1)
  await checkWidth()
  await page.route("**/api/traffic/explore?*", route => route.fulfill({ status: 503, json: { error: "统计暂不可用" } }), { times: 1 })
  await pick("比较范围", "week")
  await box.getByText("重试").click()
  await total.waitFor()
  assert.equal(JSON.parse(last().get("spec")).compare, "week")
  await page.keyboard.press("Escape")
  await box.waitFor({ state: "hidden" })
  assert.equal(await page.locator("#totalValue").innerText(), "38.42 GB")
  await done()
}

async function checkSubscriptions(browser, origin, lan) {
  const { page, done } = await openPage(browser, origin, 1366, 768)
  await ready(page)
  await page.click("#subscriptionsBtn")
  const observed = page.locator(".device-usage")
  await observed.nth(3).waitFor()
  assert.equal(await observed.count(), 4)
  assert.equal(await page.locator(".charge").count(), 0)
  assert.match(await observed.filter({ hasText: "MacBook Pro" }).innerText(), /21.84 GB/)
  assert.match(await observed.filter({ hasText: "Windows" }).innerText(), /9.90 GB/)
  assert.equal(await page.getByText("连接未标明订阅来源").count(), 4)
  assert.equal(await page.getByText("FlClash 订阅报告", { exact: true }).count(), 0)
  if (process.env.DASHBOARD_SHOTS) await page.screenshot({ path: ".codex/observed.png" })
  await page.click("#newSubscription")
  await page.getByLabel("套餐名称").fill("工作套餐")
  await page.getByLabel("总额度（GB）").fill("80")
  await page.getByLabel("每月重置日（0 为不重置）").fill(String(new Date(start - 3 * 86400000).getUTCDate()))
  await page.getByLabel("节点或策略组（每行一个）").fill("香港 01\n自动选择")
  await page.getByLabel("节点倍率（可选）").fill("香港 01 = -2")
  const submit = page.getByRole("button", { name: "保存套餐" })
  await submit.click()
  await page.locator("#subscriptionForm [role=alert]").waitFor()
  await page.getByLabel("节点倍率（可选）").fill("香港 01 = 1.5")
  await submit.click()
  await page.locator(".charge").getByText("57.63 GB", { exact: true }).waitFor()
  await page.getByText("用量来源").click()
  assert.match(await page.locator(".breakdown").innerText(), /32.76 GB/)
  await page.getByRole("button", { name: "编辑套餐" }).click()
  await page.getByLabel("节点倍率（可选）").fill("香港 01 = 0.5")
  await submit.click()
  await page.getByText(/从下一分钟生效/).waitFor()
  await page.locator(".charge").getByText("57.63 GB", { exact: true }).waitFor()
  await page.click("#newSubscription")
  await page.getByLabel("套餐名称").fill("备用套餐")
  await page.getByLabel("总额度（GB）").fill("150")
  await page.getByLabel("节点或策略组（每行一个）").fill("其他节点")
  await submit.click()
  await page.locator(".charge").nth(1).waitFor()
  assert.equal(await page.locator("dialog").evaluate(el => el.scrollWidth > el.clientWidth), false)
  if (process.env.DASHBOARD_SHOTS) await page.screenshot({ path: ".codex/subscriptions.png" })
  await page.getByRole("button", { name: "为 MacBook Pro 添加套餐" }).click()
  assert.equal(await page.getByLabel("计入设备").inputValue(), "mac")
  await page.getByLabel("每月重置日（0 为不重置）").fill(String(new Date(start - 3 * 86400000).getUTCDate()))
  await page.getByText("使用这台设备的 FlClash 订阅报告单独预测").click()
  assert.equal(await page.getByLabel("总额度（GB）").inputValue(), "96")
  await submit.click()
  const macPlan = page.locator(".charge").nth(2)
  await macPlan.getByText("FlClash 订阅报告", { exact: true }).waitFor()
  assert.match(await macPlan.innerText(), /15.00 GB/)
  assert.match(await macPlan.innerText(), /21.84 GB/)
  assert.match(await macPlan.innerText(), /预计本期用量/)
  await page.getByRole("button", { name: "为 Windows 添加套餐" }).click()
  await page.getByLabel("每月重置日（0 为不重置）").fill(String(new Date(start - 3 * 86400000).getUTCDate()))
  await submit.click()
  const unknown = page.locator(".charge").nth(3)
  await unknown.getByText(/额度未知/).waitFor()
  assert.match(await unknown.innerText(), /9.90 GB/)
  assert.equal(await unknown.locator("progress").count(), 0)
  await page.route("**/api/traffic/subscription-sources?*", route => route.fulfill({ status: 503, json: { error: "暂不可用" } }), { times: 1 })
  await page.locator("dialog").getByRole("button", { name: "刷新", exact: true }).click()
  await page.getByText(/设备代理用量读取失败/).waitFor()
  assert.equal(await page.locator(".charge").count(), 4)
  await page.locator("dialog").getByRole("button", { name: "刷新", exact: true }).click()
  await observed.nth(3).waitFor()
  await page.keyboard.press("Escape")
  await done()
  const phone = await openPage(browser, lan, 390, 844)
  await ready(phone.page)
  await phone.page.click(".theme")
  await phone.page.click("#subscriptionsBtn")
  await phone.page.locator(".charge").nth(1).waitFor()
  assert.equal(await phone.page.locator("#newSubscription, .charge button.link").count(), 0)
  assert.equal(await phone.page.locator("dialog").evaluate(el => el.scrollWidth > el.clientWidth), false)
  assert.ok(!phone.queries.some(url => url.pathname.startsWith("/api/subscriptions")))
  if (process.env.DASHBOARD_SHOTS) await phone.page.screenshot({ path: ".codex/subscriptions-phone.png" })
  await phone.page.locator("dialog").getByText("上周期", { exact: true }).click()
  await phone.page.locator(".charge").nth(1).waitFor()
  assert.equal(await phone.page.locator(".device-usage").count(), 0)
  assert.equal(await phone.page.getByText("FlClash 订阅报告", { exact: true }).count(), 0)
  await phone.done()
  for (const width of [320, 1366]) {
    const view = await openPage(browser, lan, width, width === 320 ? 780 : 900)
    const p = view.page
    await ready(p)
    if (width === 320) await p.click(".theme")
    await p.click("#subscriptionsBtn")
    await p.locator(".charge").nth(3).waitFor()
    const dialog = p.locator("dialog")
    await dialog.getByText("FlClash 订阅报告", { exact: true }).waitFor()
    assert.equal(await dialog.locator(".device-usage").count(), 4)
    assert.equal(await dialog.getByText("按设备添加").count(), 0)
    assert.equal(await dialog.evaluate(el => el.scrollWidth > el.clientWidth), false)
    assert.ok(!view.queries.some(url => url.pathname.startsWith("/api/subscriptions")))
    if (process.env.DASHBOARD_SHOTS) {
      await dialog.locator(".charge").nth(2).evaluate(el => el.scrollIntoView({ block: "center" }))
      await p.screenshot({ path: ".codex/scope-" + width + ".png" })
    }
    await p.keyboard.press("Escape")
    await dialog.waitFor({ state: "hidden" })
    await view.done()
  }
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
    await checkAnalysis(browser, origin, 390, 844)
    const copies = path.join(dir, "backups")
    const folder = path.join(copies, fs.readdirSync(copies).find(name => name.startsWith("cth-")))
    const snapshot = path.join(folder, fs.readdirSync(folder).find(name => name.endsWith(".db")))
    const cwd = fs.mkdtempSync(path.join(dir, "offline-"))
    const run = (...args) => execFileSync(path.join(dir, "hub"), args, {
      cwd, encoding: "utf8", timeout: 10000, env: { PATH: process.env.PATH, TRAFFIC_MONITOR_LISTEN: "127.0.0.1:0" },
    })
    assert.match(run("verify-backup", snapshot), /检查通过/)
    assert.match(run("restore-backup", snapshot, "recovered"), /服务未启动/)
    assert.ok(fs.statSync(path.join(cwd, "recovered", "traffic_monitor.db")).size > 0)
    assert.equal(fs.existsSync(path.join(cwd, "data")), false)
    console.log("设备诊断、离线备份校验与新目录恢复通过")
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
    await checkMotionAndHistory(browser, origin)
    await checkClearOutcome(browser, origin)
    await checkDeviceRecovery(browser, origin)
    await checkHybridInput(browser, origin)
    await checkFocusHandoff(browser, origin)
    await checkExplore(browser, origin, 1400)
    await checkExplore(browser, lan, 390)
    await checkExplore(browser, lan, 320)
    console.log("联合筛选、应用分组、日期下钻、趋势流向与洞察定位通过")
    await checkSubscriptions(browser, origin, lan)
    console.log("独立套餐、倍率、规则换版、来源分解与手机只读通过")
    await checkAgentFlow(dir)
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
