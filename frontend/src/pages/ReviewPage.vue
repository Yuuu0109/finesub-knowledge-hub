<script setup lang="ts">
import { scopedDraftKey } from "../transport";
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import { api, post, date, labels, type Detail } from "../api";
import { useApp } from "../context";
import Icon from "../components/Icon.vue";
import MessageDialog from "../components/MessageDialog.vue";
import FormValidation from "../components/FormValidation.vue";
import Markdown from "../components/Markdown.vue";
import Diff from "../components/Diff.vue";
import StructuredPushSummary from "../components/StructuredPushSummary.vue";
import { nextParams, queueParams, readDraft, writeDraft, removeDraft } from "../workflow";

const props = defineProps<{ entryId: string; queueQuery?: string }>();
const { user, team, go, toast, refresh } = useApp();

const detail = ref<Detail | null>(null),
  loading = ref(true),
  busy = ref(false),
  tab = ref("read"),
  compareTo = ref<"previous" | "published">("previous"),
  queueFinished = ref(false),
  nextBusy = ref(false),
  continueReview = ref(true),
  draftWarning = ref(false);

const queue = queueParams(props.queueQuery || "status=pending");
let queueAnchor = "";

const decisionReason = ref(""),
  commentBody = ref(""),
  editContent = ref(""),
  editBaseRevision = ref(""),
  editSource = ref(""),
  deleteEntry = ref(false);

const confirmDiscard = ref(false);
const admin = computed(() => user.value?.role === "admin");
const isCurrent = computed(
  () => detail.value?.entry.id === detail.value?.entry.current_revision,
);
const currentNotes = computed(
  () =>
    detail.value?.reviews.filter((r) => r.revision_id === detail.value?.entry.id) || [],
);
const latestDecision = computed(() =>
  detail.value?.decisions.find((d) => d.revision_id === detail.value?.entry.id),
);
// This view is keyed by session and entry. Pending writes belong to that
// original session even if the parent is switching teams when we unmount.
const draftSuffix = `${user.value?.id}:${props.entryId}`;
const legacyDraftKey = scopedDraftKey(`finesub-edit:${draftSuffix}`);
const editDraftKey = team.value
  ? scopedDraftKey(`finesub-edit:${team.value.id}:${draftSuffix}`)
  : legacyDraftKey;
type EditDraft = { content: string; baseRevision: string; source: string; deleteEntry: boolean };
const editStale = computed(() => editBaseRevision.value !== detail.value?.entry.id);
const editDirty = computed(
  () =>
    !!detail.value &&
    isCurrent.value &&
    (editContent.value !== detail.value.entry.content ||
      editSource.value !== detail.value.entry.source ||
      deleteEntry.value !== (detail.value.entry.operation === "delete")),
);
const diffCounts = computed(() => ({
  added: detail.value?.diff.filter((l) => l.startsWith("+") && !l.startsWith("+++")).length || 0,
  removed: detail.value?.diff.filter((l) => l.startsWith("-") && !l.startsWith("---")).length || 0,
}));

const pendingDrafts = new Map<string, unknown>();
const writtenDrafts = new Map<string, string>();
let draftTimer: ReturnType<typeof setTimeout> | null = null;

function writeNow(key: string, value: unknown): boolean {
  pendingDrafts.delete(key);
  if (!pendingDrafts.size && draftTimer) {
    clearTimeout(draftTimer);
    draftTimer = null;
  }
  const serialized = JSON.stringify(value);
  if (writtenDrafts.get(key) === serialized) return true;
  const ok = writeDraft(key, value);
  if (ok) writtenDrafts.set(key, serialized);
  else writtenDrafts.delete(key);
  return ok;
}
function flushDrafts() {
  if (draftTimer) {
    clearTimeout(draftTimer);
    draftTimer = null;
  }
  const queued = [...pendingDrafts];
  pendingDrafts.clear();
  for (const [key, value] of queued) if (!writeNow(key, value)) draftWarning.value = true;
}
function persist(key: string, value: unknown) {
  pendingDrafts.set(key, value);
  if (draftTimer) clearTimeout(draftTimer);
  draftTimer = setTimeout(flushDrafts, 400);
}
function dropDraft(key: string) {
  pendingDrafts.delete(key);
  writtenDrafts.delete(key);
  removeDraft(key);
}

