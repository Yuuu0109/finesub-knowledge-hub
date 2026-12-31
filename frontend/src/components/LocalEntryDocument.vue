<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { diffLines, findMatches, findSections, previewText } from "../localEditorText";
import { readDraft, writeDraft } from "../workflow";
import ActionMenu from "./ActionMenu.vue";
import Diff from "./Diff.vue";
import Icon from "./Icon.vue";
import Markdown from "./Markdown.vue";

const props = defineProps<{
  content: string;
  original: string;
  positionKey: string;
  busy: boolean;
  readonly: boolean;
}>();
const emit = defineEmits<{ edit: [text: string]; save: []; reload: []; help: [] }>();
const tab = defineModel<"edit" | "preview" | "diff">("tab", { required: true });
const tabs = { edit: "编辑", preview: "预览", diff: "对比" };
const body = ref<HTMLTextAreaElement>();
const finding = ref(false);
const query = ref("");
const search = ref<HTMLInputElement>();
const matchIndex = ref(0);
const matches = computed(() => findMatches(props.content, query.value));
const changes = computed(() => diffLines(props.original, props.content));
const sections = computed(() => findSections(props.content));
const count = computed(() => Array.from(props.content.trim()).length.toLocaleString());
let scrollTop = 0;
let scrollTimer: ReturnType<typeof setTimeout> | undefined;

function remember() {
  clearTimeout(scrollTimer);
  writeDraft(props.positionKey, { scrollTop });
}
function scrolled() {
  if (tab.value !== "edit") return;
  scrollTop = body.value!.scrollTop;
  clearTimeout(scrollTimer);
  scrollTimer = setTimeout(remember, 250);
}
watch(tab, value => {
  if (value !== "edit") finding.value = false;
  else nextTick(() => { if (body.value) body.value.scrollTop = scrollTop; });
});

// Measure the wrapped prefix at the editor's actual width. Counting newlines
// alone would miss the target in long paragraphs, especially in narrow windows.
async function locate(start: number, length = 0) {
  tab.value = "edit";
  await nextTick();
  const textarea = body.value;
  if (!textarea) return;
  const measure = textarea.cloneNode(false) as HTMLTextAreaElement;
  measure.removeAttribute("aria-label");
  measure.style.cssText = `position:fixed;visibility:hidden;height:0;width:${textarea.clientWidth}px;overflow:hidden`;
  measure.value = textarea.value.slice(0, start) + "|";
  textarea.after(measure);
  const offset = measure.scrollHeight;
  measure.remove();
  textarea.focus({ preventScroll: true });
  textarea.setSelectionRange(start, start + length);
  textarea.scrollTop = offset - textarea.clientHeight / 2;
}
function jump(event: Event) {
  const select = event.target as HTMLSelectElement;
  if (!select.value) return;
  void locate(Number(select.value));
  select.value = "";
}
async function find() {
  const textarea = body.value!;
  const selection = textarea.value.slice(textarea.selectionStart, textarea.selectionEnd);
  if (selection && !selection.includes("\n")) query.value = selection;
  tab.value = "edit";
  finding.value = true;
  await nextTick();
  search.value?.focus();
  search.value?.select();
}
function step(delta: number) {
  const total = matches.value.length;
  if (!total) return;
  matchIndex.value = (matchIndex.value + delta + total) % total;
  void locate(matches.value[matchIndex.value], query.value.length);
}
watch([query, () => props.content], () => { matchIndex.value = 0; });
function closeFind() {
  finding.value = false;
  body.value?.focus();
}
function shortcuts(event: KeyboardEvent) {
  if (event.isComposing || document.querySelector("dialog[open]")) return;
  const key = event.key.toLowerCase();
  if (event.ctrlKey || event.metaKey) {
    if (key === "s") emit("save");
    else if (key === "f") void find();
    else return;
  } else if (key === "escape" && finding.value) closeFind();
  else if (key === "f3" && finding.value) step(event.shiftKey ? -1 : 1);
  else if (key === "enter" && finding.value && event.target === body.value &&
    matches.value.length && body.value?.selectionStart === matches.value[matchIndex.value] &&
    body.value.selectionEnd === body.value.selectionStart + query.value.length) step(event.shiftKey ? -1 : 1);
  else return;
  event.preventDefault();
}
onMounted(() => {
  scrollTop = readDraft<{ scrollTop: number }>(props.positionKey)?.scrollTop || 0;
  body.value!.scrollTop = scrollTop;
  window.addEventListener("keydown", shortcuts);
  window.addEventListener("pagehide", remember);
});
onBeforeUnmount(() => {
  remember();
  window.removeEventListener("keydown", shortcuts);
  window.removeEventListener("pagehide", remember);
});
</script>

