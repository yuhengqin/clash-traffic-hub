<script setup lang="ts">
import { onUnmounted, ref, shallowRef, watch } from "vue"
import MeterHistory from "./MeterHistory.vue"
import { api } from "../core/dashboard.ts"
import { isAbortError } from "../core/api.ts"
import { state, toApiRange } from "../core/store.ts"
import { deviceName, rangeLabel } from "../core/labels.ts"
import { formatBytes, formatDateTime, formatPercent } from "../core/utils.ts"
import { IconChevronDown } from "@tabler/icons-vue"

const emit = defineEmits<{ issue: [message: string] }>()
interface Meter {
  deviceId: string
  samples: number; resets: number; gaps: number
  firstMinute: number; minutes: number; expected: number; lastMinute: number
  controllerUp: number; controllerDown: number
  linkedUp: number; linkedDown: number
  directUp: number; directDown: number
  filteredUp: number; filteredDown: number
  unknownUp: number; unknownDown: number
  residualUp: number; residualDown: number
}
interface Report { devices: Meter[]; expired: boolean }
const result = shallowRef<Report>()
const error = ref("")
const expanded = ref<string[]>([])
const signed = (n: number) => (n < 0 ? "−" : n > 0 ? "+" : "") + formatBytes(Math.abs(n))
const { filters, runtime } = state
const scope = () => [filters.device, filters.start, filters.endExclusive].join("/")
const columns = ["控制器增量", "连接快照增量", "明确直连"]
const comparable = (m: Meter) => m.samples > m.resets
function amounts(m: Meter) {
  return [m.controllerUp + m.controllerDown, m.linkedUp + m.linkedDown, m.directUp + m.directDown]
}
function ratio(m: Meter) {
  const delta = m.residualUp + m.residualDown
  const base = m.controllerUp + m.controllerDown
  return !base || !comparable(m) ? "—" : (delta < 0 ? "−" : delta > 0 ? "+" : "") + formatPercent(Math.abs(delta), base)
}
function issue(m: Meter) {
  if (!m.samples) return "无对账记录"
  if (!comparable(m)) return "采样不足"
  return [m.minutes < m.expected && "覆盖不完整", m.gaps && "间隔异常", m.resets && "计数器重置"].filter(Boolean).join(" · ")
}
function toggle(id: string) {
  expanded.value = expanded.value.includes(id) ? expanded.value.filter(value => value !== id) : [...expanded.value, id]
}

async function load() {
  error.value = ""
  try {
    const data = await api.read<Report>("meter", "traffic/meter", toApiRange(filters))
    const incomplete = data.devices.filter(m => issue(m)).length
    emit("issue", data.expired ? "有时段已过保留期" : incomplete ? incomplete + " 台设备对账数据不完整" : "")
    result.value = data
  } catch (err) {
    if (!isAbortError(err)) error.value = "无法读取对账记录。" + (result.value ? "仍显示上次结果。" : "")
  }
}
// 切换范围立即清掉旧读数。同一范围的后台刷新保留展开行，聚焦排行不改变对账条件。
watch([scope, () => runtime.lastUpdated], ([key, stamp], [previous, last]) => {
  if (key !== previous) {
    result.value = undefined
    expanded.value = []
    load()
  } else if (stamp && last) load()
}, { immediate: true })
onUnmounted(() => api.abort("meter"))
</script>

