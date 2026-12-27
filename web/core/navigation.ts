import { nextTick, onMounted, onUnmounted, shallowRef, toRaw, watch, type Ref } from "vue"
import { layer, restoreNavigation, setFocus, setSecondary, state } from "./store.ts"
import { cancelLocation, dashboard, locate, nextPage, page, pageReady, type Page } from "./pages.ts"
import type { AnalysisTarget } from "./explore.ts"
import type { Navigation } from "./models.ts"

const { analysis, filters, runtime } = state
const session = performance.timeOrigin
let pending: Navigation | "enter" | null = null
let depth = 0

export const devicePanel = shallowRef<"side" | "full">()
export function toggleDevices() {
  if (devicePanel.value === "full") {
    history.back()
    return
  }
  if (devicePanel.value) devicePanel.value = undefined
  else if (matchMedia("(max-width: 899px)").matches) {
    // 全屏状态占用一个历史条目，返回时无需重新查询排行或切换栏目。
    save()
    history.pushState({ ...history.state, devices: true }, "")
    devicePanel.value = "full"
  } else devicePanel.value = "side"
}

// 只保存筛选和列表位置。历史条目不能携带密钥、接口响应或跨重载恢复旧数据。
function snapshot(focus: string | null = null): Navigation {
  return {
    filters: { ...filters }, analysis: { ...analysis }, lists: structuredClone(toRaw(state.lists)),
    originalRangeSnapshot: toRaw(runtime.originalRangeSnapshot), scrollY, focus,
  }
}

function entry(view = snapshot()) {
  return { session, depth, view, page: toRaw(page.value) }
}
function save(focus: string | null = null) {
  history.replaceState(entry(snapshot(focus)), "")
}

export function visit(name: Page["name"], control: string, item?: AnalysisTarget | number, editor?: number, editing?: boolean) {
  const view = snapshot()
  view.control = control
  history.replaceState(entry(view), "")
  const next = nextPage(name, item)
  if (name === "editor") Object.assign(next, { editor, editing })
  pending = null
  undoView.value = undefined
  cancelLocation()
  if (name === "dashboard") depth = 0
  devicePanel.value = undefined
  page.value = next
  history.pushState(entry(), "")
  window.scrollTo(0, 0)
  nextTick(() => document.getElementById("pageTitle")?.focus({ preventScroll: true }))
}

export function returnPage() {
  if (dashboard.value) return
  save()
  history.back()
}

const undoMessages = {
  range: "已恢复原时间范围",
  devices: "已显示全部设备",
  focus: "已取消聚焦",
  filters: "已重置筛选",
}
export interface UndoView {
  view: Navigation
  depth: number
  kind: keyof typeof undoMessages
  message: string
  detail?: string
}
export const undoView = shallowRef<UndoView>()
export function changeWithUndo(action: () => void | { message: string; detail: string }, kind?: UndoView["kind"]) {
  const before = { view: snapshot(), depth }
  before.view.control = document.activeElement?.id
  const keyboard = document.activeElement?.matches(":focus-visible")
  const revision = runtime.revision
  const result = action()
  if (runtime.revision === revision) return
  const feedback = kind ? { message: undoMessages[kind] } : result
  if (!feedback) return
  undoView.value = { ...before, kind: kind ?? "filters", ...feedback }
  if (keyboard && kind) nextTick(() => document.getElementById("undoBtn")?.focus({ preventScroll: true }))
}

export function undoChange() {
  const undo = undoView.value
  if (!undo) return
  const { view } = undo
  if (view.filters.device !== "all" && !state.data.devices.some(d => d.deviceId === view.filters.device)) {
    undoView.value = undefined
    runtime.notice = "原设备已不可用，请重新选择设备。"
    return
  }
  depth = undo.depth
  pending = view
  restoreNavigation(view)
  save()
}

