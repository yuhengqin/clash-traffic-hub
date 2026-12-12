<script setup lang="ts">
import { computed, nextTick, ref } from "vue"
import { NButton } from "naive-ui"
import { IconCalendarEvent, IconChevronDown, IconDevices, IconRestore, IconX } from "@tabler/icons-vue"
import {
  clearFilters, deviceMissing, inputRange, isMultiDeviceMode, restoreOriginalRange, setDevice, setFocus,
  setMode, setRange, state, summaryMaxDays,
} from "../core/store.ts"
import type { Preset } from "../core/models.ts"
import { deviceName, presetLabel, primaryName, rangeLabel, scopeDates } from "../core/labels.ts"
import { formatInputDateTime } from "../core/utils.ts"
import { changeWithUndo } from "../core/navigation.ts"
import { vSelection } from "../core/selection.ts"
import Modal from "./Modal.vue"

const { filters, runtime, analysis, data } = state
const sources = computed(() => {
  const ids = isMultiDeviceMode() ? ["all", ...data.devices.map(d => d.deviceId)] : [runtime.localDeviceId]
  return ids.map(id => ({ value: id, label: deviceName(id) }))
})
const quick = computed<Preset[]>(() => runtime.cycles ? ["current", "previous", "today", "7d", "30d"] : ["1h", "today", "yesterday", "7d", "30d"])
const presets = computed<Preset[]>(() => [...(runtime.cycles ? ["current", "previous"] as const : []), "1h", "today", "yesterday", "3d", "7d", "15d", "30d"])
const custom = computed(() => filters.range === "custom" || !quick.value.includes(filters.range))
const menu = ref(false)
const modal = ref<InstanceType<typeof Modal>>()
const menuButton = ref<HTMLButtonElement>()
const start = ref(""), end = ref(""), error = ref("")
function openMenu() {
  start.value = formatInputDateTime(filters.start)
  end.value = formatInputDateTime(filters.endExclusive - 1)
  error.value = ""
  menu.value = true
}
function select(value: Preset) {
  modal.value?.dismiss()
  setRange(value)
}
async function clearScope(action: () => void, message: string) {
  const keyboard = document.activeElement?.matches(":focus-visible")
  changeWithUndo(action, message)
  await nextTick()
  if (keyboard) (document.getElementById("undoBtn") ?? menuButton.value)?.focus({ preventScroll: true })
}
function submit() {
  try {
    setRange("custom", inputRange(start.value, end.value))
    modal.value?.dismiss()
  } catch (err) {
    error.value = err instanceof RangeError ? err.message : "请检查开始和结束时间"
  }
}
</script>
<template>
  <div class="controls row">
    <div class="source-wrap row" v-if="sources.length > 1">
      <IconDevices aria-hidden="true" />
      <select id="dataSource" class="source" :value="filters.device" aria-label="数据来源" :title="deviceName(filters.device)"
        @change="setDevice(($event.target as HTMLSelectElement).value)">
        <option v-if="deviceMissing" :value="filters.device" disabled>{{ deviceName(filters.device) }}（暂不可用）</option>
        <option v-for="source in sources" :key="source.value" :value="source.value">{{ source.label }}</option>
      </select>
      <IconChevronDown aria-hidden="true" />
    </div>
    <span v-else class="source-name row"><IconDevices aria-hidden="true" />{{ deviceName(filters.device) }}</span>
    <div class="ranges row" role="group" aria-label="时间范围" v-selection="filters.range">
      <button v-for="preset in quick" :key="preset" :data-range="preset" :aria-pressed="filters.range === preset"
        class="plain preset" @click="select(preset)">{{ presetLabel(preset) }}</button>
      <button id="rangeMenuBtn" ref="menuButton" class="plain" :aria-pressed="custom" :title="rangeLabel" aria-haspopup="dialog"
        :aria-label="'选择时间范围，当前' + rangeLabel" :aria-expanded="menu" @click="openMenu">
        <IconCalendarEvent /><span class="desktop">{{ custom && filters.range !== "custom" ? rangeLabel : "自定义" }}</span>
        <span class="mobile">{{ filters.range === "custom" ? "自定义" : rangeLabel }}</span><IconChevronDown />
      </button>
    </div>
    <div class="segmented" role="group" aria-label="展示模式" :class="{ summary: filters.mode === 'summary' }">
      <button class="plain" data-mode="detail" title="查看应用和连接明细" :aria-pressed="filters.mode === 'detail'" @click="setMode('detail')">细节</button>
      <button class="plain" data-mode="summary" title="查看各维度汇总，不含连接明细" :aria-pressed="filters.mode === 'summary'" @click="changeWithUndo(() => setMode('summary'))">汇总</button>
    </div>
  </div>
  <div v-if="filters.range !== 'today' || analysis.focus || (filters.device !== 'all' && isMultiDeviceMode())" class="scope row arrive">
    <span v-if="scopeDates">{{ scopeDates }}</span>
    <button v-if="runtime.originalRangeSnapshot" id="restoreRangeBtn" class="link" @click="clearScope(restoreOriginalRange, '已恢复原时间范围。')"><IconRestore />恢复原范围</button>
    <button v-if="filters.device !== 'all' && isMultiDeviceMode()" id="allDevicesBtn" class="link" @click="deviceMissing ? setDevice('all') : clearScope(() => setDevice('all'), '已显示全部设备。')">切回全部设备</button>
    <button v-if="analysis.focus" class="focus-tag plain" id="clearFocusBtn" :aria-label="'清除聚焦 ' + primaryName(analysis.focus)" @click="clearScope(() => setFocus(null), '已清除聚焦，恢复当前排行。')">
      <span>聚焦 {{ primaryName(analysis.focus) }}</span><IconX />
    </button>
    <button class="link" id="clearFiltersBtn" @click="clearScope(clearFilters, '已重置设备、时间和列表筛选。')">重置筛选</button>
  </div>
  <Modal v-if="menu" ref="modal" title="时间范围" @close="menu = false" v-slot="{ close }">
    <div class="preset-grid">
      <button v-for="preset in presets" :key="preset" :aria-pressed="filters.range === preset"
        class="plain" @click="select(preset)">{{ presetLabel(preset) }}</button>
      <button v-if="filters.mode === 'summary'" :aria-pressed="filters.range === 'summaryMax'"
        class="plain" @click="select('summaryMax')">汇总最长 {{ summaryMaxDays() }} 天</button>
    </div>
    <form id="rangeForm" class="form" @submit.prevent="submit" @input="error = ''">
      <label>开始时间<input v-model="start" id="start" type="datetime-local" required /></label>
      <label>结束时间（包含该分钟）<input v-model="end" id="end" type="datetime-local" required :aria-invalid="!!error" :aria-describedby="error ? 'rangeError' : undefined" /></label>
      <p v-if="error" id="rangeError" role="alert">{{ error }}</p>
      <div class="form-actions">
        <NButton @click="close">取消</NButton>
        <NButton type="primary" attr-type="submit">应用自定义范围</NButton>
      </div>
    </form>
  </Modal>
</template>
