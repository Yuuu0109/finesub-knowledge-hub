<script setup lang="ts">
import { onMounted, ref } from "vue";
import { date, labels } from "../api";
import { notifyDesktopLocalChanged } from "../desktopLocal";
import { bindStructuredReceipt, listPushReceipts, type PushReceipt } from "../structuredPush";
import MessageDialog from "./MessageDialog.vue";
import Modal from "./Modal.vue";

const emit = defineEmits<{ close: [] }>();
const rows = ref<PushReceipt[]>([]);
const page = ref(1);
const hasMore = ref(false);
const loading = ref(false);
const confirm = ref<PushReceipt>();
const binding = ref("");
const error = ref("");
const results = ref<Record<string, string>>({});
const statuses: Record<string, string> = {
  ...labels,
  approved: "已通过，待发布",
  published: "已发布",
  superseded: "已被新修订替代",
};
async function load(target = 1) {
  if (loading.value || binding.value) return;
  loading.value = true;
  error.value = "";
  try {
    const response = await listPushReceipts(target);
    rows.value = response.items;
    page.value = response.page;
    hasMore.value = response.has_more;
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    loading.value = false;
  }
}
async function bind() {
  const row = confirm.value;
  if (!row || row.status !== "published" || !row.release_id || binding.value) return;
  confirm.value = undefined;
  binding.value = row.id;
  error.value = "";
  try {
    const result = await bindStructuredReceipt(row.id);
    results.value[row.id] = result.unchanged
      ? "没有新绑定，当前库未切换。"
      : `已绑定 ${result.nodes} 个节点、${result.items} 项内容，已切换到副本。`;
    if (result.changed) results.value[row.id] += `保留了 ${result.changed} 处本机改动。`;
    if (!result.unchanged) notifyDesktopLocalChanged();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    binding.value = "";
  }
}
onMounted(load);
</script>

<template>
  <Modal title="发布回执" :busy="!!binding" @close="emit('close')">
    <div class="receipt-line">
      <span class="muted">我提交的本机词条</span>
      <button type="button" class="button small" :disabled="loading || !!binding" @click="load()">刷新</button>
    </div>
    <p v-if="error" class="form-error" role="alert">{{ error }}</p>
    <p v-else-if="loading" class="empty-small" role="status">正在读取回执…</p>
    <p v-else-if="!rows.length" class="empty-small" role="status">暂无投稿记录</p>
    <article v-for="row in rows" :key="row.id">
      <div class="receipt-line">
        <strong>{{ row.path }}</strong>
        <button v-if="row.status === 'published' && row.release_id && !results[row.id]"
          class="button small" type="button" :disabled="loading || !!binding" @click="confirm = row">
          {{ binding === row.id ? "正在绑定…" : "绑定到本机" }}
        </button>
      </div>
      <small class="muted">{{ date(row.created_at) }} · {{ statuses[row.status] || row.status }}
        <template v-if="row.release_id"> · 版本 {{ row.release_id.slice(0, 8) }}</template>
      </small>
      <p v-if="results[row.id]" role="status">{{ results[row.id] }}</p>
    </article>
    <div v-if="hasMore || page > 1" class="modal-actions">
      <button class="button small" type="button" :disabled="loading || !!binding || page <= 1"
        @click="load(page - 1)">上一页</button>
      <span>第 {{ page }} 页</span>
      <button class="button small" type="button" :disabled="loading || !!binding || !hasMore"
        @click="load(page + 1)">下一页</button>
    </div>
    <MessageDialog v-if="confirm" title="绑定到本机" icon="link" confirm-label="确认绑定"
      :message="`请先退出 Nonoka。将把「${confirm.path}」的团队节点编号绑定到本机词条。有新绑定时会切换到副本，保留原库和本机改动。`"
      @close="confirm = undefined" @confirm="bind" />
  </Modal>
</template>

<style scoped>
article { margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--line-1); }
.receipt-line { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.button { flex-shrink: 0; }
strong { overflow-wrap: anywhere; }
p { margin-top: 8px; }
</style>
