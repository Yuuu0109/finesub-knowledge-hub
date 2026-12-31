<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from "vue";
import type { Release } from "../api";
import {
  appendLocalMerge,
  applyLocalKnowledge,
  discardLocalKnowledge,
  localKnowledgeConflict,
  notifyDesktopLocalChanged,
  previewLocalKnowledge,
  previewTeamMerge,
  resolveLocalMerge,
  saveLocalMerge,
  saveLocalMergeBackup,
  type LocalChoices,
  type LocalConflict,
  type LocalKnowledgePreview,
  type NonokaSourceOrigin,
} from "../desktopLocal";
import MessageDialog from "./MessageDialog.vue";
import Modal from "./Modal.vue";

const props = defineProps<{ merge: boolean; current: boolean; team?: Release }>();
const emit = defineEmits<{ close: []; applied: [message: string]; archived: [available: boolean] }>();
const base = ref<NonokaSourceOrigin>(props.current ? "current" : "file");
const source = ref<"file" | "folder">("file");
const includeLocal = ref(!!props.team);
const preview = ref<LocalKnowledgePreview | null>(null);
const choices = ref<LocalChoices>({});
const selected = ref("");
const comparison = ref<LocalConflict>();
type Action = "preview" | "resolve" | "append" | "save" | "backup" | "apply";
const action = ref<Action | "">("");
const confirmBackup = ref(false);
const error = ref("");
const saved = ref("");
const remaining = computed(() => preview.value?.conflicts.filter((path) => !choices.value[path]) || []);
// ResolveLocalMerge works on the whole preview. Don't send anything the user already decided.
const canResolve = computed(() => props.merge && !includeLocal.value && !!preview.value?.modelEligible &&
  remaining.value.length > 0 && remaining.value.length === preview.value.conflicts.length);
const options = computed(() => {
  const conflict = comparison.value;
  if (!conflict) return [];
  const sides = [
    { key: "base", title: "基础库", label: "保留基础库", doc: conflict.base },
    { key: "incoming", title: "导入库", label: "采用导入库", doc: conflict.incoming },
    { key: "suggested", title: "合并建议", label: "采用建议", doc: conflict.suggested },
  ] as const;
  return sides.filter((side) => side.doc);
});
let disposed = false;

