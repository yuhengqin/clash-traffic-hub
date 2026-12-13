<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from "vue"
import { state } from "../core/store.ts"
import { api, refresh } from "../core/dashboard.ts"
import { isAbortError } from "../core/api.ts"
import { deviceName, health, samplingLabels } from "../core/labels.ts"
import type { Device } from "../core/models.ts"
import { formatDateTime, formatBytes } from "../core/utils.ts"

interface Check extends Device {
  pending: boolean; lastClockOffsetMs: number; interrupted: boolean; covered: number
  health?: {
    sampling: keyof typeof samplingLabels; resumeAt?: number; lastSample: number; databaseBytes?: number; queued?: number; pollMs: number
    revision?: string; modified?: boolean; filterDirect: boolean
  }
}
interface Diagnostics {
  backup?: { day: string; running: boolean; failed: boolean }
  now: number; protocol: number; upload: boolean; lastDelivery: number; deliveryFailed: boolean
  devices: Check[]
}
const props = defineProps<{ mobile: boolean }>()
const emit = defineEmits<{ close: [] }>()
const { data, runtime, filters } = state
const root = ref<HTMLElement>()
const snapshot = shallowRef<Diagnostics>()
const loading = ref(false), failed = ref(false)
const time = (n: number) => n > 0 ? formatDateTime(n) : "暂无记录"
const screen = matchMedia("(max-width: 899px)")
function close() { emit("close") }
onMounted(() => {
  if (root.value instanceof HTMLDialogElement) root.value.showModal()
  root.value?.querySelector("button")?.focus({ preventScroll: true })
  screen.addEventListener("change", close)
})
onBeforeUnmount(() => {
  screen.removeEventListener("change", close)
  if (root.value instanceof HTMLDialogElement) root.value.close()
})

watch([() => data.devices, () => runtime.localControls, () => runtime.catalogError], async (_, __, cleanup) => {
  failed.value = false
  if (!runtime.localControls || runtime.catalogError) {
    snapshot.value = undefined
    loading.value = false
    return
  }
  loading.value = true
  let current = true
  cleanup(() => { current = false; api.abort("diagnostics") })
  try {
    const result = await api.read<Diagnostics>("diagnostics", "diagnostics")
    if (current) snapshot.value = result
  } catch (err) {
    if (current && !isAbortError(err)) { failed.value = true; snapshot.value = undefined }
  } finally { if (current) loading.value = false }
}, { immediate: true })