<template>
  <div class="document-toolbar">
    <div class="tabs" role="group" aria-label="正文视图">
      <button v-for="(label, key) in tabs" :key="key"
        :class="{ active: key === tab }" :aria-pressed="key === tab" @click="tab = key">{{ label }}</button>
    </div>
    <div class="tools">
      <select aria-label="跳转章节" title="跳转章节" :disabled="!sections.length" @change="jump">
        <option value="">章节</option>
        <option v-for="section in sections" :key="section.offset" :value="section.offset">
          {{ section.title }}
        </option>
      </select>
      <button class="icon-button" title="查找正文 (Ctrl+F)" aria-label="打开正文查找"
        aria-keyshortcuts="Control+F Meta+F" :aria-pressed="finding" @click="finding ? closeFind() : find()">
        <Icon name="search" :size="17" />
      </button>
      <ActionMenu label="更多操作">
        <button :disabled="busy" @click="emit('reload')">重新加载</button>
        <button @click="emit('help')">格式说明</button>
      </ActionMenu>
    </div>
  </div>
  <form v-if="finding" class="finder" @submit.prevent="step(0)">
    <div class="search-field">
      <input ref="search" v-model="query" aria-label="查找正文" placeholder="查找正文"
        @keydown.shift.enter.prevent="step(-1)" />
      <span v-if="query" role="status">{{ matches.length ? matchIndex + 1 + ' / ' + matches.length : '无结果' }}</span>
    </div>
    <button type="button" class="icon-button" aria-label="上一处" :disabled="!matches.length" @click="step(-1)">
      <Icon name="back" :size="16" />
    </button>
    <button type="button" class="icon-button" aria-label="下一处" :disabled="!matches.length" @click="step(1)">
      <Icon name="chevron" :size="16" />
    </button>
    <button type="button" class="icon-button" aria-label="关闭查找" @click="closeFind">
      <Icon name="close" :size="16" />
    </button>
  </form>
  <textarea v-show="tab === 'edit'" ref="body" class="editor-body" aria-label="词条正文"
    :value="content" :readonly="readonly || busy" spellcheck="false" autocapitalize="off"
    @input="emit('edit', ($event.target as HTMLTextAreaElement).value)" @scroll="scrolled"></textarea>
  <div v-if="tab === 'preview'" class="preview">
    <Markdown :text="previewText(content)" />
  </div>
  <div v-else-if="tab === 'diff'" class="comparison">
    <template v-if="changes.length">
      <div class="legend"><span class="red-text">− 本机原文</span><span class="green-text">+ 当前草稿</span></div>
      <Diff :lines="changes" />
    </template>
    <p v-else class="empty-small">正文没有改动</p>
  </div>
  <footer class="document-footer"><span>{{ count }} 字</span></footer>
</template>

<style scoped>
.document-toolbar, .finder, .legend {
  display: flex;
  align-items: center;
  gap: 8px;
  padding-inline: 20px;
  background: var(--surface-2);
  border-bottom: 1px solid var(--line-1);
}
.tabs button { padding-block: 12px; font-size: var(--text-sm); }
.tools { display: flex; align-items: center; gap: 4px; }
.tools select {
  width: 84px;
  height: var(--control-compact-h);
  padding-right: 26px;
  font-size: var(--text-sm);
  background-color: var(--surface-1);
}
.tools select::picker(select) { min-width: 200px; }
.tools button[aria-pressed=true] { color: var(--brand-700); background: var(--brand-50); }
.finder { padding-block: 8px; gap: 4px; }
.finder .search-field { min-width: 0; }
.finder span { white-space: nowrap; font-size: var(--text-xs); }
.editor-body, .preview, .comparison { flex: 1; min-height: 0; overflow: auto; }
.editor-body {
  resize: none;
  font-family: var(--font-mono);
  font-size: var(--text-base);
  line-height: 1.9;
  border: 0;
  border-radius: 0;
  padding: 20px 24px;
  tab-size: 4;
  color: var(--ink-1);
}
.editor-body:focus { box-shadow: none; }
.editor-body:focus-visible { outline: 1px solid var(--line-2); outline-offset: -1px; }
.preview :deep(.markdown), .preview :deep(blockquote) { border-left: 0; }
.comparison { display: flex; flex-direction: column; }
.legend { padding-block: 8px; gap: 16px; font-size: var(--text-xs); }
.document-footer {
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
  .document-toolbar, .finder { padding-inline: 12px; }
  .document-toolbar .tabs { gap: 14px; }
  .tools { gap: 0; }
  .editor-body { padding: 16px; }
}
</style>
