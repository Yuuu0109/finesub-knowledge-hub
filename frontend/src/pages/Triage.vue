<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { api, post, labels, type Entry, type Detail } from "../api";
import { useApp } from "../context";
import Comparison from "../components/Comparison.vue";
import Modal from "../components/Modal.vue";
import Icon from "../components/Icon.vue";

type Row = Entry & {
  stamp: string;
  risks: string[];
  errors: string[];
  ok: number;
  issue: number;
  unsure: number;
  rows: { part: string; section: string; before: string; after: string }[];
  comments: {
    part: string;
    choice: "issue" | "unsure" | "ok";
    reason: string;
  }[];
};
type Queue = { total: number; risk: number; count: number; items: Row[] };

const { go, toast } = useApp();
const data = ref<Queue>({ total: 0, risk: 0, count: 0, items: [] });
const scope = ref("all"),
  page = ref(1),
  busy = ref(false),
  error = ref("");
const editing = ref<Row | null>(null),
  draft = ref(""),
  editReason = ref("");
const returning = ref<string>(""),
  returnReason = ref("");
const selected = ref<string[]>([]);

const canSelect = (r: Row) => !r.errors.length && !r.risks.includes("发布基线冲突");
const selectable = computed(() => data.value.items.filter(canSelect));
const chosen = computed(() =>
  selectable.value.filter((r) => selected.value.includes(r.id)),
);
const filters = computed(() => [
  { id: "all", label: "全部", count: data.value.total },
  { id: "risk", label: "有提示", count: data.value.risk },
  { id: "normal", label: "无提示", count: data.value.total - data.value.risk },
]);
const target = (row: Row) => ({ id: row.id, stamp: row.stamp });

async function run(fn: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    await fn();
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}

async function reload(): Promise<void> {
  const result = await api<Queue>(
    "/quick/queue?scope=" + scope.value + "&page=" + page.value,
  );
  if (!result.items.length && page.value > 1) {
    page.value = 1;
    return await reload();
  }
  data.value = result;
  selected.value = [];
  returning.value = "";
  returnReason.value = "";
}

function filter(id: string, p = 1) {
  scope.value = id;
  page.value = p;
  run(async () => {
    await reload();
    window.scrollTo(0, 0);
  });
}

function quickDecide(row: Row, action: "approved" | "needs_changes", reason = "") {
  run(async () => {
    await post("/quick/final", { ...target(row), action, reason });
    toast(action === "approved" ? "已通过" : "已退回");
    await reload();
  });
}

function openEdit(row: Row) {
  run(async () => {
    const detail = await api<Detail>(
      "/entries/" + row.entry_id + "?revision_id=" + row.id,
    );
    if (detail.entry.current_revision !== row.id)
      throw Error("已有新修订，请刷新");
    editing.value = row;
    draft.value = detail.entry.content;
    editReason.value = "";
  });
}

function saveEdit() {
  if (!editing.value) return;
  const row = editing.value;
  run(async () => {
    await post("/quick/final", {
      ...target(row),
      action: "approved",
      reason: editReason.value,
      content: draft.value,
    });
    editing.value = null;
    toast("已修改并通过");
    await reload();
  });
}

function bulkApprove(publishNow: boolean) {
  if (!chosen.value.length) return;
  run(async () => {
    const res = await post<{ approved: number; release_id?: string | null }>("/quick/bulk", {
      items: chosen.value.map(target),
      allow_risks: true,
      publish: publishNow,
    });
    if (publishNow && res.release_id) {
      toast(`已通过 ${res.approved} 项并创建发布`);
      go("releases");
      return;
    }
    toast(`已批量通过 ${res.approved} 项`);
    await reload();
  });
}

onMounted(() => run(reload));
</script>

