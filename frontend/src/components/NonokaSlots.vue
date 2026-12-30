<script setup lang="ts">
import { date } from "../api";
import {
  notifyDesktopLocalChanged,
  rollbackNonokaSlot,
  switchNonokaSlot,
  type NonokaStatusView,
} from "../desktopLocal";

defineProps<{ busy: boolean }>();
const status = defineModel<NonokaStatusView | null>({ required: true });
const switching = defineModel<string>("switching", { required: true });
const emit = defineEmits<{ error: [message: string]; notice: [message: string] }>();

async function switchTo(slotName?: string) {
  switching.value = slotName || "__rollback__";
  emit("error", "");
  emit("notice", "");
  try {
    const result = slotName ? await switchNonokaSlot(slotName) : await rollbackNonokaSlot();
    status.value = result.status;
    const name = result.status.activeLabel || result.active;
    const saved = result.savedPreviousEdits ? "（原改动已自动保存）" : "";
    emit("notice", (slotName ? "已切换至 " : "已切回 ") + name + saved);
    notifyDesktopLocalChanged();
  } catch (e) {
    emit("error", e instanceof Error ? e.message : String(e));
  } finally {
    switching.value = "";
  }
}
</script>

<template>
  <section class="slot-section">
    <div class="slot-head">
      <h3>已保存的知识库</h3>
      <button v-if="status?.previous" type="button" class="text-button"
        :disabled="busy || !!switching" @click="switchTo()">
        {{ switching === "__rollback__" ? "切换中…" : "切回上一个" }}
      </button>
    </div>
    <div v-if="status?.slots.length" class="slot-list">
      <div v-for="slot in status.slots" :key="slot.name" class="slot-row">
        <div class="slot-info">
          <div class="slot-title">
            <strong>{{ slot.label }}</strong>
            <span v-if="slot.active" class="tag current">使用中</span>
          </div>
          <div class="slot-meta muted small-text">
            <span v-if="slot.releaseName">{{ slot.releaseName }}</span>
            <span v-if="slot.subjects" class="mono-num">{{ slot.subjects }} 词条</span>
            <span v-if="slot.updatedAt">{{ date(slot.updatedAt) }}</span>
          </div>
        </div>
        <button v-if="!slot.active" type="button" class="button small"
          :disabled="busy || !!switching" @click="switchTo(slot.name)">
          {{ switching === slot.name ? "切换中…" : "切换" }}
        </button>
      </div>
    </div>
    <p v-else class="empty-small slot-empty">暂无已保存的知识库</p>
  </section>
</template>

<style scoped>
.slot-section {
  display: grid;
  gap: 10px;
  padding-top: 14px;
  border-top: 1px solid var(--line-1);
}
.slot-head, .slot-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.slot-head h3 {
  font-size: var(--text-sm);
}
.slot-row {
  padding: 10px 0;
  border-top: 1px solid var(--line-1);
}
.slot-row:first-child {
  border-top: 0;
  padding-top: 2px;
}
.slot-info {
  min-width: 0;
  display: grid;
  gap: 4px;
  overflow-wrap: anywhere;
}
.slot-title, .slot-meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.slot-title {
  font-size: var(--text-sm);
}
.slot-meta {
  gap: 10px;
}
.mono-num {
  font-family: var(--font-mono);
}
.slot-empty {
  padding: 8px 0;
}
</style>
