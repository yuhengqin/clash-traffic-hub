import type { ObjectDirective } from "vue"

// 同一组选项共用一块选中背景。只在选项或容器尺寸变化时测量，缩放窗口时立即定位。
const observers = new WeakMap<HTMLElement, ResizeObserver>()

function position(group: HTMLElement, animate: boolean) {
  const current = group.querySelector<HTMLElement>('button[aria-pressed="true"]')
  if (!current?.offsetWidth) {
    delete group.dataset.highlight
    return
  }
  const { offsetLeft, offsetTop, offsetWidth, offsetHeight } = current
  const base = Number(group.dataset.highlight) || offsetWidth
  const target = `translate(${offsetLeft}px, ${offsetTop}px) scaleX(${offsetWidth / base})`
  if (group.dataset.highlight && group.style.getPropertyValue("--selection") === target &&
      group.style.getPropertyValue("--selection-height") === offsetHeight + "px") return
  group.classList.toggle("moving", animate && !!group.dataset.highlight)
  const width = animate ? base : offsetWidth
  group.dataset.highlight = String(width)
  group.style.setProperty("--selection-width", width + "px")
  group.style.setProperty("--selection-height", offsetHeight + "px")
  group.style.setProperty("--selection", `translate(${offsetLeft}px, ${offsetTop}px) scaleX(${offsetWidth / width})`)
}

export const vSelection: ObjectDirective<HTMLElement, string> = {
  mounted(group) {
    position(group, false)
    const observer = new ResizeObserver(() => position(group, false))
    observer.observe(group)
    observers.set(group, observer)
  },
  updated(group, { value, oldValue }) {
    if (value !== oldValue) position(group, true)
  },
  unmounted(group) {
    observers.get(group)?.disconnect()
    observers.delete(group)
  },
}
