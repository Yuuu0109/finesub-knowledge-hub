<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, onUnmounted, ref } from "vue";
import { api, post, date, labels, type ReleaseCandidate, type Release } from "../api";
import { useApp } from "../context";
import Icon from "../components/Icon.vue";
import Modal from "../components/Modal.vue";
import FormValidation from "../components/FormValidation.vue";
import DownloadLink from "../components/DownloadLink.vue";
import PackageCheck from "../components/PackageCheck.vue";
import StructuredPushSummary from "../components/StructuredPushSummary.vue";
import { toggleGroup } from "../workflow";
import {
  applyNonokaPackage,
  applyNonokaRelease,
  getNonokaStatus,
  notifyDesktopLocalChanged,
  switchNonokaSlot,
  type NonokaStatusView,
} from "../desktopLocal";
const LocalKnowledgeDialog = defineAsyncComponent(() => import("../components/LocalKnowledgeDialog.vue"));
const { user, settings, go, toast, refresh } = useApp();
const rows = ref<Release[]>([]),
  candidates = ref<ReleaseCandidate[]>([]),
  selected = ref<string[]>([]),
  busy = ref(false),
  nonokaBusyId = ref(""),
  nonokaStatus = ref<NonokaStatusView | null>(null),
  mergeRelease = ref<Release | null>(null),
  publishOpen = ref(false),
  rollback = ref<Release | null>(null),
  name = ref(""),
  notes = ref(""),
  useException = ref(false),
  exceptionReason = ref("");
const hasStructuredPush = computed(() => !rollback.value &&
  candidates.value.some((c) => c.structured_push && selected.value.includes(c.id)));
const addException = computed(() => hasStructuredPush.value && useException.value);
const releaseNotes = computed(() => addException.value
  ? [notes.value, "共享例外：" + exceptionReason.value.trim()].filter(Boolean).join("\n")
  : notes.value);
