<script setup lang="ts">
import { computed } from "vue"
import CopyText from "./CopyText.vue"
import type { Detail } from "../core/models.ts"
import { deviceName, byDevice } from "../core/labels.ts"
import { state } from "../core/store.ts"
import { formatBytes } from "../core/utils.ts"

defineProps<{ rows: Detail[] }>()
const { analysis } = state
const host = computed(() => (byDevice.value ? analysis.focus : analysis.secondary) ?? "")
const hostLabel = computed(() => analysis.dimension === "host" && !byDevice.value ? "子域名" : "主机")
const chain = (row: Detail) => row.chains?.length ? row.chains.join(" → ") : row.outbound
const process = (row: Detail) => row.process && row.process !== "Unknown" ? row.process : ""
</script>
<template>
  <div class="connections">
    <div class="host-label row">{{ hostLabel }} <CopyText :label="hostLabel" :text="host" /></div>
    <article v-for="row in rows" :key="JSON.stringify([row.deviceId,row.sourceIP,row.destinationIP,row.process,row.chains,row.outbound,row.ruleGroup,row.providers])" class="connection">
      <div>
        <strong><CopyText v-if="process(row)" label="进程" :text="process(row)" /><template v-else>未知进程</template></strong>
        <span class="muted">{{ deviceName(row.deviceId) }}</span>
      </div>
      <div>
        <span class="muted">来源地址</span>
        <CopyText v-if="row.sourceIP" label="来源地址" :text="row.sourceIP" /><span v-else>内部连接</span>
      </div>
      <div>
        <span class="muted">目标地址</span>
        <CopyText v-if="row.destinationIP" label="目标地址" :text="row.destinationIP" /><span v-else>未知</span>
      </div>
      <div>
        <span class="muted">代理链路</span>
        <CopyText v-if="chain(row)" label="代理链路" :text="chain(row)" /><span v-else>未知</span>
        <span class="muted">规则 {{ row.ruleGroup && row.ruleGroup !== "unknown" ? row.ruleGroup : "未知" }}</span>
        <span v-if="row.providers?.length" class="muted">订阅 {{ row.providers.join(" → ") }}</span>
      </div>
      <div class="traffic-total">
        <strong>{{ formatBytes(row.total) }}</strong>
        <span class="muted amounts"><span>上传 {{ formatBytes(row.upload) }}</span><span>下载 {{ formatBytes(row.download) }}</span></span>
      </div>
    </article>
  </div>
</template>
