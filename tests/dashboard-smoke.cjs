// 在 macOS 或非容器 Linux 上，执行 npm ci 和 npm run build 后，从仓库根目录构建并启动独立的测试 Hub：
//   work=$(mktemp -d) && CGO_ENABLED=1 go build -o "$work/hub" .
//   (cd "$work" && env -i PATH="$PATH" TRAFFIC_MONITOR_LISTEN=127.0.0.1:18089 TRAFFIC_MONITOR_HUB_MODE=1 ./hub)
// 在可加载 playwright 且已安装其 Chromium 的环境中另开终端执行：
//   node tests/dashboard-smoke.cjs http://127.0.0.1:18089
const assert = require("node:assert/strict")
const { chromium } = require("playwright")

async function checkDashboard(browser, origin, viewport) {
  const page = await browser.newPage({ viewport })
  const errors = []
  const assetTypes = new Set()
  page.on("pageerror", error => errors.push(error.message))
  page.on("requestfailed", request => {
    if (["stylesheet", "script"].includes(request.resourceType())) {
      errors.push(`${request.url()}: ${request.failure()?.errorText}`)
    }
  })
  page.on("response", response => {
    const type = response.request().resourceType()
    if (!["script", "stylesheet"].includes(type)) return
    const headers = response.headers()
    if (![200, 304].includes(response.status()) || !headers.etag || headers["cache-control"] !== "no-cache") {
      errors.push(`${response.url()}: HTTP ${response.status()}, ETag=${headers.etag}, Cache-Control=${headers["cache-control"]}`)
    }
    assetTypes.add(type)
  })
  try {
    for (const navigate of [() => page.goto(origin), () => page.reload()]) {
      const [aggregate, document] = await Promise.all([
        page.waitForResponse(response => new URL(response.url()).pathname === "/api/traffic/aggregate"),
        navigate(),
      ])
      assert.equal(document.status(), 200)
      assert.equal(aggregate.status(), 200)
      assert.equal(await page.title(), "Clash Traffic Hub")
      await page.locator('footer a[href="/LICENSE"]').waitFor({ state: "visible" })
      await page.locator("#trendChartWrap svg").first().waitFor({ state: "attached" })
      const bytes = await page.evaluate(() => [...performance.getEntriesByType("navigation"), ...performance.getEntriesByType("resource")]
        .filter(e => !new URL(e.name).pathname.startsWith("/api/"))
        .reduce((sum, e) => sum + e.encodedBodySize, 0))
      assert.ok(bytes > 0 && bytes <= 300 * 1024, "实际首屏静态资源传输 " + bytes + " 字节")
    }
    assert.deepEqual(assetTypes, new Set(["stylesheet", "script"]))
    assert.deepEqual(errors, [])
  } finally {
    await page.close()
  }
}

async function main() {
  const target = new URL(process.argv[2])
  assert.equal(target.hostname, "127.0.0.1", "仅对独立的回环测试 Hub 运行")
  const browser = await chromium.launch()
  try {
    for (const viewport of [{ width: 1440, height: 900 }, { width: 390, height: 844 }]) {
      await checkDashboard(browser, target.origin, viewport)
    }
  } finally {
    await browser.close()
  }
}

module.exports = { checkDashboard }
if (require.main === module) main().catch(error => {
  console.error(error)
  process.exitCode = 1
})
