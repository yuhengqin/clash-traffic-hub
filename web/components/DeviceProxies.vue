<script setup lang="ts">
import { deviceName } from "../core/labels.ts"
import { formatBytes, formatDateTime } from "../core/utils.ts"
import type { ObservedUsage } from "../core/subscriptions.ts"

defineProps<{ data: ObservedUsage; editable: boolean }>()
defineEmits<{ add: [device: string] }>()
</script>

<template>
  <section class="observed" aria-label="设备代理用量">
    <div class="row spread">
      <h3>近 30 天代理用量</h3>
      <span class="muted">{{ formatDateTime(data.start) }} 至 {{ formatDateTime(data.until - 1) }}</span>
    </div>
    <p v-if="!data.devices.length" class="empty">近 30 天还没有设备采样，开始采集或收到上报后将在这里显示。</p>
    <template v-else>
      <p class="muted">仅统计各设备采到的代理流量，不含直连和未知出口。这里的用量不会额外计入套餐。</p>
      <p v-if="data.inexact" class="muted">部分归档无法按时间拆分，已排除这些记录。</p>
      <div class="device-grid">
        <article v-for="d in data.devices" :key="d.device" class="device-usage">
          <div class="row spread">
            <h4>{{ deviceName(d.device) }}</h4>
            <button v-if="editable" :id="'add-' + d.device" class="link" :aria-label="'为 ' + deviceName(d.device) + ' 添加套餐'" @click="$emit('add', d.device)">按设备添加</button>
          </div>
          <div class="row spread device-total">
            <strong v-if="d.bytes || (d.coverage === 'observed' && !d.pending && !d.interrupted && !d.unknownBytes && !data.inexact)">{{ formatBytes(d.bytes) }}</strong>
            <span v-else>未记录到代理流量</span>
            <span class="muted">{{ d.pending ? "正在补传" : d.interrupted ? "采样有中断" : d.coverage === "observed" ? "采样完整" : "仅部分时段有采样" }}</span>
          </div>
          <ul>
            <li v-for="(node,i) in d.nodes" :key="i">
              <div class="row spread">
                <span>{{ node.name }}</span>
                <b>{{ formatBytes(node.bytes) }}</b>
              </div>
              <span class="muted">{{ node.providers?.length ? node.providers.join(" → ") : "连接未标明订阅来源" }}</span>
            </li>
          </ul>
          <p v-if="d.nodeCount > d.nodes.length" class="muted">共 {{ d.nodeCount }} 条出口记录，列出用量最高的 {{ d.nodes.length }} 条。</p>
          <p v-if="d.unknownBytes" class="muted">另有 {{ formatBytes(d.unknownBytes) }} 无法确认出口。</p>
        </article>
      </div>
    </template>
  </section>
</template>

<style scoped>
.observed { margin-top: 20px; }
.observed > .row { margin-bottom: 4px; }
.row { flex-wrap: wrap; gap: 2px 10px; }
.device-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(340px, 100%), 1fr)); gap: 14px; margin-top: 12px; }
.device-usage { padding: 12px 16px; border-radius: var(--radius); background: var(--soft); min-width: 0; }
.device-usage h4 { margin: 0; font-size: 15px; font-weight: 610; }
.device-total { margin: 4px 0 8px; }
.device-total strong { font-weight: 640; font-size: 21px; }
ul { margin: 0; list-style: none; padding: 0; }
li { border-top: 1px solid var(--line); padding-block: 8px; }
li:last-child { padding-bottom: 0; }
li .row > span { flex: 1 1 95px; }
li b { font-weight: 560; }
@media (max-width: 480px) {
  .device-usage { padding: 10px 12px; }
}
</style>
