import { test } from "node:test"
import assert from "node:assert/strict"
import { checkDraft, createDraft, localDay, monthWeeks, moveDay, pickDay } from "../web/core/rangePicker.ts"
import { presetRange, toApiRange } from "../web/core/store.ts"

function zone(t, name) {
  const previous = process.env.TZ
  process.env.TZ = name
  t.after(() => {
    if (previous === undefined) delete process.env.TZ
    else process.env.TZ = previous
  })
}

const minute = 60000
const hour = 60 * minute

test("日历从周一开始，包含闰日和跨年边界，换月不会跳过较短的月份", () => {
  const weeks = monthWeeks("2024-02-29")
  assert.equal(weeks[0][0], "2024-01-29")
  assert.equal(weeks.at(-1).at(-1), "2024-03-03")
  assert.equal(weeks[4][3], "2024-02-29")
  assert.equal(monthWeeks("2023-01-01")[0][0], "2022-12-26")
  assert.equal(moveDay("2024-03-31", 0, -1), "2024-02-29")
  assert.equal(moveDay("2024-02-29", 0, 12), "2025-02-28")
  assert.equal(moveDay("2024-12-31", 1), "2025-01-01")
})

test("按浏览器本地时间包含起止两天，第一次选择等待结束，支持反选和同日", t => {
  zone(t, "Asia/Kathmandu")
  const now = Date.parse("2026-01-01T19:30Z")
  const today = localDay(now)
  assert.equal(today, "2026-01-02")
  const original = presetRange("today", now)
  const draft = createDraft(original, today)
  const check = () => checkDraft(draft, today, original)
  assert.equal(draft.precise, false)
  assert.deepEqual(check().bounds, original)
  pickDay(draft, today)
  assert.equal(draft.pending, true)
  assert.equal(draft.end, "")
  assert.equal(check().bounds, undefined)
  pickDay(draft, "2025-12-31")
  assert.equal(draft.pending, false)
  assert.deepEqual(toApiRange(check().bounds), {
    start: Date.parse("2025-12-30T18:15Z"), end: Date.parse("2026-01-02T18:15Z") - 1,
  })
  pickDay(draft, "2026-01-01")
  pickDay(draft, "2026-01-01")
  assert.deepEqual(check().bounds, presetRange("yesterday", now))
})

test("滚动一小时和图表选区重开保留分钟，跨日和单分钟均含结束分钟", () => {
  const now = +new Date(2026, 1, 5, 0, 25, 30)
  const today = localDay(now)
  const rolling = presetRange("1h", now)
  const zoom = { start: rolling.start + 5 * minute, endExclusive: rolling.start + 10 * minute }
  for (const original of [rolling, zoom]) {
    const draft = createDraft(original, today)
    assert.equal(draft.precise, true)
    assert.deepEqual(checkDraft(draft, today, original).bounds, original)
  }
  const draft = createDraft(rolling, today)
  assert.equal(draft.start, "2026-02-04")
  assert.equal(draft.endTime, "00:25")
  pickDay(draft, today)
  pickDay(draft, today)
  assert.equal(checkDraft(draft, today, rolling).field, "end")
  draft.startTime = "00:25"
  const { bounds } = checkDraft(draft, today, rolling)
  assert.equal(bounds.endExclusive - bounds.start, minute)
  assert.equal(toApiRange(bounds).end, rolling.endExclusive - 1)
})

test("账期只截短自定义草稿，未来日期、倒序、不存在的日期与超长查询均不可提交", () => {
  const original = { start: +new Date(2026, 2, 1), endExclusive: +new Date(2026, 3, 1) }
  const today = "2026-03-10"
  const draft = createDraft(original, today)
  assert.equal(draft.end, today)
  assert.equal(original.endExclusive, +new Date(2026, 3, 1))
  assert.equal(checkDraft(draft, today, original).bounds.endExclusive, +new Date(2026, 2, 11))
  for (const [field, value] of [
    ["start", ""], ["end", "2026-02-29"], ["end", "2026-02-28"], ["start", "2026-03-11"],
    ["end", "2026-03-11"], ["start", "2020-01-01"],
  ]) {
    assert.equal(checkDraft({ ...draft, [field]: value }, today, original).bounds, undefined)
  }
  assert.ok(checkDraft({ ...draft, start: "2025-01-01" }, today, original).bounds)
})

test("夏令时按本地日界计 23 或 25 小时，拒绝跳过的分钟并保留重复小时的原始时刻", t => {
  zone(t, "America/New_York")
  for (const [day, hours] of [["2026-03-08", 23], ["2026-11-01", 25]]) {
    const original = presetRange("today", +new Date(day + "T12:00"))
    const draft = createDraft(original, day)
    const { bounds } = checkDraft(draft, day, original)
    assert.equal(bounds.endExclusive - bounds.start, hours * hour)
    assert.deepEqual(bounds, original)
  }
  const spring = presetRange("today", Date.parse("2026-03-08T15:00Z"))
  const gap = { ...createDraft(spring, "2026-03-08"), precise: true, startTime: "02:30" }
  assert.equal(checkDraft(gap, "2026-03-08", spring).field, "start")
  const autumn = presetRange("1h", Date.parse("2026-11-01T06:11Z"))
  const repeated = createDraft(autumn, "2026-11-01")
  assert.deepEqual(checkDraft(repeated, "2026-11-01", autumn).bounds, autumn)
})

test("本地零点被跳过时，全天预设仍以自然日打开", t => {
  zone(t, "America/Santiago")
  const today = "2026-09-06"
  const original = presetRange("today", +new Date(today + "T12:00"))
  const draft = createDraft(original, today)
  assert.equal(draft.startTime, "01:00")
  assert.equal(draft.precise, false)
  assert.deepEqual(checkDraft(draft, today, original).bounds, original)
})
