<script setup lang="ts">
import { onUnmounted, ref, shallowRef } from "vue"
import { fields, ranks, dayMS, type Query } from "../core/explore.ts"
import { state } from "../core/store.ts"

type Conditions = Omit<Query, "start" | "end">
interface Preset { name: string; value: Conditions }
const props = defineProps<{ query: Query; ready: boolean }>()
const emit = defineEmits<{ apply: [value: Conditions] }>()
const key = "traffic-monitor:conditions"
const presets = shallowRef<Preset[]>([])
const name = ref(""), selected = ref(""), message = ref("")
const valid = (v: Conditions) => v && typeof v.device === "string" && Object.hasOwn(ranks, v.rank)
  && ["previous", "none", "week"].includes(v.compare) && Array.isArray(v.terms) && Array.isArray(v.groups)
  && v.terms.length <= 24 && v.groups.length <= 32
  && v.terms.every(t => Object.hasOwn(fields, t.field) && typeof t.exclude === "boolean" && validValues(t.values))
  && v.groups.every(g => ["process", "host"].includes(g.field) && typeof g.name === "string" && validValues(g.values))
function validValues(v: string[]) {
  return Array.isArray(v) && !!v.length && v.length <= 64 && v.every(s => typeof s === "string" && !!s.trim())
}
// 只恢复已知字段，时段沿用当前选区，编辑时不回写已保存的对象。
function copy({ device, rank, terms, groups, compare }: Conditions): Conditions {
  return JSON.parse(JSON.stringify({ device, rank, terms, groups, compare }))
}
const unavailable = ref(false)
let snapshot: string | null
function sync() {
  try {
    const raw = localStorage.getItem(key)
    if (!unavailable.value && raw === snapshot) return true
    const saved = JSON.parse(raw ?? "[]")
    if (!Array.isArray(saved) || !saved.every(p => p && typeof p.name === "string" && valid(p.value))) throw new Error()
    presets.value = saved
    snapshot = raw
    unavailable.value = false
    if (!saved.some(p => p.name === selected.value)) selected.value = ""
    return false
  } catch {
    unavailable.value = true
    message.value = "无法读取本机常用条件，原记录保留。"
    return false
  }
}
function onStorage(e: StorageEvent) {
  if ((e.key === key || e.key === null) && !sync() && !unavailable.value) message.value = "其他页面已更新常用条件，请核对。"
}
sync()
window.addEventListener("storage", onStorage)
onUnmounted(() => window.removeEventListener("storage", onStorage))
function persist(next: Preset[]) {
  if (!sync()) {
    if (!unavailable.value) message.value = "其他页面已更新条件，请核对后重试。"
    return false
  }
  const raw = JSON.stringify(next)
  try { localStorage.setItem(key, raw) }
  catch { message.value = "浏览器存储不可用，未保存更改。"; return false }
  snapshot = raw
  presets.value = next
  return true
}
function save() {
  const label = name.value.trim()
  if (!label || !props.ready) return
  if (presets.value.some(p => p.name === label)) { message.value = "名称已存在，请换一个名称。"; return }
  if (persist([...presets.value, { name: label, value: copy(props.query) }])) {
    selected.value = label
    name.value = ""
    message.value = "已保存到当前浏览器。"
  }
}
function apply() {
  const value = presets.value.find(p => p.name === selected.value)?.value
  if (!value) return
  if (value.device !== "all" && !state.data.devices.some(d => d.deviceId === value.device)) {
    message.value = "已保存的设备不可用，请检查设备列表。"
    return
  }
  if (value.compare === "week" && props.query.end - props.query.start > 7 * dayMS) {
    message.value = "上周同期比较需要先缩短到七天以内。"
    return
  }
  emit("apply", copy(value))
  message.value = "已应用，时段保持不变。"
}
function remove() {
  if (persist(presets.value.filter(p => p.name !== selected.value))) {
    selected.value = ""
    message.value = "已删除常用条件。"
  }
}
</script>
<template>
  <details class="saved">
    <summary>常用条件{{ presets.length ? "（" + presets.length + "）" : "" }}</summary>
    <p class="muted">仅在当前浏览器保存设备、比较范围、筛选条件、分组和排行维度。应用后保留当前时段。</p>
    <form v-if="!unavailable" class="row" @submit.prevent="save">
      <input v-model="name" aria-label="条件名称" placeholder="条件名称" maxlength="40" />
      <button class="link" :disabled="!name.trim() || !ready">保存当前条件</button>
      <template v-if="presets.length">
        <select aria-label="常用条件" v-model="selected" @change="message = ''">
          <option value="" disabled>选择已保存条件</option>
          <option v-for="p in presets" :key="p.name" :value="p.name">{{ p.name }}</option>
        </select>
        <button type="button" class="link" :disabled="!selected" @click="apply">应用条件</button>
        <button type="button" class="link" :disabled="!selected" @click="remove">删除条件</button>
      </template>
    </form>
    <p v-if="message" role="status">{{ message }}</p>
  </details>
</template>
<style scoped>
.saved { font-size: 13px; }
summary { color: var(--accent); cursor: pointer; width: fit-content; }
form { flex-wrap: wrap; gap: 8px; }
input, select { max-width: 200px; }
</style>
