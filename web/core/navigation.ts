import { nextTick, onMounted, onUnmounted, toRaw, watch, type Ref } from "vue"
import { layer, restoreNavigation, setFocus, setSecondary, state } from "./store.ts"
import type { Navigation } from "./models.ts"

const { analysis, filters, runtime } = state
// 只保存筛选和列表位置。历史条目不能携带密钥、接口响应或跨重载恢复旧数据。
function snapshot(focus: string | null = null): Navigation {
  return {
    filters: { ...filters }, analysis: { ...analysis }, lists: toRaw(state.lists),
    originalRangeSnapshot: toRaw(runtime.originalRangeSnapshot), scrollY, focus,
  }
}

export function useNavigation(panel: Ref<HTMLElement | undefined>) {
  const session = performance.timeOrigin
  let pending: Navigation | "enter" | null = null
  let depth = 0

  function save(focus: string | null = null) {
    history.replaceState({ session, depth, view: snapshot(focus) }, "")
  }

  function enter(label: string) {
    if (layer.value === "details" || (layer.value === "secondary" && filters.mode === "summary")) return
    save(label)
    pending = "enter"
    if (layer.value === "ranking") setFocus(label)
    else setSecondary(label)
    depth++
    history.pushState({ session, depth, view: snapshot() }, "")
  }

  function back(levels = 1) {
    if (depth >= levels) {
      save()
      history.go(-levels)
    } else if (levels === 1 && analysis.secondary) setSecondary(null)
    else setFocus(null)
  }

  function pop(event: PopStateEvent) {
    if (event.state?.session !== session) return
    const view: Navigation = event.state.view
    if (view.filters.device !== "all" && !state.data.devices.some(d => d.deviceId === view.filters.device)) {
      runtime.notice = "原设备已不可用，请重新选择设备。"
      return
    }
    depth = event.state.depth
    pending = view
    restoreNavigation(view)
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
      selected?.focus({ preventScroll: true })
      window.scrollTo(0, target.scrollY)
    }
  }, { flush: "post" })

  watch(() => runtime.revision, () => {
    if (pending) return
    if (layer.value === "ranking") depth = 0
    if (layer.value === "secondary") depth = Math.min(depth, 1)
    save()
  }, { flush: "sync" })

  onMounted(() => {
    history.scrollRestoration = "manual"
    save()
    window.addEventListener("popstate", pop)
  })
  onUnmounted(() => window.removeEventListener("popstate", pop))
  return { enter, back }
}
