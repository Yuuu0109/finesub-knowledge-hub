<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import { api, post, labels, date, type MergeSession, type MergeUnit } from "../api";
import { useApp } from "../context";
import FormValidation from "../components/FormValidation.vue";
import { desktop } from "../transport";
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
const sessions = ref<MergeSession[]>([]);
const active = ref<MergeSession | null>(null);
const units = ref<MergeUnit[]>([]);
const bucketFilter = ref("all");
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

const filteredUnits = computed(() =>
  bucketFilter.value === "all"
    ? units.value
    : units.value.filter((u) => u.bucket === bucketFilter.value),
);
const readyUnits = computed(() => units.value.filter((u) => u.status === "ready"));
const openUnits = computed(() => units.value.filter((u) => u.status === "open"));
const pendingAiCount = computed(() =>
  units.value.filter((u) => ["pending", "leased", "failed"].includes(u.ai_status)).length,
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
    const res = await api<{ session: MergeSession; items: MergeUnit[] }>(`/merge-sessions/${id}/units`);
    active.value = res.session;
    units.value = res.items;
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
    toast("汇总会话已创建");
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}

function pickFile(e: Event) {
  const input = e.target as HTMLInputElement;
  sourceFile.value = input.files?.[0] || null;
  if (sourceFile.value && !sourceLabel.value) {
    sourceLabel.value = sourceFile.value.name.replace(/\.[^.]+$/, "");
  }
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
    sourceLabel.value = "";
    sourceContributor.value = "";
    sourceFile.value = null;
    if (fileInput.value) fileInput.value.value = "";
    await post(`/merge-sessions/${active.value.id}/index`);
    toast(`已加入 ${res.code}（${res.docs} 篇）并完成分桶`);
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
    toast("确定性聚类与分桶完成");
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

async function saveUnit(action: "ready" | "skip" | "edit", unit?: MergeUnit) {
  const target = unit || editing.value;
  if (!active.value || !target) return;
  busy.value = true;
  try {
    await api(`/merge-sessions/${active.value.id}/units/${target.id}/resolve`, {
      method: "PATCH",
      body: JSON.stringify({
        action,
        content: action === "edit" ? draftText.value : undefined,
      }),
    });
    editing.value = null;
    await openSession(active.value.id);
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}

async function markAllReady() {
  if (!active.value || !openUnits.value.length) return;
  busy.value = true;
  let ok = 0;
  let failed = 0;
  try {
    for (const unit of openUnits.value) {
      try {
        await api(`/merge-sessions/${active.value.id}/units/${unit.id}/resolve`, {
          method: "PATCH",
          body: JSON.stringify({ action: "ready" }),
        });
        ok++;
      } catch {
        failed++;
      }
    }
    await openSession(active.value.id);
    toast(failed ? `已就绪 ${ok} 项，${failed} 项需编辑修正` : `已全部标记就绪（${ok} 项）`, failed > 0 && ok === 0);
  } finally {
    busy.value = false;
  }
}

async function commitReady(autoApprove: boolean) {
  if (!active.value || !readyUnits.value.length) return;
  busy.value = true;
  try {
    const res = await post<{ created: number; approved?: number }>(
      `/merge-sessions/${active.value.id}/commit`,
      {
        unit_ids: readyUnits.value.map((u) => u.id),
        auto_approve: autoApprove,
      },
    );
    toast(autoApprove ? `已直接通过 ${res.approved ?? res.created} 项，可直接发布` : `已提交 ${res.created} 项至待审核`);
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
    window.addEventListener("desktop-local-changed", loadDesktopLocal);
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
  if (desktop) window.removeEventListener("desktop-local-changed", loadDesktopLocal);
});
</script>

<template>
  <section class="merge-workbench">
    <div class="page-heading">
      <h1>多源汇总</h1>
      <div class="tools">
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
            :class="{ active: active?.id === s.id }"
            @click="openSession(s.id)"
          >
            <strong>{{ s.name }}</strong>
            <small>{{ labels[s.status] || s.status }} · {{ s.sources.length }} 源 · {{ s.stats.total_units }} 项</small>
            <small class="muted">{{ date(s.updated_at) }}</small>
          </button>
          <p v-if="!sessions.length" class="empty-small">暂无汇总会话</p>
        </div>
      </aside>

      <div v-if="active" class="merge-main">
        <section class="panel block">
          <div class="panel-heading">
            <div>
              <h2>{{ active.name }}</h2>
              <small class="muted">{{ active.profile }} · {{ active.sources.length }} 份来源</small>
            </div>
            <div class="tools">
              <button class="button small" :disabled="busy || !active.sources.length" @click="runIndex">
                重新分桶
              </button>
              <button
                v-if="openUnits.length"
                class="button small"
                :disabled="busy"
                @click="markAllReady"
              >
                全部就绪（{{ openUnits.length }}）
              </button>
              <button
                class="button"
                :disabled="busy || !readyUnits.length"
                @click="commitReady(false)"
              >
                提交待审（{{ readyUnits.length }}）
              </button>
              <button
                class="button"
                :class="{ primary: !(desktop && pendingAiCount > 0) }"
                :disabled="busy || !readyUnits.length"
                @click="commitReady(true)"
              >
                直接通过入库（{{ readyUnits.length }}）
              </button>
            </div>
          </div>

          <form class="source-form" @submit.prevent="uploadSource">
            <input v-model="sourceLabel" required maxlength="160" aria-label="来源名称" placeholder="来源名称（如 成员A库）" :disabled="busy" />
            <input v-model="sourceContributor" maxlength="80" placeholder="提供者" :disabled="busy" />
            <select v-model="sourceCategory" :disabled="busy">
              <option value="common">通用知识</option>
              <option value="streamer">主播档案</option>
              <option value="style">翻译风格</option>
            </select>
            <select v-model="sourceTrust" :disabled="busy">
              <option value="member_library">成员库</option>
              <option value="team_package">团队包</option>
              <option value="untrusted_external">外部资料</option>
            </select>
            <label class="file-picker source-file" :class="{ disabled: busy }">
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
            <button class="button" :disabled="busy || !sourceFile || !sourceLabel.trim()">
              <Icon name="upload" :size="15" />加入来源
            </button>
            <FormValidation />
          </form>

          <div v-if="active.sources.length" class="source-tags">
            <span v-for="src in active.sources" :key="src.id" class="tag">
              {{ src.code }} · {{ src.label }}（{{ src.source_kind }}）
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
                <button type="button" class="button small" :disabled="activeRunHere" @click="openDesktopTools('llm')">
                  配置 LLM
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
                <span class="runner-counts muted small-text mono-inline">
                  完成 {{ runnerState.completed }} · 自修 {{ runnerState.repaired }} · 失败 {{ runnerState.failed }}
                </span>
              </div>
              <p v-if="runnerState.error" class="form-error" role="alert">{{ runnerState.error }}</p>
            </div>

            <details class="cli-fallback">
              <summary>命令行方式</summary>
              <div class="runner-head cli-row">
                <select v-model="runnerProvider">
                  <option value="codex">Codex CLI（订阅额度）</option>
                  <option value="agy">Antigravity CLI（订阅额度）</option>
                  <option value="openai_compat">本地 API Key（OpenAI 兼容）</option>
                  <option value="gemini">本地 API Key（Gemini）</option>
                </select>
                <button type="button" class="button small" @click="copyRunnerCmd">复制命令</button>
              </div>
              <code class="runner-cmd">{{ runnerCommand }}</code>
            </details>
          </template>
          <template v-else>
            <div class="runner-head">
              <strong>本机模型汇总 · 待处理 {{ pendingAiCount }} 项</strong>
              <select v-model="runnerProvider">
                <option value="codex">Codex CLI（订阅额度）</option>
                <option value="agy">Antigravity CLI（订阅额度）</option>
                <option value="openai_compat">本地 API Key（OpenAI 兼容）</option>
                <option value="gemini">本地 API Key（Gemini）</option>
              </select>
              <button class="button small" @click="copyRunnerCmd">复制命令</button>
            </div>
            <code class="runner-cmd">{{ runnerCommand }}</code>
          </template>
        </section>

        <section class="panel block">
          <div class="queue-tabs">
            <button :class="{ active: bucketFilter === 'all' }" @click="bucketFilter = 'all'">
              全部 {{ units.length }}
            </button>
            <button
              v-for="b in ['pure_new', 'additive_clean', 'field_conflict', 'entity_ambiguity', 'unstructured_note']"
              :key="b"
              :class="{ active: bucketFilter === b }"
              @click="bucketFilter = b"
            >
              {{ labels[b] }} {{ active.stats.buckets[b] || 0 }}
            </button>
          </div>

          <div v-if="!filteredUnits.length" class="empty-small">当前分桶无待处理单元</div>
          <article v-for="u in filteredUnits" :key="u.id" class="unit-card">
            <div class="unit-head">
              <div>
                <strong>{{ u.target_path }}</strong>
                <span class="badge">{{ labels[u.bucket] || u.bucket }}</span>
                <span class="tag">{{ labels[u.ai_status] || u.ai_status }}</span>
                <span class="tag">{{ labels[u.status] || u.status }}</span>
              </div>
              <div class="tools" v-if="u.status !== 'committed'">
                <button class="button small" :disabled="busy" @click="openEditor(u)">查看 / 编辑</button>
                <button v-if="u.status !== 'ready'" class="button small" :disabled="busy" @click="saveUnit('ready', u)">标记就绪</button>
                <button v-if="u.status !== 'skipped'" class="text-button" :disabled="busy" @click="saveUnit('skip', u)">跳过</button>
              </div>
            </div>
            <ul v-if="u.conflicts.length" class="conflict-list">
              <li v-for="(c, idx) in u.conflicts" :key="idx">
                <strong>{{ c.section }} · {{ c.key }}</strong>
                <span v-if="c.errors?.length">：{{ c.errors.join("；") }}</span>
                <span v-else-if="c.options?.length">：{{ c.options.map((o) => o.body).join(" / ") }}</span>
              </li>
            </ul>
            <p v-if="u.candidates?.[0]?.reasons?.length" class="muted small-text">
              {{ u.candidates[0].reasons.join("；") }}
            </p>
          </article>
        </section>
      </div>
    </div>

    <Modal v-if="editing" :title="editing.target_path" @close="editing = null">
      <textarea v-model="draftText" rows="16" class="mono-editor"></textarea>
      <div class="modal-actions">
        <button class="button" @click="editing = null">取消</button>
        <button class="button primary" :disabled="busy" @click="saveUnit('edit')">保存并标记就绪</button>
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
.source-file { grid-column: span 2; }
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
.cli-fallback summary { cursor: pointer; font-size: var(--text-xs); color: var(--ink-3); padding: 2px 0; }
.cli-row { margin: 8px 0; justify-content: flex-start; }
.runner-cmd { display: block; padding: 10px 12px; background: var(--surface-1); border: 1px solid var(--line-1); border-radius: var(--r-sm); font-family: var(--font-mono); font-size: 12px; overflow-wrap: anywhere; }
.unit-card { padding: 12px 0; border-top: 1px solid var(--line-1); }
.unit-head { display: flex; justify-content: space-between; gap: 12px; align-items: center; flex-wrap: wrap; }
.unit-head > div { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.conflict-list { margin: 8px 0 0 18px; padding: 0; font-size: 13px; color: var(--ink-2); }
.mono-editor { width: 100%; font-family: var(--font-mono); font-size: 13px; line-height: 1.55; }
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
