<script setup lang="ts" generic="T extends { id: string; name: string; intro: string }">
import { onMounted, ref, watch } from "vue";
import { readDraft, writeDraft } from "../workflow";
import Icon from "./Icon.vue";

const props = defineProps<{
  widthKey: string;
  label: string;
  categories: Record<string, string>;
  categoryLabels?: Record<string, string>;
  items: T[];
  currentId?: string;
  busy: boolean;
  count: string;
  refreshLabel: string;
}>();
const category = defineModel<string>("category", { required: true });
const emit = defineEmits<{ select: [item: T]; refresh: [] }>();
const workspace = ref<HTMLElement>();
const list = ref<HTMLElement>();
const width = ref(readDraft<{ width: number }>(props.widthKey)?.width || 276);
const minWidth = 232;
const maxWidth = 460;

function revealCurrent() {
  list.value?.querySelector("[aria-current=true]")?.scrollIntoView({ block: "nearest" });
}
onMounted(revealCurrent);
watch(() => props.currentId, revealCurrent, { flush: "post" });

function resize(value: number) {
  width.value = Math.round(Math.max(minWidth, Math.min(value, maxWidth,
    (workspace.value?.clientWidth || 1000) - 412)));
}
function drag(event: PointerEvent) {
  if (!(event.currentTarget as HTMLElement).hasPointerCapture(event.pointerId)) return;
  resize(event.clientX - workspace.value!.getBoundingClientRect().left - 8);
}
function keyboardResize(delta: number) {
  resize(list.value!.offsetWidth + delta);
  writeDraft(props.widthKey, { width: width.value });
}
</script>

<template>
  <div ref="workspace" class="knowledge-workspace" :style="{ '--list-width': width + 'px' }">
    <aside class="panel index-panel" aria-label="知识条目">
      <div class="filters">
        <slot name="search" />
        <div class="queue-tabs" role="group" aria-label="分类筛选">
          <button v-for="(text, key) in categories" :key="key" :aria-pressed="category === key"
            :aria-label="categoryLabels?.[key]" :title="categoryLabels?.[key]"
            @click="category = key">{{ text }}</button>
        </div>
        <slot name="filters" />
      </div>
      <div ref="list" class="entries">
        <button v-for="item in items" :key="item.id" :title="item.intro || item.name"
          :aria-label="item.name" :aria-current="currentId === item.id" :disabled="busy"
          @click="currentId !== item.id && emit('select', item)">
          <span>{{ item.name }}</span>
          <slot name="indicator" :item="item" />
        </button>
        <slot v-if="!items.length && !busy" name="empty" />
      </div>
      <footer class="index-footer">
        <span>{{ count }}</span>
        <slot name="pagination" />
        <button class="icon-button" :aria-label="refreshLabel" :title="refreshLabel" :disabled="busy"
          @click="emit('refresh')"><Icon name="refresh" :size="16" /></button>
      </footer>
    </aside>
    <div class="divider" role="separator" aria-label="调整列表宽度" aria-orientation="vertical"
      :aria-valuemin="minWidth" :aria-valuemax="maxWidth" :aria-valuenow="width" tabindex="0"
      @pointerdown.prevent="($event.currentTarget as HTMLElement).setPointerCapture($event.pointerId)"
      @pointermove="drag" @lostpointercapture="writeDraft(widthKey, { width })"
      @keydown.left.prevent="keyboardResize(-16)" @keydown.right.prevent="keyboardResize(16)"></div>
    <section class="panel editor-panel" :aria-label="label">
      <header v-if="currentId" class="panel-heading">
        <slot name="heading" />
      </header>
      <slot />
    </section>
  </div>
</template>

<style scoped>
.knowledge-workspace {
  display: grid;
  grid-template-columns: clamp(232px, var(--list-width), 38%) 16px minmax(0, 1fr);
  grid-template-rows: minmax(0, 1fr);
  height: 100%;
}
.index-panel, .editor-panel {
  display: flex;
  flex-direction: column;
  border-radius: var(--r-lg);
}
.filters { padding: 16px 12px 10px; border-bottom: 1px solid var(--line-1); }
.filters :slotted(.search-field) { min-width: 0; }
.queue-tabs { margin: 10px 0 0; gap: 2px; flex-wrap: nowrap; }
.queue-tabs > button {
  flex: 1 0 auto;
  padding: 4px;
  min-height: var(--control-compact-h);
  font-size: var(--text-sm);
}
.entries { flex: 1; overflow-y: auto; padding: 8px; }
.entries button {
  width: 100%;
  padding: 10px 12px;
  border: 0;
  border-radius: var(--r-sm);
  display: flex;
  align-items: center;
  gap: 8px;
  text-align: left;
  background: transparent;
  color: var(--ink-2);
}
.entries button:hover { background: var(--surface-2); }
.entries button[aria-current=true] {
  background: var(--brand-50);
  color: var(--brand-700);
  font-weight: 600;
}
.entries button > span:first-child, .panel-heading :slotted(h1) {
  flex: 1;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.index-footer {
  border-top: 1px solid var(--line-1);
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 4px 10px 4px 18px;
  font-size: var(--text-xs);
  color: var(--ink-3);
}
.divider { display: grid; place-items: center; cursor: col-resize; touch-action: none; }
.divider::before { content: ""; width: 4px; height: 32px; border-radius: 3px; background: var(--line-2); }
.divider:hover::before, .divider:focus-visible::before { background: var(--brand-500); }
.panel-heading { padding: 12px 20px; gap: 14px; }
.panel-heading :slotted(h1) { font-size: var(--text-lg); }
.editor-panel > :slotted(.empty-state) { flex: 1; min-height: 0; }
.editor-panel :deep(.document-toolbar) {
  gap: 8px;
  padding-inline: 20px;
  background: var(--surface-2);
}
.editor-panel :deep(.tabs button) { padding-block: 12px; font-size: var(--text-sm); }
.editor-panel :deep(.editor-body) {
  font-family: var(--font-mono);
  font-size: var(--text-base);
  line-height: 1.9;
  padding: 20px 24px;
  tab-size: 4;
  color: var(--ink-1);
}
.editor-panel :deep(.preview .markdown), .editor-panel :deep(.preview blockquote) { border-left: 0; }
.editor-panel :deep(.document-footer) {
  border-top: 1px solid var(--line-1);
  padding: 0 20px;
  min-height: 43px;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  font-size: var(--text-xs);
  color: var(--ink-3);
}
@media (max-width: 1060px) {
  .editor-panel :deep(.document-toolbar) { padding-inline: 12px; }
  .editor-panel :deep(.document-toolbar .tabs) { gap: 14px; }
  .editor-panel :deep(.editor-body) { padding: 16px; }
}
@media (max-width: 980px) {
  .panel-heading { padding: 10px 14px; }
}
</style>
