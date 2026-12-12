<script setup lang="ts">
import { onUnmounted, ref, shallowRef } from "vue"
import Modal from "../components/Modal.vue"
import { api } from "../core/dashboard.ts"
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
defineEmits<{ close: [] }>()
const snapshot = shallowRef<Diagnostics>()
const loading = ref(false), failed = ref(false)
const time = (n: number) => n > 0 ? formatDateTime(n) : "暂无记录"
async function load() {
  loading.value = true
  failed.value = false
  try { snapshot.value = await api.read<Diagnostics>("diagnostics", "diagnostics") }
  catch (err) { if (!isAbortError(err)) failed.value = true }
  finally { loading.value = false }
}
load()
onUnmounted(() => api.abort("diagnostics"))
</script>
<template>
  <Modal wide title="设备诊断" @close="$emit('close')">
    <div class="row spread">
      <p class="muted" v-if="snapshot">截至 {{ time(snapshot.now) }} · 上报协议 {{ snapshot.protocol }} · 数据库大小不含预写日志</p>
      <button class="link" :disabled="loading" @click="load">{{ failed ? "重试" : "刷新" }}</button>
    </div>
    <p class="notice error" v-if="failed" role="alert">设备诊断读取失败。{{ snapshot ? "仍显示上次记录。" : "" }}</p>
    <p class="empty" v-if="!snapshot && loading" role="status">正在核对设备状态…</p>
    <template v-if="snapshot">
      <div class="backup" v-if="snapshot.backup">
        <strong>自动备份</strong>
        <span v-if="snapshot.backup.day">已校验 {{ snapshot.backup.day }}（UTC）的副本</span>
        <span v-if="snapshot.backup.running">正在检查副本…</span>
        <span v-else-if="snapshot.backup.failed" class="caution">备份或轮换未完成，请检查备份目录、磁盘空间和服务日志。</span>
        <span v-else-if="!snapshot.backup.day">等待首次备份</span>
      </div>
      <p v-if="snapshot.upload" :class="{ caution: snapshot.deliveryFailed }">
        最近成功上报 {{ time(snapshot.lastDelivery) }}。{{ snapshot.deliveryFailed ? "本次上报失败，请检查中心地址、网络和授权。" : "" }}
      </p>
      <article v-for="d in snapshot.devices" :key="d.deviceId">
        <div class="row spread">
          <h3>{{ deviceName(d.deviceId) }}</h3>
          <span :class="d.status === 'online' ? 'good' : 'muted'">{{ health(d) }}</span>
        </div>
        <div v-if="!d.isLocal" class="muted">
          最近联系 {{ time(d.lastSeenAt) }}　最近流量上报 {{ time(d.lastUploadAt) }}　中心与设备时差 {{ d.lastClockOffsetMs }} 毫秒
        </div>
        <p v-if="d.pending" class="caution">上次分批上报尚未完成，统计可能偏低。</p>
        <p v-if="d.health?.resumeAt" class="caution">恢复后将从设备时间 {{ time(d.health.resumeAt) }} 开始重新采样。若相差较大，请核对该设备时钟。</p>
        <p v-if="d.interrupted" class="caution">最近一小时有采样中断或计数器重置，请结合流量对账检查。</p>
        <p v-if="d.health?.sampling === 'denied'" class="caution">控制器拒绝访问，请在该设备核对密钥。</p>
        <p v-if="d.health?.sampling === 'failed'" class="caution">最近采集失败，请在该设备检查控制器是否运行、地址是否正确。</p>
        <p v-if="!d.health" class="muted">尚未收到诊断信息，等待设备下次上报。</p>
        <dl>
          <div v-if="d.health"><dt>采集状态</dt><dd>{{ samplingLabels[d.health.sampling] }}</dd></div>
          <div v-if="d.health?.lastSample"><dt>上次采样（设备时间）</dt><dd>{{ time(d.health.lastSample) }}</dd></div>
          <div v-if="d.health?.sampling !== 'unconfigured' || d.covered"><dt>近一小时采样</dt><dd>{{ d.covered }} / 60 分钟</dd></div>
          <template v-if="d.health">
            <div v-if="d.health.queued != null"><dt>{{ d.isLocal ? "待传记录" : "本批之后待传" }}</dt><dd>{{ d.health.queued > 10000 ? "超过 10000" : d.health.queued }} 条</dd></div>
            <div v-if="d.health.sampling !== 'unconfigured'"><dt>采样间隔 · 直连</dt><dd>{{ d.health.pollMs / 1000 }} 秒 · {{ d.health.filterDirect ? "过滤" : "统计" }}</dd></div>
            <div><dt>数据库</dt><dd>{{ d.health.databaseBytes == null ? "未知" : formatBytes(d.health.databaseBytes) }}</dd></div>
            <div v-if="d.health.revision"><dt>构建版本</dt><dd>{{ d.health.revision }}{{ d.health.modified ? "（含改动）" : "" }}</dd></div>
          </template>
        </dl>
      </article>
      <p class="muted">采样按已结束的分钟统计。待传记录只计算已落盘的队列，设备断开后保留最后一次报告，中心重启后需重新上报。</p>
    </template>
  </Modal>
</template>
<style scoped>
.backup { margin: 6px 0 12px; display: flex; flex-wrap: wrap; gap: 4px 12px; }
article { border-top: 1px solid var(--line); padding: 16px 0; }
article p, article .muted { margin-top: 5px; }
.spread { justify-content: space-between; }
.spread > :last-child { flex-shrink: 0; }
.caution { font-size: 13px; color: var(--warn); }
dl { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 175px), 1fr)); gap: 12px; margin: 12px 0 0; }
dt { color: var(--muted); font-size: 12px; }
dd { margin: 2px 0; font-weight: 540; }
@media (max-width: 550px) {
  dl { gap: 6px; }
  dl div { display: flex; gap: 8px; justify-content: space-between; align-items: baseline; }
  dd { font-size: 13px; text-align: right; }
}
</style>
