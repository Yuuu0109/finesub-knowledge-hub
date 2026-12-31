<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from "vue";
import Icon from "./Icon.vue";

defineProps<{ label: string; disabled?: boolean }>();
const root = ref<HTMLElement>();
const trigger = ref<HTMLButtonElement>();
const open = ref(false);

function dismiss(event: Event) {
  if (!root.value?.contains(event.target as Node)) open.value = false;
}
function close() {
  if (!open.value) return;
  open.value = false;
  trigger.value?.focus();
}
onMounted(() => {
  document.addEventListener("pointerdown", dismiss);
  document.addEventListener("focusin", dismiss);
});
onBeforeUnmount(() => {
  document.removeEventListener("pointerdown", dismiss);
  document.removeEventListener("focusin", dismiss);
});
</script>

<template>
  <div ref="root" class="action-menu" @keydown.esc="close">
    <button ref="trigger" type="button" class="icon-button" :title="label" :aria-label="label"
      :disabled="disabled" :aria-expanded="open" @click="open = !open">
      <Icon name="more" :size="19" />
    </button>
    <div v-show="open" class="panel menu-items" @click="close"><slot /></div>
  </div>
</template>

<style scoped>
.action-menu { position: relative; }
.icon-button[aria-expanded=true] { color: var(--brand-700); background: var(--brand-50); }
.menu-items {
  position: absolute;
  right: 0;
  top: calc(100% + 4px);
  z-index: 2;
  padding: 4px;
  min-width: 132px;
  box-shadow: var(--shadow-lg);
}
.menu-items :deep(button) {
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: 8px;
  background: none;
  border: 0;
  border-radius: var(--r-xs);
  width: 100%;
  padding: 8px 12px;
  color: var(--ink-2);
  font-size: var(--text-sm);
  font-weight: 500;
  white-space: nowrap;
}
.menu-items :deep(button:hover:not(:disabled)) { background: var(--surface-2); }
</style>