function backToQueue() {
  if (!props.queueQuery) return go("quick");
  const list = new URLSearchParams(queue);
  list.set("selected", props.entryId);
  go("entries", "", list.toString());
}

function discardEdit() {
  confirmDiscard.value = false;
  if (!detail.value) return;
  restoring = true;
  editContent.value = detail.value.entry.content;
  editSource.value = detail.value.entry.source;
  editBaseRevision.value = detail.value.entry.id;
  deleteEntry.value = detail.value.entry.operation === "delete";
  dropDraft(editDraftKey);
  setTimeout(() => (restoring = false), 0);
}

let restoring = false;
let sequence = 0;

async function load(version = "") {
  const request = ++sequence;
  loading.value = true;
  try {
    const d = await api<Detail>(
      `/entries/${props.entryId}?${new URLSearchParams({ revision_id: version, compare_to: compareTo.value })}`,
    );
    if (request !== sequence) return;
    if (!queueAnchor) {
      queueAnchor = d.entry.id;
      const checkingChanges = queue.get("status") === "pending" || queue.has("reviewed") ||
        queue.has("batch_id") || queue.has("group_id") || queue.has("mine");
      tab.value = checkingChanges && d.entry.number > 1 ? "diff" : "read";
    }
    restoring = true;
    detail.value = d;
    editContent.value = d.entry.content;
    editBaseRevision.value = d.entry.id;
    editSource.value = d.entry.source;
    deleteEntry.value = d.entry.operation === "delete";
    // A remembered member may have been an administrator. Only restore
    // their draft once they can edit this globally unique entry again.
    const canRestore = admin.value && d.entry.id === d.entry.current_revision;
    const current = canRestore ? readDraft<EditDraft>(editDraftKey) : null;
    const saved = current ?? (canRestore && editDraftKey !== legacyDraftKey
      ? readDraft<EditDraft>(legacyDraftKey) : null);
    if (saved && typeof saved.content === "string" && typeof saved.source === "string") {
      editContent.value = saved.content;
      editBaseRevision.value = saved.baseRevision || d.entry.id;
      editSource.value = saved.source;
      deleteEntry.value = !!saved.deleteEntry;
      if (!writeNow(editDraftKey, saved)) draftWarning.value = true;
      else if (!current) removeDraft(legacyDraftKey);
    }
    decisionReason.value = "";
    commentBody.value = "";
    setTimeout(() => (restoring = false), 0);
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    if (request === sequence) loading.value = false;
  }
}

watch([editContent, editSource, deleteEntry, editBaseRevision], () => {
  if (!restoring && detail.value && isCurrent.value) {
    persist(editDraftKey, {
      content: editContent.value,
      baseRevision: editBaseRevision.value,
      source: editSource.value,
      deleteEntry: deleteEntry.value,
    });
  }
});