export function useNavigation(panel: Ref<HTMLElement | undefined>) {
  let returning = false
  let collapsing = false

  function enter(label: string) {
    if (layer.value === "details" || (layer.value === "secondary" && filters.mode === "summary")) return
    save(label)
    page.value.query = undefined
    pending = "enter"
    if (layer.value === "ranking") setFocus(label)
    else setSecondary(label)
    depth++
    history.pushState(entry(), "")
  }

  function back(levels = 1) {
    if (returning || collapsing) return
    if (depth >= levels) {
      returning = true
      save()
      history.go(levels === 1 && analysis.secondary ? -1 : -depth)
    } else if (levels === 1 && analysis.secondary) setSecondary(null)
    else setFocus(null)
  }

  function pop(event: PopStateEvent) {
    if (event.state?.session !== session) {
      returning = collapsing = false
      return
    }
    if (event.state.devices) {
      devicePanel.value = "full"
      return
    }
    if (devicePanel.value === "full") {
      devicePanel.value = undefined
      return
    }
    if (collapsing) {
      collapsing = false
      depth = event.state.depth
      save()
      return
    }
    const view: Navigation = event.state.view
    const destination: Page = event.state.page
    cancelLocation()
    if (destination.name !== "dashboard") {
      pending = null
      returning = false
      undoView.value = undefined
      depth = event.state.depth
      locate(view.scrollY, view.control)
      devicePanel.value = undefined
      page.value = destination
      if (!view.control) pageReady()
      return
    }
    page.value = destination
    // 页内返回只退层级。用户在下一级选中的时间、缩放前范围和模式继续生效。
    if (returning && view.filters.device === filters.device && view.analysis.dimension === analysis.dimension) {
      view.filters = { ...filters }
      view.originalRangeSnapshot = toRaw(runtime.originalRangeSnapshot)
    }
    returning = false
    if (view.filters.device !== "all" && !state.data.devices.some(d => d.deviceId === view.filters.device)) {
      undoView.value = undefined
      runtime.notice = "原设备已不可用，请重新选择设备。"
      return
    }
    depth = event.state.depth
    pending = view
    restoreNavigation(view)
    save(view.focus)
  }

  // 数据到达后再定位，避免在只有加载提示的短页面上提前滚动。
  watch(() => runtime.loading, async loading => {
    if (loading || !pending) return
    const target = pending
    pending = null
    await nextTick()
    const root = panel.value
    if (!root) return
    if (target === "enter") {
      root.querySelector<HTMLButtonElement>(".back")?.focus({ preventScroll: true })
      const first = root.querySelector("tbody tr, .connection, .empty")
      if (matchMedia("(max-width:767px)").matches || (first && first.getBoundingClientRect().bottom > innerHeight)) {
        root.scrollIntoView({ block: "start" })
      }
      save()
    } else {
      const selected = [...root.querySelectorAll<HTMLButtonElement>("[data-label]")].find(b => b.dataset.label === target.focus)
      const control = target.control === "restoreLargeRangeBtn" || target.control === "restoreRangeBtn"
        ? document.getElementById("restoreLargeRangeBtn") ?? document.getElementById("restoreRangeBtn")
        : target.control && document.getElementById(target.control)
      const targetButton = control || selected ||
        root.querySelector<HTMLElement>(".back, .policy")
      targetButton?.focus({ preventScroll: true })
      window.scrollTo(0, target.scrollY)
      if (target.focus && targetButton && (targetButton.getBoundingClientRect().top < 0 ||
          targetButton.getBoundingClientRect().bottom > innerHeight)) targetButton.scrollIntoView({ block: "center" })
    }
  }, { flush: "post" })

  // 浏览器后退不会先调用页内返回。及时记录当前条目的已用条件，前进时独立恢复。
  watch(page, () => {
    if (!dashboard.value) history.replaceState({ ...history.state, page: toRaw(page.value) }, "")
  }, { deep: true })
  watch(() => runtime.revision, () => {
    undoView.value = undefined
    if (pending || !dashboard.value || devicePanel.value === "full") return
    page.value.query = undefined
    // 从连接明细改查汇总时，当前已是关联分布。复用它的历史位置，避免再后退一次仍停在这一层。
    if (layer.value === "secondary" && depth > 1) {
      if (!collapsing) history.back()
      collapsing = true
      return
    }
    if (layer.value === "ranking") depth = 0
    save()
  }, { flush: "sync" })

  // 用户在等待期间已经开始另一项操作，不再用迟到的结果移动滚动位置和焦点。
  function interrupt() { pending = null; cancelLocation() }
  const inputEvents = ["pointerdown", "keydown", "wheel", "touchmove"]
  onMounted(() => {
    history.scrollRestoration = "manual"
    save()
    window.addEventListener("popstate", pop)
    for (const event of inputEvents) window.addEventListener(event, interrupt, { capture: true, passive: true })
  })
  onUnmounted(() => {
    window.removeEventListener("popstate", pop)
    for (const event of inputEvents) window.removeEventListener(event, interrupt, true)
  })
  return { enter, back }
}
