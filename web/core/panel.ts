import { defineAsyncComponent, h, shallowRef, type Component } from "vue"
import { toast } from "./dashboard.ts"

// 常驻页面可能已经保留了其他表单的草稿。只重新加载失败的区域，避免刷新整个看板。
export function useLazyView<T extends Component>(loader: () => Promise<{ default: T }>) {
  function create(): T {
    return defineAsyncComponent<T>({
      loader,
      loadingComponent: () => h("p", { class: "empty", role: "status" }, "正在加载…"),
      errorComponent: () => h("div", { class: "notice error", role: "alert" }, [
        "加载失败，请检查网络连接。",
        h("button", { class: "link", onClick: () => { view.value = create() } }, "重试"),
      ]),
    })
  }
  const view = shallowRef(create())
  return view
}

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
      if (current === request) toast("无法打开，请检查网络连接后重试。")
    }
  }
  return { panel, attrs, open, close() { request++; panel.value = undefined } }
}