<template>
  <div class="meter">
    <p class="muted">{{ deviceName(filters.device) }} · {{ rangeLabel }} · 含过滤前的直连，不随排行聚焦变化</p>
    <div v-if="error" class="notice error" role="alert">{{ error }}<button class="link" @click="load">重试</button></div>
    <p v-else-if="!result" class="empty" role="status">正在读取对账记录…</p>
    <template v-if="result">
      <p v-if="result.expired" class="warning">有时段已超出保留期，仅展示仍有记录的部分。</p>
      <p v-if="!result.devices.length" class="empty">这段时间没有可对账的设备。</p>
      <table v-else aria-label="各设备流量对账">
        <thead>
          <tr>
            <th scope="col">设备</th>
            <th v-for="label in columns" :key="label" class="extra" scope="col">{{ label }}</th>
            <th scope="col">差额</th>
            <th scope="col">覆盖（分钟）</th>
          </tr>
        </thead>
        <tbody v-for="m in result.devices" :key="m.deviceId" :data-meter-device="m.deviceId">
          <tr>
            <th scope="row">
              <button v-if="m.samples" class="link" :aria-expanded="expanded.includes(m.deviceId)" @click="toggle(m.deviceId)">
                <IconChevronDown />{{ deviceName(m.deviceId) }}
              </button>
              <span v-else>{{ deviceName(m.deviceId) }}</span>
              <small v-if="issue(m)" class="warning">{{ issue(m) }}</small>
            </th>
            <td v-for="(n, i) in amounts(m)" :key="i" class="extra">{{ comparable(m) ? formatBytes(n) : "—" }}</td>
            <td><span class="difference">{{ comparable(m) ? signed(m.residualUp + m.residualDown) : "—" }}</span><small>{{ ratio(m) }}</small></td>
            <td>{{ m.samples ? m.minutes + " / " + m.expected : "—" }}<small v-if="m.samples">{{ formatPercent(m.minutes, m.expected) }}</small></td>
          </tr>
          <tr v-if="m.samples && expanded.includes(m.deviceId)">
            <td colspan="6" class="detail">
              <dl v-if="comparable(m)">
                <div v-for="(n, i) in amounts(m)" :key="i" class="compact"><dt>{{ columns[i] }}</dt><dd>{{ formatBytes(n) }}</dd></div>
                <div><dt>上传差额</dt><dd>{{ signed(m.residualUp) }}</dd></div>
                <div><dt>下载差额</dt><dd>{{ signed(m.residualDown) }}</dd></div>
                <div><dt>无链路</dt><dd>{{ formatBytes(m.unknownUp + m.unknownDown) }}</dd></div>
                <div><dt>已过滤</dt><dd>{{ formatBytes(m.filteredUp + m.filteredDown) }}</dd></div>
              </dl>
              <p><template v-if="m.firstMinute">首次采样分钟 {{ formatDateTime(m.firstMinute) }} · </template>最后采样分钟 {{ formatDateTime(m.lastMinute) }} · {{ m.samples }} 次采样</p>
              <p v-if="m.resets" class="warning">计数器重置 {{ m.resets }} 次，重置时的采样已排除。</p>
              <p v-if="m.gaps" class="warning">采样间隔异常 {{ m.gaps }} 次，部分流量可能跨时段。</p>
              <MeterHistory v-if="m.firstMinute" :id="m.deviceId" />
            </td>
          </tr>
        </tbody>
      </table>
      <p class="muted">差额为控制器增量减去连接快照增量，比例以控制器增量为分母。短连接和计时差异都可能影响结果，不能据此判定漏计。差额不计入应用排行、套餐或自动切换。</p>
    </template>
  </div>
</template>

<style scoped>
.meter { container-type: inline-size; font-size: 13px; padding: 4px 0 14px; }
table { margin-block: 12px; table-layout: fixed; }
th, td { padding: 8px 6px; text-align: right; font-weight: 450; }
th:first-child { width: 23%; text-align: left; }
thead, .detail { background: var(--soft); color: var(--muted); }
tbody tr:last-child > * { border-bottom: 1px solid var(--line); }
th .link { padding: 0; text-align: left; }
[aria-expanded=false] svg { transform: rotate(-90deg); }
.warning { color: var(--warn); display: block; font-size: 12px; }
td small { display: block; color: var(--muted); }
.difference { font-weight: 620; }
.detail { text-align: left; padding: 10px 12px; }
dl { display: grid; grid-template-columns: repeat(4, 1fr); margin: 0 0 8px; gap: 8px; }
dd { margin: 0; font-weight: 560; color: var(--text); }
.compact { display: none; }
@container (max-width: 690px) {
  .extra { display: none; }
  .compact { display: block; }
  th:first-child { width: 38%; }
  th:nth-last-child(2) { width: 29%; }
  th:last-child { width: 33%; }
  th, td { padding-inline: 2px; }
  dl { grid-template-columns: repeat(2, 1fr); }
}
</style>
