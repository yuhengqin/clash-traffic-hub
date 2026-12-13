import { shallowRef, type Component } from "vue"
import { toast } from "./dashboard.ts"

// 按需加载不在首屏的窗口。加载失败时保留当前页面，允许重试。
export function usePanel() {
  const panel = shallowRef<Component>()
  const attrs = shallowRef<Record<string, unknown>>()
  let request = 0
  async function open(loader: () => Promise<{ default: Component }>, options?: Record<string, unknown>) {
    const current = ++request
    try {
      const module = await loader()
      if (current === request) {
        attrs.value = options
        panel.value = module.default
      }
    } catch {
      if (current === request) toast("无法打开，请刷新看板后重试。")
    }
  }
  return { panel, attrs, open, close() { request++; panel.value = undefined } }
}
