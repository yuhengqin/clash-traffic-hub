<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from "vue"
import { IconX } from "@tabler/icons-vue"

const props = defineProps<{ title: string; locked?: boolean; wide?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const dialog = ref<HTMLDialogElement>()
const visible = ref(true)
onMounted(() => dialog.value!.showModal())
onBeforeUnmount(() => dialog.value?.close())

// 保持在原生顶层直到退出过渡结束，期间阻止重复提交和点击穿透。
function dismiss() { visible.value = false }
function cancel() { if (!props.locked) dismiss() }
defineExpose({ dismiss })
</script>
<template>
  <Transition name="modal" appear @after-leave="emit('close')">
    <dialog ref="dialog" v-show="visible" :aria-label="title" :class="{ wide }"
      :inert="!visible" @cancel.prevent="cancel">
      <div class="modal-header row">
        <h2>{{ title }}</h2>
        <button class="plain" :disabled="locked" type="button" aria-label="关闭" @click="cancel"><IconX /></button>
      </div>
      <slot :close="cancel" />
    </dialog>
  </Transition>
</template>
