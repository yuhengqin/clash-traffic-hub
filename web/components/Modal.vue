<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from "vue"
import { IconX } from "@tabler/icons-vue"

const props = defineProps<{ title: string; locked?: boolean; wide?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const dialog = ref<HTMLDialogElement>()
onMounted(() => dialog.value!.showModal())
onBeforeUnmount(() => dialog.value!.close())
function close() {
  if (!props.locked) emit("close")
}
</script>
<template>
  <dialog ref="dialog" :aria-label="title" :class="{ wide }" @cancel.prevent="close">
    <div class="modal-header row">
      <h2>{{ title }}</h2>
      <button v-if="!locked" class="plain" type="button" aria-label="关闭" @click="close"><IconX /></button>
    </div>
    <slot />
  </dialog>
</template>
