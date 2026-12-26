<script setup lang="ts">
import { computed, ref, onMounted, onUnmounted, nextTick } from "vue";
import { api, post, labels, type Entry } from "../api";
import { useApp } from "../context";
import Comparison from "../components/Comparison.vue";
import Icon from "../components/Icon.vue";

type Card = Entry & {
  part: string;
  before: string;
  after: string;
  section: string;
  context: string;
  topic?: string;
  citation?: string;
};
type Previous = { card: Card; id: string };
type Deck = {
  items: Card[];
  done: number;
  total: number;
  previous?: Previous | null;
};
const { go, settings, toast } = useApp();
const deck = ref<Deck>({ items: [], done: 0, total: 0 });
const card = computed(() => deck.value.items[0]);
const previous = ref<Previous | null>(null);
const busy = ref(false),
  error = ref(""),
  reason = ref(""),
  explain = ref(false);
const choices = [
  { value: "ok", label: "正确", key: "1" },
  { value: "issue", label: "有问题", key: "2" },
  { value: "unsure", label: "不确定", key: "3" },
];

async function run(action: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    await action();
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
function reset() {
  reason.value = "";
  explain.value = false;
  nextTick(() => window.scrollTo({ top: 0, behavior: "instant" }));
}
async function load() {
  deck.value = await api<Deck>("/quick/cards");
  previous.value = deck.value.previous ?? null;
  reset();
}
function answer(choice: string) {
  const current = card.value;
  if (!current || error.value) return;
  run(async () => {
    const { id } = await post("/quick/vote", {
      revision_id: current.id,
      part: current.part,
      choice,
      reason: choice === "ok" ? "" : reason.value.trim(),
    });
    previous.value = { card: current, id };
    deck.value.items.shift();
    deck.value.done++;
    reset();
    if (!deck.value.items.length) await load();
  });
}
function undo() {
  const last = previous.value;
  if (!last) return;
  run(async () => {
    try {
      await post("/quick/undo", { id: last.id });
    } catch (e) {
      if ([404, 409].includes((e as { status: number }).status))
        previous.value = null;
      throw e;
    }
    previous.value = null;
    await load();
    const items = deck.value.items;
    const idx = items.findIndex(
      (c) => c.id === last.card.id && c.part === last.card.part,
    );
    if (idx > 0) items.unshift(...items.splice(idx, 1));
    toast("已撤回上一题");
  });
}
function postpone() {
  if (busy.value || error.value || deck.value.items.length < 2) return;
  const next = deck.value.items.shift();
  if (next) deck.value.items.push(next);
  reset();
}
function hotkey(e: KeyboardEvent) {
  if (
    e.repeat ||
    e.isComposing ||
    e.defaultPrevented ||
    e.ctrlKey ||
    e.metaKey ||
    e.altKey ||
    busy.value ||
    document.querySelector("dialog[open], .sidebar-overlay") ||
    (e.target as HTMLElement)?.closest(
      "input,textarea,select,[contenteditable=true]",
    )
  )
    return;
  const option = choices.find((x) => x.key === e.key);
  if (option) {
    e.preventDefault();
    answer(option.value);
  }
  if (e.key.toLowerCase() === "s") {
    e.preventDefault();
    postpone();
  }
  if (e.key.toLowerCase() === "z") {
    e.preventDefault();
    undo();
  }
}
onMounted(() => {
  run(load);
  window.addEventListener("keydown", hotkey);
});
onUnmounted(() => window.removeEventListener("keydown", hotkey));
</script>

<template>
  <section class="deck">
    <header class="deck-head">
      <div>
        <h1>快速审核</h1>
        <span>{{ settings.name }}</span>
      </div>
      <button class="button small" :disabled="busy" @click="run(load)">
        <Icon name="refresh" :size="16" />刷新
      </button>
    </header>
    <p v-if="error" role="alert" class="form-error">{{ error }} · 请刷新题目</p>
    <article class="panel question" :aria-busy="busy">
      <div class="pace">
        <span aria-live="polite">已答 {{ deck.done }} / {{ deck.total }}</span>
        <progress
          :value="deck.done"
          :max="deck.total || 1"
          aria-label="答题进度"
        />
        <button class="text-button" :disabled="!previous || busy" @click="undo">
          撤回上一题 <kbd>Z</kbd>
        </button>
      </div>
      <div v-if="card" :key="card.part + card.id" class="sheet">
        <div class="caption">
          <span
            >{{ card.topic || labels[card.category] }} · 第
            {{ card.number }} 版</span
          >
          <button class="text-button" @click="go('review', card.entry_id)">
            查看全文 <Icon name="arrow" :size="15" />
          </button>
        </div>
        <h2>{{ card.title }}</h2>
        <p v-if="card.context" class="context">{{ card.context }}</p>
        <Comparison :row="card" />
        <div class="source">
          <b>来源</b>
          <div v-if="card.citation">
            {{ card.citation }}
            <details>
              <summary>完整出处与许可</summary>
              {{ card.source }}
            </details>
          </div>
          <span v-else>{{ card.source || "未附证据" }}</span>
        </div>
        <div class="options">
          <button
            class="text-button more"
            :aria-expanded="explain"
            @click="explain = !explain"
          >
            {{ explain ? "收起说明" : "有疑问？选填原因或建议" }}
          </button>
          <button
            v-if="deck.items.length > 1"
            class="text-button more"
            :disabled="busy || !!error"
            aria-keyshortcuts="S"
            @click="postpone"
          >
            跳过 <kbd>S</kbd>
          </button>
        </div>
        <div v-if="explain" class="reason">
          <button
            v-for="tag in ['译名不一致', '需要出处', '语境不符']"
            :key="tag"
            class="button small"
            @click="reason = tag"
          >
            {{ tag }}
          </button>
          <input
            v-model="reason"
            maxlength="200"
            aria-label="原因或修改建议"
            placeholder="也可以直接写建议（选填）"
          />
        </div>
      </div>
      <div v-else class="finish" role="status">
        <template v-if="busy">正在取题…</template>
        <template v-else-if="!error">
          <h2>{{ deck.total ? "这一轮答完了" : "暂无需要你判断的改动" }}</h2>
          <p>自己的提交会留给其他成员和管理员审核。</p>
          <button class="button primary" @click="go('contribute')">
            提交改动
          </button>
          <button class="button" @click="go('releases')">查看团队版本</button>
        </template>
      </div>
      <div v-if="card" class="answers">
        <button
          v-for="opt in choices"
          :key="opt.key"
          class="button"
          :class="opt.value"
          :disabled="busy || !!error"
          :aria-keyshortcuts="opt.key"
          @click="answer(opt.value)"
        >
          {{ opt.label }}<kbd>{{ opt.key }}</kbd>
        </button>
      </div>
    </article>
    <p class="hint">
      选择后自动进入下一题。“不确定”会交给管理员核对，跳过只把题目放到这一组的末尾。
    </p>
  </section>
</template>

<style scoped>
.deck {
  max-width: 850px;
  margin: clamp(0px, 4vh, 46px) auto 0;
  overflow-wrap: anywhere;
}
.deck-head,
.pace,
.caption,
.source,
.reason,
.answers {
  display: flex;
  gap: 12px;
  align-items: center;
}
.deck-head,
.caption {
  justify-content: space-between;
}
.deck-head {
  margin-bottom: 20px;
}
.deck-head h1 {
  font-size: 25px;
  margin-bottom: 4px;
}
.deck-head span,
.caption,
.hint,
.context,
.finish p {
  color: var(--ink-3);
}
.question {
  overflow: visible;
}
.pace,
.answers {
  padding: 18px 28px;
}
.pace {
  border-bottom: 1px solid var(--line-1);
  font-size: 13px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
progress {
  appearance: none;
  border: none;
  background: var(--line-1);
  border-radius: 9px;
  flex: 1;
  min-width: 30px;
  width: auto;
  height: 7px;
  accent-color: var(--brand-500);
}
progress::-webkit-progress-bar {
  background: var(--line-1);
  border-radius: 9px;
}
progress::-webkit-progress-value {
  background: var(--brand-500);
  border-radius: 9px;
}
.sheet {
  padding: 26px 28px 14px;
}
.sheet h2,
.finish h2 {
  font-size: 24px;
  line-height: 1.35;
  margin: 8px 0;
}
.context,
.source,
.finish p {
  line-height: 1.7;
}
.source {
  align-items: baseline;
  white-space: pre-line;
  color: var(--ink-2);
}
.source b {
  flex-shrink: 0;
  color: var(--ink-3);
  font-size: 13px;
}
.options {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  margin-top: 6px;
}
.source summary {
  cursor: pointer;
  color: var(--brand-700);
}
.more {
  min-height: 44px;
}
.reason {
  flex-wrap: wrap;
  gap: 6px;
  margin: 8px 0;
}
.reason input {
  flex-basis: 100%;
}
.answers {
  border-top: 1px solid var(--line-1);
  background: var(--surface-1);
  border-radius: 0 0 var(--r-lg) var(--r-lg);
}
.answers .button {
  touch-action: manipulation;
  flex: 1;
  min-height: 54px;
  font-size: 16px;
  gap: 9px;
  font-weight: 600;
}
.answers .ok {
  background: var(--green-600);
  color: white;
  border-color: var(--green-600);
}
.answers .ok:hover:not(:disabled) {
  background: var(--green-700);
  color: white;
}
.answers .issue {
  background: var(--red-50);
  color: var(--red-600);
  border-color: var(--red-100);
}
kbd {
  font: 12px var(--font-mono);
  padding: 2px 5px;
  border: 1px solid currentColor;
  border-radius: 4px;
}
.hint {
  font-size: 13px;
  margin-top: 15px;
  text-align: center;
}
.finish {
  text-align: center;
  padding: 60px 16px;
}
.finish p {
  margin-bottom: 22px;
}
@media (max-width: 760px) {
  .deck {
    margin: 0;
  }
  .deck-head {
    margin-bottom: 14px;
  }
  .deck-head h1,
  .sheet h2,
  .finish h2 {
    font-size: 21px;
  }
  .pace,
  .sheet,
  .answers {
    padding: 14px;
  }
  .answers {
    position: sticky;
    bottom: 0;
    gap: 7px;
    padding-bottom: calc(14px + env(safe-area-inset-bottom));
  }
  .answers .button {
    padding: 4px;
    font-size: 15px;
    min-height: 50px;
  }
  .hint {
    text-align: left;
  }
  kbd {
    display: none;
  }
}
</style>
