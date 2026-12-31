<script setup lang="ts">
import { computed, ref, watch, nextTick } from "vue";
import Icon from "../components/Icon.vue";
import Modal from "../components/Modal.vue";
import LocalEntryDocument from "../components/LocalEntryDocument.vue";
import { useLocalEditor } from "../useLocalEditor";
import { readDraft, writeDraft } from "../workflow";

const {
  library, entry, scope, draft, dirty, stale, tab, prompt, changes, busy, error, restored,
  draftError, pendingIds, status, selected, switchLibrary, canLeave, edit, load, reload, acceptBase, save,
} = useLocalEditor();
defineExpose({ canLeave });

const categories = { all: "全部", streamer: "主播", common: "通用", style: "翻译风格" };
const query = ref("");
const category = ref("all");
const visible = computed(() => {
  const filter = query.value.trim().toLowerCase();
  return (library.value?.entries || []).filter(row =>
    (category.value === "all" || row.category === category.value) &&
    (!filter || [row.name, row.intro].some(text => text?.toLowerCase().includes(filter))));
});
const list = ref<HTMLElement>();
const choices = computed(() => {
  const current = status.value;
  if (!current) return [];
  // Before the first activation the working library has no saved slot yet.
  return current.hasLiveDb && !current.active
    ? [{ name: "", label: current.activeLabel || "本机知识库" }, ...current.slots]
    : current.slots;
});
const selectedChoice = computed(() => choices.value.find(slot => slot.name === selected.value));
const currentName = computed(() => selectedChoice.value?.label || library.value?.label || "选择知识库");
function changeLibrary(event: Event) {
  const select = event.target as HTMLSelectElement;
  const target = select.value;
  select.value = selected.value;
  void switchLibrary(target);
}
watch(scope, () => {
  query.value = "";
  category.value = "all";
  if (list.value) list.value.scrollTop = 0;
});
watch(() => entry.value?.id, async () => {
  await nextTick();
  list.value?.querySelector("[aria-current=true]")?.scrollIntoView({ block: "nearest" });
});

const widthKey = "finesub-local-editor-width";
const workspace = ref<HTMLElement>();
const width = ref(readDraft<{ width: number }>(widthKey)?.width || 276);
const minWidth = 232;
const maxWidth = 460;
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
  writeDraft(widthKey, { width: width.value });
}
function viewChanges() {
  prompt.value = "";
  tab.value = "diff";
}
</script>

