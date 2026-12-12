<script setup lang="ts">
import { onMounted, onUnmounted, reactive, ref } from "vue"
import { NButton, NCheckbox } from "naive-ui"
import { canUseLocalControls, state } from "../core/store.ts"
import { api, applySwitchBadge, toast } from "../core/dashboard.ts"
import { isAbortError } from "../core/api.ts"
import type { Group, SwitchEvent, Target } from "../core/models.ts"
import { bytesToMegabytes, formatBytes, formatDateTime, megabytesToBytes, secondsToMinutes } from "../core/utils.ts"
import Modal from "../components/Modal.vue"

const labels: Record<string, string> = {
  switched: "已切换目标节点", skipped: "已跳过切换", error: "切换失败",
  restored: "已恢复原节点", restore_skipped: "已跳过恢复", restore_error: "恢复失败",
}
const draft = reactive({ enabled: false, threshold: "", cooldown: "", restore: false, quiet: "" })
const edited = new Set<keyof typeof draft>()
const targets = reactive(new Map<string, Target>())
const groups = ref<(Group & { target: Target })[]>([])
const events = ref<SwitchEvent[]>([])
const loading = ref(true), ready = ref(false), saving = ref(false), initialized = ref(false)
const error = ref("")
const close = () => { state.autoSwitch.open = false }
function enable(value: boolean) {
  edited.add("enabled")
  draft.enabled = value
  if (!value) return
  if (Number(draft.threshold) <= 0 || Number(draft.threshold) === 500) {
    draft.threshold = "100"
    edited.add("threshold")
  }
  if (Number(draft.cooldown) <= 0) {
    draft.cooldown = "10"
    edited.add("cooldown")
  }
}
function restore(value: boolean) {
  edited.add("restore")
  draft.restore = value
  if (value && Number(draft.quiet) <= 0) {
    draft.quiet = "5"
    edited.add("quiet")
  }
}

