import { test } from "node:test"
import assert from "node:assert/strict"
import { preferredZone, parseRates, projection, splitNames, usageKnown } from "../web/core/subscriptions.ts"

test("倍率保留千分位与节点名内的等号", () => {
  assert.deepEqual(parseRates("a=b = 1.125\n另一个 = 0.1"), { "a=b": 1125, 另一个: 100 })
  for (const value of ["x", "a=100.1", "a=0", "a=1\na=2", "a=0.0001"]) assert.throws(() => parseRates(value))
  assert.deepEqual(splitNames(" A \n\nA\nB"), ["A", "B"])
})
test("未知额度时仍可画出完整的用量，不能生成零额度线", () => {
  const points = projection({ coverage: "observed", start: 10, end: 1010, until: 110, usedBytes: 0, days: [] })
  assert.equal(points.quota, undefined)
  assert.doesNotMatch(points.line, /NaN|Infinity/)
})

test("缺失来源、边界和采样不能生成预测", () => {
  const v = { start: 10, end: 1010, until: 510, quotaBytes: 1000, usedBytes: 400, forecast: 800, days: [], coverage: "observed" }
  assert.equal(projection(v).current, 500)
  for (const condition of [{ pending: true }, { historyGap: true }, { missingSourceBytes: 1 }, { coverage: "partial" }, { inexact: true }]) {
    assert.equal(projection({ ...v, ...condition }), undefined)
    assert.equal(usageKnown({ ...v, ...condition, usedBytes: 0 }), false)
  }
})

test("新增套餐优先采用设备已有的统一时区，冲突时保留浏览器时区", () => {
  const plans = [{ device: "one", timeZone: "Asia/Shanghai" }, { device: "two", timeZone: "Asia/Shanghai" }]
  assert.equal(preferredZone(plans, "", "UTC"), "Asia/Shanghai")
  assert.equal(preferredZone([], "one", "UTC"), "UTC")
  plans.push({ device: "one", timeZone: "Asia/Tokyo" })
  assert.equal(preferredZone(plans, "", "UTC"), "UTC")
  assert.equal(preferredZone(plans, "one", "UTC"), "UTC")
  assert.equal(preferredZone(plans, "two", "UTC"), "Asia/Shanghai")
})