async function act(fn: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true;
  try {
    await fn();
    await refresh();
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}

function quickDecision(status: "approved" | "needs_changes" | "rejected") {
  if (!detail.value || editDirty.value || !isCurrent.value) return;
  const textMap = { approved: "已通过", needs_changes: "已退回", rejected: "已驳回" };
  act(async () => {
    await post(`/entries/${props.entryId}/decision`, {
      revision_id: detail.value!.entry.id,
      status,
      reason: decisionReason.value.trim(),
    });
    decisionReason.value = "";
    await load();
    toast(textMap[status]);
    if (continueReview.value) await next();
  });
}

function saveRevision() {
  act(async () => {
    await post(`/entries/${props.entryId}/revisions`, {
      base_revision: editBaseRevision.value,
      content: editContent.value,
      source: editSource.value,
      operation: deleteEntry.value ? "delete" : "upsert",
    });
    dropDraft(editDraftKey);
    tab.value = "diff";
    await load();
    toast("新版本已保存");
  });
}

function submitNote() {
  if (!detail.value || !commentBody.value.trim()) return;
  act(async () => {
    const rid = detail.value!.entry.id;
    await post(`/entries/${props.entryId}/reviews`, {
      revision_id: rid,
      verdict: "evidence",
      body: commentBody.value.trim(),
    });
    commentBody.value = "";
    await load(rid);
    toast("备注已提交");
  });
}

async function next() {
  if (nextBusy.value) return;
  nextBusy.value = true;
  try {
    const data = await api<{ items: { entry_id: string }[] }>(
      "/entries?" + nextParams(queue.toString(), queueAnchor),
    );
    const other = data.items[0];
    if (other) go("review", other.entry_id, queue.toString());
    else queueFinished.value = true;
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    nextBusy.value = false;
  }
}

async function changeComparison() {
  if (!detail.value) return;
  const id = detail.value.entry.id;
  const requested = compareTo.value;
  try {
    const d = await api<Detail>(`/entries/${props.entryId}?revision_id=${id}&compare_to=${requested}`);
    if (detail.value?.entry.id === id && compareTo.value === requested) {
      detail.value.diff = d.diff;
      detail.value.comparison = d.comparison;
    }
  } catch (e) {
    toast((e as Error).message, true);
  }
}

function beforeUpdate(event: Event) {
  if (busy.value || nextBusy.value || loading.value) {
    event.preventDefault();
    return;
  }
  if (!detail.value || !editDirty.value) return;
  const editOk = writeNow(editDraftKey, {
    content: editContent.value,
    source: editSource.value,
    baseRevision: editBaseRevision.value,
    deleteEntry: deleteEntry.value,
  });
  if (!editOk) {
    draftWarning.value = true;
    event.preventDefault();
  }
}

onMounted(() => {
  load();
  window.addEventListener("desktop-before-update", beforeUpdate);
});
onUnmounted(() => {
  flushDrafts();
  sequence++;
  window.removeEventListener("desktop-before-update", beforeUpdate);
});
</script>

<template>
  <div v-if="loading && !detail" class="loading-state">
    <span class="spinner"></span>正在读取词条
  </div>
  <template v-if="detail">
    <div class="review-top">
      <button class="text-button muted" @click="backToQueue">
        <Icon name="back" :size="16" />返回
      </button>
      <div class="review-top-actions">
        <select
          v-if="detail.versions.length > 1"
          :value="detail.entry.id"
          aria-label="切换版本"
          @change="
            tab = 'read';
            load(($event.target as HTMLSelectElement).value);
          "
        >
          <option v-for="v in detail.versions" :key="v.id" :value="v.id">
            v{{ v.number }} · {{ labels[v.status] }}
          </option>
        </select>
        <button class="button small" :disabled="loading || nextBusy || busy" @click="next">
          下一条<Icon name="arrow" :size="15" />
        </button>
      </div>
    </div>

    <div class="review-heading">
      <div>
        <div class="inline-meta">
          <span class="eyebrow">{{ labels[detail.entry.category] }}</span>
          <span v-if="detail.entry.kind" class="tag">{{ detail.entry.kind }}</span>
          <span class="tag">v{{ detail.entry.number }}</span>
          <span v-if="!isCurrent" class="badge needs_changes">历史版本</span>
          <span v-if="detail.entry.operation === 'delete'" class="badge rejected">拟删除</span>
        </div>
        <h1>{{ detail.entry.title }}</h1>
        <p v-if="detail.entry.source" class="muted small-text">来源 · {{ detail.entry.source }}</p>
      </div>
      <span class="badge large" :class="detail.entry.status">{{ labels[detail.entry.status] }}</span>
    </div>

    <div v-if="queueFinished" class="queue-complete" role="status">
      <Icon name="check" :size="20" /><strong>已处理完当前队列</strong>
      <button class="button small" @click="backToQueue">返回</button>
      <button v-if="admin" class="button primary small" @click="go('releases')">发布版本</button>
    </div>
    <p v-if="draftWarning" class="form-error" role="alert">草稿保存失败，请复制未保存内容。</p>

    <div class="review-grid">
      <section class="document-panel panel">
        <div class="document-toolbar">
          <div class="tabs">
            <button :class="{ active: tab === 'diff' }" @click="tab = 'diff'">对比</button>
            <button :class="{ active: tab === 'read' }" @click="tab = 'read'">正文</button>
            <button :class="{ active: tab === 'raw' }" @click="tab = 'raw'">原文</button>
            <button v-if="admin && isCurrent" :class="{ active: tab === 'edit' }" @click="tab = 'edit'">
              编辑
            </button>
          </div>
          <span class="muted small-text">{{ date(detail.entry.created_at) }}</span>
        </div>

        <div v-if="tab === 'diff'" class="diff-summary">
          <label>
            对比
            <select v-model="compareTo" aria-label="对比版本" :disabled="loading" @change="changeComparison">
              <option value="previous">上一版本</option>
              <option value="published">当前正式版本</option>
            </select>
          </label>
          <span>{{ detail.comparison.number ? `v${detail.comparison.number}` : "无基线" }} → v{{ detail.entry.number }}</span>
          <span class="diff-totals">
            <b class="green-text">+{{ diffCounts.added }}</b>
            <b class="red-text">−{{ diffCounts.removed }}</b>
          </span>
        </div>

        <div v-if="admin && editDirty && tab !== 'edit'" class="draft-banner">
          <span>修改未保存</span>
          <button class="text-button" @click="tab = 'edit'">继续编辑</button>
        </div>
        <div v-if="detail.errors.length" class="validation-box error">
          <strong>格式错误</strong>
          <p v-for="item in detail.errors" :key="item">{{ item }}</p>
        </div>
        <details v-if="detail.warnings.length" class="validation-box">
          <summary>{{ detail.warnings.length }} 项提示</summary>
          <p v-for="item in detail.warnings" :key="item">{{ item }}</p>
        </details>

        <StructuredPushSummary v-if="admin && detail.entry.push_summary"
          :key="detail.entry.id" :summary="detail.entry.push_summary" class="validation-box" />
        <Markdown v-if="tab === 'read'" :text="detail.entry.content" />
        <Diff v-else-if="tab === 'diff'" :lines="detail.diff" />
        <pre v-else-if="tab === 'raw'" class="raw-document">{{ detail.entry.content }}</pre>
        <form v-else class="edit-form" @submit.prevent="saveRevision">
          <p v-if="detail.entry.push_summary" class="callout">
            新修订不继承原投稿的误听词、内部关系和发布回执。
          </p>
          <div v-if="editStale" class="callout">
            草稿已过期
            <button type="button" class="text-button" @click="editBaseRevision = detail.entry.id">
              覆盖继续
            </button>
          </div>
          <label>
            Markdown 正文
            <textarea v-model="editContent" class="code-editor" spellcheck="false" rows="22"></textarea>
          </label>
          <label>
            来源
            <input v-model="editSource" maxlength="2000" placeholder="来源（选填）" />
          </label>
          <label class="checkbox-label">
            <input v-model="deleteEntry" type="checkbox" />删除此词条
          </label>
          <FormValidation />
          <div class="heading-actions">
            <button class="button primary" :disabled="busy || editStale || !editDirty">保存新版本</button>
            <button type="button" class="button" :disabled="busy" @click="confirmDiscard = true">丢弃</button>
          </div>
        </form>
      </section>

      <aside class="review-sidebar">
        <section class="decision-panel">
          <div class="section-label">
            <Icon name="shield" :size="17" />
            <h2>词条状态</h2>
          </div>
          <div class="decision-status">
            <span class="badge" :class="detail.entry.status">{{ labels[detail.entry.status] }}</span>
            <span v-if="detail.entry.published" class="muted">已发布</span>
          </div>
          <p v-if="latestDecision" class="decision-reason">
            {{ latestDecision.reason }}
            <small>{{ latestDecision.author }} · {{ date(latestDecision.created_at) }}</small>
          </p>

          <template v-if="admin && isCurrent && !detail.entry.published">
            <input
              v-model="decisionReason"
              maxlength="500"
              placeholder="简短备注（选填）"
              aria-label="审核备注"
            />
            <div class="quick-actions">
              <button
                :class="['button', { primary: tab !== 'edit' }]"
                :disabled="busy || loading || editDirty || !!detail.errors.length"
                @click="quickDecision('approved')"
              >
                通过
              </button>
              <button
                class="button"
                :disabled="busy || loading || editDirty"
                @click="quickDecision('needs_changes')"
              >
                退回
              </button>
              <button
                class="button"
                :disabled="busy || loading || editDirty"
                @click="quickDecision('rejected')"
              >
                驳回
              </button>
            </div>
            <label class="checkbox-label">
              <input v-model="continueReview" type="checkbox" />处理后自动下一条
            </label>
            <p v-if="editDirty" class="small-text muted">请先保存编辑内容</p>
          </template>

          <button
            v-if="admin && detail.entry.status === 'approved' && !detail.entry.published"
            class="button full"
            @click="go('releases')"
          >
            前往发布 <Icon name="arrow" :size="16" />
          </button>

          <div v-if="detail.related.length" class="related-entries">
            <h3>关联词条 · {{ detail.related.length + 1 }}</h3>
            <button
              v-for="item in detail.related"
              :key="item.id"
              class="text-button"
              @click="go('review', item.entry_id, 'group_id=' + detail.entry.group_id)"
            >
              <span>{{ item.title }}</span>
              <small>{{ labels[item.status] }}</small>
            </button>
          </div>
        </section>

        <section class="records-panel">
          <div class="section-label">
            <Icon name="message" :size="17" />
            <h2>备注</h2>
            <span class="count-chip">{{ currentNotes.length }}</span>
          </div>

          <div v-if="detail.quick_votes?.length" class="callout">
            <p v-for="(v, i) in detail.quick_votes" :key="i">
              {{ ({ ok: "正确", issue: "有问题", unsure: "不确定" })[v.choice] }} {{ v.reason }}
            </p>
          </div>

          <article v-for="note in currentNotes" :key="note.id" class="record">
            <div class="record-header">
              <strong>{{ note.author }}</strong>
              <small>{{ date(note.created_at) }}</small>
            </div>
            <p class="preserve-lines">{{ note.body }}</p>
          </article>

          <form class="record-form" @submit.prevent="submitNote">
            <textarea
              v-model="commentBody"
              rows="3"
              required
              aria-label="备注"
              maxlength="4000"
              placeholder="补充备注或依据"
            ></textarea>
            <FormValidation />
            <button class="button small" :disabled="busy || !commentBody.trim()">提交备注</button>
          </form>
        </section>
      </aside>
    </div>
    <MessageDialog
      v-if="confirmDiscard"
      icon="edit"
      title="丢弃未保存的修改？"
      message="正文和来源将恢复到当前版本，草稿将被清除。"
      confirm-label="确认丢弃"
      @close="confirmDiscard = false"
      @confirm="discardEdit"
    />
  </template>
  <div v-else-if="!loading" class="empty-state">
    <Icon name="file" :size="36" />
    <h2>无法读取词条</h2>
    <button class="button" @click="load()">重试</button>
  </div>
</template>

<style scoped>
.quick-actions {
  display: flex;
  gap: 8px;
  margin: 10px 0;
}
.quick-actions .button {
  flex: 1;
}
</style>
