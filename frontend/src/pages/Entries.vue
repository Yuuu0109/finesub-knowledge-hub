<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from "vue";
import { api, date, labels, type Detail, type Entry } from "../api";
import { useApp } from "../context";
import Diff from "../components/Diff.vue";
import Icon from "../components/Icon.vue";
import KnowledgeWorkspace from "../components/KnowledgeWorkspace.vue";
import Markdown from "../components/Markdown.vue";
import { previewText } from "../localEditorText";
import { queueParams } from "../workflow";

const props = defineProps<{
  mine?: boolean;
  initialStatus?: string;
  initialQuery?: string;
}>();
const { go } = useApp();
const searchInput = ref<HTMLInputElement>();
defineExpose({ searchInput });

const categories = { "": "全部", streamer: "主播", common: "通用", style: "风格", translation: "纠错" };
const statuses = ["pending", "needs_changes", "approved", "rejected"];
const tabs = { read: "正文", raw: "原文", diff: "对比" };
const initial = queueParams(props.initialQuery);
const initialSelection = new URLSearchParams(props.initialQuery).get("selected");
const initialStatus = initial.get("status") || props.initialStatus || "";
const query = ref(initial.get("q") || "");
const status = ref(statuses.includes(initialStatus) ? initialStatus : "");
const category = ref(initial.get("category") || "");
const reviewed = ref(initial.get("reviewed") || "");
const batch = ref(initial.get("batch_id") || "");
const group = ref(initial.get("group_id") || "");
const mine = ref(props.mine || initial.get("mine") === "true");
const page = ref(Math.max(1, Number(initial.get("page")) || 1));
const pageCount = (count: number) => Math.max(1, Math.ceil(count / 30));
const total = ref(0);
const pages = computed(() => pageCount(total.value));
const scope = computed(() => batch.value ? "当前导入批次" : group.value ? "关联变更组" : mine.value ? "我的审核" : "");
const hasFilters = computed(() => !!(scope.value || query.value || status.value || reviewed.value || category.value));
const reviewing = computed(() => !!(scope.value || status.value === "pending" || reviewed.value));

const rows = shallowRef<Entry[]>([]);
const items = computed(() => rows.value.map(row => ({ ...row, name: row.title, intro: row.summary })));
const selected = shallowRef<Entry>();
const detail = shallowRef<Detail>();
const tab = ref<keyof typeof tabs>("read");
const loading = ref(false);
const listError = ref("");
const detailError = ref("");
let sequence = 0;
let previewSequence = 0;
let searchTimer: ReturnType<typeof setTimeout>;

function params(targetPage = page.value) {
  const p = new URLSearchParams();
  for (const [key, value] of Object.entries({
    q: query.value, status: status.value, category: category.value, reviewed: reviewed.value,
    batch_id: batch.value, group_id: group.value, mine: mine.value ? "true" : "", page: String(targetPage),
  })) {
    if (value) p.set(key, value);
  }
  return p;
}
function openEntry() {
  if (selected.value) go("review", selected.value.entry_id, params().toString());
}
function select(row?: Entry) {
  // Keep the selection in the desktop route, separate from the server's queue filters.
  const p = params();
  if (row) p.set("selected", row.entry_id);
  history.replaceState(null, "", `#/${props.mine ? "mine" : "entries"}?${p}`);
  void preview(row);
}
function resetFilters() {
  query.value = status.value = category.value = reviewed.value = batch.value = group.value = "";
  mine.value = !!props.mine;
  filter();
}
async function preview(row?: Entry) {
  const current = ++previewSequence;
  selected.value = row;
  detail.value = undefined;
  detailError.value = "";
  tab.value = "read";
  if (!row) return;
  try {
    const request = new URLSearchParams({ revision_id: row.id });
    const data = await api<Detail>(`/entries/${row.entry_id}?${request}`);
    if (current === previewSequence) detail.value = data;
  } catch (e) {
    if (current === previewSequence) detailError.value = (e as Error).message;
  }
}
async function load(targetPage = page.value): Promise<void> {
  clearTimeout(searchTimer);
  const current = ++sequence;
  const requestedHash = location.hash;
  loading.value = true;
  listError.value = "";
  try {
    const data = await api<{ items: Entry[]; total: number }>("/entries?" + params(targetPage));
    // Navigation changes the hash before Vue unmounts the previous list.
    if (current !== sequence || location.hash !== requestedHash) return;
    const lastPage = pageCount(data.total);
    if (targetPage > lastPage) return load(lastPage);
    rows.value = data.items;
    total.value = data.total;
    page.value = targetPage;
    const preferred = selected.value?.entry_id || initialSelection;
    select(data.items.find(row => row.entry_id === preferred) || data.items[0]);
  } catch (e) {
    if (current !== sequence || location.hash !== requestedHash) return;
    rows.value = [];
    total.value = 0;
    listError.value = (e as Error).message;
    void preview();
  } finally {
    if (current === sequence) loading.value = false;
  }
}
function filter() {
  void load(1);
}
watch(query, () => {
  clearTimeout(searchTimer);
  // Do not let an earlier result or a page change overtake the pending search.
  sequence++;
  loading.value = true;
  searchTimer = setTimeout(filter, 300);
}, { flush: "sync" });
onMounted(() => load());
onUnmounted(() => {
  clearTimeout(searchTimer);
  sequence++;
  previewSequence++;
});
</script>

