<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { labels } from "../api";
import {
  discardStructuredPush,
  listStructuredPush,
  maxPushEntries,
  type PushList,
  type PushSelection,
} from "../structuredPush";
import Icon from "./Icon.vue";

const selection = defineModel<PushSelection>();
const list = ref<PushList>();
const loading = ref(false);
const error = ref("");
const filter = ref("");
const checked = ref(new Set<string>());
const visible = computed(() => {
  const term = filter.value.trim().toLowerCase();
  return (list.value?.entries || []).filter((entry) =>
    !term || entry.title.toLowerCase().includes(term) || labels[entry.category]?.includes(term));
});

watch(checked, (keys) => {
  selection.value = list.value && keys.size
    ? { id: list.value.id, keys: [...keys] }
    : undefined;
});

let generation = 0;
function discard() {
  generation++;
  if (list.value?.id) void discardStructuredPush(list.value.id).catch(() => {});
  list.value = undefined;
}

function invalidate() {
  discard();
  checked.value = new Set();
  loading.value = false;
  error.value = "本机知识库已切换，请刷新后重新选择。";
}

async function load() {
  if (loading.value) return;
  discard();
  const current = generation;
  checked.value = new Set();
  filter.value = error.value = "";
  loading.value = true;
  try {
    const result = await listStructuredPush();
    if (current === generation) list.value = result;
    else if (result.id) await discardStructuredPush(result.id);
  } catch (e) {
    if (current === generation) error.value = e instanceof Error ? e.message : String(e);
  } finally {
    if (current === generation) loading.value = false;
  }
}
onMounted(() => {
  window.addEventListener("desktop-local-changed", invalidate);
  void load();
});
onBeforeUnmount(() => {
  window.removeEventListener("desktop-local-changed", invalidate);
  discard();
});
</script>

<template>
  <div class="push-picker">
    <div class="picker-header">
      <input v-model="filter" type="search" placeholder="搜索词条或分类" aria-label="搜索可分享词条"
        :disabled="!list?.entries?.length" />
      <span v-if="list">已选 {{ checked.size }} / {{ list.entries?.length || 0 }}</span>
      <button v-if="checked.size" class="text-button" type="button" @click="checked = new Set()">清空选择</button>
      <button type="button" class="icon-button" title="刷新本机词条" aria-label="刷新本机词条"
        :disabled="loading" @click="load"><Icon name="refresh" :size="16" /></button>
    </div>
    <p v-if="loading" role="status">正在读取本机词条…</p>
    <p v-else-if="error" class="form-error" role="alert">{{ error }}</p>
    <template v-else-if="list">
      <div v-if="visible.length" class="picker-list" role="group" aria-label="可分享词条">
        <label v-for="entry in visible" :key="entry.key" class="checkbox-label">
          <input type="checkbox" v-model="checked" :value="entry.key"
            :disabled="checked.size >= maxPushEntries && !checked.has(entry.key)" />
          {{ entry.title }}<small>{{ labels[entry.category] || entry.category }}</small>
        </label>
      </div>
      <p v-else role="status">{{ list.entries?.length ? "没有匹配的词条" : "当前库没有可分享的词条" }}</p>
      <p v-if="checked.size >= maxPushEntries">每次最多选 {{ maxPushEntries }} 条。</p>
      <p v-if="list.skippedSubjects || list.skippedNodes || list.skippedLegacy">
        已跳过 {{ list.skippedSubjects }} 个词条、{{ list.skippedNodes }} 个节点和 {{ list.skippedLegacy }} 项旧版内容。
      </p>
      <p v-if="list.entries?.length">预览会将所选词条中可分享的内容和证据摘要发送到团队。私人内容和数据库留在本机。</p>
    </template>
  </div>
</template>

<style scoped>
.picker-header {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  color: var(--ink-3);
}
.picker-header input { flex: 1; min-width: 160px; }
.picker-list {
  max-height: 260px;
  overflow-y: auto;
  margin-top: 12px;
  border: 1px solid var(--line-1);
  border-radius: var(--r-md);
}
.checkbox-label { padding: 9px 12px; }
.checkbox-label + .checkbox-label { border-top: 1px solid var(--line-1); }
.checkbox-label:has(:checked) { background: var(--brand-50); }
small { margin-left: auto; white-space: nowrap; }
p { margin: 10px 0; }
p:not(.form-error) { color: var(--ink-3); }
</style>
