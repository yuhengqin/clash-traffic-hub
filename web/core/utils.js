const pad = value => String(value).padStart(2, "0")
const units = ["B", "KB", "MB", "GB", "TB", "PB"]

/** 按 1024 进位显示字节数，保留两位小数，小于 1 KB 时显示整字节。 */
export function formatBytes(bytes) {
  if (!Number.isFinite(bytes) || bytes < 0) return "—"
  let index = 0
  while (bytes >= 1024 && index < units.length - 1) {
    bytes /= 1024
    index++
  }
  return `${bytes.toFixed(index ? 2 : 0)} ${units[index]}`
}

/** 返回含百分号的占比。分母不可用时不推断为零。 */
export function formatPercent(part, total) {
  if (!Number.isFinite(part) || !Number.isFinite(total) || total <= 0 || part < 0) return "—"
  const percent = part / total * 100
  return percent > 0 && percent < 0.1 ? "<0.1%" : `${percent.toFixed(1)}%`
}

/** 把毫秒时间戳转换为本地 datetime-local 的分钟值。 */
export function formatInputDateTime(ts) {
  const date = new Date(ts)
  if (!Number.isFinite(ts) || Number.isNaN(date.getTime())) return ""
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

/** 本地日期和时间，精确到分钟。 */
export function formatDateTime(ts) {
  return formatInputDateTime(ts).replace("T", " ") || "—"
}

/** 本地时间轴的 HH:mm 标签。 */
export function formatShortTime(ts) {
  return formatInputDateTime(ts).slice(-5) || "—"
}

/** 设备最近联系时间。后端用 0 表示尚无记录。 */
export function formatRelativeTime(ts, now = Date.now()) {
  if (!Number.isFinite(ts) || ts <= 0) return "暂无"
  const seconds = Math.floor((now - ts) / 1000)
  if (seconds < 0) return formatDateTime(ts)
  if (!seconds) return "刚刚"
  if (seconds < 60) return `${seconds} 秒前`
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} 小时前`
  return `${Math.floor(seconds / 86400)} 天前`
}

/** 自动切换阈值转为表单的整数 MB，未启用的零阈值留空。 */
export function bytesToMegabytes(bytes) {
  return Number.isFinite(bytes) && bytes > 0 ? String(Math.round(bytes / 1048576)) : ""
}

/** 从阈值输入得到整数字节，空值对应未设阈值。 */
export function megabytesToBytes(mb) {
  return Math.round(Number(mb) * 1048576)
}

/** 将冷却秒数转为表单的整数分钟。 */
export function secondsToMinutes(sec) {
  return Number.isFinite(sec) && sec >= 0 ? String(Math.round(sec / 60)) : ""
}

const entities = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }

/** 转义插入 HTML 文本或带引号属性中的值。 */
export function escapeHTML(str) {
  return String(str ?? "").replace(/[&<>"']/g, char => entities[char])
}

/** 在原文中逐段匹配字面关键词，再分别转义，避免命中实体或注入标记。 */
export function highlightMatch(text, query) {
  const needle = String(query ?? "").trim()
  if (!needle) return escapeHTML(text)
  const literal = needle.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")
  return String(text ?? "").split(new RegExp(`(${literal})`, "giu"))
    .map((part, i) => i % 2 ? `<mark class="search-hit">${escapeHTML(part)}</mark>` : escapeHTML(part))
    .join("")
}

/**
 * 优先使用安全上下文的剪贴板，失败后尝试兼容复制。
 * 返回 manual 时可用 selectCopyTarget 选中可见原文并提示用户。
 * @param {string} text 要复制的原文
 * @returns {Promise<{ok: boolean, method: string, fallbackSelected?: boolean}>}
 */
export async function copyText(text) {
  try {
    if (window.isSecureContext && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return { ok: true, method: "clipboard" }
    }
  } catch {
    // 浏览器可能拒绝剪贴板权限，继续尝试当前手势下的兼容复制。
  }

  const previous = document.activeElement
  const field = document.createElement("textarea")
  field.readOnly = true
  field.style.cssText = "position:fixed;left:-10000px;top:0"
  field.value = text
  try {
    document.body.appendChild(field)
    field.select()
    field.setSelectionRange(0, text.length)
    if (document.execCommand("copy") === true) return { ok: true, method: "execCommand" }
  } catch {
    // 部分浏览器禁用兼容复制，交给调用方显示手动复制入口。
  } finally {
    field.remove()
    previous?.focus({ preventScroll: true })
  }
  return { ok: false, method: "manual" }
}

/** 自动复制受限时选中可见原文，并将真实结果交给反馈组件。 */
export function selectCopyTarget(element, showMessage) {
  const selection = window.getSelection()
  const visible = element?.getClientRects().length && selection
  if (visible) selection.selectAllChildren(element)
  const selected = Boolean(visible && !selection.isCollapsed)
  showMessage(selected ? "复制受限，已选中文本请按 Ctrl/Cmd+C 手动复制" : "复制受限，请手动选择文本并复制")
  return selected
}

/**
 * 同步替换列表时保持容器滚动和焦点。重复控件使用唯一 data-focus-key 或 id，
 * 行和翻页按钮也可以直接用 data-primary、data-secondary、data-step。
 */
export function preserveFocusAndScroll(container, renderFn) {
  const { scrollTop, scrollLeft } = container
  const active = document.activeElement
  const key = container.contains(active) && ["id", "data-focus-key", "data-primary", "data-secondary", "data-step"]
    .find(attr => active.hasAttribute(attr))
  const value = key && active.getAttribute(key)
  const caret = key && active.selectionStart != null && [active.selectionStart, active.selectionEnd]
  renderFn()
  if (key && !container.contains(active)) {
    const target = container.querySelector(`[${key}="${CSS.escape(value)}"]`)
    target?.focus({ preventScroll: true })
    if (caret) target?.setSelectionRange(...caret)
  }
  container.scrollTop = scrollTop
  container.scrollLeft = scrollLeft
}

/** 读取静态看板中的必需元素。 */
export function byId(id) {
  const node = document.getElementById(id)
  if (!node) throw new Error(`缺少看板元素 #${id}`)
  return node
}

/** 只在渲染结果改变时替换内容，保留键盘焦点和滚动位置。 */
export function patchHTML(container, html) {
  if (rendered.get(container) === html) return
  preserveFocusAndScroll(container, () => { container.innerHTML = html })
  rendered.set(container, html)
}

const rendered = new WeakMap()
let toastTimer

/** 非阻塞的操作反馈。 */
export function toast(message) {
  const region = byId("liveToast")
  clearTimeout(toastTimer)
  region.textContent = message
  toastTimer = setTimeout(() => { region.textContent = "" }, 4000)
}
