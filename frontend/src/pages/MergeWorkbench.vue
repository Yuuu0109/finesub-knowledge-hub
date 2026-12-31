<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import { api, post, labels, type MergeSession, type MergeUnit } from "../api";
import { useApp } from "../context";
import FormValidation from "../components/FormValidation.vue";
import NonokaExtract from "../components/NonokaExtract.vue";
import { desktop } from "../transport";
import { redactDefaultServer } from "../server";
import {
  formatLLMSummary,
  getLocalConfig,
  getMergeRunnerState,
  openDesktopTools,
  startMergeRunner,
  stopMergeRunner,
  subscribeMergeProgress,
  type LocalConfigView,
  type MergeRunnerState,
} from "../desktopLocal";
import Icon from "../components/Icon.vue";
import Modal from "../components/Modal.vue";

const { settings, go, toast } = useApp();
// Older team servers predate these two eligibility flags.
type WorkUnit = MergeUnit & { needs_manual_review?: boolean; can_auto_approve?: boolean };
type UnitFilter = "manual" | "model" | "ready" | "all";
const sessions = ref<MergeSession[]>([]);
const active = ref<MergeSession | null>(null);
const units = ref<WorkUnit[]>([]);
const bucketFilter = ref("all");
const unitFilter = ref<UnitFilter>("all");
const busy = ref(false);
const error = ref("");

const newName = ref("");
const sourceLabel = ref("");
const sourceContributor = ref("");
const sourceCategory = ref<"common" | "streamer" | "style">("common");
const sourceTrust = ref<"team_package" | "member_library" | "untrusted_external">("member_library");
const sourceFile = ref<File | null>(null);
const fileInput = ref<HTMLInputElement | null>(null);

const editing = ref<MergeUnit | null>(null);
const draftText = ref("");
const splitting = ref<MergeUnit | null>(null);
const splitTitles = ref<Record<string, string>>({});
const splitError = ref("");
const titleHint = computed(() => {
  const titles = Object.values(splitTitles.value).map((t) => t.trim().toLowerCase());
  if (titles.some((t) => !t)) return "请为每个来源填写词条名";
  if (new Set(titles).size !== titles.length) return "各来源的词条名须不同，可以保留一个原名";
  return "";
});
const runnerProvider = ref<"codex" | "agy" | "openai_compat" | "gemini">("codex");
const localConfig = ref<LocalConfigView | null>(null);
const runnerState = ref<MergeRunnerState | null>(null);
const runnerBusy = ref(false);
let unsubscribeProgress: (() => void) | undefined;

const llmSummary = computed(() => formatLLMSummary(localConfig.value?.llm));
const activeRunHere = computed(
  () => !!runnerState.value?.running && runnerState.value.sessionId === active.value?.id,
);
const showRunStatus = computed(
  () => !!runnerState.value && runnerState.value.sessionId === active.value?.id && (runnerState.value.running || !!runnerState.value.message || !!runnerState.value.error),
);

