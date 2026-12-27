<script setup lang="ts">
import { computed } from "vue"
import { flow, bytes, ranks, type Path, type Rank } from "../core/explore.ts"
import { formatBytes, formatPercent } from "../core/utils.ts"
import { deviceName } from "../core/labels.ts"

const props = defineProps<{ paths: Path[]; total: number; canFilter: (name: string, key: Rank) => boolean }>()
const emit = defineEmits<{ refine: [key: Rank, name: string] }>()
function choose(key: Rank, name: string) {
  if (props.canFilter(name, key)) emit("refine", key, name)
}
const graph = computed(() => flow(props.paths))
function label(n: { field: string; name: string }) {
  if (n.field === "device") return deviceName(n.name)
  return n.name === "Unknown" || !n.name ? "未知" : n.name
}
function short(value: string) {
  let w = 0, out = ""
  for (const ch of value) {
    w += ch.charCodeAt(0) > 255 ? 2 : 1
    if (w > 21) return out + "…"
    out += ch
  }
  return out
}
</script>
<template>
  <section v-if="paths.length">
    <h3>主要流向 <small>{{ paths.length }} 条路径 · 占筛选结果的 {{ formatPercent(graph.sum, total) }} · 点击节点筛选，合并组仅供查看</small></h3>
    <div tabindex="0" class="map" role="region" aria-label="横向查看流向，下方有完整文字列表">
      <svg :viewBox="'0 0 804 ' + (graph.height + 26)" role="group" aria-label="所列路径从设备经应用到主机和出口的流量分布">
        <text v-for="(key, i) in graph.columns" :key :x="6 + i * 201" y="16">{{ ranks[key] }}</text>
        <g transform="translate(0 26)">
          <path v-for="(edge,i) in graph.links" :key="i" :d="edge.curve" fill="none" :stroke-width="edge.width"
            :stroke="'var(--' + edge.from.field + ')'">
            <title>{{ label(edge.from) }} → {{ label(edge.to) }} · {{ formatBytes(edge.total) }}</title>
          </path>
          <g v-for="(n,i) in graph.nodes" :key="i" :role="canFilter(n.name, n.field) ? 'button' : undefined"
            :tabindex="canFilter(n.name, n.field) ? 0 : undefined" :aria-label="'筛选' + ranks[n.field] + ' ' + label(n)"
            @click="choose(n.field, n.name)" @keydown.enter.prevent="choose(n.field, n.name)" @keydown.space.prevent="choose(n.field, n.name)">
            <rect :x="n.x" :y="n.y + n.size / 2 - 11" width="190" height="22" fill="transparent" />
            <rect :x="n.x" :y="n.y" width="5" :height="n.size" rx="2" :fill="'var(--' + n.field + ')'" />
            <text :x="n.x + 11" :y="n.y + n.size / 2 + 4">{{ short(label(n)) }}<title>{{ label(n) }} · {{ formatBytes(n.total) }}</title></text>
          </g>
        </g>
      </svg>
    </div>
    <details>
      <summary>查看路径、规则和订阅</summary>
      <div class="path" v-for="(p,i) in paths" :key="i">
        <span>{{ deviceName(p.device) }} → {{ p.process }} → {{ p.host }} → {{ p.outbound }}
          <small>{{ p.rule }} · {{ p.provider === "Unknown" ? "未记录订阅" : p.provider }}</small></span>
        <strong>{{ formatBytes(bytes(p)) }}</strong>
      </div>
    </details>
  </section>
</template>
<style scoped>
section { border-block: 1px solid var(--line); padding: 18px 0 8px; }
small { color: var(--muted); font-weight: 400; font-size: 12px; }
h3 small { margin-left: 8px; }
.map { overflow-x: auto; margin: 10px 0 3px; }
svg { display: block; width: 100%; min-width: 705px; --device: var(--total); --process: var(--download); --host: var(--upload); --outbound: var(--total); }
text { fill: var(--muted); font-size: 13px; font-weight: 550; }
g text { fill: var(--text); stroke: var(--surface); stroke-width: 4px; paint-order: stroke; stroke-linejoin: round; }
g[role=button] { cursor: pointer; }
g[role=button]:is(:hover,:focus-visible) text { fill: var(--accent); text-decoration: underline; }
path { stroke-opacity: .21; }
path:hover { stroke-opacity: .52; }
summary { color: var(--accent); font-weight: 530; cursor: pointer; line-height: var(--target); }
.path { display: flex; align-items: center; justify-content: space-between; gap: 10px; padding: 10px 0; border-top: 1px solid var(--line); }
.path small { display: block; }
strong { white-space: nowrap; }
</style>
