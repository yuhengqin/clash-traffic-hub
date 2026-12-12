import { state, canUseLocalControls } from "../core/store.js"
import { byId, toast } from "../core/utils.js"

/** 本机配置只在内存和表单之间传递。删除入口按实例角色确定范围。 */
export function mountSettings(api, reload) {
  const { settings, runtime } = state
  const dialog = byId("settingsModal")
  const confirm = byId("clearConfirmModal")
  const url = byId("settingsUrl")
  const secret = byId("settingsSecret")
  const grouping = byId("domainGroupingEnabled")
  const direct = byId("filterDirectTraffic")
  const days = byId("retentionDays")
  const save = byId("settingsSaveBtn")
  const cancel = byId("settingsCancelBtn")
  const close = byId("settingsCloseBtn")
  const clear = byId("clearTrafficBtn")
  const confirmButton = byId("clearConfirmBtn")
  const cancelClear = byId("clearCancelBtn")
  let busy = false

  function setBusy(value) {
    busy = value
    for (const button of [save, cancel, close, clear, confirmButton, cancelClear]) button.disabled = value
    for (const field of [url, secret, grouping, direct, days]) field.disabled = value
  }

  function open() {
    if (!canUseLocalControls() || dialog.open) return
    settings.open = true
    document.body.dataset.role = runtime.hubMode ? "hub" : "agent"
    clear.textContent = runtime.hubMode ? "清除中心数据库中所有设备的流量记录" : "清除本机全部流量记录"
    byId("clearConfirmTitle").textContent = clear.textContent
    byId("settingsTitle").textContent = settings.required ? "连接 Mihomo" : "本机设置"
    byId("settingsDescription").textContent = settings.required
      ? "首次使用请填写 Mihomo 控制器地址和 Secret，保存后开始采集。"
      : runtime.hubMode ? "仅接收其他设备流量时，控制器地址与密钥均可留空。" : "保存后立即用于后续采集。"
    byId("settingsError").textContent = ""
    cancel.hidden = close.hidden = byId("clearTrafficSection").hidden = settings.required
    save.textContent = settings.required ? "保存并连接" : "保存修改"
    url.required = !runtime.hubMode
    url.value = settings.mihomo.url
    secret.value = settings.mihomo.secret ?? ""
    grouping.checked = settings.domainGroupingEnabled
    direct.checked = settings.filterDirectTraffic
    days.value = settings.retentionDays
    dialog.showModal()
    url.focus()
  }

  byId("settingsBtn").addEventListener("click", open)
  for (const button of [cancel, close]) button.addEventListener("click", () => {
    if (!settings.required && !busy) dialog.close()
  })
  dialog.addEventListener("cancel", event => {
    if (settings.required || busy) event.preventDefault()
  })
  dialog.addEventListener("close", () => {
    if (dialog.open) return
    settings.open = false
    secret.value = ""
  })

  byId("settingsForm").addEventListener("submit", async event => {
    event.preventDefault()
    if (busy || !canUseLocalControls()) return
    const payload = {
      mihomo: { url: url.value.trim(), secret: secret.value.trim() },
      domainGroupingEnabled: grouping.checked, filterDirectTraffic: direct.checked, retentionDays: days.valueAsNumber,
    }
    const error = byId("settingsError")
    error.textContent = ""
    setBusy(true)
    try {
      const result = await api.sendJSON("/api/settings", "PUT", payload)
      if (!result?.ok || typeof result.url !== "string" || (!runtime.hubMode && !result.url)) {
        throw new Error("未能确认保存结果，请检查控制器地址后重试。")
      }
      payload.mihomo.url = result.url
      Object.assign(settings, payload, { required: false, open: false })
    } catch (err) {
      error.textContent = err.message || "保存失败，请重试。"
      return
    } finally {
      setBusy(false)
    }
    dialog.close()
    toast("设置已保存")
    reload("settings")
  })

  clear.addEventListener("click", () => {
    if (!canUseLocalControls() || settings.required || busy) return
    byId("clearConfirmError").textContent = ""
    confirm.showModal()
    cancelClear.focus()
  })
  confirm.addEventListener("cancel", event => {
    if (busy) event.preventDefault()
  })
  cancelClear.addEventListener("click", () => confirm.close())
  confirmButton.addEventListener("click", async () => {
    if (!confirm.open || busy || !canUseLocalControls() || settings.required) return
    setBusy(true)
    byId("clearConfirmError").textContent = ""
    try {
      const result = await api.deleteJSON("/api/traffic/logs")
      if (!result?.ok) throw new Error("未能确认清除结果，请刷新后核对。")
    } catch (err) {
      byId("clearConfirmError").textContent = err.message || "清除失败，请重试。"
      return
    } finally {
      setBusy(false)
    }
    confirm.close()
    dialog.close()
    settings.open = false
    toast("已清除全部流量记录")
    reload("cleared")
  })

  return function checkSetup() {
    settings.required = !runtime.hubMode && canUseLocalControls() && !settings.mihomo?.url
    if (settings.required) open()
    return settings.required
  }
}
