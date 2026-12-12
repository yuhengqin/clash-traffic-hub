<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, shallowRef } from "vue"
import { NButton, NCheckbox } from "naive-ui"
import { canUseLocalControls, state } from "../core/store.ts"
import { api, applySwitchBadge, toast } from "../core/dashboard.ts"
import { isAbortError, UnconfirmedWrite } from "../core/api.ts"
import type { Group, SwitchEvent, SwitchSettings, Target } from "../core/models.ts"
import { bytesToMegabytes, formatBytes, formatDateTime, megabytesToBytes, secondsToMinutes } from "../core/utils.ts"
import Modal from "../components/Modal.vue"

const labels: Record<string, string> = {
  switched: "已切换", skipped: "已跳过切换", error: "切换失败",
  restored: "已恢复原节点", restore_skipped: "已跳过恢复", restore_error: "恢复失败",
}
const reasons: Record<string, string> = {
  "already selected": "已在使用该节点", "group not found": "找不到策略组",
  "selection changed manually": "节点已被手动更改", "original proxy is no longer available": "原节点已不可用",
  "cyclic auto switch target chain": "目标策略组互相指向，请修改目标节点",
}
function reason(message?: string) {
  if (!message) return ""
  if (Object.hasOwn(reasons, message)) return reasons[message]
  if (message.startsWith("target proxy ")) return "目标节点不可用"
  return "请检查控制器连接和节点设置"
}

const modal = ref<InstanceType<typeof Modal>>()
const original = shallowRef<SwitchSettings>()
const draft = reactive({ enabled: false, threshold: "", cooldown: "", restore: false, quiet: "" })
const targets = reactive(new Map<string, Target>())
const groups = shallowRef<Group[]>([])
const events = shallowRef<SwitchEvent[]>([])
const loading = ref(false), saving = ref(false), uncertain = ref(false)
const error = ref(""), groupError = ref(""), eventError = ref("")
const online = computed(() => groups.value.map(group => ({ ...group, target: targets.get(group.name)! })))
const offline = computed(() => {
  const names = new Set(groups.value.map(group => group.name))
  return [...targets.values()].filter(item => item.targetProxy && !names.has(item.groupName))
})
const canSave = computed(() => !!original.value && !uncertain.value && !saving.value &&
  (!draft.enabled || (!loading.value && groups.value.length > 0 && !groupError.value)))

function enable(value: boolean) {
  draft.enabled = value
  if (value && !draft.threshold) draft.threshold = "100"
  if (value && !groups.value.length) loadGroups()
  error.value = ""
}
function restore(value: boolean) {
  draft.restore = value
  if (value && !Number(draft.quiet)) draft.quiet = "5"
  error.value = ""
}
async function loadConfig() {
  error.value = ""
  try {
    const config = await api.fetchBadge()
    if (typeof config?.enabled !== "boolean" || typeof config.restoreEnabled !== "boolean" ||
      ![config.thresholdBytesPerMinute, config.cooldownSeconds, config.restoreQuietMinutes].every(Number.isSafeInteger) ||
      (config.groupTargets !== null && (!Array.isArray(config.groupTargets) || config.groupTargets.some(
        item => !item?.groupName || !item.targetProxy || typeof item.enabled !== "boolean")))) {
      throw new Error("配置不完整")
    }
    applySwitchBadge(config)
    Object.assign(draft, {
      enabled: config.enabled, threshold: bytesToMegabytes(config.thresholdBytesPerMinute),
      cooldown: secondsToMinutes(config.cooldownSeconds), restore: config.restoreEnabled, quiet: String(config.restoreQuietMinutes),
    })
    for (const item of config.groupTargets ?? []) targets.set(item.groupName, { ...item })
    original.value = config
    if (config.enabled) loadGroups()
  } catch (err) {
    if (!isAbortError(err)) error.value = "无法读取自动切换设置，请重试。"
  }
}

async function loadGroups() {
  if (loading.value) return
  loading.value = true
  groupError.value = ""
  try {
    const available = await api.fetchGroups()
    if (!Array.isArray(available) || available.some(group => !group?.name ||
      (group.all !== null && !Array.isArray(group.all)))) throw new Error("策略组响应无效")
    for (const group of available) {
      group.all ??= []
      if (!targets.has(group.name)) targets.set(group.name, { groupName: group.name, targetProxy: "", enabled: false })
    }
    groups.value = available
  } catch (err) {
    if (!isAbortError(err)) groupError.value = "无法更新策略组。请检查控制器后重试，或先取消勾选「启用自动切换」并保存。"
  } finally {
    loading.value = false
  }
}

