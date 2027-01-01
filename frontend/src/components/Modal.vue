<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, useId } from "vue";
import Icon from "./Icon.vue";
defineProps<{ title: string; wide?: boolean; busy?: boolean }>();
const emit = defineEmits<{ close: [] }>();
const dialog = ref<HTMLDialogElement>();
const titleId = useId();

// 从弹窗内拖到遮罩上松手时，浏览器也可能把 click 派发给 dialog。
let pressedBackdrop = false;
function onPointerDown(event: PointerEvent) {
  pressedBackdrop = event.target === event.currentTarget;
  if (pressedBackdrop && dialog.value?.querySelector("input:focus:is(:read-write, [readonly]), textarea:focus")) {
    event.preventDefault(); // 误点遮罩时保留输入焦点和选区。
    pressedBackdrop = false;
  }
}

onMounted(() => dialog.value?.showModal());
// 卸载前先关闭，让浏览器把焦点还给触发按钮（也可能在下层弹窗中）。
onBeforeUnmount(() => dialog.value?.close());
</script>
<template>
  <dialog
    ref="dialog"
    class="modal"
    :aria-labelledby="titleId"
    :class="{ wide }"
    @cancel.prevent="!busy && emit('close')"
    @pointerdown.capture="onPointerDown"
    @click.self="pressedBackdrop && !busy && emit('close')"
  >
    <div class="modal-header">
      <h2 :id="titleId"><slot name="icon" />{{ title }}</h2>
      <button type="button" class="icon-button" :disabled="busy" aria-label="关闭弹窗" @click="emit('close')">
        <Icon name="close" :size="18" />
      </button>
    </div>
    <div class="modal-body"><slot /></div>
  </dialog>
</template>