const exceptionError = computed(() => {
  if (!addException.value) return "";
  if (/^\s*共享例外[：:]/m.test(notes.value)) return "请只在共享例外栏填写一次理由。";
  if (!exceptionReason.value.trim() || exceptionReason.value.trim() === "具体理由")
    return "请填写允许本次共享的实际理由。";
  if (releaseNotes.value.length > 10000) return "发布说明与共享例外合计不能超过 10000 字。";
  return "";
});
const rollbackPreview = ref<{
  parent_id: string;
  compensating: boolean;
  items: {
    entry_id: string; path: string; operation: "new" | "changed" | "deleted";
    before: string; after: string; native_extras_changed?: boolean;
  }[];
} | null>(null);
const latest = computed(()=>rows.value.find(r=>r.current));
const repeatedNames = computed(() => {
  const seen = new Set<string>();
  const repeated = new Set<string>();
  for (const { name } of rows.value) {
    if (seen.has(name)) repeated.add(name);
    seen.add(name);
  }
  return repeated;
});
const localCreatedAt = new Intl.DateTimeFormat("zh-CN", {
  dateStyle: "medium", timeStyle: "short", hour12: false,
});
const admin = computed(() => user.value?.role === "admin");
const eligible = computed(() => candidates.value.filter(c => !c.blockers.length));
const processing = computed(() => rows.value.some(r => ['queued', 'processing'].includes(r.status)));
const loading = ref(false), error = ref('');
const hasPersonalSlot = computed(() => !!nonokaStatus.value?.slots.some(s => s.name === "personal"));
async function loadNonoka() {
  try {
    nonokaStatus.value = await getNonokaStatus();
  } catch (e) {
    toast(e instanceof Error ? e.message : String(e), true);
  }
}
function nonokaBlocker(row: Release): string {
  if (row.status !== "ready") return "发布包尚未生成";
  const report = row.report;
  if (!report.nonoka_ready) {
    if (report.native_import_requires_compat_tool) return "此版本需要专用兼容工具";
    if (!row.count) return "空知识库不能替换本机库";
  }
  const checksum = report.nonoka_ready ? report.nonoka_bundle_sha256 : report.sha256;
  return /^[0-9a-f]{64}$/i.test(checksum || "") ? "" : "缺少有效的发布包校验值";
}
function canMerge(row: Release): boolean {
  // Merging reads the published documents, independently of the replacement bundle.
  return !!nonokaStatus.value?.hasLiveDb && row.status === "ready" && row.count > 0 &&
    !row.report.native_import_requires_compat_tool && /^[0-9a-f]{64}$/i.test(row.report.sha256 || "");
}
function knowledgePath(row: Release) {
  const endpoint = row.report.distribution === "independent-package" ? "package" : "download";
  return "/releases/" + row.id + "/" + endpoint;
}
function knowledgeLabel(row: Release) {
  return row.report.native_import_requires_compat_tool ? "兼容知识库包" : "知识库包";
}
async function syncReleaseToNonoka(row: Release) {
  if (nonokaBusyId.value || nonokaBlocker(row)) return;
  nonokaBusyId.value = row.id;
  try {
    const res = row.report.nonoka_ready
      ? await applyNonokaRelease(row.id, row.report.nonoka_bundle_sha256!)
      : await applyNonokaPackage(row, settings.value);
    nonokaStatus.value = res.status;
    notifyDesktopLocalChanged();
    const extra = res.backedUpPersonal
      ? "，原个人库已自动备份"
      : res.savedPreviousEdits
        ? "，原知识库的改动已保存"
        : "";
    toast(`已替换到本机 Nonoka（${res.subjects || row.count} 词条${extra}）`);
  } catch (e) {
    toast(e instanceof Error ? e.message : String(e), true);
  } finally {
    nonokaBusyId.value = "";
  }
}
async function restorePersonalSlot() {
  if (nonokaBusyId.value) return;
  nonokaBusyId.value = "__personal__";
  try {
    const res = await switchNonokaSlot("personal");
    nonokaStatus.value = res.status;
    notifyDesktopLocalChanged();
    toast(res.savedPreviousEdits ? "已切回个人知识库（原改动已保存）" : "已切回个人知识库");
  } catch (e) {
    toast(e instanceof Error ? e.message : String(e), true);
  } finally {
    nonokaBusyId.value = "";
  }
}
function selectCandidate(item: ReleaseCandidate, checked: boolean) {
  selected.value = toggleGroup(eligible.value, selected.value, item, checked);
}
let timer: ReturnType<typeof setInterval>;
async function load() {
  if (loading.value) return;
  loading.value = true; error.value = '';
  try {
    rows.value = await api("/releases");
    candidates.value = admin.value ? await api<ReleaseCandidate[]>("/releases/candidates") : [];
    const kept = selected.value.filter((id) => eligible.value.some((c) => c.id === id));
    selected.value = kept.length ? kept : eligible.value.map((c) => c.id);
  } catch (e) {
    error.value = (e as Error).message;
    toast(error.value, true);
  } finally { loading.value = false; }
}
function startPublish() {
  rollback.value = null;
  rollbackPreview.value = null;
  name.value = `知识库 · ${new Date().toLocaleDateString("zh-CN")}`;
  notes.value = "";
  useException.value = false;
  exceptionReason.value = "";
  publishOpen.value = true;
}
async function startRollback(row: Release) {
  if (busy.value || processing.value) return;
  busy.value = true;
  try {
    rollbackPreview.value = await api("/releases/" + row.id + "/rollback-preview");
    rollback.value = row;
    name.value = ("回退至 " + row.name).slice(0, 120);
    notes.value = "";
    publishOpen.value = true;
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}
async function publish() {
  if (busy.value || exceptionError.value) return;
  busy.value = true;
  try {
    await post("/releases", {
      name: name.value,
      notes: releaseNotes.value,
      revision_ids: rollback.value ? [] : selected.value,
      rollback_id: rollback.value?.id || null,
      expected_parent: rollbackPreview.value?.parent_id,
    });
    publishOpen.value = false;
    selected.value = [];
    await load();
    await refresh();
    toast("发布任务已创建，正在生成并校验完整知识库");
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}
async function retry(id: string | null) {
  if (!id) return;
  busy.value = true;
  try {
    await post("/jobs/" + id + "/retry");
    await load();
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}
onMounted(() => {
  load();
  loadNonoka();
  window.addEventListener("desktop-local-changed", loadNonoka);
  timer = setInterval(() => {
    if (rows.value.some((r) => ["queued", "processing"].includes(r.status)))
      load();
  }, 2500);
});
onUnmounted(() => {
  clearInterval(timer);
  window.removeEventListener("desktop-local-changed", loadNonoka);
});
</script>
<template>
  <div class="page-heading">
    <div>
      <h1>共享与同步</h1>
      <p class="muted small-text">替换会先保存原库。要保留当前库的改动，可选择合并到本机。</p>
    </div>
    <button class="button" @click="load">
      <Icon name="refresh" :size="17" />刷新
    </button>
  </div>
  <section v-if="latest" class="panel team-version">
    <h2>当前版本 · {{latest.name}}</h2>
    <p>{{ latest.count }} 个词条 · {{ latest.report.delta?.length || 0 }} 项变化</p>
    <div v-if="latest.status === 'ready'" class="team-downloads">
      <button
        type="button"
        class="button primary"
        :disabled="!!nonokaBusyId || !!nonokaBlocker(latest)"
        :title="nonokaBlocker(latest) || undefined"
        @click="syncReleaseToNonoka(latest)"
      >
        <Icon name="refresh" :size="16" />
        {{ nonokaBusyId === latest.id ? "正在替换到 Nonoka…" : "一键替换到本机 Nonoka" }}
      </button>
      <button v-if="canMerge(latest)" type="button" class="button"
        :disabled="!!nonokaBusyId" @click="mergeRelease = latest">
        <Icon name="merge" :size="16" />合并到本机
      </button>
      <span v-if="nonokaBlocker(latest)" class="muted small-text">{{ nonokaBlocker(latest) }}</span>
      <DownloadLink
        class="button"
        :class="{ primary: !!nonokaBlocker(latest) }"
        :path="knowledgePath(latest)" :sha256="latest.report.sha256">
        <Icon name="download" :size="16"/>{{ latest.report.distribution === 'independent-package' ? '校验并下载独立包' : '下载' + knowledgeLabel(latest) }}
      </DownloadLink>
      <DownloadLink v-if="latest.report.nonoka_ready" class="button"
        :path="'/releases/'+latest.id+'/nonoka-bundle'" :sha256="latest.report.nonoka_bundle_sha256">
        <Icon name="download" :size="16"/>下载 Nonoka 知识库包
      </DownloadLink>
    </div>
    <div v-if="nonokaStatus" class="nonoka-bar">
      <div class="nonoka-bar-info">
        <span class="badge" :class="nonokaStatus.hasLiveDb ? 'approved' : 'needs_changes'">
          本机 Nonoka · {{ nonokaStatus.activeLabel || (nonokaStatus.hasLiveDb ? "个人知识库" : "未找到知识库") }}
        </span>
        <span v-if="nonokaStatus.hasUnsavedEdits" class="badge pending">有未同步改动</span>
      </div>
      <div class="tools">
        <button
          v-if="hasPersonalSlot && nonokaStatus.active !== 'personal'"
          type="button"
          class="button small"
          :disabled="!!nonokaBusyId"
          @click="restorePersonalSlot"
        >
          {{ nonokaBusyId === "__personal__" ? "切换中…" : "切回个人库" }}
        </button>
        <button type="button" class="text-button" @click="go('local')">
          管理知识库
        </button>
      </div>
    </div>
    <PackageCheck v-if="latest.report.distribution === 'independent-package'" :versions="rows" :latest="latest" />
  </section>
  <p v-if="error" class="form-error" role="alert">{{ error }}</p>
  <p v-if="processing" class="callout" role="status">正在生成发布包…</p>
  <section v-if="admin" class="panel release-candidates">
    <div class="panel-heading">
      <div>
        <h2>
          待发布变更 <span class="count-chip">{{ candidates.length }}</span>
        </h2>
      </div>
      <button
        class="button primary"
        :disabled="!selected.length || busy || loading || processing || !!error"
        @click="startPublish"
      >
        <Icon name="plus" :size="17" />创建发布 · {{ selected.length }}
      </button>
    </div>
    <div v-if="candidates.length" class="content-pad">
      <label class="checkbox-label"
        ><input
          type="checkbox"
          :checked="eligible.length > 0 && selected.length === eligible.length"
          :disabled="!eligible.length || busy || loading"
          @change="
            selected = ($event.target as HTMLInputElement).checked
              ? eligible.map((c) => c.id)
              : []
          "
        />选择全部可发布变更（{{ eligible.length }}）</label
      >
      <div class="candidate-grid">
        <div v-for="item in candidates" :key="item.id" class="candidate-item" :class="{ blocked: item.blockers.length }"
          ><input :checked="selected.includes(item.id)" :disabled="!!item.blockers.length || busy || loading" :aria-label="'选择 ' + item.title" @change="selectCandidate(item, ($event.target as HTMLInputElement).checked)" type="checkbox" /><span
            ><strong>{{ item.title }}</strong
            ><small
              >{{ labels[item.category] }} · v{{ item.number
              }}<span v-if="item.group_id"> · 关联变更组</span></small
            ></span
          ><span
            class="badge"
            :class="item.operation === 'delete' ? 'rejected' : 'approved'"
            >{{ item.operation === "delete" ? "拟删除" : "已通过" }}</span
          ><StructuredPushSummary v-if="item.push_summary" :summary="item.push_summary" compact />
          <div v-if="item.blockers.length" class="candidate-blockers"><p v-for="reason in item.blockers" :key="reason">{{ reason }}</p>
            <button class="text-button" @click="go('review', item.entry_id, item.group_id ? 'group_id=' + item.group_id : '')">处理此项 <Icon name="arrow" :size="14" /></button>
            <button v-for="related in item.related.filter(r => r.status !== 'approved')" :key="related.id" class="text-button" @click="go('review', related.entry_id, 'group_id=' + item.group_id)">审核 {{ related.title }}</button>
          </div></div
        >
      </div>
    </div>
    <div v-else class="empty-small">
      {{ loading ? '正在检查发布条件…' : '暂无待发布变更' }}
      <button v-if="!loading" class="text-button" @click="go('entries', 'pending')">前往审核</button>
    </div>
  </section>
  <div class="section-heading">
    <h2>历史发布</h2>
    <span class="muted">{{ rows.length }} 个版本</span>
  </div>
  <div v-if="!rows.length" class="panel empty-state">
    <Icon name="download" :size="36" />
    <h3>还没有发布版本</h3>
  </div>
  <article
    v-for="row in rows"
    :key="row.id"
    class="panel release-card"
    :class="{ rollback: row.rollback_of }"
  >
    <div class="release-icon">
      <Icon :name="row.rollback_of ? 'refresh' : 'book'" :size="21" />
    </div>
    <div class="release-body">
      <div class="release-title">
        <h2>{{ row.name }}</h2>
        <code v-if="row.status === 'ready' && row.report.sha256 && repeatedNames.has(row.name)"
          class="release-id muted" :title="row.id">{{ row.id.slice(0, 8) }}</code>
        <span v-if="row.current && row.status === 'ready'" class="tag current">
          <Icon name="check" :size="14" />当前正式版本
        </span>
        <span v-else class="badge" :class="row.status">{{ labels[row.status] }}</span>
        <span v-if="row.rollback_of" class="tag rollback-tag">回退版本</span>
      </div>
      <details v-if="row.status === 'ready' && row.report.sha256" class="package-info">
        <summary class="release-meta">
          <span>{{ row.count }} 条知识</span>
          <span v-if="row.report.files != null">{{ row.report.files }} 个文件</span>
          <span v-if="row.report.delta">{{ row.report.delta.length }} 项变更</span>
          <span class="release-toggle">版本详情<Icon name="chevron" :size="14" /></span>
        </summary>
        <div class="release-detail">
          <dl>
            <dt>创建时间</dt>
            <dd><time :datetime="row.created_at">{{ localCreatedAt.format(new Date(row.created_at)) }}</time>（本地）</dd>
            <dt>版本号</dt><dd class="release-id">{{ row.id }}</dd>
            <template v-if="row.parent_id">
              <dt>上一版本</dt><dd class="release-id">{{ row.parent_id }}</dd>
            </template>
            <dt>校验方式</dt>
            <dd>
              {{ row.report.native ? "原生回读通过" : "兼容规则校验" }}
              <template v-if="row.profile"> · {{ row.profile }}</template>
              <template v-if="row.report.native?.engine"> · {{ row.report.native.engine }}</template>
            </dd>
            <dt>SHA-256</dt><dd><code>{{ row.report.sha256 }}</code></dd>
            <template v-if="row.report.nonoka_bundle_sha256">
              <dt>Nonoka 包 SHA-256</dt><dd><code>{{ row.report.nonoka_bundle_sha256 }}</code></dd>
            </template>
          </dl>
          <p v-if="row.report.native?.style_migrations?.length" class="callout">
            需人工核对风格迁移 · {{ row.report.native.style_migrations.join("、") }}
          </p>
          <div v-if="!row.current && (row.report.nonoka_ready || (admin && row.report.distribution === 'independent-package'))" class="team-downloads">
            <DownloadLink v-if="admin && row.report.distribution === 'independent-package'" class="button small" :path="knowledgePath(row)" :sha256="row.report.sha256">校验并下载此版本</DownloadLink>
            <DownloadLink v-if="row.report.nonoka_ready" class="button small" :path="'/releases/'+row.id+'/nonoka-bundle'" :sha256="row.report.nonoka_bundle_sha256">下载 Nonoka 包</DownloadLink>
          </div>
          <ul v-if="row.report.delta?.length" class="release-changes" aria-label="版本变更">
            <li v-for="d in row.report.delta" :key="d.revision_id">
              <span>{{ labels[d.operation] || d.operation }}</span>{{ d.path }}
            </li>
          </ul>
        </div>
      </details>
      <div v-else class="release-meta">
        <span>{{ date(row.created_at) }}</span>
        <span>{{ row.count }} 条知识</span>
        <span v-if="row.report.files != null">{{ row.report.files }} 个文件</span>
        <code>{{ row.id.slice(0, 8) }}</code>
      </div>
      <p v-if="row.notes">{{ row.notes }}</p>
      <div v-if="row.report.errors?.length" class="form-error">
        <p v-for="error in row.report.errors" :key="error">{{ error }}</p>
      </div>
      <p v-if="row.report.native_import_requires_compat_tool" class="small-text muted">
        此版本需要专用兼容工具
      </p>
      <p v-else-if="row.status === 'ready' && !row.current && nonokaBlocker(row)" class="small-text muted">
        {{ nonokaBlocker(row) }}
      </p>
      <details v-if="row.report.warnings?.length" class="release-warnings">
        <summary>{{ row.report.warnings.length }} 项兼容提示</summary>
        <p v-for="warning in row.report.warnings" :key="warning">
          {{ warning }}
        </p>
      </details>
    </div>
    <div v-if="admin || row.status === 'ready'" class="release-actions"
      :class="{ 'with-replacement': row.status === 'ready' }">
      <template v-if="row.status === 'ready'">
        <button
          type="button"
          class="button primary small"
          :disabled="!!nonokaBusyId || !!nonokaBlocker(row)"
          :title="nonokaBlocker(row) || undefined"
          @click="syncReleaseToNonoka(row)"
        >
          <Icon name="refresh" :size="15" />
          {{ nonokaBusyId === row.id ? "替换中…" : "替换到本机 Nonoka" }}
        </button>
        <DownloadLink
          class="button small"
          :class="{ primary: !!nonokaBlocker(row) }"
          :path="admin ? '/releases/' + row.id + '/download' : knowledgePath(row)"
          :sha256="row.report.sha256"
        >
          <Icon name="download" :size="15" />{{ knowledgeLabel(row) }}
        </DownloadLink>
        <div v-if="admin || canMerge(row)" class="release-management">
          <button v-if="canMerge(row)" type="button" class="text-button"
            :disabled="!!nonokaBusyId" @click="mergeRelease = row">
            <Icon name="merge" :size="15" />合并到本机
          </button>
          <DownloadLink v-if="admin" class="text-button" :path="'/releases/' + row.id + '/download?archive=true'">
            审核归档
          </DownloadLink>
          <button v-if="admin && !row.current" class="text-button" :disabled="busy || processing || loading" @click="startRollback(row)">
            回退到此版本
          </button>
        </div>
      </template>
      <template v-else-if="row.status === 'failed'">
        <button
          class="button"
          :disabled="busy || !row.job_id"
          @click="retry(row.job_id)"
        >
          重试生成
        </button>
        <span v-if="!row.job_id" class="muted small-text">任务记录缺失</span>
      </template>
      <span v-else class="muted">正在生成…</span>
    </div>
  </article>
  <LocalKnowledgeDialog
    v-if="mergeRelease"
    :team="mergeRelease"
    :merge="true"
    :current="true"
    @applied="toast"
    @close="mergeRelease = null"
  />
  <Modal
    v-if="publishOpen"
    :title="rollback ? '回退正式知识库' : '创建发布版本'"
    @close="!busy && (publishOpen = false)"
    ><form @submit.prevent="publish">
      <template v-if="rollback && rollbackPreview">
        <div class="callout">
          请核对恢复到「{{ rollback.name }}」的 {{ rollbackPreview.items.length }} 项变化。
          <span v-if="rollbackPreview.compensating">
            确认后将创建补偿修订并重新校验发布。历史版本保持不变，内容不会发往原生共享服务。
          </span>
          <span v-else>将沿用旧版回退流程，生成新的兼容包。</span>
        </div>
        <section class="rollback-items" aria-label="撤销差异">
          <details v-for="item in rollbackPreview.items" :key="item.entry_id" :open="item.operation === 'deleted'">
            <summary>
              {{ labels[item.operation] }} · {{ item.path }}
              <span v-if="item.native_extras_changed">
                · {{ item.before === item.after ? "正文未变，" : "" }}{{ item.operation === "deleted"
                  ? "一并删除误听词和内部关系" : "按历史版本恢复误听词和内部关系" }}
              </span>
            </summary>
            <strong>当前内容</strong><pre>{{ item.before || '无' }}</pre>
            <template v-if="!item.native_extras_changed || item.before !== item.after">
              <strong>恢复后</strong><pre>{{ item.after || '无' }}</pre>
            </template>
          </details>
        </section>
      </template>
      <label>版本名称<input v-model="name" required maxlength="120" /></label
      ><label
        >发布说明<textarea
          v-model="notes"
          :required="!!rollback"
          :aria-label="rollback ? '回退原因' : '发布说明'"
          rows="3"
          :placeholder="rollback ? '回退原因' : '变更内容'"
        ></textarea>
      </label>
      <template v-if="hasStructuredPush">
        <label class="checkbox-label">
          <input type="checkbox" v-model="useException" :disabled="busy" />
          共享例外 · 允许证据不足的本机投稿随本次版本发布
        </label>
        <label v-if="useException">
          共享例外理由（将写入发布说明）
          <input v-model="exceptionReason" required maxlength="200" :disabled="busy" placeholder="说明核对依据，最多 200 字" />
          <small v-if="exceptionError && exceptionReason" class="form-error" role="alert">{{ exceptionError }}</small>
        </label>
      </template>
      <FormValidation />
      <ul v-if="!rollback" class="confirmation-list">
        <li
          v-for="item in candidates.filter((c) => selected.includes(c.id))"
          :key="item.id"
        >
          {{ item.path }}<span>v{{ item.number }}</span>
          <StructuredPushSummary v-if="item.push_summary" :summary="item.push_summary" />
        </li>
      </ul>
      <div class="modal-actions">
        <button type="button" class="button" @click="publishOpen = false">
          取消</button
        ><button class="button primary" :disabled="busy || !!exceptionError">
          {{ rollback ? "确认回退并生成版本" : "确认并生成发布包" }}
        </button>
      </div>
    </form></Modal
  >
</template>

<style scoped>
.confirmation-list li:has(.push-summary) { flex-wrap: wrap; }
.confirmation-list .push-summary, .candidate-item .push-summary { margin: 0; }
.rollback-items {max-height:36vh; overflow:auto; overflow-wrap:anywhere;}
.rollback-items summary {padding:12px 0;}
.rollback-items pre {white-space:pre-wrap; font:inherit; margin:6px 0 12px; color:var(--ink-2);}
.team-version {padding:20px; margin-bottom:20px; overflow-wrap:anywhere;}
.team-downloads {display:flex; align-items:center; flex-wrap:wrap; gap:10px; margin:12px 0;}
.nonoka-bar {display:flex; align-items:center; justify-content:space-between; gap:12px; flex-wrap:wrap; margin-top:14px; padding-top:12px; border-top:1px solid var(--line-1);}
.nonoka-bar-info {display:flex; align-items:center; gap:12px; flex-wrap:wrap;}
.team-version p {margin:9px 0; line-height:1.65; color:var(--ink-2);}
.package-info summary {
  width: fit-content;
}
.release-toggle {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  margin-left: 4px;
  color: var(--brand-600);
  font-weight: 500;
}
.package-info summary:hover .release-toggle {color:var(--brand-800);}
.release-toggle svg {transform:rotate(90deg); transition:transform .15s ease;}
.package-info[open] .release-toggle svg {transform:rotate(90deg) scaleX(-1);}
.release-detail {
  margin-top: 12px;
  padding-top: 12px;
  border-top: 1px solid var(--line-1);
  font-size: var(--text-sm);
}
.release-detail dl {
  display: grid;
  grid-template-columns: max-content minmax(0,1fr);
  align-items: baseline;
  gap: 6px 16px;
  margin: 0;
}
.release-detail dt {color:var(--ink-3);}
.release-detail dd {margin:0;}
.release-id, .release-detail code {
  font: var(--text-xs)/1.6 var(--font-mono);
  white-space: normal;
  overflow-wrap: anywhere;
  user-select: all;
}
.release-changes {
  max-height: min(32vh, 276px);
  overflow-y: auto;
  margin: 12px 0 0;
  padding: 4px 12px;
  list-style: none;
  border-radius: var(--r-sm);
  background: var(--surface-2);
}
.release-changes li {display:flex; gap:12px; padding:6px 0;}
.release-changes li + li {border-top:1px solid var(--line-1);}
.release-changes li span {flex:0 0 auto; min-width:3em; color:var(--ink-3);}
@container release (max-width: 480px) {
  .release-detail dl {grid-template-columns:1fr; gap:2px;}
  .release-detail dt {font-size:var(--text-xs);}
  .release-detail dt:not(:first-child) {margin-top:6px;}
}
</style>