async function loadEvents() {
  eventError.value = ""
  try {
    const recent = await api.fetchEvents()
    if (!Array.isArray(recent)) throw new Error("记录格式有误")
    events.value = recent
  } catch (err) {
    if (!isAbortError(err)) eventError.value = "触发记录读取失败"
  }
}

function matches(result: SwitchSettings, payload: SwitchSettings) {
  const saved = result?.groupTargets ?? []
  const targets = payload.groupTargets ?? []
  return result?.enabled === payload.enabled && result.restoreEnabled === payload.restoreEnabled &&
    result.cooldownSeconds === payload.cooldownSeconds && result.restoreQuietMinutes === payload.restoreQuietMinutes &&
    result.thresholdBytesPerMinute === payload.thresholdBytesPerMinute && Array.isArray(saved) && saved.length === targets.length &&
    targets.every((item, i) => saved[i]?.groupName === item.groupName && saved[i].targetProxy === item.targetProxy &&
      saved[i].enabled === item.enabled)
}
async function save() {
  const config = original.value
  if (!config || saving.value || !(canSave.value || uncertain.value) || !canUseLocalControls()) return
  const threshold = megabytesToBytes(draft.threshold)
  const cooldown = Math.round(Number(draft.cooldown) * 60)
  if (draft.enabled) {
    if (!Number.isSafeInteger(threshold) || threshold < 1 || !Number.isSafeInteger(cooldown) || cooldown < 0) {
      error.value = "请检查每分钟阈值和冷却时间。"
      return
    }
    const invalid = online.value.find(group => group.target.enabled && !group.all.includes(group.target.targetProxy))
    if (invalid) {
      error.value = "请为「" + invalid.name + "」选择可用的目标节点，或取消勾选该组。"
      return
    }
    if (![...targets.values()].some(item => item.enabled)) {
      error.value = "请至少启用一个策略组并选择目标节点。"
      return
    }
  }
  if (draft.restore && (!Number.isSafeInteger(Number(draft.quiet)) || Number(draft.quiet) < 1)) {
    error.value = "恢复前至少需要等待 1 分钟。"
    return
  }
  // 暂停时保留原配置。在线组并不代表所有已配置的组，离线组也要一并提交。
  const payload = {
    enabled: draft.enabled, thresholdBytesPerMinute: draft.enabled ? threshold : config.thresholdBytesPerMinute,
    cooldownSeconds: draft.enabled ? cooldown : config.cooldownSeconds, restoreEnabled: draft.restore,
    restoreQuietMinutes: draft.restore ? Number(draft.quiet) : config.restoreQuietMinutes,
    groupTargets: draft.enabled ? [...targets.values()].filter(item => item.targetProxy) : config.groupTargets,
  }
  saving.value = true
  error.value = ""
  try {
    if (!uncertain.value) {
      try {
        uncertain.value = !matches(await api.saveSwitch(payload), payload)
      } catch (err) {
        if (!(err instanceof UnconfirmedWrite)) throw err
        uncertain.value = true
      }
    }
    if (uncertain.value && !matches(await api.fetchBadge(), payload)) {
      uncertain.value = false
      error.value = "本机配置与当前输入不同。请核对后再决定是否保存。"
      return
    }
    applySwitchBadge(payload)
    modal.value?.dismiss()
    toast("自动切换设置已保存")
  } catch (err) {
    error.value = uncertain.value ? "暂时无法核对保存结果。请检查连接，再次核对。" : "保存失败，请检查设置后重试。"
  } finally {
    saving.value = false
  }
}
onMounted(() => { loadConfig(); loadEvents() })
onUnmounted(() => {
  for (const channel of ["autoSwitch", "groups", "events"]) api.abort(channel)
})
</script>
<template>
  <Modal ref="modal" title="大流量自动切换" wide :locked="saving" @close="state.autoSwitch.open = false" v-slot="{ close }">
    <div v-if="!original" class="empty" role="status">
      {{ error || '正在读取自动切换设置…' }}
      <button v-if="error" class="link" @click="loadConfig">重试</button>
    </div>
    <form v-else id="autoSwitchForm" class="form" :inert="saving" @submit.prevent="save" @input="!uncertain && (error = '')">
      <NCheckbox :checked="draft.enabled" @update:checked="enable">启用自动切换</NCheckbox>
      <p class="muted">同一主机在策略组内的上传和下载合计达到阈值时，切换到指定节点。每分钟最多切换一次。</p>
      <Transition name="reveal">
        <div v-if="draft.enabled" class="switch-fields">
          <fieldset class="fields">
            <label>每分钟阈值（MB）<input id="autoSwitchThreshold" v-model="draft.threshold" type="number" inputmode="decimal" min="0" step="any" required /></label>
            <label>冷却时间（分钟，0 表示不等待）<input id="autoSwitchCooldown" v-model="draft.cooldown" type="number" inputmode="decimal" min="0" step="any" required /></label>
          </fieldset>
          <div class="row spread">
            <h3>策略组</h3>
            <NButton :loading="loading" :disabled="loading" @click="loadGroups">刷新策略组</NButton>
          </div>
          <p v-if="groupError" role="alert">{{ groupError }}</p>
          <p v-else-if="!groups.length" role="status">{{ loading ? "正在读取策略组…" : "没有可控策略组，请检查 Mihomo 后刷新策略组。" }}</p>
          <div v-for="group in online" class="group" :key="group.name">
            <NCheckbox v-model:checked="group.target.enabled" :disabled="!group.all.length && !group.target.enabled" :aria-label="'启用 ' + group.name">{{ group.name }}</NCheckbox>
            <span class="muted">{{ group.all.length ? "当前节点 " + (group.now || "未知") : "暂无可用节点" }}</span>
            <label v-if="group.target.enabled">目标节点
              <select v-model="group.target.targetProxy" :aria-label="group.name + ' 的目标节点'" required>
                <option v-if="!group.all.includes(group.target.targetProxy)" disabled :value="group.target.targetProxy">{{ group.target.targetProxy ? group.target.targetProxy + "（暂不可用）" : "请选择节点" }}</option>
                <option v-for="proxy in group.all" :key="proxy" :value="proxy">{{ proxy }}</option>
              </select>
            </label>
          </div>
          <p v-if="!loading && !groupError && offline.length" class="muted">暂不可用的策略组将保留原设置：{{ offline.map(item => item.groupName).join("、") }}</p>
        </div>
      </Transition>
      <NCheckbox :checked="draft.restore" @update:checked="restore">自动恢复原节点</NCheckbox>
      <Transition name="reveal">
        <label v-if="draft.restore">连续多少分钟未触发后恢复
          <input id="autoRestoreQuietMinutes" v-model="draft.quiet" type="number" inputmode="numeric" min="1" step="1" required />
        </label>
      </Transition>
      <p v-if="draft.restore" class="muted">{{ !draft.enabled ? '暂停新切换后，已有任务仍会尝试恢复。' : '' }}手动更换节点后不再自动恢复。</p>
      <p v-if="error" role="alert">{{ error }}</p>
      <div class="form-actions">
        <NButton @click="close">取消</NButton>
        <NButton type="primary" attr-type="submit" :disabled="saving || (!canSave && !uncertain)" :loading="saving">{{ uncertain ? "核对保存结果" : "保存修改" }}</NButton>
      </div>
    </form>
    <section v-if="events.length || eventError" class="events">
      <h3>最近触发记录</h3>
      <div v-if="eventError" class="row" role="status">{{ eventError }}<button class="link" @click="loadEvents">重试</button></div>
      <article v-for="event in events" :key="event.id">
        <div class="row spread">
          <strong>{{ !event.host && !event.totalBytes ? "自动恢复检查" : event.host || "未知主机" }}</strong>
          <time>{{ formatDateTime(event.triggeredAt) }}</time>
        </div>
        <p class="muted">
          {{ !event.host && !event.totalBytes ? "等待时间结束" : "分钟累计 " + formatBytes(event.totalBytes) }}
         　{{ formatDateTime(event.windowStart) }} 至 {{ formatDateTime(event.windowEnd) }}
        </p>
        <p v-for="item in event.results" :key="item.groupName" :class="{ danger: item.status.endsWith('error') }">
          {{ item.groupName }} → {{ item.targetProxy }}　{{ labels[item.status] || "状态未知" }} {{ reason(item.message) }}
        </p>
        <p v-if="event.error && !event.results?.length" class="danger">{{ reason(event.error) }}</p>
      </article>
    </section>
  </Modal>
</template>
