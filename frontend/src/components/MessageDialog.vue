<script setup lang="ts">
import { useId } from "vue";
import Icon from "./Icon.vue";
import Modal from "./Modal.vue";

defineProps<{
  title: string;
  message: string;
  icon: InstanceType<typeof Icon>["$props"]["name"];
  confirmLabel?: string;
}>();
const emit = defineEmits<{ close: []; confirm: [] }>();
const descriptionId = useId();
</script>

<template>
  <Teleport to="body">
    <Modal class="message-dialog" :title="title" :aria-describedby="descriptionId" @close="emit('close')">
      <template #icon><Icon :name="icon" /></template>
      <p :id="descriptionId">{{ message }}</p>
      <div class="modal-actions">
        <button type="button" class="button" :class="{ primary: !confirmLabel }" autofocus @click="emit('close')">
          {{ confirmLabel ? "取消" : "知道了" }}
        </button>
        <button v-if="confirmLabel" type="button" class="button primary" @click="emit('confirm')">
          {{ confirmLabel }}
        </button>
      </div>
    </Modal>
  </Teleport>
</template>