<template>
  <Teleport to="#editor-library-picker">
    <select class="library-picker" aria-label="切换编辑的知识库"
      :title="currentName + '（仅切换编辑对象）'"
      :value="selected" :disabled="!!busy || !choices.some(slot => slot.name !== selected)"
      @change="changeLibrary">
      <option v-if="!selectedChoice" :value="selected" disabled>{{ currentName }}</option>
      <option v-for="slot in choices" :key="slot.name" :value="slot.name">{{ slot.label }}</option>
    </select>
  </Teleport>
  <div ref="workspace" class="local-editor" :style="{ '--list-width': width + 'px' }">
    <aside class="panel index-panel" aria-label="知识条目">
      <div class="filters">
        <div class="search-field">
          <Icon name="search" :size="17" />
          <input v-model="query" type="search" placeholder="搜索名称或简介" aria-label="搜索词条" />
        </div>
        <div class="queue-tabs" role="group" aria-label="分类筛选">
          <button v-for="(label, key) in categories" :key="key" :aria-pressed="category === key"
            @click="category = key">{{ label }}</button>
        </div>
      </div>
      <div ref="list" class="entries">
        <button v-for="row in visible" :key="row.id" :title="row.intro || row.name"
          :aria-current="entry?.id === row.id" :disabled="!!busy"
          @click="entry?.id !== row.id && load(row.id)">
          <span>{{ row.name }}</span>
          <i v-if="entry?.id === row.id ? dirty : pendingIds.has(row.id)" title="有草稿" aria-hidden="true"></i>
        </button>
        <p v-if="!visible.length && !busy && library" class="empty-small">
          {{ library.entries.length ? '没有匹配的词条' : '暂无词条' }}
        </p>
      </div>
      <footer class="index-footer">
        <span>{{ busy === 'switching' ? '正在切换…' : busy === 'loading' ? '正在读取…' : '共 ' + visible.length + ' 条' }}</span>
        <button class="icon-button" aria-label="刷新词条列表" title="刷新词条列表" :disabled="!!busy"
          @click="load()"><Icon name="refresh" :size="16" /></button>
      </footer>
    </aside>
    <div class="divider" role="separator" aria-label="调整列表宽度" aria-orientation="vertical"
      :aria-valuemin="minWidth" :aria-valuemax="maxWidth" :aria-valuenow="width" tabindex="0"
      @pointerdown.prevent="($event.currentTarget as HTMLElement).setPointerCapture($event.pointerId)"
      @pointermove="drag" @lostpointercapture="writeDraft(widthKey, { width })"
      @keydown.left.prevent="keyboardResize(-16)" @keydown.right.prevent="keyboardResize(16)"></div>
    <section class="panel editor-panel" aria-label="编辑知识库">
      <template v-if="entry && library">
        <header class="panel-heading">
          <h1 :title="entry.name">{{ entry.name }}</h1>
          <span class="save-state" role="status" :class="{ dirty }">
            {{ busy === 'saving' ? '保存中…' : stale ? '存在冲突' : restored ? '已恢复草稿' :
              dirty ? '未保存' : library.readOnlyReason ? '只读' : '已保存' }}
          </span>
          <button class="button primary small" :disabled="!dirty || !!busy || !!library.readOnlyReason"
            aria-keyshortcuts="Control+S Meta+S" title="保存到本机 (Ctrl+S)" @click="save()">保存</button>
        </header>
        <p v-if="library.readOnlyReason" class="callout">{{ library.readOnlyReason }}</p>
        <p v-if="draftError" class="form-error" role="alert">{{ draftError }}</p>
        <p v-if="error" class="form-error" role="alert">{{ error }}</p>
        <div v-if="stale" class="conflict">
          <span>其他程序已修改此词条</span>
          <button v-if="tab !== 'diff'" class="text-button" @click="viewChanges">查看差异</button>
          <button v-else class="text-button" @click="acceptBase">已核对，继续编辑</button>
          <button class="text-button" @click="reload">重新加载</button>
        </div>
        <LocalEntryDocument
          :key="scope + ':' + entry.id" v-model:tab="tab" :position-key="scope + ':position:' + entry.id"
          :content="draft" :original="entry.content" :busy="!!busy" :readonly="!!library.readOnlyReason"
          @edit="edit" @save="save()" @reload="reload" @help="prompt = 'help'"
        />
      </template>
      <div v-else class="empty-state">
        <template v-if="busy"><span class="spinner"></span>正在读取知识库…</template>
        <template v-else-if="error">
          <p class="form-error" role="alert">{{ error }}</p>
          <button class="button" @click="load()">重试</button>
        </template>
        <template v-else><Icon name="book" :size="32" />{{ library ? '当前知识库暂无词条' : '请选择要编辑的知识库' }}</template>
      </div>
    </section>
    <Modal v-if="prompt === 'confirm'" title="确认保存修改？" @close="prompt = ''">
      <p v-for="change in changes" :key="change">{{ change }}</p>
      <div class="modal-actions">
        <button class="button" @click="prompt = ''">取消</button>
        <button class="button primary" @click="save(true)">确认保存</button>
      </div>
    </Modal>
    <Modal v-if="prompt === 'conflict'" title="词条已在其他地方修改" @close="prompt = ''">
      <p>本次修改尚未写入知识库，可以先对比最新内容和草稿。</p>
      <div class="modal-actions">
        <button class="button" @click="prompt = ''">保留草稿</button>
        <button class="button" @click="reload">重新加载</button>
        <button class="button primary" @click="viewChanges">查看差异</button>
      </div>
    </Modal>
    <Modal v-if="prompt === 'discard'" title="放弃草稿并重新加载？" @close="prompt = ''">
      <p>将从本机重新读取「{{ entry?.name }}」，当前草稿会被清除。</p>
      <div class="modal-actions">
        <button class="button" @click="prompt = ''">取消</button>
        <button class="button primary" @click="load(entry?.id, true)">放弃并重新加载</button>
      </div>
    </Modal>
    <Modal v-if="prompt === 'help'" title="编辑格式" @close="prompt = ''">
      <p>保留原有章节结构。修改一级标题会更改词条名称，移除整章会一并移除该章内容。</p>
      <p>术语行按原有顺序填写。</p>
      <code>原名 | 中文定名 | 别名 | 描述</code>
    </Modal>
  </div>
</template>

<style scoped>
.library-picker { width: clamp(150px, 16vw, 240px); }
.local-editor {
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
.search-field { min-width: 0; }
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
.entries button span, .panel-heading h1 {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.entries i { margin-left: auto; flex: none; width: 6px; height: 6px; background: var(--brand-500); border-radius: 50%; }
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
.panel-heading h1 { flex: 1; font-size: var(--text-lg); }
.save-state { color: var(--ink-3); font-size: var(--text-xs); }
.save-state.dirty { color: var(--amber-600); }
.editor-panel > :is(.form-error, .callout) { margin: 8px 16px; max-height: 20%; overflow: auto; overflow-wrap: anywhere; }
.editor-panel > .callout { border: 0; border-radius: var(--r-md); }
.conflict { background: var(--amber-50); color: var(--amber-600); display: flex; align-items: center; flex-wrap: wrap; gap: 6px; padding: 6px 12px; font-size: var(--text-sm); }
.conflict span { margin-right: auto; }
.empty-state { flex: 1; min-height: 0; }
@media (max-width: 980px) {
  .panel-heading { padding: 10px 14px; }
}
</style>
