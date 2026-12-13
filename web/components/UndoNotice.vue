<script setup lang="ts">
import { ref, watch } from "vue"
import { IconClock, IconDevices, IconFilterOff, IconFocus, IconX } from "@tabler/icons-vue"
import { undoChange, undoView, type UndoView } from "../core/navigation.ts"

const props = defineProps<{ notice: UndoView }>()
const icons = { range: IconClock, devices: IconDevices, focus: IconFocus, filters: IconFilterOff }
const card = ref<HTMLElement>()
const hovered = ref(false)
const focused = ref(false)
let remaining = 0

// 同一条提示暂停后继续倒计时，下一次操作独立计时。
watch([() => props.notice, hovered, focused], ([notice, hover, focus], [previous], cleanup) => {
  if (notice !== previous) remaining = 7000
  if (hover || focus) return
  const start = performance.now()
  const timer = window.setTimeout(() => { undoView.value = undefined }, remaining)
  cleanup(() => {
    clearTimeout(timer)
    remaining -= performance.now() - start
  })
}, { immediate: true })

function dismiss() {
  const el = card.value
  if (el?.contains(document.activeElement)) {
    const control = props.notice.view.control
    const target = el.closest("dialog")?.querySelector<HTMLElement>("#trendChartWrap") ||
      (control && document.getElementById(control)) || document.getElementById("rangeMenuBtn")
    target?.focus({ preventScroll: true })
  }
  undoView.value = undefined
}
</script>

<template>
  <div ref="card" class="undo-notice row" @keydown.esc.stop.prevent="dismiss"
    @pointerenter="hovered = $event.pointerType !== 'touch'" @pointerleave="hovered = false"
    @focusin="focused = true" @focusout="focused = false">
    <component :is="icons[notice.kind]" aria-hidden="true" />
    <span class="message">
      {{ notice.message }}
      <span v-if="notice.detail" class="detail muted" :title="notice.detail">{{ notice.detail }}</span>
    </span>
    <button id="undoBtn" class="plain" @click="undoChange"><span>撤销</span></button>
    <button class="plain dismiss" aria-label="关闭提示" @click="dismiss"><IconX aria-hidden="true" /></button>
  </div>
</template>

<style scoped>
.undo-notice {
  position: fixed;
  z-index: 3000;
  top: calc(12px + env(safe-area-inset-top));
  left: 50%;
  transform: translateX(-50%);
  width: max-content;
  max-width: min(480px, 100vw - 24px);
  padding: 2px 4px 2px 15px;
  gap: 0;
  background: var(--surface);
  color: var(--text);
  border: 1px solid var(--line);
  border-radius: 12px;
  box-shadow: 0 4px 16px #1018281a, 0 1px 4px #1018280a;
  font-weight: 500;
}
:root[data-theme="dark"] .undo-notice { background: var(--soft); }
.message { margin: 6px 12px 6px 8px; }
.detail { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 400; }
.undo-notice .plain { flex: none; padding: 0; min-width: var(--target); background: transparent; }
#undoBtn span {
  padding: 3px 10px;
  border-radius: 10px;
  background: var(--text);
  color: var(--surface);
  font-size: 12px;
  line-height: 18px;
  font-weight: 500;
}
.dismiss svg { width: 15px; height: 15px; }
@media (hover: hover) {
  #undoBtn:hover { opacity: .82; }
  .dismiss:hover { background: var(--soft); }
}
@media (max-width: 767px), (any-pointer: coarse) {
  .undo-notice { top: calc(6px + env(safe-area-inset-top)); padding-right: 1px; }
  #undoBtn span { padding: 5px 11px; font-size: 13px; }
}
@media (max-width: 480px) {
  .undo-notice { width: calc(100vw - 2 * var(--gutter)); max-width: none; }
  .message { flex: 1; }
}
@media (max-width: 350px) {
  .undo-notice { width: calc(100vw - 10px); }
}
</style>
