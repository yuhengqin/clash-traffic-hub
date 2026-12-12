<script setup lang="ts">
import { ref } from "vue"
import { IconCopy } from "@tabler/icons-vue"
import { toast } from "../core/dashboard.ts"
import { copyText, selectCopyTarget } from "../core/utils.ts"

const props = defineProps<{ text: string; label: string; disabled?: boolean }>()
const value = ref<HTMLElement>()
async function copy() {
  const result = await copyText(props.text)
  if (result.ok) toast("已复制")
  else if (value.value) selectCopyTarget(value.value, toast)
}
</script>
<template>
  <span class="copy-field">
    <span ref="value" class="copy-value"><slot>{{ text }}</slot></span>
    <button v-if="!disabled && text" class="plain copy" :aria-label="'复制' + label" :title="'复制' + label" @click.stop="copy">
      <IconCopy />
    </button>
  </span>
</template>