async function load() {
  loading.value = true
  ready.value = false
  error.value = ""
  try {
    const [config, available, recent] = await api.fetchAutoSwitch()
    if (!Array.isArray(available) || !Array.isArray(recent) ||
      available.some(group => !group.name || !Array.isArray(group.all))) throw new Error("策略组响应无效")
    if (!initialized.value) {
      applySwitchBadge(config)
      const initial: Partial<typeof draft> = {
        enabled: config.enabled, threshold: bytesToMegabytes(config.thresholdBytesPerMinute),
        cooldown: secondsToMinutes(config.cooldownSeconds), restore: config.restoreEnabled,
        quiet: String(config.restoreQuietMinutes),
      }
      // 首次响应也可能晚于用户输入。
      for (const key of edited) delete initial[key]
      Object.assign(draft, initial)
      for (const item of config.groupTargets ?? []) targets.set(item.groupName, item)
      initialized.value = true
    }
    // 刷新仅替换在线组和节点列表。已编辑的字段及暂时不可用的组都保留。
    groups.value = available.map(group => {
      if (!targets.has(group.name)) {
        targets.set(group.name, { groupName: group.name, targetProxy: group.now || group.all[0] || "", enabled: false })
      }
      return { ...group, target: targets.get(group.name)! }
    })
    events.value = recent
    ready.value = available.length > 0
  } catch (err) {
    if (!isAbortError(err)) error.value = "未能完整读取配置，已暂停保存。请检查控制器连接后刷新策略组。"
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!ready.value || saving.value || !canUseLocalControls()) return
  const payload = {
    enabled: draft.enabled, thresholdBytesPerMinute: megabytesToBytes(draft.threshold),
    cooldownSeconds: Number(draft.cooldown) * 60, restoreEnabled: draft.restore,
    restoreQuietMinutes: Number(draft.quiet), groupTargets: [...targets.values()],
  }
  if (payload.enabled && !payload.thresholdBytesPerMinute) {
    error.value = "启用自动切换时请填写每分钟阈值。"
    return
  }
  if (payload.groupTargets.some(item => !item.targetProxy)) {
    error.value = "请为每个策略组选择目标节点。"
    return
  }
  saving.value = true
  error.value = ""
  try {
    applySwitchBadge(await api.saveSwitch(payload))
    close()
    toast("自动切换配置已保存")
  } catch (err) {
    error.value = err instanceof Error ? err.message : "保存失败，请重试。"
  } finally {
    saving.value = false
  }
}
onMounted(load)
onUnmounted(() => api.abort("autoSwitch"))
</script>
<template>
  <Modal title="大流量自动切换" wide :locked="saving" @close="close">
    <form id="autoSwitchForm" class="form" :inert="saving" @submit.prevent="save">
      <fieldset class="fields">
        <NCheckbox :checked="draft.enabled" @update:checked="enable">启用自动切换</NCheckbox>
        <label>每分钟阈值（MB）<input id="autoSwitchThreshold" v-model="draft.threshold" @input="edited.add('threshold')" type="number" min="1" step="1" :required="draft.enabled" placeholder="例如 100" /></label>
        <label>冷却时间（分钟）<input id="autoSwitchCooldown" v-model="draft.cooldown" @input="edited.add('cooldown')" type="number" min="0" step="1" placeholder="例如 10" /></label>
        <NCheckbox :checked="draft.restore" @update:checked="restore">自动恢复原节点</NCheckbox>
        <label>恢复前静默时间（分钟）<input id="autoRestoreQuietMinutes" v-model="draft.quiet" @input="edited.add('quiet')" type="number" min="0" step="1" placeholder="例如 5" /></label>
      </fieldset>
      <div class="row spread">
        <h3>策略组</h3>
        <NButton :loading="loading" :disabled="loading" @click="load">刷新策略组</NButton>
      </div>
      <div v-if="groups.length" class="groups">
        <div v-for="group in groups" class="group" :key="group.name">
          <NCheckbox v-model:checked="group.target.enabled" :aria-label="'启用 ' + group.name">{{ group.name }}</NCheckbox>
          <span class="muted">{{ group.type }}　当前节点 {{ group.now || "未知" }}</span>
          <label>目标节点
            <select v-model="group.target.targetProxy" :aria-label="group.name + ' 的目标节点'" required>
              <option v-if="!group.all.includes(group.target.targetProxy)" :value="group.target.targetProxy">{{ group.target.targetProxy || "未选择" }}（暂不可用）</option>
              <option v-for="proxy in group.all" :key="proxy" :value="proxy">{{ proxy }}</option>
            </select>
          </label>
        </div>
      </div>
      <p v-else-if="!error" role="status">{{ loading ? "正在读取策略组…" : "没有可控策略组，请检查 Mihomo 后刷新策略组" }}</p>
      <p v-if="error" role="alert">{{ error }}</p>
      <div class="form-actions">
        <NButton @click="close">取消</NButton>
        <NButton type="primary" attr-type="submit" :disabled="!ready" :loading="saving">保存自动切换配置</NButton>
      </div>
    </form>
    <section class="events">
      <h3>最近触发记录</h3>
      <article v-for="event in events" :key="event.id">
        <div class="row spread">
          <strong>{{ !event.host && !event.totalBytes ? "自动恢复检查" : event.host || "未知" }}</strong>
          <time>{{ formatDateTime(event.triggeredAt) }}</time>
        </div>
        <p class="muted">
          {{ !event.host && !event.totalBytes ? "静默窗口结束" : "分钟累计 " + formatBytes(event.totalBytes) }}
         　{{ formatDateTime(event.windowStart) }} 至 {{ formatDateTime(event.windowEnd) }}
        </p>
        <p v-for="item in event.results" :key="item.groupName">
          {{ item.groupName }} → {{ item.targetProxy }}　{{ labels[item.status] || item.status }} {{ item.message }}
        </p>
        <p v-if="event.error" class="danger">{{ event.error }}</p>
      </article>
      <p v-if="!events.length && initialized" class="muted">暂无自动切换记录</p>
    </section>
  </Modal>
</template>
