import { state, canUseLocalControls } from "../core/store.js"
import { isAbortError } from "../core/api.js"
import {
  byId, bytesToMegabytes, escapeHTML, formatBytes, formatDateTime, megabytesToBytes, secondsToMinutes, toast,
} from "../core/utils.js"

const labels = {
  switched: "已切换目标节点", skipped: "已跳过切换", error: "切换失败",
  restored: "已恢复原节点", restore_skipped: "已跳过恢复", restore_error: "恢复失败",
}

function eventHTML(event) {
  const results = (event.results ?? []).map(item => {
    const status = labels[item.status] ?? item.status
    return `<p>${escapeHTML(item.groupName)} → ${escapeHTML(item.targetProxy)} · ${escapeHTML(status)}
      ${item.message ? " · " + escapeHTML(item.message) : ""}</p>`
  })
  const restore = !event.host && !event.totalBytes
  return `<article><div class="row spread"><strong>${restore ? "自动恢复检查" : escapeHTML(event.host || "未知")}</strong>
    <time>${formatDateTime(event.triggeredAt)}</time></div>
    <p class="muted">${restore ? "静默窗口结束" : "分钟累计 " + formatBytes(event.totalBytes)}
      · ${formatDateTime(event.windowStart)} 至 ${formatDateTime(event.windowEnd)}</p>
    ${results.join("")}${event.error ? `<p class="error">${escapeHTML(event.error)}</p>` : ""}</article>`
}

function groupHTML(group, target) {
  const proxies = group.all ?? []
  const missing = !proxies.includes(target.targetProxy)
  const options = (missing ? [target.targetProxy, ...proxies] : proxies).map(proxy => {
    const selected = proxy === target.targetProxy
    return `<option value="${escapeHTML(proxy)}" ${selected ? "selected" : ""}>${escapeHTML(proxy)}${missing && selected ? "（暂不可用）" : ""}</option>`
  }).join("")
  const name = escapeHTML(group.name)
  return `<tr data-group-name="${name}">
    <td><input type="checkbox" class="auto-switch-group-enabled" aria-label="启用 ${name}" ${target.enabled ? "checked" : ""} /></td>
    <td>${name}</td><td>${escapeHTML(group.type)}</td><td>${escapeHTML(group.now || "未知")}</td>
    <td><select class="auto-switch-target-select" aria-label="${name} 的目标节点">${options}</select></td>
  </tr>`
}

