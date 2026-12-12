<script setup lang="ts">
import { computed, ref } from "vue"
import { NButton } from "naive-ui"
import { IconCalendarEvent, IconChevronDown, IconDevices, IconRestore, IconX } from "@tabler/icons-vue"
import {
  clearFilters, inputRange, isMultiDeviceMode, restoreOriginalRange, setDevice, setFocus,
  setMode, setRange, state, summaryMaxDays,
} from "../core/store.ts"
import type { Preset } from "../core/models.ts"
import { deviceName, presetLabel, primaryName, rangeLabel } from "../core/labels.ts"
import { formatInputDateTime } from "../core/utils.ts"
import Modal from "./Modal.vue"

const { filters, runtime, analysis, data } = state
const sources = computed(() => {
  const ids = isMultiDeviceMode() ? ["all", ...data.devices.map(d => d.deviceId)] : [runtime.localDeviceId]
  return ids.map(id => ({ value: id, label: deviceName(id) }))
})
const quick: Preset[] = ["1h", "today", "yesterday", "7d", "30d"]
const presets: Preset[] = ["1h", "today", "yesterday", "3d", "7d", "15d", "30d"]
const custom = computed(() => filters.range === "custom" || !quick.includes(filters.range))
const menu = ref(false)
const start = ref(""), end = ref(""), error = ref("")
function openMenu() {
  start.value = formatInputDateTime(filters.start)
  end.value = formatInputDateTime(filters.endExclusive - 1)
  error.value = ""
  menu.value = true
}
function select(value: Preset) {
  menu.value = false
  setRange(value)
}
function submit() {
  try {
    setRange("custom", inputRange(start.value, end.value))
    menu.value = false
  } catch (err) {
    error.value = err instanceof RangeError ? err.message : "请检查开始和结束时间"
  }
}
</script>
<template>
  <div class="controls row">
    <div class="source-wrap row">
      <IconDevices aria-hidden="true" />
      <select id="dataSource" class="source" :value="filters.device" aria-label="数据来源" :title="deviceName(filters.device)"
        :disabled="sources.length < 2" @change="setDevice(($event.target as HTMLSelectElement).value)">
        <option v-for="source in sources" :key="source.value" :value="source.value">{{ source.label }}</option>
      </select>
      <IconChevronDown aria-hidden="true" />
    </div>
    <div class="ranges row" role="group" aria-label="时间范围">
      <button v-for="preset in quick" :key="preset" :data-range="preset" :aria-pressed="filters.range === preset"
        class="plain preset" @click="select(preset)">{{ presetLabel(preset) }}</button>
      <button id="rangeMenuBtn" class="plain" :aria-pressed="custom" :title="rangeLabel" aria-haspopup="dialog"
        aria-label="选择时间范围" @click="openMenu">
        <IconCalendarEvent /><span class="desktop">{{ custom && filters.range !== "custom" ? rangeLabel : "自定义" }}</span>
        <span class="mobile">{{ filters.range === "custom" ? "自定义" : rangeLabel }}</span><IconChevronDown />
      </button>
    </div>
    <div class="segmented" role="group" aria-label="展示模式">
      <button class="plain" data-mode="detail" :aria-pressed="filters.mode === 'detail'" @click="setMode('detail')">细节</button>
      <button class="plain" data-mode="summary" :aria-pressed="filters.mode === 'summary'" @click="setMode('summary')">汇总</button>
    </div>
  </div>
  <div v-if="filters.range !== 'today' || analysis.focus || (filters.device !== 'all' && isMultiDeviceMode())" class="scope row">
    <span v-if="filters.range === 'custom'">{{ rangeLabel }}</span>
    <button v-if="runtime.originalRangeSnapshot" id="restoreRangeBtn" class="link" @click="restoreOriginalRange"><IconRestore />恢复原范围</button>
    <button v-if="filters.device !== 'all' && isMultiDeviceMode()" class="link" @click="setDevice('all')">切回全部设备</button>
    <button v-if="analysis.focus" class="focus-tag plain" id="clearFocusBtn" aria-label="清除聚焦" @click="setFocus(null)">
      <span>聚焦 {{ primaryName(analysis.focus) }}</span><IconX />
    </button>
    <button class="link" id="clearFiltersBtn" @click="clearFilters">清除筛选</button>
  </div>
  <Modal v-if="menu" title="时间范围" @close="menu = false">
    <div class="preset-grid">
      <button v-for="preset in presets" :key="preset" :aria-pressed="filters.range === preset"
        class="plain" @click="select(preset)">{{ presetLabel(preset) }}</button>
      <button v-if="filters.mode === 'summary'" :aria-pressed="filters.range === 'summaryMax'"
        class="plain" @click="select('summaryMax')">汇总最长 {{ summaryMaxDays() }} 天</button>
    </div>
    <form id="rangeForm" class="form" @submit.prevent="submit">
      <label>开始时间<input v-model="start" id="start" type="datetime-local" required /></label>
      <label>结束时间（包含该分钟）<input v-model="end" id="end" type="datetime-local" required /></label>
      <p v-if="error" role="alert">{{ error }}</p>
      <div class="form-actions">
        <NButton @click="menu = false">取消</NButton>
        <NButton type="primary" attr-type="submit">应用自定义范围</NButton>
      </div>
    </form>
  </Modal>
</template>
