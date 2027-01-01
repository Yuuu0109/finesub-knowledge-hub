<script setup lang="ts">
import { computed, ref, watch } from "vue";
import Icon from "../components/Icon.vue";
import Modal from "../components/Modal.vue";
import LocalEntryDocument from "../components/LocalEntryDocument.vue";
import { useLocalEditor } from "../useLocalEditor";
import KnowledgeWorkspace from "../components/KnowledgeWorkspace.vue";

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
});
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
  <KnowledgeWorkspace :key="scope" class="local-editor" label="编辑知识库" width-key="finesub-local-editor-width"
    v-model:category="category" :categories="categories" :items="visible" :current-id="entry?.id"
    :busy="!!busy" refresh-label="刷新词条列表" @refresh="load()" @select="load($event.id)"
    :count="busy === 'switching' ? '正在切换…' : busy === 'loading' ? '正在读取…' : '共 ' + visible.length + ' 条'">
    <template #search>
      <div class="search-field">
        <Icon name="search" :size="17" />
        <input v-model="query" type="search" placeholder="搜索名称或简介" aria-label="搜索词条" />
      </div>
    </template>
    <template #indicator="{ item }">
      <i v-if="entry?.id === item.id ? dirty : pendingIds.has(item.id)" class="draft-dot" title="有草稿" aria-hidden="true"></i>
    </template>
    <template #empty>
      <p v-if="library" class="empty-small">{{ library.entries.length ? '没有匹配的词条' : '暂无词条' }}</p>
    </template>
    <template v-if="entry && library" #heading>
      <h1 :title="entry.name">{{ entry.name }}</h1>
      <span class="save-state" role="status" :class="{ dirty }">
        {{ busy === 'saving' ? '保存中…' : stale ? '存在冲突' : restored ? '已恢复草稿' :
          dirty ? '未保存' : library.readOnlyReason ? '只读' : '已保存' }}
      </span>
      <button class="button primary small" :disabled="!dirty || !!busy || !!library.readOnlyReason"
        aria-keyshortcuts="Control+S Meta+S" title="保存到本机 (Ctrl+S)" @click="save()">保存</button>
    </template>
    <template v-if="entry && library">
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
  </KnowledgeWorkspace>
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
</template>

<style scoped>
.library-picker { width: clamp(150px, 16vw, 240px); }
.draft-dot { flex: none; width: 6px; height: 6px; background: var(--brand-500); border-radius: 50%; }
.save-state { color: var(--ink-3); font-size: var(--text-xs); }
.save-state.dirty { color: var(--amber-600); }
.editor-panel > :is(.form-error, .callout) { margin: 8px 16px; max-height: 20%; overflow: auto; overflow-wrap: anywhere; }
.editor-panel > .callout { border: 0; border-radius: var(--r-md); }
.conflict { background: var(--amber-50); color: var(--amber-600); display: flex; align-items: center; flex-wrap: wrap; gap: 6px; padding: 6px 12px; font-size: var(--text-sm); }
.conflict span { margin-right: auto; }
</style>
