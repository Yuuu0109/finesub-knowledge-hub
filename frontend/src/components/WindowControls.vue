<script setup lang="ts">
// 无边框窗口没有系统标题栏，最小化、最大化与关闭由页面自己画。
import { onMounted, onUnmounted, ref } from "vue";
import Icon from "./Icon.vue";

type Controls = {
  minimize(): Promise<void>;
  toggleMaximize(): Promise<void>;
  isMaximized(): Promise<boolean>;
  close(): Promise<void>;
};

const props = defineProps<{ closeDisabled?: boolean }>();
const emit = defineEmits<{ closeBlocked: [] }>();
const controls = ref<Controls | null>(null);
const maximized = ref(false);

async function sync() {
  if (!controls.value) return;
  try {
    maximized.value = await controls.value.isMaximized();
  } catch {
    // 窗口正在关闭时查询会失败，保持上一次状态即可。
  }
}

onMounted(async () => {
  try {
    const { currentWindow } = await import("mygo-runtime");
    controls.value = currentWindow;
    await sync();
    window.addEventListener("resize", sync);
  } catch {
    controls.value = null;
  }
});

onUnmounted(() => window.removeEventListener("resize", sync));

async function minimize() {
  try {
    await controls.value?.minimize();
  } catch {
    // 忽略：窗口已不可用。
  }
}

async function toggle() {
  try {
    await controls.value?.toggleMaximize();
  } catch {
    // 忽略：窗口已不可用。
  }
  await sync();
}

async function close() {
  if (props.closeDisabled) return;
  if (!window.dispatchEvent(new Event("desktop-before-update", { cancelable: true }))) {
    emit("closeBlocked");
    return;
  }
  try {
    await controls.value?.close();
  } catch {
    // 忽略：窗口已不可用。
  }
}
</script>

<template>
  <div v-if="controls" class="window-controls">
    <button type="button" title="最小化" aria-label="最小化" @click="minimize">
      <Icon name="minimize" :size="16" />
    </button>
    <button
      type="button"
      :title="maximized ? '还原' : '最大化'"
      :aria-label="maximized ? '还原' : '最大化'"
      @click="toggle"
    >
      <Icon :name="maximized ? 'restore' : 'maximize'" :size="16" />
    </button>
    <button type="button" class="window-close" :disabled="closeDisabled" title="关闭" aria-label="关闭" @click="close">
      <Icon name="close" :size="16" />
    </button>
  </div>
</template>

