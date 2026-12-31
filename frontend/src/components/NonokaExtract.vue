<script setup lang="ts">
import { onBeforeUnmount, ref } from "vue";
import {
  discardNonokaSource,
  extractNonokaSource,
  readNonokaSource,
  saveNonokaSource,
  type NonokaSourceOrigin,
  type NonokaSourceSummary,
} from "../desktopLocal";
import Icon from "./Icon.vue";
import Modal from "./Modal.vue";

const props = defineProps<{ disabled?: boolean; current?: boolean; allowMerge?: boolean; small?: boolean }>();
const emit = defineEmits<{ use: [file: File] }>();
const open = ref(false);
const origin = ref<NonokaSourceOrigin>("file");
const includeLocal = ref(false);
const result = ref<NonokaSourceSummary | null>(null);
const action = ref<"extract" | "save" | "use" | "">("");
const error = ref("");
const saved = ref("");

function reset() {
  if (result.value) void discardNonokaSource(result.value.id).catch(() => {});
  result.value = null;
  saved.value = "";
  error.value = "";
}

function reselect() {
  includeLocal.value = false;
  reset();
}

function show() {
  origin.value = props.current ? "current" : "file";
  includeLocal.value = false;
  open.value = true;
}

function close() {
  open.value = false;
  reset();
}
onBeforeUnmount(close);

async function run(kind: "extract" | "save" | "use") {
  if (action.value) return;
  action.value = kind;
  error.value = "";
  try {
    if (kind === "extract") {
      reset();
      const next = await extractNonokaSource(origin.value, includeLocal.value);
      if (open.value) result.value = next;
      else if (next) await discardNonokaSource(next.id);
    } else if (result.value && kind === "save") {
      const path = await saveNonokaSource(result.value.id);
      if (path) saved.value = path;
    } else if (result.value && props.allowMerge) {
      const file = await readNonokaSource(result.value);
      if (open.value && props.allowMerge) emit("use", file);
      close();
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : "提取操作失败，请重试";
  } finally {
    action.value = "";
  }
}
</script>

<template>
  <button type="button" class="button" :class="{ small }" :disabled="disabled" @click="show">
    <Icon name="download" :size="16" />提取知识库
  </button>
  <Teleport to="body">
    <Modal v-if="open" title="提取知识库" :busy="!!action" @close="close">
      <div class="extract-body">
        <template v-if="!result">
          <label>
            从哪里提取
            <select v-model="origin" :disabled="!!action" @change="reselect">
              <option value="current">当前知识库</option>
              <option value="file">知识库文件</option>
              <option value="folder">知识库文件夹</option>
            </select>
          </label>
          <label class="checkbox-label">
            <input v-model="includeLocal" type="checkbox" :disabled="!!action" @change="reset" />
            包含仅自己可见的内容
          </label>
        </template>
        <div v-else class="extract-result">
          <strong role="status">{{ saved ? "已保存到电脑" : `已提取 ${result.exported} 个词条` }}</strong>
          <p v-if="result.method === 'rendered-fallback' || !result.schema" class="small-text">
            Markdown 缺少节点可见性信息，无法区分私人内容，分享前请逐条确认。
          </p>
          <p v-else-if="includeLocal" class="small-text">可能包含私人内容，分享前请检查。</p>
          <details class="small-text muted">
            <summary>查看详情</summary>
            <p>{{ result.exported }} 个词条 · {{ result.schema ? "SQLite" : "Markdown" }} · {{ Math.ceil(result.bytes / 1024) }} KB</p>
            <p v-if="result.skippedSubjects">跳过了 {{ result.skippedSubjects }} 个私人词条</p>
            <p v-if="result.skippedNodes">跳过了 {{ result.skippedNodes }} 条私人内容</p>
            <p v-if="result.skippedPrivateLines">已移除 {{ result.skippedPrivateLines }} 行隐私信息</p>
            <p v-if="saved">保存位置　{{ saved }}</p>
          </details>
        </div>
        <p v-if="error" class="form-error" role="alert">{{ error }}</p>
      </div>
      <div class="modal-actions">
        <button v-if="result" type="button" class="text-button" :disabled="!!action" @click="reselect">重新提取</button>
        <button v-else type="button" class="button" :disabled="!!action" @click="close">取消</button>
        <button v-if="!result" type="button" class="button primary" :disabled="!!action" @click="run('extract')">
          {{ action === "extract" ? "提取中…" : origin === "current" ? "开始提取" : origin === "folder" ? "选择文件夹" : "选择文件" }}
        </button>
        <template v-else>
          <button v-if="!saved" type="button" class="button" :class="{ primary: !allowMerge }" :disabled="!!action" @click="run('save')">
            {{ action === "save" ? "保存中…" : "保存到电脑" }}
          </button>
          <button v-if="allowMerge" type="button" class="button primary" :disabled="!!action" @click="run('use')">
            {{ action === "use" ? "读取中…" : "用于汇总" }}
          </button>
          <button v-else-if="saved" type="button" class="button primary" @click="close">完成</button>
        </template>
      </div>
    </Modal>
  </Teleport>
</template>

<style scoped>
.extract-body {
  display: grid;
  gap: 14px;
}
.extract-result {
  display: grid;
  gap: 8px;
  overflow-wrap: anywhere;
}
.extract-result summary {
  cursor: pointer;
}
.extract-result details p {
  margin-top: 6px;
}
.modal-actions {
  flex-wrap: wrap;
}
.modal-actions .text-button {
  margin-right: auto;
}
</style>
