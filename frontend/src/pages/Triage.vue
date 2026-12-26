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
const current = ref<Row | null>(null),
  mode = ref(""),
  reason = ref(""),
  draft = ref("");
const selected = ref<string[]>([]);
const normal = computed(() => data.value.items.filter((r) => !r.risks.length));
const chosen = computed(() =>
  normal.value.filter((r) => selected.value.includes(r.id)),
);
const filters = computed(() => [
  { id: "all", label: "全部", count: data.value.total },
  { id: "risk", label: "需详审", count: data.value.risk },
  { id: "normal", label: "可批量", count: data.value.total - data.value.risk },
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
}
function filter(id: string, p = 1) {
  scope.value = id;
  page.value = p;
  run(async () => {
    await reload();
    window.scrollTo(0, 0);
  });
}
function open(row: Row, action: string) {
  current.value = row;
  reason.value = "";
  draft.value = "";
  if (action === "edit") {
    run(async () => {
      const detail = await api<Detail>(
        "/entries/" + row.entry_id + "?revision_id=" + row.id,
      );
      if (detail.entry.current_revision !== row.id)
        throw Error("已有新修订，请刷新");
      draft.value = detail.entry.content;
      mode.value = action;
    });
  } else mode.value = action;
}
function submit() {
  run(async () => {
    if (mode.value === "bulk") {
      await post("/quick/bulk", { items: chosen.value.map(target) });
      toast("原生校验通过，已确认 " + chosen.value.length + " 项");
    } else if (current.value) {
      await post("/quick/final", {
        ...target(current.value),
        action: mode.value === "return" ? "needs_changes" : "approved",
        reason: reason.value,
        content: mode.value === "edit" ? draft.value : undefined,
      });
      toast(mode.value === "return" ? "已退回" : "已确认，可在发布版本中选择");
    }
    close();
    await reload();
  });
}
function close() {
  current.value = null;
  mode.value = "";
}
onMounted(() => run(reload));
</script>

<template>
  <section class="triage">
    <div class="page-heading">
      <h1>待确认</h1>
      <div class="tools">
        <button class="button" :disabled="busy" @click="run(reload)">
          <Icon name="refresh" :size="16" />刷新
        </button>
        <button class="button primary" @click="go('releases')">去发布</button>
      </div>
    </div>
    <nav aria-label="筛选待确认项" class="filters">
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
            ? "此筛选下没有待处理项"
            : "待审队列已清空"
      }}
    </p>
    <div v-if="normal.length" class="bar">
      <label class="checkbox-label"
        ><input
          type="checkbox"
          :checked="chosen.length === normal.length"
          :disabled="busy"
          @change="
            selected =
              chosen.length === normal.length ? [] : normal.map((r) => r.id)
          "
        />本页可批量项</label
      >
      <button
        class="button primary"
        :disabled="busy || !!error || !chosen.length"
        @click="mode = 'bulk'"
      >
        核对摘要 · {{ chosen.length }}
      </button>
    </div>
    <article v-for="r in data.items" :key="r.id" class="panel task">
      <header>
        <div class="subject">
          <input
            v-if="!r.risks.length"
            type="checkbox"
            :aria-label="'选择 ' + r.title"
            :value="r.id"
            v-model="selected"
            :disabled="busy"
          />
          <h2>{{ r.title }}</h2>
          <small>{{ labels[r.category] }} · v{{ r.number }}</small>
        </div>
        <button class="text-button" @click="go('review', r.entry_id)">
          详情 <Icon name="arrow" :size="14" />
        </button>
      </header>
      <div class="tags">
        <span v-for="risk in r.risks" :key="risk" class="badge needs_changes">{{
          risk
        }}</span>
      </div>
      <p v-for="err in r.errors" :key="err" class="form-error">{{ err }}</p>
      <Comparison
        v-for="row in r.rows.slice(0, r.risks.length ? 2 : 5)"
        :key="row.part"
        :row="row"
        compact
      />
      <details v-if="r.risks.length && r.rows.length > 2">
        <summary>其余 {{ r.rows.length - 2 }} 处差异</summary>
        <Comparison
          v-for="row in r.rows.slice(2)"
          :key="row.part"
          :row="row"
          compact
        />
      </details>
      <p class="source">来源 · {{ r.source || "未附证据" }}</p>
      <p v-for="(v, i) in r.comments" :key="i" class="warn">
        {{ r.rows.find((x) => x.part === v.part)?.section }} ·
        {{
          v.choice === "issue"
            ? "有问题"
            : v.choice === "unsure"
              ? "不确定"
              : "正确"
        }}
        {{ v.reason }}
      </p>
      <footer>
        <small v-if="r.ok + r.issue + r.unsure"
          >独立反馈 · 正确 {{ r.ok }} / 有问题 {{ r.issue }} / 不确定
          {{ r.unsure }}</small
        >
        <small v-else>暂无独立反馈，可直接裁决</small>
        <div class="tools">
          <button class="button" :disabled="busy" @click="open(r, 'return')">
            退回
          </button>
          <button
            v-if="r.operation !== 'delete' && !r.group_id"
            class="button"
            :disabled="busy"
            @click="open(r, 'edit')"
          >
            修改
          </button>
          <button
            class="button primary"
            :disabled="busy || !!error || !!r.errors.length"
            @click="open(r, 'approve')"
          >
            确认此项
          </button>
        </div>
      </footer>
    </article>
    <div v-if="data.count > 20" class="tools">
      <button
        class="button"
        :disabled="busy || page <= 1"
        @click="filter(scope, page - 1)"
      >
        上一页
      </button>
      {{ page }} / {{ Math.ceil(data.count / 20) }}
      <button
        class="button"
        :disabled="busy || page * 20 >= data.count"
        @click="filter(scope, page + 1)"
      >
        下一页
      </button>
    </div>
    <Modal
      v-if="mode"
      :busy="busy"
      :title="
        mode === 'bulk'
          ? '批量确认 · ' + chosen.length + ' 项'
          : current?.title || '处理改动'
      "
      @close="close"
    >
      <template v-if="mode === 'bulk'">
        <p>将用原生引擎校验选中内容。任何一项失败，整批保留待审状态。</p>
        <section v-for="r in chosen" :key="r.id" class="summary">
          <strong>{{ r.title }}</strong> · {{ r.source }}
          <Comparison v-for="p in r.rows" :key="p.part" :row="p" compact />
        </section>
      </template>
      <template v-else-if="current">
        <p class="warn">{{ current.risks.join(" · ") }}</p>
        <template v-if="mode === 'edit'">
          <p>修改后会创建新修订，旧票仅保留在历史记录中。</p>
          <textarea v-model="draft" rows="13" aria-label="修改正文" />
        </template>
        <template v-else-if="mode === 'approve'">
          <Comparison
            v-for="p in current.rows"
            :key="p.part"
            :row="p"
            compact
          />
        </template>
        <p class="source">{{ current.source || "未附证据" }}</p>
        <input
          v-model="reason"
          placeholder="给提交者的说明（选填）"
          maxlength="500"
          aria-label="裁决说明"
        />
      </template>
      <p v-if="error" role="alert" class="form-error">{{ error }}</p>
      <div class="confirm">
        <button class="button" :disabled="busy" @click="close">取消</button>
        <button
          class="button primary"
          :disabled="busy || (mode === 'edit' && !draft.trim())"
          @click="submit"
        >
          {{
            busy
              ? "处理中…"
              : mode === "bulk"
                ? "校验并确认所选"
                : mode === "return"
                  ? "确认退回"
                  : mode === "edit"
                    ? "修改并确认"
                    : current?.operation === "delete"
                      ? "确认删除提案"
                      : "最终确认"
          }}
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
.confirm {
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
  padding: 10px 15px;
  border: 1px solid transparent;
  border-radius: var(--r-md);
  color: var(--ink-2);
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
.task,
.summary {
  margin-bottom: 16px;
  padding: 20px;
}
.task h2 {
  font-size: 19px;
  line-height: 1.5;
}
.summary {
  padding: 14px 0;
  border-bottom: 1px solid var(--line-1);
}
.source,
small {
  color: var(--ink-3);
  font-size: 13px;
  line-height: 1.7;
  white-space: pre-line;
}
.source,
.tags,
.warn {
  margin: 10px 0;
}
.warn {
  color: var(--amber-600);
}
footer,
.confirm {
  border-top: 1px solid var(--line-1);
  padding-top: 14px;
  margin-top: 14px;
}
.confirm {
  justify-content: flex-end;
}
.empty {
  padding: 50px 20px;
  text-align: center;
}
summary {
  cursor: pointer;
  padding: 8px 0;
  color: var(--brand-700);
}
textarea {
  width: 100%;
  margin: 12px 0;
}
@media (max-width: 620px) {
  .filters button {
    padding: 10px 8px;
  }
  .filters b {
    margin-left: 1px;
  }
  .task {
    padding: 14px;
  }
  .tools {
    gap: 6px;
  }
  .tools .button {
    min-height: 42px;
    padding: 7px 11px;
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