function stage(unit: WorkUnit) {
  if (unit.status === "committed" || unit.status === "skipped") return "done";
  if (unit.status === "open" && ["pending", "leased"].includes(unit.ai_status)) return "model";
  const proposal = unit.ai_proposal;
  const needsReview = unit.needs_manual_review ?? (
    unit.conflicts.some((c) => c.kind === "entity" || c.kind === "absorption") ||
    (!proposal?.reviewed_by && (proposal?.unresolved_choices?.length ||
      (unit.bucket === "entity_ambiguity" && proposal?.entity_decision?.verdict !== "same_entity")))
  );
  return unit.status === "ready" && !needsReview ? "ready" : "manual";
}
function canApprove(unit: WorkUnit) {
  return stage(unit) === "ready" && (unit.can_auto_approve ??
    (unit.ai_status === "not_needed" || unit.ai_status === "completed"));
}
function stateLabel(unit: WorkUnit) {
  switch (stage(unit)) {
    case "model": return unit.ai_status === "leased" ? "模型处理中" : "待模型处理";
    case "manual": return unit.ai_status === "failed" ? "模型处理失败，待确认" : "待人工确认";
    case "ready": return canApprove(unit) ? "已就绪" : "需提交审核";
    case "done": return unit.status === "committed" ? "已提交" : "已跳过";
  }
}
function conflictsFor(unit: WorkUnit): MergeUnit["conflicts"] {
  const choices = unit.ai_proposal?.unresolved_choices;
  return stage(unit) === "manual" && Array.isArray(choices) && choices.length ? choices : unit.conflicts;
}
function sessionLabel(session: MergeSession) {
  if (session.status === "committed") return "已提交";
  if (session.status === "partially_committed") return "部分已提交";
  if (session.stats.unit_status?.open) return "待处理";
  if (session.stats.unit_status?.ready || session.status === "ready") return "待提交";
  return labels[session.status] || "处理中";
}
const groups = computed(() => {
  const result: Record<ReturnType<typeof stage>, WorkUnit[]> = { manual: [], model: [], ready: [], done: [] };
  for (const unit of units.value) {
    if (bucketFilter.value === "all" || unit.bucket === bucketFilter.value) result[stage(unit)].push(unit);
  }
  return result;
});
const filters = computed(() => [
  { id: "all", label: "全部", count: Object.values(groups.value).reduce((n, group) => n + group.length, 0) },
  { id: "manual", label: "待确认", count: groups.value.manual.length },
  { id: "model", label: "待模型处理", count: groups.value.model.length },
  { id: "ready", label: "已就绪", count: groups.value.ready.length },
] as const);
const filteredUnits = computed(() => unitFilter.value === "all"
  ? Object.values(groups.value).flat()
  : groups.value[unitFilter.value]);
const readyUnits = computed(() => filteredUnits.value.filter((u) => stage(u) === "ready"));
const directUnits = computed(() => readyUnits.value.filter(canApprove));
const categories = computed(() =>
  ["pure_new", "additive_clean", "field_conflict", "entity_ambiguity", "unstructured_note"]
    .filter((key) => active.value?.stats.buckets[key]),
);
const pendingAiCount = computed(() =>
  units.value.filter((u) => u.status === "open" && ["pending", "leased", "failed"].includes(u.ai_status)).length,
);
const runnerCommand = computed(() => {
  if (!active.value) return "";
  const origin = location.origin.startsWith("http") ? location.origin : "http://127.0.0.1:8765";
  const team = settings.value.slug || "default";
  return `python scripts/local_runner.py cloud-sync --server ${origin} --team ${team} --session ${active.value.id} --provider ${runnerProvider.value}`;
});

