<script setup lang="ts">
import { ref } from "vue";
import Icon from "./Icon.vue";
import { notifyDesktopLocalChanged, pickNonokaDir, type NonokaStatusView } from "../desktopLocal";

defineProps<{ busy: boolean }>();
const status = defineModel<NonokaStatusView | null>({ required: true });
const emit = defineEmits<{ error: [message: string] }>();
const picking = ref(false);

async function choose() {
  picking.value = true;
  emit("error", "");
  try {
    const selected = await pickNonokaDir();
    if (!selected) return;
    status.value = selected;
    notifyDesktopLocalChanged();
  } catch (e) {
    emit("error", e instanceof Error ? e.message : String(e));
  } finally {
    picking.value = false;
  }
}
</script>

<template>
  <button
    v-if="status && !status.hasLiveDb"
    type="button"
    class="button small"
    :disabled="busy || picking"
    @click="choose"
  >
    <Icon name="folder" :size="16" />选择文件夹
  </button>
</template>
