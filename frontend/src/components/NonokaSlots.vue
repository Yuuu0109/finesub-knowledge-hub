<script setup lang="ts">
import { ref } from "vue";
import { date } from "../api";
import {
  getNonokaStatus,
  notifyDesktopLocalChanged,
  rollbackNonokaSlot,
  switchNonokaSlot,
  type NonokaStatusView,
} from "../desktopLocal";
import Icon from "./Icon.vue";
import NonokaStorage from "./NonokaStorage.vue";

defineProps<{ busy: boolean }>();
const status = defineModel<NonokaStatusView | null>({ required: true });
const switching = defineModel<string>("switching", { required: true });
const emit = defineEmits<{ error: [message: string]; notice: [message: string] }>();
const managing = ref(false);

async function copiesChanged() {
  emit("notice", "");
  emit("error", "");
  try {
    status.value = await getNonokaStatus();
  } catch (e) {
    emit("error", e instanceof Error ? e.message : String(e));
  }
  notifyDesktopLocalChanged();
}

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
      <div class="slot-tools">
        <button v-if="status?.previous" type="button" class="text-button"
          :disabled="busy || !!switching" @click="switchTo()">
          {{ switching === "__rollback__" ? "切换中…" : "切回上一个" }}
        </button>
        <button type="button" class="text-button" :disabled="busy || !!switching" @click="managing = true">
          <Icon name="restore" :size="16" />管理副本
        </button>
      </div>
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
            <span v-if="slot.subjects">{{ slot.subjects }} 词条</span>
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
    <NonokaStorage v-if="managing" @close="managing = false" @changed="copiesChanged" />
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
.slot-head, .slot-tools {
  flex-wrap: wrap;
}
.slot-tools {
  display: flex;
  gap: 8px;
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
.slot-empty {
  padding: 8px 0;
}
</style>
