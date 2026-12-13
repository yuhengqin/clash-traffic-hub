<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref } from "vue"
import { NButton, NCheckbox } from "naive-ui"
import type { Preset } from "../core/models.ts"
import { setRange, state, summaryMaxDays } from "../core/store.ts"
import { presetLabel } from "../core/labels.ts"
import { checkDraft, createDraft, localDay, pickDay } from "../core/rangePicker.ts"
import Modal from "./Modal.vue"
import RangeCalendar from "./RangeCalendar.vue"

const props = defineProps<{ anchor: HTMLButtonElement }>()
defineEmits<{ close: [] }>()
const { filters, runtime, settings } = state
const presets = computed<Preset[]>(() => [...(runtime.cycles ? ["current", "previous"] as const : []),
  "1h", "today", "yesterday", "3d", "7d", "15d", "30d"])
const modal = ref<InstanceType<typeof Modal>>()
const position = ref<Record<string, string>>()
function place() {
  const rect = props.anchor.getBoundingClientRect()
  position.value = { "--anchor-x": rect.right + "px", "--anchor-y": rect.bottom + "px" }
}
onMounted(() => {
  place()
  window.addEventListener("resize", place)
})
onUnmounted(() => {
  window.removeEventListener("resize", place)
  props.anchor.focus({ preventScroll: true })
})
function outside(event: MouseEvent) {
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
  if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) {
    modal.value?.dismiss()
  }
}

const opened = Date.now()
const today = computed(() => localDay(Math.max(opened, runtime.lastUpdated)))
const original = { start: filters.start, endExclusive: filters.endExclusive }
const draft = reactive(createDraft(original, today.value))
const cursor = ref(draft.end)
const fields = ["start", "end"] as const
type Field = typeof fields[number]
const result = computed(() => checkDraft(draft, today.value, original))
const editing = ref<Field>()
const error = computed(() => {
  if (draft.pending && result.value.field === "end") return ""
  if (editing.value && !draft[editing.value]) return ""
  return result.value.error
})
const precision = computed(() => {
  const start = result.value.bounds?.start
  if (start && start < runtime.hourStart) return "早期数据按日汇总，过期或无法拆分的部分不计入。"
  if (start && start < runtime.minuteStart) return "部分时段按小时汇总，无法拆分的部分不计入。"
  return ""
})

function inputValue(field: Field) {
  if (!draft[field] || !draft.precise) return draft[field]
  return draft[field] + "T" + draft[`${field}Time`]
}
function edit(field: Field, value: string) {
  const [day, time] = value.split("T")
  draft[field] = day
  if (time) draft[`${field}Time`] = time
  if (field === "end") draft.pending = false
  if (day >= localDay(60000) && day <= today.value) cursor.value = day
}
function select(preset: Preset) {
  setRange(preset)
  modal.value?.dismiss()
}
function submit() {
  const { bounds } = result.value
  if (draft.pending || !bounds) return
  // 未改变图表选区时保留“恢复原范围”。
  if (filters.range !== "custom" || filters.start !== bounds.start || filters.endExclusive !== bounds.endExclusive) {
    setRange("custom", bounds)
  }
  modal.value?.dismiss()
}
</script>

<template>
  <Modal ref="modal" title="时间范围" class="range-picker" :style="position" @click.self="outside" @close="$emit('close')" v-slot="{ close }">
    <div class="shortcuts" role="group" aria-label="快捷范围">
      <button v-for="preset in presets" :key="preset" :aria-pressed="filters.range === preset"
        class="plain" @click="select(preset)">{{ presetLabel(preset) }}</button>
      <button v-if="filters.mode === 'summary'" :aria-pressed="filters.range === 'summaryMax'"
        class="plain longest" @click="select('summaryMax')">汇总最长 {{ summaryMaxDays() }} 天</button>
    </div>
    <form id="rangeForm" novalidate @submit.prevent="submit">
      <div class="inputs" :class="{ precise: draft.precise }">
        <div class="row spread option">
          <h3>自定义范围</h3>
          <NCheckbox v-model:checked="draft.precise">指定具体时间</NCheckbox>
        </div>
        <div v-for="field in fields" :key="field" class="field">
          <div class="row spread">
            <label :for="field">{{ field === "start" ? "开始" : "结束" }}{{ draft.precise ? "时间" : "日期" }}</label>
            <button v-if="field === 'end'" class="link" type="button" aria-label="将结束日期设为今天" @click="edit('end', today)">设为今天</button>
          </div>
          <input :id="field" :type="draft.precise ? 'datetime-local' : 'date'" :value="inputValue(field)" required
            :max="draft.precise ? today + 'T23:59' : today" :aria-invalid="!!error && result.field === field"
            :aria-describedby="error && result.field === field ? 'rangeError' : 'rangeHint'"
            @focus="editing = field" @blur="editing = undefined" @input="edit(field, ($event.target as HTMLInputElement).value)" />
        </div>
        <p id="rangeHint" class="muted">本地时间，{{ draft.precise ? "包含结束分钟" : "含开始日和结束日" }}</p>
        <p v-if="precision" class="caution">{{ precision }}</p>
      </div>
      <RangeCalendar v-model="cursor" :start="draft.start" :end="draft.end" :pending="draft.pending" :today @pick="pickDay(draft, $event)" />
      <div class="range-actions row spread">
        <div class="feedback">
          <p v-if="error" id="rangeError" role="alert">{{ error }}</p>
          <p v-else-if="draft.pending" role="status">请选择结束日期</p>
          <p v-else class="retention muted">
            <span>分钟明细 {{ settings.retentionDays }} 天</span>
            <span>小时汇总 {{ settings.hourlyDays }} 天</span>
            <span>日汇总 {{ settings.dailyDays }} 天</span>
          </p>
        </div>
        <div class="form-actions">
          <NButton @click="close">取消</NButton>
          <NButton type="primary" attr-type="submit" :disabled="draft.pending || !result.bounds">确定</NButton>
        </div>
      </div>
    </form>
  </Modal>
