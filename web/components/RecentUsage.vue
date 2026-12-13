<script setup lang="ts">
import { deviceName } from "../core/labels.ts"
import { formatBytes, formatDateTime } from "../core/utils.ts"
import { kinds, type Report, type Finding } from "../core/explore.ts"

defineProps<{ report: Report }>()
function weekly(end: number) {
  const boundary = Math.floor(end / 3600000) * 3600000
  const utc = (n: number) => new Date(n).toISOString().slice(0, 16).replace("T", " ")
  return utc(boundary - 3600000) + " 至 " + utc(boundary) + " UTC"
}
defineEmits<{ inspect: [item: Finding] }>()
function explain(f: Finding) {
  switch (f.kind) {
    case "weekly": return "过去 " + f.weeks + " 周同一时段的中位数为 " + formatBytes(f.reference) + "，本次达到两倍且至少 128 MB。"
    case "burst": return "此前 11 个五分钟时段的中位数为 " + formatBytes(f.reference) + "，最近 5 分钟达到三倍且至少 64 MB。"
    case "sustained": return "过去半小时内，每 5 分钟至少传输 10 MB。"
    case "newRoute": return "前一小时访问同一主机的其他已知出口共传输 " + formatBytes(f.reference) + "，当前出口新出现且达到 64 MB。"
    default: return "前一小时没有相应记录，本小时达到 64 MB。"
  }
}
</script>
<template>
  <section>
    <h3>最近 60 个已结束的分钟 <small>{{ formatDateTime(report.end - 3600000) }} 至 {{ formatDateTime(report.end) }}（不含）</small></h3>
    <p class="muted">
      {{ report.observed }} / {{ report.devices }} 台设备可分析，{{ report.comparable }} 台可与前一小时比较，{{ report.weekly }} 台可与往周比较。
      <span v-if="report.pending">{{ report.pending }} 台正在补传。</span>
      <span v-if="report.interrupted">{{ report.interrupted }} 台有采样中断或计数器重置。</span>
    </p>
    <p class="muted">往周比较使用 {{ weekly(report.end) }}，不含结束时刻。</p>
    <p class="empty" v-if="!report.items.length">
      {{ report.observed || report.weekly ? "可分析的时段没有达到提示阈值。" : "暂时没有可分析的设备。需要连续一小时的完整分钟采样。" }}
    </p>
    <article v-for="f in report.items" :key="f.device + ':' + f.kind">
      <header><strong>{{ kinds[f.kind] }}</strong><b>{{ formatBytes(f.bytes) }}</b></header>
      <div>{{ [deviceName(f.device), f.process, f.host, f.outbound].filter(Boolean).join(" → ") }}</div>
      <p class="muted">{{ explain(f) }}</p>
      <div class="row">
        <small>{{ formatDateTime(f.start) }} 至 {{ formatDateTime(f.end) }}</small>
        <button class="link" :id="'finding-' + f.device + '-' + f.kind" @click="$emit('inspect', f)">查看时段</button>
      </div>
    </article>
    <p class="muted">每台设备每类只列出用量最高的一项。往周比较取最近一个完整 UTC 小时，对照过去四周同一时段，至少需要两周数据。</p>
  </section>
</template>
<style scoped>
h3, header, .row { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 6px; }
h3 { font-size: 18px; margin-bottom: 6px; }
small { font-weight: 400; color: var(--muted); font-size: 12px; }
article { padding: 16px 0 10px; border-top: 1px solid var(--line); }
article:first-of-type { margin-top: 18px; }
article:last-of-type { border-bottom: 1px solid var(--line); margin-bottom: 14px; }
article p { margin-block: 4px; }
strong, b { font-size: 16px; font-weight: 620; }
b { color: var(--accent); }
header { margin-bottom: 6px; }
</style>