async function loadSessions() {
  busy.value = true;
  error.value = "";
  try {
    sessions.value = await api<MergeSession[]>("/merge-sessions");
    if (active.value) {
      const updated = sessions.value.find((s) => s.id === active.value!.id);
      if (updated) await openSession(updated.id);
    } else if (sessions.value.length) {
      await openSession(sessions.value[0].id);
    }
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}

async function openSession(id: string) {
  busy.value = true;
  error.value = "";
  try {
    const res = await api<{ session: MergeSession; items: WorkUnit[] }>(`/merge-sessions/${id}/units`);
    if (active.value?.id !== id || res.session.status === "committed") {
      clearSource();
      bucketFilter.value = "all";
      unitFilter.value = "all";
    }
    active.value = res.session;
    units.value = res.items;
    if (!categories.value.includes(bucketFilter.value)) bucketFilter.value = "all";
    if (!filteredUnits.value.length) unitFilter.value = "all";
    const index = sessions.value.findIndex((s) => s.id === id);
    if (index !== -1) sessions.value[index] = res.session;
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}

async function createSession() {
  if (!newName.value.trim()) return;
  busy.value = true;
  try {
    const created = await post<MergeSession>("/merge-sessions", { name: newName.value.trim() });
    newName.value = "";
    sessions.value.unshift(created);
    await openSession(created.id);
    toast("已新建汇总任务");
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}

function clearSource() {
  sourceLabel.value = "";
  sourceContributor.value = "";
  sourceCategory.value = "common";
  sourceTrust.value = "member_library";
  sourceFile.value = null;
  if (fileInput.value) fileInput.value.value = "";
}

function useExtractedSource(file: File) {
  if (!active.value || active.value.status === "committed") return;
  if (sourceFile.value) clearSource();
  sourceFile.value = file;
  sourceLabel.value ||= "本机知识库";
  sourceTrust.value = "member_library";
  toast("已选好文件，尚未上传");
}

function pickFile(e: Event) {
  const input = e.target as HTMLInputElement;
  const file = input.files?.[0];
  if (!file) return;
  sourceFile.value = file;
  sourceLabel.value = file.name.replace(/\.[^.]+$/, "").slice(0, 160);
  sourceContributor.value = "";
  sourceCategory.value = "common";
  sourceTrust.value = "member_library";
}

async function uploadSource() {
  if (!active.value || !sourceFile.value || !sourceLabel.value.trim()) return;
  busy.value = true;
  try {
    const form = new FormData();
    form.append("label", sourceLabel.value.trim());
    form.append("contributor_name", sourceContributor.value.trim());
    form.append("category", sourceCategory.value);
    form.append("trust_tier", sourceTrust.value);
    form.append("file", sourceFile.value);
    const res = await api(`/merge-sessions/${active.value.id}/sources`, { method: "POST", body: form });
    clearSource();
    await post(`/merge-sessions/${active.value.id}/index`);
    toast(`已上传并整理 ${res.docs} 个词条`);
    await openSession(active.value.id);
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}

async function runIndex() {
  if (!active.value) return;
  busy.value = true;
  try {
    await post(`/merge-sessions/${active.value.id}/index`);
    await openSession(active.value.id);
    toast("已重新整理");
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}

function openEditor(unit: MergeUnit) {
  editing.value = unit;
  draftText.value = unit.final_content || unit.deterministic_draft || "";
}

function splitSources(unit: MergeUnit) {
  // Only independent sources with the same path can be safely disambiguated here.
  const sources = unit.candidates?.flatMap((candidate) => candidate.sources || []) || [];
  if (sources.length < 2 || !sources.every((s) => s.source_id && s.title && s.raw_path && s.raw_path === sources[0]?.raw_path))
    return [];
  return new Set(sources.map((s) => s.source_id)).size === sources.length ? sources : [];
}

function openSplit(unit: MergeUnit) {
  splitError.value = "";
  splitTitles.value = Object.fromEntries(splitSources(unit).map((s) => [s.source_id, s.title]));
  splitting.value = unit;
}

async function saveUnit(action: "skip" | "edit" | "split", unit?: MergeUnit) {
  const target = action === "split" ? splitting.value : unit || editing.value;
  if (!active.value || !target || busy.value || (action === "split" && titleHint.value)) return;
  busy.value = true;
  try {
    await api(`/merge-sessions/${active.value.id}/units/${target.id}/resolve`, {
      method: "PATCH",
      body: JSON.stringify({
        action,
        content: action === "edit" ? draftText.value : undefined,
        split_titles: action === "split"
          ? Object.fromEntries(Object.entries(splitTitles.value).map(([id, title]) => [id, title.trim()]))
          : undefined,
      }),
    });
    editing.value = null;
    if (action === "split") {
      splitting.value = null;
      bucketFilter.value = "all";
      toast("已按来源拆分，请核对各词条");
    }
    await openSession(active.value.id);
  } catch (e) {
    if (action === "split") splitError.value = (e as Error).message;
    else toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}

async function commitReady(autoApprove: boolean) {
  const targets = autoApprove ? directUnits.value : readyUnits.value;
  if (!active.value || busy.value || !targets.length) return;
  busy.value = true;
  try {
    const res = await post<{ created: number; approved?: number }>(
      `/merge-sessions/${active.value.id}/commit`,
      {
        unit_ids: targets.map((u) => u.id),
        auto_approve: autoApprove,
      },
    );
    toast(autoApprove ? `已通过 ${res.approved ?? res.created} 项，待发布` : `已提交 ${res.created} 项至待审核`);
    await openSession(active.value.id);
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}

async function copyRunnerCmd() {
  try {
    await navigator.clipboard.writeText(runnerCommand.value);
    toast("已复制本机执行命令");
  } catch {
    toast("复制失败，请手动选中复制", true);
  }
}

async function loadDesktopLocal() {
  if (!desktop) return;
  try {
    const [cfg, st] = await Promise.all([getLocalConfig(), getMergeRunnerState()]);
    localConfig.value = cfg;
    runnerState.value = st;
  } catch {}
}

async function startLocalMerge() {
  if (!desktop || !active.value || runnerBusy.value) return;
  runnerBusy.value = true;
  try {
    runnerState.value = await startMergeRunner(active.value.id);
  } catch (e) {
    toast(e instanceof Error ? e.message : String(e), true);
  } finally {
    runnerBusy.value = false;
  }
}

async function stopLocalMerge() {
  if (!desktop) return;
  try {
    runnerState.value = await stopMergeRunner();
  } catch (e) {
    toast(e instanceof Error ? e.message : String(e), true);
  }
}

onMounted(() => {
  loadSessions();
  if (desktop) {
    loadDesktopLocal();
    window.addEventListener("desktop-model-changed", loadDesktopLocal);
    unsubscribeProgress = subscribeMergeProgress((st) => {
      const wasRunning = !!runnerState.value?.running;
      runnerState.value = st;
      if (wasRunning && !st.running && active.value && st.sessionId === active.value.id) {
        void openSession(active.value.id);
      }
    });
  }
});

onUnmounted(() => {
  unsubscribeProgress?.();
  if (desktop) window.removeEventListener("desktop-model-changed", loadDesktopLocal);
});
</script>

<template>
  <section class="merge-workbench">
    <div class="page-heading">
      <h1>多源汇总</h1>
      <div class="tools">
        <NonokaExtract
          v-if="desktop"
          :disabled="busy"
          :allow-merge="!!active && active.status !== 'committed'"
          @use="useExtractedSource"
        />
        <button class="button" :disabled="busy" @click="loadSessions">
          <Icon name="refresh" :size="16" />刷新
        </button>
        <button class="button" @click="go('quick')">待审核</button>
        <button class="button" @click="go('releases')">发布版本</button>
      </div>
    </div>

    <p v-if="error" class="form-error" role="alert">{{ error }}</p>

    <div class="merge-grid">
      <aside class="panel merge-sessions">
        <div class="panel-heading"><h2>汇总任务</h2></div>
        <form class="inline-form" @submit.prevent="createSession">
          <input v-model="newName" required maxlength="160" aria-label="任务名称" placeholder="任务名称" :disabled="busy" />
          <button class="button small" :disabled="busy">新建</button>
          <FormValidation />
        </form>
        <div class="session-list">
          <button
            v-for="s in sessions"
            :key="s.id"
            class="session-item"
            :disabled="busy"
            :class="{ active: active?.id === s.id }"
            @click="openSession(s.id)"
          >
            <strong>{{ s.name }}</strong>
            <small class="muted">{{ sessionLabel(s) }} · {{ s.sources.length }} 份资料</small>
          </button>
          <p v-if="!sessions.length" class="empty-small">暂无汇总任务</p>
        </div>
      </aside>

      <div v-if="active" class="merge-main">
        <section class="panel block">
          <div class="panel-heading">
            <h2>{{ active.name }}</h2>
            <div v-if="active.sources.length && active.status !== 'committed'" class="tools">
              <button class="button small" :disabled="busy" @click="runIndex">
                重新整理
              </button>
            </div>
          </div>

          <form v-if="active.status !== 'committed'" class="source-form" @submit.prevent="uploadSource">
            <div class="source-file">
              <label class="file-picker" :class="{ disabled: busy }">
                <span class="file-picker-btn">选择文件</span>
                <span class="file-picker-name" :class="{ filled: !!sourceFile }">
                  {{ sourceFile ? sourceFile.name : "未选择文件" }}
                </span>
                <input
                  ref="fileInput"
                  type="file"
                  accept=".zip,.md,.txt,.csv,.tsv"
                  aria-label="选择来源文件"
                  :disabled="busy"
                  @change="pickFile"
                />
              </label>
              <button v-if="sourceFile" type="button" class="icon-button" aria-label="移除文件" title="移除文件" :disabled="busy" @click="clearSource">
                <Icon name="close" :size="16" />
              </button>
            </div>
            <template v-if="sourceFile">
              <input v-model="sourceLabel" required maxlength="160" aria-label="来源名称" placeholder="来源名称" :disabled="busy" />
              <select v-model="sourceTrust" aria-label="资料来源" :disabled="busy">
                <option value="member_library">个人知识库</option>
                <option value="team_package">团队知识库</option>
                <option value="untrusted_external">外部资料</option>
              </select>
            </template>
            <button class="button primary" :disabled="busy || !sourceFile || !sourceLabel.trim()">
              <Icon name="upload" :size="15" />上传到团队
            </button>
            <details v-if="sourceFile" class="source-options">
              <summary>更多选项</summary>
              <div class="tools">
                <input v-model="sourceContributor" maxlength="80" aria-label="提供者" placeholder="提供者" :disabled="busy" />
                <select v-model="sourceCategory" aria-label="默认分类" :disabled="busy">
                  <option value="common">通用知识</option>
                  <option value="streamer">主播档案</option>
                  <option value="style">翻译风格</option>
                </select>
              </div>
            </details>
            <FormValidation />
          </form>

          <div v-if="active.sources.length" class="source-tags">
            <span v-for="src in active.sources" :key="src.id" class="tag">
              {{ src.label }}
            </span>
          </div>
        </section>

        <section v-if="pendingAiCount || showRunStatus" class="panel block runner-box">
          <template v-if="desktop">
            <div class="runner-head">
              <div class="runner-title">
                <strong>本机模型汇总 · 待处理 {{ pendingAiCount }} 项</strong>
                <span class="muted small-text mono-inline">{{ llmSummary }}</span>
              </div>
              <div class="tools">
                <button type="button" class="button small" :disabled="activeRunHere" @click="openDesktopTools">
                  模型设置
                </button>
                <button
                  v-if="activeRunHere"
                  type="button"
                  class="button small"
                  @click="stopLocalMerge"
                >
                  停止汇总
                </button>
                <button
                  v-else
                  type="button"
                  class="button primary small"
                  :disabled="busy || runnerBusy || !pendingAiCount || !!runnerState?.running"
                  @click="startLocalMerge"
                >
                  {{ runnerBusy ? "启动中…" : "开始本机汇总" }}
                </button>
              </div>
            </div>

            <div v-if="showRunStatus && runnerState" class="runner-status" role="status">
              <div class="runner-progress-row">
                <span v-if="runnerState.running" class="spinner"></span>
                <span>{{ runnerState.message }}</span>
                <span v-if="runnerState.completed || runnerState.failed || runnerState.repaired" class="runner-counts muted small-text">
                  完成 {{ runnerState.completed }} 项
                  <template v-if="runnerState.repaired"> · 自动修正 {{ runnerState.repaired }} 项</template>
                  <template v-if="runnerState.failed"> · 失败 {{ runnerState.failed }} 项</template>
                </span>
              </div>
              <p v-if="runnerState.error" class="form-error" role="alert">{{ redactDefaultServer(runnerState.error) }}</p>
            </div>

          </template>
          <details v-else class="cli-fallback">
            <summary>使用本机模型汇总（{{ pendingAiCount }} 项）</summary>
            <div class="runner-head cli-row">
              <select v-model="runnerProvider" aria-label="模型提供方">
                <option value="codex">Codex CLI（订阅额度）</option>
                <option value="agy">Antigravity CLI（订阅额度）</option>
                <option value="openai_compat">本地 API Key（OpenAI 兼容）</option>
                <option value="gemini">本地 API Key（Gemini）</option>
              </select>
              <button class="button small" @click="copyRunnerCmd">复制命令</button>
            </div>
            <code class="runner-cmd">{{ runnerCommand }}</code>
          </details>
        </section>

        <section v-if="units.length" class="panel block">
          <div class="unit-filters">
            <div role="group" aria-label="汇总状态" class="queue-tabs">
              <button v-for="f in filters" :key="f.id"
                :aria-pressed="unitFilter === f.id" :disabled="busy || !f.count" @click="unitFilter = f.id">
                {{ f.label }} <b>{{ f.count }}</b>
              </button>
            </div>
            <select v-if="categories.length > 1" v-model="bucketFilter" aria-label="汇总分类"
              :disabled="busy" @change="unitFilter = 'all'">
              <option value="all">全部分类</option>
              <option v-for="b in categories" :key="b" :value="b">{{ labels[b] }}（{{ active.stats.buckets[b] }}）</option>
            </select>
          </div>
          <div v-if="active.status !== 'committed' && readyUnits.length" class="tools unit-actions">
            <button class="text-button" :disabled="busy" @click="commitReady(false)">
              提交审核（{{ readyUnits.length }}）
            </button>
            <button v-if="directUnits.length" class="button primary" :disabled="busy" @click="commitReady(true)"
            >
              直接入库（{{ directUnits.length }}）
            </button>
          </div>

          <div v-if="!filteredUnits.length" class="empty-small">此分类下暂无内容</div>
          <article v-for="u in filteredUnits" :key="u.id" class="unit-card">
            <div class="unit-head">
              <div>
                <strong :title="u.target_path">{{ u.target_path.split("/").pop()?.replace(/\.md$/i, "") }}</strong>
                <span class="badge">{{ labels[u.bucket] || "其他" }}</span>
                <span :class="stage(u) === 'manual' ? 'badge needs_changes' : 'tag'">{{ stateLabel(u) }}</span>
              </div>
              <div class="tools" v-if="active.status !== 'committed' && u.status !== 'committed'">
                <button class="button small" :disabled="busy" @click="openEditor(u)">
                  {{ stage(u) === "manual" || stage(u) === "model" ? "人工核对" : "查看 / 编辑" }}
                </button>
                <button v-if="splitSources(u).length" class="button small" :disabled="busy" @click="openSplit(u)">
                  按来源拆分
                </button>
                <button v-if="u.status !== 'skipped'" class="text-button" :disabled="busy" @click="saveUnit('skip', u)">跳过</button>
              </div>
            </div>
            <ul v-if="(stage(u) === 'manual' || stage(u) === 'model') && conflictsFor(u).length" class="conflict-list">
              <li v-for="(c, idx) in conflictsFor(u)" :key="idx">
                <strong>{{ c.section }} · {{ c.key }}</strong>
                <span v-if="c.errors?.length">：{{ c.errors.join("；") }}</span>
                <span v-else-if="c.options?.length">：{{ c.options.map((o) => o.body).join(" / ") }}</span>
              </li>
            </ul>
            <details v-if="u.candidates?.[0]?.reasons?.length" class="unit-reasons muted small-text">
              <summary>查看原因</summary>
              <p v-for="reason in u.candidates[0].reasons" :key="reason">{{ reason }}</p>
            </details>
          </article>
        </section>
      </div>
    </div>

    <Modal v-if="splitting" title="按来源拆分" :busy="busy" @close="splitting = null">
      <form class="split-form" @input="splitError = ''" @submit.prevent="saveUnit('split')">
        <p class="callout">同名词条指向不同对象时，可以分别命名。拆分将按各来源原文重建词条，不会保留手动编辑的内容。</p>
        <label v-for="source in splitSources(splitting)" :key="source.source_id">
          {{ source.code }} · {{ source.label }}
          <input v-model="splitTitles[source.source_id]" required maxlength="120" :disabled="busy" placeholder="填写词条名" />
        </label>
        <p v-if="titleHint" class="small-text muted" role="status">{{ titleHint }}</p>
        <p v-if="splitError" class="form-error" role="alert">{{ splitError }}</p>
        <div class="modal-actions">
          <button class="button" type="button" :disabled="busy" @click="splitting = null">取消</button>
          <button class="button primary" :disabled="busy || !!titleHint">确认拆分</button>
        </div>
      </form>
    </Modal>
    <Modal v-if="editing" :title="editing.target_path" :busy="busy" @close="editing = null">
      <ul v-if="conflictsFor(editing).length" class="conflict-list">
        <li v-for="(conflict, idx) in conflictsFor(editing)" :key="idx">
          <strong>{{ conflict.section }} · {{ conflict.key }}</strong>
          <p v-for="err in conflict.errors" :key="err">{{ err }}</p>
          <p v-for="(option, i) in conflict.options" :key="i">{{ option.body }}</p>
        </li>
      </ul>
      <textarea v-model="draftText" rows="16" class="mono-editor" aria-label="汇总正文"></textarea>
      <div class="modal-actions">
        <button class="button" :disabled="busy" @click="editing = null">取消</button>
        <button class="button primary" :disabled="busy || !draftText.trim()" @click="saveUnit('edit')">保存并确认</button>
      </div>
    </Modal>
  </section>
</template>

<style scoped>
.merge-grid { display: grid; grid-template-columns: 260px 1fr; gap: 18px; align-items: start; }
.merge-sessions { padding: 0; overflow: hidden; }
.inline-form { display: flex; flex-wrap: wrap; gap: 8px; padding: 12px; border-bottom: 1px solid var(--line-1); }
.inline-form input { flex: 1; min-width: 0; }
.inline-form .form-validation { flex-basis: 100%; }
.source-form .form-validation { grid-column: 1 / -1; }
.session-list { display: flex; flex-direction: column; }
.session-item { display: flex; flex-direction: column; align-items: flex-start; gap: 3px; width: 100%; padding: 12px 14px; border: 0; border-bottom: 1px solid var(--line-1); background: transparent; color: var(--ink-2); text-align: left; cursor: pointer; transition: background 0.15s, color 0.15s; }
.session-item:hover:not(.active) { background: var(--surface-2); color: var(--ink-1); }
.session-item.active { background: var(--brand-50); color: var(--brand-800); }
.merge-main { display: flex; flex-direction: column; gap: 16px; min-width: 0; }
.block { padding: 16px; }
.source-form { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 10px; align-items: center; margin-top: 12px; }
.source-file { grid-column: span 2; min-width: 0; display: flex; gap: 4px; align-items: center; }
.source-file .file-picker { flex: 1; }
.source-options { grid-column: 1 / -1; }
.source-options .tools { margin-top: 8px; }
.unit-reasons { margin-top: 8px; }
@media (max-width: 640px) { .source-file { grid-column: span 1; } }
.source-tags { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 12px; }
.runner-box { background: var(--surface-2); display: grid; gap: 12px; }
.runner-head { display: flex; flex-wrap: wrap; gap: 10px; align-items: center; justify-content: space-between; }
.runner-title { display: flex; flex-wrap: wrap; gap: 8px 12px; align-items: baseline; }
.mono-inline { font-family: var(--font-mono); }
.runner-status { display: grid; gap: 8px; padding-top: 10px; border-top: 1px solid var(--line-1); font-size: var(--text-xs); color: var(--ink-2); }
.runner-progress-row { display: flex; flex-wrap: wrap; gap: 8px 12px; align-items: center; }
.runner-counts { margin-left: auto; }
.cli-fallback { border-top: 1px solid var(--line-1); padding-top: 8px; }
.cli-fallback:only-child { border-top: 0; padding-top: 0; }
.cli-fallback summary { padding: 2px 0; }
.cli-row { margin: 8px 0; justify-content: flex-start; }
.runner-cmd { display: block; padding: 10px 12px; background: var(--surface-1); border: 1px solid var(--line-1); border-radius: var(--r-sm); font-family: var(--font-mono); font-size: var(--text-xs); overflow-wrap: anywhere; }
.unit-filters { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; margin-bottom: 12px; }
.unit-filters .queue-tabs { margin: 0; }
.unit-filters select { width: auto; max-width: 100%; }
.unit-actions { justify-content: flex-end; margin-bottom: 12px; }
.unit-card { padding: 12px 0; border-top: 1px solid var(--line-1); overflow-wrap: anywhere; }
.unit-head { display: flex; justify-content: space-between; gap: 12px; align-items: center; flex-wrap: wrap; }
.unit-head > div { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.conflict-list { margin: 8px 0 12px 18px; padding: 0; font-size: var(--text-sm); color: var(--ink-2); overflow-wrap: anywhere; }
.split-form { display: grid; gap: 12px; overflow-wrap: anywhere; }
.split-form label { display: grid; }
.mono-editor { width: 100%; font-family: var(--font-mono); font-size: var(--text-sm); line-height: 1.55; }
@media (max-width: 900px) { .merge-grid { grid-template-columns: 1fr; } }
@media (max-width: 720px) {
  .merge-workbench :deep(.page-heading),
  .merge-workbench .panel-heading { flex-direction: column; align-items: flex-start; gap: 12px; }
}
@media (max-width: 640px) {
  .source-form { grid-template-columns: 1fr; }
  .source-file { grid-column: span 1; }
}
</style>
