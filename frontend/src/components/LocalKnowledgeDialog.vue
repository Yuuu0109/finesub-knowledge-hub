<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from "vue";
import {
  applyLocalKnowledge,
  discardLocalKnowledge,
  localKnowledgeConflict,
  notifyDesktopLocalChanged,
  previewLocalKnowledge,
  saveLocalMerge,
  type LocalChoices,
  type LocalConflict,
  type LocalKnowledgePreview,
  type NonokaSourceOrigin,
} from "../desktopLocal";
import Modal from "./Modal.vue";

const props = defineProps<{ merge: boolean; current: boolean }>();
const emit = defineEmits<{ close: []; applied: [message: string] }>();
const base = ref<NonokaSourceOrigin>(props.current ? "current" : "file");
const source = ref<NonokaSourceOrigin>("file");
const includeLocal = ref(false);
const preview = ref<LocalKnowledgePreview | null>(null);
const choices = ref<LocalChoices>({});
const selected = ref("");
const comparison = ref<LocalConflict>();
const action = ref<"preview" | "save" | "apply" | "">("");
const error = ref("");
const saved = ref("");
const remaining = computed(() => preview.value?.conflicts.filter((path) => !choices.value[path]) || []);
let disposed = false;

watch(selected, async (path, _, onCleanup) => {
  comparison.value = undefined;
  if (!path || !preview.value) return;
  let stale = false;
  onCleanup(() => { stale = true; });
  error.value = "";
  try {
    const data = await localKnowledgeConflict(preview.value.id, path);
    if (!stale) comparison.value = data;
  } catch (e) {
    if (!stale) error.value = e instanceof Error ? e.message : String(e);
  }
});

function reset() {
  if (preview.value) void discardLocalKnowledge(preview.value.id).catch(() => {});
  preview.value = null;
  choices.value = {};
  selected.value = saved.value = error.value = "";
}
onBeforeUnmount(() => {
  disposed = true;
  reset();
});

function choose(side: "base" | "incoming") {
  choices.value[selected.value] = side;
  saved.value = error.value = "";
}

