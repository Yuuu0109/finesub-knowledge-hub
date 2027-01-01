<script setup lang="ts">
import { onMounted, ref } from "vue";
import { date } from "../api";
import {
  listLearningArchives,
  readLearningArchive,
  saveLearningArchive,
  type LearningArchiveExport,
  type LearningArchivePage,
  type LearningArchiveSummary,
} from "../learningArchive";
import Icon from "./Icon.vue";
import MessageDialog from "./MessageDialog.vue";
import Modal from "./Modal.vue";

const emit = defineEmits<{ close: [] }>();
const archives = ref<LearningArchiveSummary[]>([]);
const current = ref<LearningArchiveSummary>();
const details = ref<LearningArchivePage>();
const offset = ref(0);
const limit = 20;
const exporting = ref<LearningArchiveExport>();
const busy = ref(false);
const saved = ref("");
const error = ref("");

async function run(task: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true;
  error.value = saved.value = "";
  try {
    await task();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}

function refresh() {
  return run(async () => {
    archives.value = await listLearningArchives() ?? [];
  });
}
onMounted(refresh);

function open(archive: LearningArchiveSummary, start = 0) {
  return run(async () => {
    current.value = archive;
    details.value = undefined;
    offset.value = start;
    details.value = await readLearningArchive(archive.id, start, limit);
  });
}

function back() {
  current.value = undefined;
  details.value = undefined;
  saved.value = error.value = "";
}

function save() {
  const kind = exporting.value;
  const archive = current.value;
  if (!kind || !archive) return;
  exporting.value = undefined;
  return run(async () => {
    saved.value = await saveLearningArchive(archive.id, kind);
  });
}
</script>

<template>
  <Teleport to="body">
    <Modal class="learning-archive" title="学习归档" :busy="busy" @close="emit('close')">
      <div class="archive-body">
        <div class="archive-row">
          <button v-if="current" class="text-button" :disabled="busy" @click="back">
            <Icon name="back" :size="16" />返回列表
          </button>
          <span v-else class="muted small-text">仅保存在本机 · {{ archives.length }} 份来源库</span>
          <button class="icon-button" aria-label="刷新学习归档" :disabled="busy"
            @click="current ? open(current, offset) : refresh()">
            <Icon name="refresh" :size="16" />
          </button>
        </div>
        <p v-if="error" class="form-error" role="alert">{{ error }}</p>
        <p v-if="saved" class="green-text" role="status">已保存到 {{ saved }}</p>
        <p v-if="busy" class="muted small-text" role="status">处理中…</p>
        <template v-if="!current">
          <p v-if="!archives.length && !busy && !error" class="empty-small">暂无学习归档</p>
          <div v-for="archive in archives" :key="archive.id" class="archive-row summary">
            <div class="info">
              <strong>{{ archive.source }}</strong>
              <span class="small-text muted">
                <time :datetime="archive.createdAt">{{ date(archive.createdAt) }}</time>
                · 未匹配 {{ archive.archived }} 条 · 去重 {{ archive.duplicates }} 条
              </span>
            </div>
            <button class="button small" :disabled="busy" @click="open(archive)">查看明细</button>
          </div>
        </template>
        <template v-else>
          <div class="info">
            <strong>{{ current.source }}</strong>
            <span class="small-text muted">
              {{ date(current.createdAt) }} · 未匹配 {{ current.archived }} 条 · 去重 {{ current.duplicates }} 条
            </span>
          </div>
          <template v-if="details">
            <ul v-if="details.total" class="records" aria-label="未匹配原因" tabindex="0">
              <li v-for="(record, index) in details.items" :key="offset + index" class="info">
                <div><span class="tag">{{ record.kind }}</span> {{ record.reason }}</div>
                <span class="small-text muted">{{ record.value }}</span>
              </li>
            </ul>
            <p v-else class="empty-small">没有未匹配的记录</p>
            <div v-if="details.total > limit" class="pagination">
              <span>第 {{ offset / limit + 1 }} / {{ Math.ceil(details.total / limit) }} 页</span>
              <div>
                <button class="button small" :disabled="busy || !offset"
                  @click="open(current, offset - limit)">上一页</button>
                <button class="button small" :disabled="busy || offset + limit >= details.total"
                  @click="open(current, offset + limit)">下一页</button>
              </div>
            </div>
          </template>
          <div class="modal-actions">
            <button class="button" :disabled="busy || !current.archived" @click="exporting = 'details'">另存未匹配明细</button>
            <button class="button primary" :disabled="busy" @click="exporting = 'source'">另存来源 SQLite</button>
          </div>
        </template>
      </div>
    </Modal>
  </Teleport>
  <MessageDialog v-if="exporting" icon="download" confirm-label="确认保存"
    :title="exporting === 'source' ? '另存来源 SQLite' : '另存未匹配明细'"
    :message="exporting === 'source'
      ? '将保存合入前的完整来源库，包含私人内容和历史。可通过「替换知识库」恢复，请勿上传或分享。'
      : '将保存这份来源库的全部未匹配记录和原因（JSONL），可能包含私人内容，请勿上传或分享。'"
    @close="exporting = undefined" @confirm="save" />
</template>

<style scoped>
.learning-archive { width: min(680px, calc(100vw - 32px)); }
.archive-body, .info { display: grid; gap: 12px; overflow-wrap: anywhere; }
.info { gap: 5px; min-width: 0; }
.archive-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}
.summary { padding-top: 12px; border-top: 1px solid var(--line-1); }
.records { list-style: none; margin: 0; padding: 0; max-height: 42vh; overflow: auto; }
.records li { padding: 10px 0; border-top: 1px solid var(--line-1); }
.archive-body .pagination { padding: 10px 0 0; flex-wrap: wrap; }
.archive-body .modal-actions { margin-top: 4px; flex-wrap: wrap; }
</style>