watch([selected, () => preview.value?.id], async ([path, id], _, onCleanup) => {
  comparison.value = undefined;
  if (!path || !id) return;
  let stale = false;
  onCleanup(() => { stale = true; });
  error.value = "";
  try {
    const data = await localKnowledgeConflict(id, path);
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

function choose(side: LocalChoices[string]) {
  if (choices.value[selected.value] === side) delete choices.value[selected.value];
  else choices.value[selected.value] = side;
  saved.value = error.value = "";
}

async function run(kind: Action) {
  if (action.value || (kind === "resolve" && !canResolve.value)) return;
  if (kind !== "preview" && kind !== "resolve" && remaining.value.length) return;
  if (kind === "backup" && (!confirmBackup.value || !preview.value?.preservesHistory)) return;
  confirmBackup.value = false;
  action.value = kind;
  error.value = "";
  try {
    if (kind === "preview" || kind === "resolve" || kind === "append") {
      let plan: LocalKnowledgePreview | null;
      if (kind === "preview") {
        plan = props.team
          ? await previewTeamMerge(props.team, includeLocal.value)
          : await previewLocalKnowledge(props.merge ? base.value : "", source.value, includeLocal.value);
      } else {
        if (!preview.value) return;
        plan = kind === "resolve"
          ? await resolveLocalMerge(preview.value.id)
          : await appendLocalMerge(preview.value.id, choices.value, source.value);
      }
      if (!plan) return;
      if (disposed) return await discardLocalKnowledge(plan.id);
      choices.value = {};
      saved.value = "";
      preview.value = plan;
      selected.value = plan.conflicts[0] || "";
    } else if (preview.value && (kind === "save" || kind === "backup")) {
      const save = kind === "backup" ? saveLocalMergeBackup : saveLocalMerge;
      const path = await save(preview.value.id, choices.value);
      if (path) saved.value = path;
    } else if (preview.value) {
      const result = await applyLocalKnowledge(preview.value.id, choices.value);
      preview.value = null;
      notifyDesktopLocalChanged();
      const label = result.status.activeLabel || result.active;
      const learning = props.merge ? result.learning : undefined;
      let message = "已切换至 " + label;
      if (learning) {
        message += `，导入学习事件 ${learning.events} 条、证据 ${learning.evidence} 条`;
        if (learning.archived === undefined) message += `，跳过 ${learning.skipped} 条`;
        if (learning.duplicates) message += `，去重 ${learning.duplicates} 条`;
        if (learning.archived) message += `，未匹配 ${learning.archived} 条已在本机归档`;
        else if (learning.archived === 0) message += "，来源库已在本机归档";
      }
      emit("archived", learning?.archived !== undefined);
      emit("applied", message);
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
      <strong v-if="team">当前知识库 ＋ {{ team.name }}</strong>
      <label v-else-if="merge">
        基础知识库
        <select v-model="base" :disabled="!!action" @change="error = ''">
          <option v-if="current" value="current">当前知识库</option>
          <option value="file">知识库文件（ZIP、SQLite）</option>
          <option value="folder">知识库文件夹</option>
        </select>
      </label>
      <label v-if="!team">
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
      <div v-if="merge && includeLocal" class="muted small-text">
        <p v-if="team">只在本机合并，不上传私人内容，不使用模型。</p>
        <template v-else>
          <p>应用时会尝试导入匹配的学习记录，本次不使用模型。</p>
          <p>合入 SQLite 时，未匹配记录和完整来源库会保存在本机学习归档中。</p>
        </template>
      </div>
    </div>
    <div v-else class="library-preview">
      <div class="merge-sources">
        <strong>{{ merge ? preview.base + " ＋ " : "" }}{{ preview.source }}</strong>
        <div v-if="merge && !team" class="append-source">
          <select v-model="source" aria-label="继续合入的来源" :disabled="!!action || !!remaining.length">
            <option value="file">文件</option>
            <option value="folder">文件夹</option>
          </select>
          <button class="button small" :disabled="!!action || !!remaining.length" @click="run('append')">
            {{ action === "append" ? "读取中…" : "继续合入" }}
          </button>
        </div>
      </div>
      <p role="status">
        共 {{ preview.subjects }} 个词条<template v-if="merge">
          · 新增 {{ preview.added }} · 去重 {{ preview.identical }} · 自动整理 {{ preview.merged }}
          <template v-if="preview.modelResolved"> · 模型处理 {{ preview.modelResolved }}</template>
          · 待选择 {{ remaining.length }}
        </template>
      </p>
      <p v-if="merge" class="muted small-text">
        <template v-if="preview.preservesHistory">
          合并并应用会保留基础库历史<template v-if="preview.history">（修订 {{ preview.history.revisions }}
            · 学习事件 {{ preview.history.events }} · 证据 {{ preview.history.evidence }} · 人工认可 {{ preview.history.acks }}）</template>。
        </template>
        <template v-else>基础库没有可保留的历史。</template>
        正文 ZIP 不含历史。
      </p>
      <p v-if="preview.skippedPrivate" class="callout">已跳过 {{ preview.skippedPrivate }} 项仅自己可见的内容，原始库中仍可查看。</p>
      <p v-if="includeLocal" class="callout">ZIP 可能包含私人内容，分享前请检查。</p>
      <div v-if="preview.warnings?.length" class="callout" role="status">
        <p v-for="(warning, index) in preview.warnings" :key="index">{{ warning }}</p>
      </div>
      <template v-if="selected">
        <div v-if="canResolve" class="model-action">
          <span class="muted small-text">会将 {{ preview.modelEligible }} 项冲突的正文发给本机配置的模型，可能使用外部服务。请确认没有私人信息。</span>
          <button class="button small" :disabled="!!action" @click="run('resolve')">
            {{ action === "resolve" ? "模型处理中…" : "用模型处理" }}
          </button>
        </div>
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
        <p v-if="comparison?.reason" class="muted small-text">{{ comparison.reason }}</p>
        <div v-if="comparison" class="comparison">
          <section v-for="side in options" :key="side.key"
            class="panel" :class="{ chosen: choices[selected] === side.key }">
            <div class="panel-heading">
              <strong>{{ side.title }} {{ side.doc?.kind }}</strong>
              <button class="button small" :class="{ primary: choices[selected] === side.key }"
                :aria-pressed="choices[selected] === side.key" :disabled="!!action" @click="choose(side.key)">
                {{ choices[selected] === side.key ? "取消选择" : side.label }}
              </button>
            </div>
            <pre tabindex="0">{{ side.doc?.body }}</pre>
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
          {{ action ? "读取中…" : team ? "预览合并" : "选择并预览" }}
        </button>
      </template>
      <template v-else>
        <button class="text-button" :disabled="!!action" @click="reset">{{ team ? "更改选项" : "重新选择" }}</button>
        <button v-if="saved" class="button" :disabled="!!action" @click="emit('close')">完成</button>
        <button v-if="merge" class="button" :disabled="!!action || !!remaining.length" @click="run('save')">
          {{ action === "save" ? "保存中…" : "另存正文 ZIP" }}
        </button>
        <button v-if="merge && preview.preservesHistory" class="button" :disabled="!!action || !!remaining.length" @click="confirmBackup = true">
          {{ action === "backup" ? "备份中…" : "另存完整库" }}
        </button>
        <button class="button primary" :disabled="!!action || !!remaining.length" @click="run('apply')">
          {{ action === "apply" ? "应用中…" : merge ? "合并并应用" : "确认替换" }}
        </button>
      </template>
    </div>
  </Modal>
  <MessageDialog
    v-if="confirmBackup"
    title="另存完整库"
    icon="download"
    message="完整库 ZIP 包含数据库和正文，可直接恢复。即使未勾选“包含仅自己可见的内容”，也会保存基础库的全部历史和私人内容。请妥善保管，勿上传或分享。"
    confirm-label="确认保存"
    @close="confirmBackup = false"
    @confirm="run('backup')"
  />
</template>

<style scoped>
.source-fields, .library-preview {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 14px;
  overflow-wrap: anywhere;
}
.conflict-picker, .model-action, .modal-actions, .merge-sources, .append-source {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}
.model-action, .merge-sources { justify-content: space-between; }
.append-source select { width: auto; }
.library-preview .callout { margin-bottom: 0; }
.conflict-picker select {
  flex: 1;
  min-width: 0;
}
.comparison {
  display: flex;
  flex-wrap: wrap;
  gap: 14px;
}
.comparison .panel { flex: 1 1 240px; }
.comparison .chosen {
  border-color: var(--brand-500);
}
.comparison .panel-heading {
  padding: 10px 14px;
  gap: 8px;
  flex-wrap: wrap;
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
</style>