async function run(kind: "preview" | "save" | "apply") {
  if (action.value) return;
  action.value = kind;
  error.value = "";
  try {
    if (kind === "preview") {
      const plan = await previewLocalKnowledge(props.merge ? base.value : "", source.value, includeLocal.value);
      if (!plan) return;
      if (disposed) return await discardLocalKnowledge(plan.id);
      preview.value = plan;
      selected.value = plan.conflicts[0] || "";
    } else if (preview.value && kind === "save") {
      const path = await saveLocalMerge(preview.value.id, choices.value);
      if (path) saved.value = path;
    } else if (preview.value) {
      const result = await applyLocalKnowledge(preview.value.id, choices.value);
      preview.value = null;
      notifyDesktopLocalChanged();
      emit("applied", "已切换至 " + (result.status.activeLabel || result.active));
      emit("close");
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    action.value = "";
  }
}
</script>

<template>
  <Modal :title="merge ? '合并知识库' : '替换知识库'" :wide="!!selected" :busy="!!action" @close="emit('close')">
    <div v-if="!preview" class="source-fields">
      <label v-if="merge">
        基础知识库
        <select v-model="base" :disabled="!!action" @change="error = ''">
          <option v-if="current" value="current">当前知识库</option>
          <option value="file">知识库文件（ZIP、SQLite）</option>
          <option value="folder">知识库文件夹</option>
        </select>
      </label>
      <label>
        {{ merge ? "要合入的知识库" : "新知识库" }}
        <select v-model="source" :disabled="!!action" @change="error = ''">
          <option value="file">知识库文件（ZIP、SQLite）</option>
          <option value="folder">知识库文件夹</option>
        </select>
      </label>
      <label v-if="merge" class="checkbox-label">
        <input v-model="includeLocal" type="checkbox" :disabled="!!action" @change="error = ''" />
        包含仅自己可见的内容
      </label>
    </div>
    <div v-else class="library-preview">
      <strong>{{ merge ? preview.base + " ＋ " : "" }}{{ preview.source }}</strong>
      <p role="status">
        共 {{ preview.subjects }} 个词条<template v-if="merge"> · 新增 {{ preview.added }} · 去重 {{ preview.identical }} · 待选择 {{ remaining.length }}</template>
      </p>
      <p v-if="preview.skippedPrivate" class="callout">已跳过 {{ preview.skippedPrivate }} 项仅自己可见的内容，原始库中仍可查看。</p>
      <p v-if="includeLocal" class="callout">合并结果可能包含私人内容，分享前请检查。</p>
      <template v-if="selected">
        <div class="conflict-picker">
          <select v-model="selected" aria-label="同名词条" :disabled="!!action">
            <option v-for="path in preview.conflicts" :key="path" :value="path">
              {{ choices[path] ? "已选" : "待选" }} · {{ path }}
            </option>
          </select>
          <button v-if="remaining.length && choices[selected]" class="text-button" :disabled="!!action" @click="selected = remaining[0]">
            下一个待选
          </button>
        </div>
        <div v-if="comparison" class="comparison">
          <section v-for="side in (['base', 'incoming'] as const)" :key="side"
            class="panel" :class="{ chosen: choices[selected] === side }">
            <div class="panel-heading">
              <strong>{{ side === "base" ? "基础库" : "导入库" }} {{ comparison[side].kind }}</strong>
              <button class="button small" :class="{ primary: choices[selected] === side }"
                :aria-pressed="choices[selected] === side" :disabled="!!action" @click="choose(side)">
                {{ side === "base" ? "保留基础库" : "采用导入库" }}
              </button>
            </div>
            <pre tabindex="0">{{ comparison[side].body }}</pre>
          </section>
        </div>
        <p v-else-if="!error" role="status">正在读取词条…</p>
      </template>
      <p v-if="saved" class="green-text" role="status">已保存到 {{ saved }}</p>
      <p class="muted small-text">应用位置　{{ preview.target }}<br />应用前请退出 Nonoka X。{{ current ? "原库会自动保存，可随时切回。" : "" }}</p>
    </div>
    <p v-if="error" class="form-error" role="alert">{{ error }}</p>
    <div class="modal-actions">
      <template v-if="!preview">
        <button class="button" :disabled="!!action" @click="emit('close')">取消</button>
        <button class="button primary" :disabled="!!action" @click="run('preview')">
          {{ action ? "读取中…" : "选择并预览" }}
        </button>
      </template>
      <template v-else>
        <button class="text-button" :disabled="!!action" @click="reset">重新选择</button>
        <button v-if="saved" class="button" :disabled="!!action" @click="emit('close')">完成</button>
        <button v-else-if="merge" class="button" :disabled="!!action || !!remaining.length" @click="run('save')">
          {{ action === "save" ? "保存中…" : "另存为 ZIP" }}
        </button>
        <button class="button primary" :disabled="!!action || !!remaining.length" @click="run('apply')">
          {{ action === "apply" ? "应用中…" : merge ? "合并并应用" : "确认替换" }}
        </button>
      </template>
    </div>
  </Modal>
</template>

<style scoped>
.source-fields, .library-preview {
  display: grid;
  gap: 14px;
  overflow-wrap: anywhere;
}
.conflict-picker, .modal-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}
.conflict-picker select {
  flex: 1;
  min-width: 0;
}
.comparison {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
}
.comparison .chosen {
  border-color: var(--brand-500);
}
.comparison .panel-heading {
  padding: 10px 14px;
  gap: 8px;
  background: var(--surface-2);
}
.comparison pre {
  margin: 0;
  padding: 14px;
  white-space: pre-wrap;
  overflow: auto;
  max-height: 32vh;
  font: var(--text-xs)/1.7 var(--font-mono);
}
.form-error {
  margin-top: 12px;
}
.modal-actions .text-button {
  margin-right: auto;
}
@media (max-width: 650px) {
  .comparison { grid-template-columns: 1fr; }
}
</style>