/** 顶栏状态和弹窗读取共用请求通道，已编辑字段只由用户更新。 */
export function mountAutoSwitch(api, renderTopbar) {
  const config = state.autoSwitch
  const dialog = byId("autoSwitchModal")
  const form = byId("autoSwitchForm")
  const enabled = byId("autoSwitchEnabled")
  const threshold = byId("autoSwitchThreshold")
  const cooldown = byId("autoSwitchCooldown")
  const restore = byId("autoRestoreEnabled")
  const quiet = byId("autoRestoreQuietMinutes")
  const groupsBody = byId("autoSwitchGroupsBody")
  const eventsBody = byId("autoSwitchEventsBody")
  const error = byId("autoSwitchError")
  const save = byId("autoSwitchSaveBtn")
  const refresh = byId("autoSwitchRefreshBtn")
  const path = "/api/auto-switch/settings"
  let generation = 0
  let saving = false

  function applySettings(settings) {
    if (typeof settings?.enabled !== "boolean") throw new Error("未能读取自动切换配置")
    Object.assign(config, settings, { groupTargets: settings.groupTargets ?? [] })
  }

  async function loadBadge() {
    if (!state.settings.mihomo?.url) {
      config.enabled = null
      return
    }
    try {
      applySettings(await api.fetchJSON(path))
    } catch (err) {
      if (isAbortError(err)) return
      config.enabled = null
      toast("未能读取自动切换状态，请打开自动切换重试")
    }
  }

  function fillFields() {
    const values = [
      [enabled, config.enabled], [restore, config.restoreEnabled],
      [threshold, bytesToMegabytes(config.thresholdBytesPerMinute)],
      [cooldown, secondsToMinutes(config.cooldownSeconds)], [quiet, config.restoreQuietMinutes],
    ]
    for (const [field, value] of values) {
      if (config.editedFields.has(field)) continue
      if (field.type === "checkbox") field.checked = Boolean(value)
      else field.value = value
    }
  }

  function remember(event) {
    const row = event.target.closest("[data-group-name]")
    if (row) {
      const groupName = row.dataset.groupName
      config.draftTargets.set(groupName, {
        groupName, enabled: row.querySelector("input").checked, targetProxy: row.querySelector("select").value,
      })
    } else {
      config.editedFields.add(event.target)
    }
  }
  form.addEventListener("input", remember)
  form.addEventListener("change", remember)

  function setDefault(field, value) {
    field.value = value
    config.editedFields.add(field)
  }
  enabled.addEventListener("change", () => {
    if (!enabled.checked) return
    if (Number(threshold.value) <= 0 || Number(threshold.value) === 500) setDefault(threshold, 100)
    if (Number(cooldown.value) <= 0) setDefault(cooldown, 10)
  })
  restore.addEventListener("change", () => {
    if (restore.checked && Number(quiet.value) <= 0) setDefault(quiet, 5)
  })

  function groupMessage(message) {
    groupsBody.innerHTML = `<tr><td colspan="5" class="empty">${message}</td></tr>`
  }

  async function loadGroups() {
    const ticket = ++generation
    config.groupsReady = false
    save.disabled = refresh.disabled = true
    error.textContent = ""
    groupMessage("正在读取策略组…")
    try {
      const { settings, groups, events } = await api.fetchAutoSwitch()
      if (ticket !== generation) return
      if (!Array.isArray(groups) || !Array.isArray(events)) throw new Error("策略组响应无效")
      if (!config.draftTargets) {
        applySettings(settings)
        config.draftTargets = new Map(config.groupTargets.map(item => [item.groupName, item]))
        fillFields()
        renderTopbar()
      }
      config.groups = groups
      config.events = events
      eventsBody.innerHTML = events.map(eventHTML).join("") || '<p class="empty">暂无自动切换记录</p>'
      if (!groups.length) {
        groupMessage("没有可控策略组，请检查 Mihomo 后刷新策略组")
        return
      }
      groupsBody.innerHTML = groups.map(group => {
        if (!config.draftTargets.has(group.name)) {
          config.draftTargets.set(group.name, {
            groupName: group.name, targetProxy: group.now || group.all?.[0] || "", enabled: false,
          })
        }
        return groupHTML(group, config.draftTargets.get(group.name))
      }).join("")
      config.groupsReady = true
      save.disabled = false
    } catch (err) {
      if (ticket !== generation || isAbortError(err)) return
      groupMessage("策略组暂不可用")
      error.textContent = "未能完整读取配置，已暂停保存。请检查控制器连接后刷新策略组。"
    } finally {
      if (ticket === generation) refresh.disabled = false
    }
  }

  byId("autoSwitchBtn").addEventListener("click", () => {
    if (!canUseLocalControls() || !state.settings.mihomo?.url || dialog.open) return
    config.open = true
    config.editedFields.clear()
    config.draftTargets = null
    eventsBody.replaceChildren()
    fillFields()
    dialog.showModal()
    loadGroups()
  })
  refresh.addEventListener("click", loadGroups)
  for (const id of ["autoSwitchCloseBtn", "autoSwitchCancelBtn"]) {
    byId(id).addEventListener("click", () => { if (!saving) dialog.close() })
  }
  dialog.addEventListener("cancel", event => { if (saving) event.preventDefault() })
  dialog.addEventListener("close", () => {
    if (dialog.open) return
    generation++
    api.abort("autoSwitch")
    config.open = config.groupsReady = false
    config.draftTargets = null
    config.editedFields.clear()
  })

  form.addEventListener("submit", async event => {
    event.preventDefault()
    if (!config.groupsReady || saving || !canUseLocalControls()) return
    const payload = {
      enabled: enabled.checked, thresholdBytesPerMinute: megabytesToBytes(threshold.value),
      cooldownSeconds: Number(cooldown.value) * 60, restoreEnabled: restore.checked,
      restoreQuietMinutes: Number(quiet.value), groupTargets: [...config.draftTargets.values()],
    }
    if (payload.enabled && !payload.thresholdBytesPerMinute) {
      error.textContent = "启用自动切换时请填写每分钟阈值。"
      threshold.focus()
      return
    }
    if (payload.groupTargets.some(item => !item.targetProxy)) {
      error.textContent = "请为每个策略组选择目标节点。"
      return
    }
    saving = true
    error.textContent = ""
    dialog.inert = true
    save.disabled = refresh.disabled = true
    try {
      applySettings(await api.sendJSON(path, "PUT", payload))
    } catch (err) {
      error.textContent = err.message || "保存自动切换配置失败"
      return
    } finally {
      dialog.inert = false
      saving = save.disabled = refresh.disabled = false
    }
    dialog.close()
    renderTopbar()
    toast("自动切换配置已保存")
  })
  return { loadBadge }
}