<template>
  <KnowledgeWorkspace label="词条预览" width-key="finesub-team-library-width"
    :category="category" :categories="categories" :category-labels="labels"
    :items="items" :current-id="selected?.id" :busy="loading" refresh-label="刷新知识条目"
    :count="loading ? '正在读取…' : '共 ' + total + ' 条'"
    @update:category="category = $event; filter()" @refresh="load()" @select="select">
    <template #search>
      <h2 class="sr-only">{{ mine ? "我的审核" : "知识条目" }}</h2>
      <form class="search-field" @submit.prevent="filter">
        <button class="icon-button" type="submit" title="查询" aria-label="查询">
          <Icon name="search" :size="17" />
        </button>
        <input ref="searchInput" v-model="query" type="search" aria-keyshortcuts="Control+K Meta+K"
          aria-label="搜索词条" placeholder="搜索名称、别名或正文" />
        <button v-if="hasFilters && !scope" class="icon-button" type="button" aria-label="清除筛选"
          title="清除筛选" @click="resetFilters"><Icon name="close" :size="16" /></button>
      </form>
    </template>
    <template #filters>
      <div class="team-filters">
        <select v-model="status" aria-label="状态筛选" @change="filter">
          <option value="">全部状态</option>
          <option v-for="key in statuses" :key="key" :value="key">{{ labels[key] }}</option>
        </select>
        <select v-model="reviewed" aria-label="我的审核记录" @change="filter">
          <option value="">全部记录</option>
          <option value="no">我未审核</option>
          <option value="yes">我已审核</option>
        </select>
      </div>
      <div v-if="scope" class="filter-summary">
        <span>{{ scope }}</span>
        <button v-if="!props.mine || query || status || category || reviewed || batch || group"
          class="text-button muted" @click="resetFilters">清除筛选</button>
      </div>
    </template>
    <template #indicator="{ item }">
      <span v-if="item.operation === 'delete'" class="badge rejected">拟删除</span>
      <span v-else class="badge" :class="item.status">
        {{ item.published ? "已发布" : item.status === "approved" ? "待发布" : labels[item.status] }}
      </span>
    </template>
    <template #pagination>
      <div v-if="pages > 1" class="page-buttons">
        <button class="icon-button" aria-label="上一页" title="上一页" :disabled="page === 1 || loading"
          @click="load(page - 1)"><Icon name="back" :size="16" /></button>
        <span>{{ page }} / {{ pages }}</span>
        <button class="icon-button" aria-label="下一页" title="下一页" :disabled="page >= pages || loading"
          @click="load(page + 1)"><Icon name="chevron" :size="16" /></button>
      </div>
    </template>
    <template v-if="selected" #heading>
      <h1 :title="selected.title">{{ selected.title }}</h1>
      <span class="badge" :class="selected.status">{{ labels[selected.status] }}</span>
      <button class="text-button" :disabled="loading" @click="openEntry">
        {{ reviewing ? "开始审核" : "查看详情" }}<Icon name="chevron" :size="15" />
      </button>
    </template>
    <template v-if="selected && detail">
      <div class="document-toolbar">
        <div class="tabs" role="group" aria-label="正文视图">
          <button v-for="(text, key) in tabs" :key="key" :class="{ active: tab === key }"
            :aria-pressed="tab === key" @click="tab = key">{{ text }}</button>
        </div>
        <span class="small-text muted">{{ date(selected.created_at) }}</span>
      </div>
      <div :key="tab" class="document-body preview">
        <Markdown v-if="tab === 'read'" :text="previewText(detail.entry.content)" />
        <pre v-else-if="tab === 'raw'" class="editor-body raw-document">{{ detail.entry.content }}</pre>
        <Diff v-else :lines="detail.diff" />
      </div>
      <footer class="document-footer">
        <span>{{ [labels[selected.category], selected.kind].filter(Boolean).join(" · ") }}</span>
        <span v-if="selected.operation === 'delete'" class="badge rejected">拟删除</span>
        <span>v{{ selected.number }}{{ selected.published ? " · 已发布" : selected.status === "approved" ? " · 待发布" : "" }}</span>
      </footer>
    </template>
    <div v-else class="empty-state">
      <template v-if="listError || detailError">
        <p class="form-error" role="alert">{{ listError || detailError }}</p>
        <button class="button" @click="listError ? load() : preview(selected)">重试</button>
      </template>
      <template v-else-if="loading || selected"><span class="spinner"></span>正在读取…</template>
      <template v-else-if="hasFilters"><Icon name="search" :size="32" />没有找到匹配的知识</template>
      <template v-else>
        <Icon name="book" :size="32" />
        <h3>团队知识库还没有词条</h3>
        <p>通过「提交改动」导入词条、知识库包或公开资料。</p>
      </template>
    </div>
  </KnowledgeWorkspace>
</template>

<style scoped>
.search-field { padding-inline: 4px; gap: 0; }
.search-field:has(button[type=button]) input::-webkit-search-cancel-button { display: none; }
.team-filters { display: grid; grid-template-columns: 1fr 1fr; gap: 8px; margin-top: 8px; }
.team-filters select { --control-inset: 8px; --select-toggle-width: 26px; width: 100%; }
.filter-summary, .page-buttons { display: flex; align-items: center; }
.filter-summary { justify-content: space-between; margin-top: 8px; font-size: var(--text-sm); }
.page-buttons { white-space: nowrap; }
.document-body { flex: 1; min-height: 0; overflow: auto; }
.document-footer { gap: 12px; }
.document-footer span:first-child { flex: 1; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
