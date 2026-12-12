<script setup lang="ts">
import { onUnmounted, ref, watch } from "vue"
import { api } from "../core/dashboard.ts"
import { isAbortError } from "../core/api.ts"
import { state } from "../core/store.ts"
import { deviceName, rangeLabel } from "../core/labels.ts"
import { formatBytes, formatDateTime } from "../core/utils.ts"
import Modal from "../components/Modal.vue"

defineEmits<{ close: [] }>()
interface Meter {
  deviceId: string
  samples: number; resets: number; gaps: number
  minutes: number; expected: number; lastMinute: number
  controllerUp: number; controllerDown: number
  linkedUp: number; linkedDown: number
  directUp: number; directDown: number
  filteredUp: number; filteredDown: number
  unknownUp: number; unknownDown: number
  residualUp: number; residualDown: number
}
const result = ref<{ devices: Meter[]; expired: boolean }>()
const error = ref("")
const signed = (n: number) => (n < 0 ? "−" : n > 0 ? "+" : "") + formatBytes(Math.abs(n))
const { filters, runtime } = state
const scope = () => [filters.device, filters.start, filters.endExclusive].join("/")
async function load() {
  error.value = ""
  try {
    result.value = await api.read("meter", "traffic/meter", { start: filters.start, end: filters.endExclusive - 1 })
  } catch (err) {
    if (!isAbortError(err)) error.value = "无法读取对账记录。" + (result.value ? "仍显示上次结果。" : "")
  }
}
watch(scope, () => { result.value = undefined; load() }, { immediate: true })
watch(() => runtime.lastUpdated, stamp => { if (stamp) load() })
onUnmounted(() => api.abort("meter"))
</script>

<template>
  <Modal wide title="流量对账" @close="$emit('close')">
    <p class="muted">{{ deviceName(filters.device) }} · {{ rangeLabel }} · 含过滤前的直连，不随排行聚焦变化</p>
    <div v-if="error" class="notice error" role="alert">{{ error }}<button class="link" @click="load">重试</button></div>
    <p v-else-if="!result" class="empty" role="status">正在读取对账记录…</p>
    <template v-if="result">
      <p v-if="result.expired" class="notice warning">有时段已超出保留期，仅展示仍有记录的部分。</p>
      <p v-if="!result.devices.length" class="empty">这段时间没有可对账的设备。</p>
      <article v-for="m in result.devices" :key="m.deviceId" class="meter">
        <div class="row spread">
          <h3>{{ deviceName(m.deviceId) }}</h3>
          <span v-if="m.minutes" class="muted">覆盖 {{ m.minutes }} / {{ m.expected }} 分钟</span>
        </div>
        <p v-if="!m.samples" class="muted">这段时间没有对账记录。</p>
        <template v-else>
          <dl v-if="m.samples > m.resets">
            <div><dt>控制器增量</dt><dd>{{ formatBytes(m.controllerUp + m.controllerDown) }}</dd></div>
            <div><dt>连接快照增量</dt><dd>{{ formatBytes(m.linkedUp + m.linkedDown) }}</dd></div>
            <div><dt>其中明确直连</dt><dd>{{ formatBytes(m.directUp + m.directDown) }}</dd></div>
            <div><dt>对账差额</dt><dd class="difference">{{ signed(m.residualUp + m.residualDown) }}</dd></div>
          </dl>
          <p v-if="m.samples > m.resets" class="muted">
            上传差额 {{ signed(m.residualUp) }}　下载差额 {{ signed(m.residualDown) }}　
            无链路 {{ formatBytes(m.unknownUp + m.unknownDown) }}　已过滤 {{ formatBytes(m.filteredUp + m.filteredDown) }}
          </p>
          <p class="muted">最后采样分钟 {{ formatDateTime(m.lastMinute) }} · {{ m.samples }} 次采样</p>
          <p v-if="m.gaps || m.resets" class="notice warning">
            <span v-if="m.resets">计数器重置 {{ m.resets }} 次，重置时的采样已排除。</span>
            <span v-if="m.gaps">采样间隔异常 {{ m.gaps }} 次，部分流量可能跨时段。</span>
          </p>
        </template>
      </article>
      <p class="muted">差额为控制器增量减去连接快照增量。短连接和计数时间差都可能影响结果，差额不计入套餐或应用排行。采样覆盖不代表所有连接都被记录。</p>
    </template>
  </Modal>
</template>

<style scoped>
.meter { margin-block: 16px; padding-bottom: 16px; border-bottom: 1px solid var(--line); }
.meter .row { flex-wrap: wrap; }
.meter dl { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 12px; margin: 10px 0; }
.meter dt { font-size: 13px; color: var(--muted); }
.meter dd { margin: 2px 0 0; font-size: 19px; font-weight: 620; }
.difference { color: var(--accent); }
@media (max-width: 680px) { .meter dl { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
</style>
