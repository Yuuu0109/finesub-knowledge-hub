<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, useId } from "vue";
import Icon from "./Icon.vue";
defineProps<{ title: string; wide?: boolean; busy?: boolean }>();
const emit = defineEmits<{ close: [] }>();
const dialog = ref<HTMLDialogElement>();
const titleId = useId();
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
    @click="
      (e) => {
        if (!busy && e.target === dialog) emit('close');
      }
    "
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