<template>
  <section class="triage">
    <div class="page-heading">
      <h1>待审核</h1>
      <div class="tools">
        <button class="button" :disabled="busy" @click="run(reload)">
          <Icon name="refresh" :size="16" />刷新
        </button>
        <button class="button" @click="go('contribute')">整理与合并</button>
        <button class="button primary" @click="go('releases')">发布版本</button>
      </div>
    </div>

    <nav aria-label="筛选待审项" class="filters">
      <button
        v-for="f in filters"
        :key="f.id"
        :disabled="busy"
        :aria-pressed="scope === f.id"
        @click="filter(f.id)"
      >
        {{ f.label }} <b>{{ f.count }}</b>
      </button>
    </nav>

    <p v-if="error" class="form-error" role="alert">{{ error }}</p>
    <p v-if="!data.items.length && !error" role="status" class="panel empty">
      {{
        busy
          ? "正在读取…"
          : data.total
            ? "此筛选下暂无待审项"
            : "暂无待审核内容"
      }}
    </p>

    <div v-if="selectable.length" class="bar">
      <label class="checkbox-label">
        <input
          type="checkbox"
          :checked="chosen.length === selectable.length && selectable.length > 0"
          :disabled="busy"
          @change="
            selected =
              chosen.length === selectable.length ? [] : selectable.map((r) => r.id)
          "
        />
        全选本页（{{ chosen.length }}/{{ selectable.length }}）
      </label>
      <div class="tools">
        <button
          class="button"
          :disabled="busy || !!error || !chosen.length"
          @click="bulkApprove(false)"
        >
          批量通过 · {{ chosen.length }}
        </button>
        <button
          class="button primary"
          :disabled="busy || !!error || !chosen.length"
          @click="bulkApprove(true)"
        >
          通过并发布 · {{ chosen.length }}
        </button>
      </div>
    </div>

    <article v-for="r in data.items" :key="r.id" class="panel task">
      <header>
        <div class="subject">
          <input
            v-if="canSelect(r)"
            type="checkbox"
            :aria-label="'选择 ' + r.title"
            :value="r.id"
            v-model="selected"
            :disabled="busy"
          />
          <h2>{{ r.title }}</h2>
          <small>{{ labels[r.category] }} · v{{ r.number }}</small>
          <span v-if="r.operation === 'delete'" class="badge rejected">拟删除</span>
        </div>
        <button class="text-button" @click="go('review', r.entry_id)">
          详情 <Icon name="arrow" :size="14" />
        </button>
      </header>

      <div v-if="r.risks.length" class="tags">
        <span v-for="risk in r.risks" :key="risk" class="badge needs_changes">{{ risk }}</span>
      </div>
      <p v-for="err in r.errors" :key="err" class="form-error">{{ err }}</p>

      <Comparison
        v-for="row in r.rows.slice(0, 4)"
        :key="row.part"
        :row="row"
        compact
      />
      <details v-if="r.rows.length > 4">
        <summary>展开其余 {{ r.rows.length - 4 }} 处改动</summary>
        <Comparison
          v-for="row in r.rows.slice(4)"
          :key="row.part"
          :row="row"
          compact
        />
      </details>

      <p v-if="r.source" class="source">来源 · {{ r.source }}</p>
      <p v-for="(v, i) in r.comments" :key="i" class="warn">
        {{ r.rows.find((x) => x.part === v.part)?.section }} ·
        {{ v.choice === "issue" ? "有问题" : v.choice === "unsure" ? "不确定" : "正确" }}
        {{ v.reason }}
      </p>

      <div v-if="returning === r.id" class="inline-return">
        <input
          v-model="returnReason"
          maxlength="500"
          placeholder="退回说明（选填）"
          @keydown.enter.prevent="quickDecide(r, 'needs_changes', returnReason)"
        />
        <button class="button small" :disabled="busy" @click="returning = ''">取消</button>
        <button class="button small primary" :disabled="busy" @click="quickDecide(r, 'needs_changes', returnReason)">
          确认退回
        </button>
      </div>

      <footer>
        <small v-if="r.ok + r.issue + r.unsure">
          反馈 · 正确 {{ r.ok }} / 有问题 {{ r.issue }} / 不确定 {{ r.unsure }}
        </small>
        <small v-else></small>
        <div class="tools">
          <button
            class="button"
            :disabled="busy"
            @click="returning = returning === r.id ? '' : r.id; returnReason = ''"
          >
            退回
          </button>
          <button
            v-if="r.operation !== 'delete' && !r.group_id"
            class="button"
            :disabled="busy"
            @click="openEdit(r)"
          >
            编辑
          </button>
          <button
            class="button primary"
            :disabled="busy || !!error || !canSelect(r)"
            @click="quickDecide(r, 'approved')"
          >
            通过
          </button>
        </div>
      </footer>
    </article>

    <div v-if="data.count > 20" class="tools">
      <button class="button" :disabled="busy || page <= 1" @click="filter(scope, page - 1)">
        上一页
      </button>
      {{ page }} / {{ Math.ceil(data.count / 20) }}
      <button class="button" :disabled="busy || page * 20 >= data.count" @click="filter(scope, page + 1)">
        下一页
      </button>
    </div>

    <Modal v-if="editing" :busy="busy" :title="editing.title" @close="editing = null">
      <textarea v-model="draft" rows="15" aria-label="修改正文" />
      <input
        v-model="editReason"
        placeholder="备注（选填）"
        maxlength="500"
        aria-label="修改备注"
      />
      <p v-if="error" role="alert" class="form-error">{{ error }}</p>
      <div class="confirm">
        <button class="button" :disabled="busy" @click="editing = null">取消</button>
        <button class="button primary" :disabled="busy || !draft.trim()" @click="saveEdit">
          {{ busy ? "保存中…" : "保存并通过" }}
        </button>
      </div>
    </Modal>
  </section>
