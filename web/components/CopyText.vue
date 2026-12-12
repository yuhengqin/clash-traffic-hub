<script setup lang="ts">
import { onUnmounted, ref, watch } from "vue"
import { IconCheck, IconCopy } from "@tabler/icons-vue"
import { toast } from "../core/dashboard.ts"
import { copyText, selectCopyTarget } from "../core/utils.ts"

const props = defineProps<{ text: string; label: string; disabled?: boolean }>()
const value = ref<HTMLElement>()
const copied = ref(false), busy = ref(false)
let timer: number
function reset() {
  clearTimeout(timer)
  copied.value = false
}
watch(() => props.text, reset)
onUnmounted(reset)
async function copy() {
  if (busy.value) return
  const text = props.text
  busy.value = true
  const result = await copyText(text)
  busy.value = false
  if (!value.value || props.text !== text) return
  reset()
  if (result.ok) {
    copied.value = true
    timer = window.setTimeout(reset, 1400)
  } else selectCopyTarget(value.value, toast)
}
</script>
<template>
  <span class="copy-field">
    <span ref="value" class="copy-value"><slot>{{ text }}</slot></span>
    <button v-if="!disabled && text" class="plain copy" :class="{ copied }" :aria-busy="busy"
      :aria-label="'复制' + label" :title="copied ? '已复制' : '复制' + label" @click.stop="copy">
      <IconCheck v-if="copied" class="swap" /><IconCopy v-else />
      <span v-if="copied" class="sr-only" role="status">已复制{{ label }}</span>
    </button>
  </span>
</template>
