const pad = (value: number) => String(value).padStart(2, "0")
export const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC"
const units = ["B", "KB", "MB", "GB", "TB", "PB"]

/** 仅为本机简写补齐 HTTP 地址。其他主机必须由用户指定协议。 */
export function controllerAddress(value: string, secret: string, allowEmpty: boolean) {
  let address = value.trim().replace(/\/+$/, "")
  if (!address) {
    if (allowEmpty && !secret.trim() && !value.trim()) return ""
    throw new RangeError(allowEmpty ? "请填写控制器地址，或同时留空地址和密钥。" : "请填写本机控制器端口或完整地址。")
  }
  if (/^\d+$/.test(address)) address = "127.0.0.1:" + address
  if (/^(localhost|127\.0\.0\.1|\[::1\]):\d+$/i.test(address)) address = "http://" + address
  const invalid = new RangeError("请填写有效的 HTTP 或 HTTPS 地址，地址中不要包含密钥、查询参数或片段。")
  let url
  try { url = new URL(address) } catch { throw invalid }
  if (!/^https?:\/\/[^/]/i.test(address) || /[?#\\\s]/.test(address) || url.username || url.password || url.port === "0") throw invalid
  if (/\/connections$/i.test(url.pathname)) throw new RangeError("请使用控制器根地址，去掉末尾的 /connections。")
  return address
}

/** 按 1024 进位显示字节数，保留两位小数，小于 1 KB 时显示整字节。 */
export function formatBytes(bytes: number) {
  if (!Number.isFinite(bytes) || bytes < 0) return "—"
  let index = 0
  while (bytes >= 1024 && index < units.length - 1) {
    bytes /= 1024
    index++
  }
  return `${bytes.toFixed(index ? 2 : 0)} ${units[index]}`
}

/** 返回含百分号的占比。分母不可用时不推断为零。 */
export function formatPercent(part: number, total: number) {
  if (!Number.isFinite(part) || !Number.isFinite(total) || total <= 0 || part < 0) return "—"
  const percent = part / total * 100
  return percent > 0 && percent < 0.1 ? "<0.1%" : `${percent.toFixed(1)}%`
}

/** 把毫秒时间戳转换为本地 datetime-local 的分钟值。 */
export function formatInputDateTime(ts: number) {
  const date = new Date(ts)
  if (!Number.isFinite(ts) || Number.isNaN(date.getTime())) return ""
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

/** 本地日期和时间，精确到分钟。 */
export function formatDateTime(ts: number) {
  return formatInputDateTime(ts).replace("T", " ") || "—"
}

/** 本地时间轴的 HH:mm 标签。 */
export function formatShortTime(ts: number) {
  return formatInputDateTime(ts).slice(-5) || "—"
}

/** 设备最近联系时间。后端用 0 表示尚无记录。 */
export function formatRelativeTime(ts: number, now = Date.now()) {
  if (!Number.isFinite(ts) || ts <= 0) return "暂无"
  const seconds = Math.floor((now - ts) / 1000)
  if (seconds < 0) return formatDateTime(ts)
  if (!seconds) return "刚刚"
  if (seconds < 60) return `${seconds} 秒前`
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} 小时前`
  return `${Math.floor(seconds / 86400)} 天前`
}

/** 保留已保存的非整 MB 阈值，零阈值留空。 */
export function bytesToMegabytes(bytes: number) {
  return Number.isFinite(bytes) && bytes > 0 ? String(bytes / 1048576) : ""
}

/** 从阈值输入得到整数字节，空值对应未设阈值。 */
export function megabytesToBytes(mb: number | string) {
  return Math.round(Number(mb) * 1048576)
}

/** 保留不足一分钟的冷却时间。 */
export function secondsToMinutes(sec: number) {
  return Number.isFinite(sec) && sec >= 0 ? String(sec / 60) : ""
}

/**
 * 优先使用安全上下文的剪贴板，失败后尝试兼容复制。
 * 返回 manual 时可用 selectCopyTarget 选中可见原文并提示用户。
 * @param {string} text 要复制的原文
 * @returns {Promise<{ok: boolean, method: string, fallbackSelected?: boolean}>}
 */
export async function copyText(text: string) {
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
    if (previous instanceof HTMLElement) previous.focus({ preventScroll: true })
  }
  return { ok: false, method: "manual" }
}

/** 自动复制受限时选中可见原文，并将真实结果交给反馈组件。 */
export function selectCopyTarget(element: HTMLElement, showMessage: (message: string) => void) {
  const selection = window.getSelection()
  const visible = element?.getClientRects().length && selection
  if (visible) selection.selectAllChildren(element)
  const selected = Boolean(visible && !selection.isCollapsed)
  showMessage(selected ? "复制受限，已选中文本请按 Ctrl/Cmd+C 手动复制" : "复制受限，请手动选择文本并复制")
  return selected
}