</template>

<style scoped>
.range-picker { width: min(608px, 100vw - 20px); padding: 12px 18px 0; scroll-padding-block: 56px 76px; }
.range-picker :deep(.modal-header) { top: -12px; margin-bottom: 6px; }
.range-picker :deep(.modal-header h2) { font-size: 16px; }
@media (min-width: 768px) {
  .range-picker {
    --top: clamp(10px, var(--anchor-y) + 8px, max(10px, 100dvh - 360px));
    inset: var(--top) auto auto clamp(12px, var(--anchor-x) - 608px, 100vw - 628px); margin: 0;
    max-height: calc(100dvh - var(--top) - 12px);
  }
  .range-picker::backdrop { background: transparent; }
}
.shortcuts { display: flex; flex-wrap: wrap; gap: 4px; padding-bottom: 12px; border-bottom: 1px solid var(--line); }
.shortcuts button { flex: 1 0 auto; font-size: 13px; padding: 0 7px; white-space: nowrap; background: var(--soft); }
.shortcuts button[aria-pressed=true] { color: var(--accent); background: var(--tint); font-weight: 630; }
@media (hover: hover) {
  .shortcuts button:enabled:hover { color: var(--accent); box-shadow: inset 0 0 0 1px var(--accent); }
}
form { display: grid; grid-template-columns: minmax(0, 1fr) 308px; gap: 12px 20px; padding-top: 12px; }
.inputs { display: grid; gap: 10px; align-content: start; border-right: 1px solid var(--line); padding-right: 20px; }
.inputs, .field { min-width: 0; }
.option, .field .row { min-height: var(--target); }
.field .row { color: var(--muted); font-size: 13px; }
.field input[aria-invalid=true] { border-color: var(--danger); outline-color: var(--danger); }
.caution { color: var(--warn); font-size: 13px; }
.range-actions { grid-column: 1/-1; border-top: 1px solid var(--line); padding: 12px 0 14px; background: var(--surface); position: sticky; bottom: 0; }
.form-actions { flex: none; }
.form-actions :deep(.n-button) { min-width: 70px; }
.feedback, .feedback .muted { font-size: 12px; }
.retention { display: flex; flex-wrap: wrap; column-gap: 12px; }
.retention span { white-space: nowrap; }
[role=status] { font-size: 14px; color: var(--accent); font-weight: 550; }
@media (max-width: 767px) {
  .range-picker {
    --top: max(8px, 50dvh - 384px);
    width: min(428px, 100vw - 16px); padding: 8px 12px 0;
    margin-block: var(--top) auto; max-height: calc(100dvh - var(--top) - 8px);
  }
  .range-picker :deep(.modal-header) { top: -8px; }
  .shortcuts { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); padding-bottom: 8px; }
  .shortcuts button { padding: 0 2px; }
  .longest { grid-column: span 2; }
  form { grid-template-columns: minmax(0, 1fr); gap: 6px; padding-top: 4px; }
  .inputs { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 4px 8px; border: 0; padding: 0; }
  .inputs > :not(.field), .precise .field { grid-column: 1/-1; }
  .field .row { gap: 0; }
  .field input:not([type=checkbox]) { padding-inline: 4px; }
  .range-actions { padding: 8px 0; }
  .retention { column-gap: 6px; }
  .form-actions { gap: 6px; }
  .form-actions :deep(.n-button) { min-width: 60px; }
}
</style>
