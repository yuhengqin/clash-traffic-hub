<script setup lang="ts">
import { computed, nextTick, ref } from "vue"
import { IconChevronLeft, IconChevronRight } from "@tabler/icons-vue"
import { localDay, monthWeeks, moveDay, weekIndex } from "../core/rangePicker.ts"

const props = defineProps<{ start: string; end: string; pending: boolean; today: string }>()
const emit = defineEmits<{ pick: [day: string] }>()
const cursor = defineModel<string>({ required: true })
const first = localDay(60000)
const month = computed(() => cursor.value.slice(0, 7))
const weeks = computed(() => monthWeeks(cursor.value))
const grid = ref<HTMLElement>()
const preview = ref("")
const selection = computed(() => {
  if (!props.pending) return [props.start, props.end]
  const day = preview.value || props.start
  return day < props.start ? [day, props.start] : [props.start, day]
})
const disabled = (day: string) => day < first || day > props.today
const selected = (day: string) => !disabled(day) && !!selection.value[0] && day >= selection.value[0] && day <= selection.value[1]

function move(day: string, extend = false) {
  const next = day > props.today ? props.today : day < first ? first : day
  cursor.value = next
  preview.value = extend ? next : ""
}

async function focus(day: string, extend = false) {
  move(day, extend)
  await nextTick()
  grid.value?.querySelector<HTMLButtonElement>('[tabindex="0"]')?.focus()
}

function navigate(event: KeyboardEvent) {
  if (event.altKey || event.metaKey || event.ctrlKey) return
  const day = cursor.value
  const steps: Record<string, number> = {
    ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7, Home: -weekIndex(day), End: 6 - weekIndex(day),
  }
  let next: string
  if (Object.hasOwn(steps, event.key)) next = moveDay(day, steps[event.key])
  else if (event.key === "PageUp" || event.key === "PageDown") {
    next = moveDay(day, 0, (event.key === "PageUp" ? -1 : 1) * (event.shiftKey ? 12 : 1))
  } else return
  event.preventDefault()
  focus(next, true)
}
</script>
<template>
  <div class="calendar">
    <div class="row spread">
      <button type="button" class="plain" aria-label="上个月" :disabled="month === first.slice(0, 7)"
        @click="move(moveDay(cursor, 0, -1))"><IconChevronLeft /></button>
      <h3 id="rangeMonth" aria-live="polite">{{ month.slice(0, 4) }} 年 {{ +month.slice(5) }} 月</h3>
      <button type="button" class="plain" aria-label="下个月" :disabled="month === today.slice(0, 7)"
        @click="move(moveDay(cursor, 0, 1))"><IconChevronRight /></button>
    </div>
    <div ref="grid" role="grid" aria-labelledby="rangeMonth" aria-multiselectable="true" @keydown="navigate" @pointerleave="preview = ''">
      <div role="row" class="weekdays">
        <span v-for="name in '一二三四五六日'" :key="name" role="columnheader" :aria-label="'星期' + name">{{ name }}</span>
      </div>
      <div v-for="week in weeks" :key="week[0]" role="row">
        <div v-for="day in week" :key="day" role="gridcell" :aria-selected="selected(day)"
          :class="{ from: day === selection[0], to: day === selection[1], outside: !day.startsWith(month) }">
          <button type="button" :tabindex="day === cursor ? 0 : -1" :disabled="disabled(day)" :aria-label="day"
            :aria-current="day === today ? 'date' : undefined"
            @pointerenter="preview = $event.pointerType === 'mouse' && !disabled(day) ? day : ''"
            @click="emit('pick', day); focus(day)"><span>{{ +day.slice(8) }}</span></button>
        </div>
      </div>
    </div>
  </div>
</template>
<style scoped>
.calendar { --size: var(--target); text-align: center; }
.plain { min-width: var(--target); }
[role=row] { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); }
.weekdays { color: var(--muted); font-size: 12px; line-height: 30px; }
[role=gridcell] { margin-block: 2px; }
[aria-selected=true] { background: var(--tint); color: var(--accent); }
.from { border-radius: 100px 0 0 100px; }
.to { border-radius: 0 100px 100px 0; }
.from.to { background: transparent; }
[role=gridcell] button {
  display: grid; place-items: center; width: 100%; height: var(--size); padding: 0;
  background: none; border: 0; border-radius: var(--radius); outline-offset: -2px;
}
.outside button { color: var(--muted); }
button:disabled { color: var(--muted); opacity: .45; }
button span {
  display: grid; place-items: center; width: min(100%, var(--size) - 2px); height: calc(var(--size) - 2px);
  border-radius: 50%; border: 1px solid transparent;
}
button[aria-current] span { border-color: var(--accent); font-weight: 650; color: var(--accent); }
@media (hover: hover) {
  button:enabled:hover span { background: var(--soft); border-color: var(--accent); }
}
[aria-selected=true]:is(.from, .to) button span { background: var(--accent); color: var(--surface); font-weight: 650; }
[aria-selected=true]:is(.from, .to) button:focus-visible { outline-offset: 1px; }
</style>