const devices = computed(() => data.devices.map(d => {
  const check = snapshot.value?.devices.find(row => row.deviceId === d.deviceId)
  const info = check?.health
  const stale = !d.isLocal && (d.status !== "online" || !d.lastSeenAt || check && check.lastSeenAt < d.lastSeenAt)
  const sampling = stale ? undefined : info?.sampling
  // 按上报的时钟偏差换回中心时间。超过两次采样间隔只提示核对，不推断控制器失败。
  const oldSample = sampling === "active" && info && (!info.lastSample ||
    snapshot.value!.now - info.lastSample - (check?.lastClockOffsetMs ?? 0) > 2 * info.pollMs)
  const label = runtime.catalogError ? "状态未知" : health(d)
  return { d, check, info, label, stale, sampling, oldSample }
}).sort((a, b) => Number(b.d.deviceId === filters.device) - Number(a.d.deviceId === filters.device)))
</script>
<template>
  <component :is="props.mobile ? 'dialog' : 'aside'" ref="root" id="devicePanel" aria-label="设备状态"
    @cancel.prevent="close" @keydown.esc.prevent.stop="close">
    <header class="row">
      <button class="link" @click="close">{{ mobile ? "返回看板" : "关闭" }}</button>
      <h2>设备状态</h2>
      <button class="link" :disabled="loading || runtime.loading" @click="refresh()">{{ failed ? "重试" : "刷新" }}</button>
    </header>
    <p v-if="runtime.catalogError" class="notice error" role="alert">设备列表更新失败，以下时间仅供参考，请刷新重试。</p>
    <p v-else-if="!runtime.localControls" class="muted">仅显示联系与流量信息。请在本机查看完整诊断。</p>
    <p v-else-if="failed" class="notice error" role="alert">设备诊断读取失败，请重试。</p>
    <p v-else-if="loading && !snapshot" role="status">正在核对设备状态…</p>
    <p v-if="snapshot" class="muted">诊断更新于 {{ time(snapshot.now) }} · 协议 {{ snapshot.protocol }}</p>
    <p v-if="runtime.hubMode" class="muted">在线只表示最近有联系。心跳和零流量采样不会更新流量上报时间。</p>
    <article v-for="{ d, check, info, label, stale, sampling, oldSample } in devices" :key="d.deviceId" :data-status-device="d.deviceId">
      <div class="row spread">
        <h3>{{ deviceName(d.deviceId) }} <small v-if="d.deviceId === filters.device">当前选择</small></h3>
        <span>{{ label }}</span>
      </div>
      <p v-if="check?.pending" class="caution">分批上报尚未完成，统计可能偏低，请等待补传。</p>
      <p v-else-if="!stale && info?.queued" class="muted">上次报告仍有记录待传，请稍后刷新。</p>
      <p v-if="sampling === 'denied'" class="caution">控制器拒绝访问，未能采集，请在该设备核对密钥。</p>
      <p v-else-if="sampling === 'failed'" class="caution">最近采集失败，请在该设备检查控制器是否运行、地址是否正确。</p>
      <p v-else-if="info && stale" class="muted">诊断报告已过期，当前采集状态未知。</p>
      <p v-else-if="oldSample" class="muted">近期采样未确认，请刷新后核对上次采样时间。</p>
      <p v-else-if="sampling" class="muted">{{ samplingLabels[sampling] }}</p>
      <p v-else-if="snapshot" class="muted">尚未收到诊断信息，请等待设备上报。</p>
      <p v-if="!stale && info?.resumeAt" class="caution">将从设备时间 {{ time(info.resumeAt) }} 重新采样，请核对设备时钟。</p>
      <p v-if="check?.interrupted" class="caution">近一小时采样中断或计数器重置，请查看流量对账。</p>
      <details>
        <summary>同步详情</summary>
        <dl>
          <template v-if="!d.isLocal">
            <div><dt>最近联系</dt><dd>{{ time(d.lastSeenAt) }}</dd></div>
            <div><dt>最近流量上报</dt><dd>{{ time(d.lastUploadAt) }}</dd></div>
          </template>
          <div><dt>最近流量</dt><dd>{{ d.lastBucketEnd > 60000 ? time(d.lastBucketEnd - 60000) : "暂无记录" }}</dd></div>
          <div v-if="info?.lastSample"><dt>上次采样（设备时间）</dt><dd>{{ time(info.lastSample) }}</dd></div>
          <div v-if="check && (check.covered || info?.sampling !== 'unconfigured')"><dt>近一小时采样</dt><dd>{{ check.covered }} / 60 分钟</dd></div>
          <div v-if="info && (!d.isLocal || snapshot?.upload)"><dt>{{ d.isLocal ? "待传记录" : "本批之后待传" }}</dt>
            <dd>{{ info.queued == null ? "未知" : (info.queued > 10000 ? "超过 10000" : info.queued) + " 条" }}</dd></div>
        </dl>
        <details v-if="check && (info || !d.isLocal && d.lastSeenAt)">
          <summary>技术详情</summary>
          <dl>
            <div v-if="!d.isLocal && d.lastSeenAt"><dt>中心与设备时差</dt><dd>{{ check.lastClockOffsetMs }} 毫秒</dd></div>
            <template v-if="info">
              <div v-if="info.sampling !== 'unconfigured'"><dt>采样间隔 · 直连</dt><dd>{{ info.pollMs / 1000 }} 秒 · {{ info.filterDirect ? "过滤" : "统计" }}</dd></div>
              <div><dt>数据库（不含 WAL）</dt><dd>{{ info.databaseBytes == null ? "未知" : formatBytes(info.databaseBytes) }}</dd></div>
              <div v-if="info.revision"><dt>构建版本</dt><dd>{{ info.revision }}{{ info.modified ? "（含改动）" : "" }}</dd></div>
            </template>
          </dl>
        </details>
      </details>
    </article>
    <template v-if="snapshot">
      <p v-if="snapshot.upload" :class="{ caution: snapshot.deliveryFailed }">
        最近成功上报 {{ time(snapshot.lastDelivery) }}。{{ snapshot.deliveryFailed ? "本次上报失败，请检查中心地址、网络和授权。" : "" }}
      </p>
      <div class="backup" v-if="snapshot.backup">
        <strong>自动备份</strong>
        <span v-if="snapshot.backup.day">已校验 {{ snapshot.backup.day }}（UTC）的副本</span>
        <span v-if="snapshot.backup.running">正在检查副本…</span>
        <span v-else-if="snapshot.backup.failed" class="caution">备份或轮换未完成，请检查备份目录、磁盘空间和服务日志。</span>
        <span v-else-if="!snapshot.backup.day">等待首次备份</span>
      </div>
      <p class="muted">覆盖按已结束的分钟统计。待传记录只包括已落盘的队列，断开后仅供参考。</p>
    </template>
  </component>
</template>
<style scoped>
#devicePanel {
  position: fixed; inset: 0 0 0 auto; width: var(--panel-width); z-index: 10;
  padding: 0 18px 24px; overflow-y: auto; overscroll-behavior: contain; background: var(--surface);
  border-left: 1px solid var(--line); font-size: 13px;
}
dialog#devicePanel { width: 100%; height: 100dvh; max-height: none; margin: 0; border: 0; border-radius: 0; }
header { min-height: 60px; background: var(--surface); position: sticky; top: 0; justify-content: space-between; }
article { border-top: 1px solid var(--line); padding: 12px 0 4px; }
article span { flex-shrink: 0; }
p, .backup { margin: 4px 0 8px; }
.backup { display: grid; }
.caution { color: var(--warn); }
small, summary { color: var(--accent); font-weight: 500; }
summary { cursor: pointer; line-height: var(--target); }
dl { margin: 0 0 8px; }
dl div { display: flex; justify-content: space-between; gap: 8px; margin-block: 4px; }
dt { color: var(--muted); }
dd { margin: 0; text-align: right; }
</style>
<style>
body:has(aside#devicePanel) { --panel-width: clamp(300px, 26vw, 390px); padding-right: var(--panel-width); }
body:has(aside#devicePanel) .controls { flex-wrap: wrap; gap: 8px; }
@media (max-width: 1250px) {
  body:has(aside#devicePanel) .controls .ranges { order: 1; flex-basis: 100%; }
  body:has(aside#devicePanel) .kpis { grid-template-columns: 1.4fr repeat(3, 1fr); gap: 8px; }
  body:has(aside#devicePanel) .kpis .row .muted { display: none; }
}
@media (max-width: 1430px) {
  body:has(aside#devicePanel) { --gutter: 14px; }
  body:has(aside#devicePanel) .ranges button.plain { padding-inline: 6px; }
  body:has(aside#devicePanel) .traffic-table :is(th, td) { padding-inline: 5px; font-size: 12px; }
  body:has(aside#devicePanel) .traffic-table .share { width: 16%; }
  body:has(aside#devicePanel) .kpis strong { font-size: 21px; }
  body:has(aside#devicePanel) .table-title { flex-wrap: wrap; }
}
</style>