</template>

<style scoped>
.triage {
  max-width: 1020px;
  margin: auto;
  overflow-wrap: anywhere;
}
.tools,
.subject,
.filters,
.tags,
header,
footer,
.bar,
.confirm,
.inline-return {
  display: flex;
  gap: 9px;
  align-items: center;
  flex-wrap: wrap;
}
header,
footer,
.bar {
  justify-content: space-between;
}
.filters {
  margin-bottom: 16px;
  gap: 5px;
}
.filters button {
  padding: 9px 14px;
  border: 1px solid transparent;
  border-radius: var(--r-md);
  background: transparent;
  color: var(--ink-2);
}
.filters button:hover:not(:disabled):not([aria-pressed="true"]) {
  background: var(--surface-3);
  color: var(--ink-1);
}
.filters button[aria-pressed="true"] {
  background: var(--brand-50);
  color: var(--brand-700);
  border-color: var(--brand-200);
}
.filters b {
  margin-left: 5px;
}
.bar {
  position: sticky;
  top: var(--topbar-h);
  background: var(--canvas);
  z-index: 3;
  padding: 10px 0;
}
.task {
  margin-bottom: 16px;
  padding: 18px 20px;
}
.task h2 {
  font-size: var(--text-emphasis);
  line-height: 1.45;
}
.source,
small {
  color: var(--ink-3);
  font-size: var(--text-sm);
  line-height: 1.6;
  white-space: pre-line;
}
.source,
.tags,
.warn {
  margin: 8px 0;
}
.warn {
  color: var(--amber-600);
}
.inline-return {
  margin-top: 10px;
  padding-top: 10px;
  border-top: 1px dashed var(--line-1);
}
.inline-return input {
  flex: 1;
  min-width: 180px;
}
footer,
.confirm {
  border-top: 1px solid var(--line-1);
  padding-top: 12px;
  margin-top: 12px;
}
.confirm {
  justify-content: flex-end;
}
.empty {
  padding: 48px 20px;
  text-align: center;
}
summary {
  cursor: pointer;
  padding: 6px 0;
  color: var(--brand-700);
}
textarea {
  width: 100%;
  margin: 10px 0;
}
@media (max-width: 620px) {
  .filters button {
    padding: 9px 8px;
  }
  .task {
    padding: 14px;
  }
  footer .tools {
    width: 100%;
    justify-content: flex-end;
  }
  .bar {
    top: 58px;
  }
}
</style>
