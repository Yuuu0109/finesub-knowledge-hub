<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from "vue";
import { api, date, labels, type Entry } from "../api";
import { useApp } from "../context";
import Icon from "../components/Icon.vue";
import { queueParams } from "../workflow";
const props = defineProps<{
  mine?: boolean;
  search?: string;
  initialStatus?: string;
  initialQuery?: string;
}>();
const { go, toast } = useApp();
const categories = ["", "common", "streamer", "style", "translation"];
const initial = queueParams(props.initialQuery);
const rows = ref<Entry[]>([]),
  query = ref(initial.get("q") || props.search || ""),
  status = ref(
    ["pending", "needs_changes", "approved", "rejected"].includes(
      initial.get("status") || props.initialStatus || "",
    )
      ? initial.get("status") || props.initialStatus!
      : "",
  ),
  category = ref(initial.get("category") || ""),
  reviewed = ref(initial.get("reviewed") || ""),
  page = ref(Math.max(1, Number(initial.get("page")) || 1)),
  total = ref(0),
  loading = ref(false);
let sequence = 0;
function params() {
  const p = new URLSearchParams(initial);
  for (const [key, value] of Object.entries({ q: query.value, status: status.value,
    category: category.value, reviewed: reviewed.value, mine: props.mine || initial.get("mine") === "true" ? "true" : "", page: String(page.value) })) {
    if (value) p.set(key, value); else p.delete(key);
  }
  return p;
}
function openEntry(entry: Entry) { go("review", entry.entry_id, params().toString()); }
function resetFilters() {
  query.value = ""; status.value = ""; category.value = ""; reviewed.value = "";
  for (const key of ["batch_id", "group_id", "mine"]) initial.delete(key);
  filter();
}
async function load() {
  const current = ++sequence;
  loading.value = true;
  try {
    const p = params();
    const data = await api("/entries?" + p);
    if (current === sequence) {
      rows.value = data.items;
      total.value = data.total;
      history.replaceState(null, "", `#/${props.mine ? "mine" : "entries"}?${p}`);
    }
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    if (current === sequence) loading.value = false;
  }
}
function filter() {
  page.value = 1;
  load();
}
watch(
  () => props.search,
  (v) => {
    query.value = v || "";
    filter();
  },
);
onMounted(load);
onUnmounted(() => { sequence++; });
</script>
<template>
  <div class="page-heading library-heading">
    <div>
      <h1>{{ mine ? "我的审核" : "知识条目" }}</h1>
      <p v-if="initial.get('batch_id')">当前导入批次</p>
      <p v-else-if="initial.get('group_id')">关联变更组</p>
    </div>
    <div class="heading-actions">
      <button class="button" @click="go('quick')">
        <Icon name="check" :size="17" />改动审核
      </button>
      <button class="button primary" @click="go('contribute')">
        <Icon name="upload" :size="17" />提交改动
      </button>
    </div>
  </div>
  <div class="queue-tabs library-categories" role="group" aria-label="分类筛选">
    <button
      v-for="key in categories"
      :key="key"
      :class="{ active: category === key }"
      :aria-pressed="category === key"
      @click="category = key; filter()"
    >
      {{ key ? labels[key] : "全部" }}
    </button>
  </div>
  <section class="panel">
    <form class="filter-bar" @submit.prevent="filter">
      <div class="search-field">
        <Icon name="search" :size="18" /><input
          v-model="query"
          aria-label="搜索词条"
          placeholder="搜索名称、别名或正文"
        />
      </div>
      <select v-model="status" aria-label="状态筛选" @change="filter">
        <option value="">全部状态</option>
        <option value="pending">待确认</option>
        <option value="needs_changes">待补充</option>
        <option value="approved">已通过</option>
        <option value="rejected">已驳回</option>
      </select>
      <select v-model="reviewed" aria-label="我的审核记录" @change="filter">
        <option value="">全部记录</option>
        <option value="no">我未审核</option>
        <option value="yes">我已审核</option>
      </select>
      <button class="button" type="submit">查询</button>
      <button type="button" class="text-button muted" @click="resetFilters">清除筛选</button>
      <button type="button" class="icon-button" aria-label="刷新知识条目" :disabled="loading" @click="load">
        <Icon name="refresh" :size="17" />
      </button>
      <button
        v-if="rows.length && (mine || status === 'pending' || reviewed || initial.has('batch_id') || initial.has('group_id'))"
        type="button"
        class="text-button"
        :disabled="loading"
        @click="openEntry(rows[0]!)"
      >
        开始审核<Icon name="arrow" :size="15" />
      </button>
    </form>
    <div class="table-scroll">
      <table>
        <thead>
          <tr>
            <th class="entry-title-column">词条</th>
            <th>分类</th>
            <th>状态</th>
            <th>更新时间</th>
            <th><span class="sr-only">操作</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="entry in rows" :key="entry.id">
            <td class="entry-title">
              <button class="table-title" @click="openEntry(entry)">
                {{ entry.title
                }}<span
                  v-if="entry.operation === 'delete'"
                  class="badge rejected"
                  >拟删除</span
                >
              </button>
              <div class="table-subtitle">{{ entry.summary }}</div>
            </td>
            <td class="entry-category">
              <span>{{ labels[entry.category] }}</span
              ><small class="cell-note">{{ entry.kind || "—" }}</small>
            </td>
            <td class="entry-status">
              <span class="badge" :class="entry.status">{{
                labels[entry.status]
              }}</span
              ><small class="cell-note">{{
                entry.published ? "已发布" : "v" + entry.number
              }}</small>
            </td>
            <td class="entry-date nowrap muted">{{ date(entry.created_at) }}</td>
            <td class="entry-open">
              <button class="text-button" @click="openEntry(entry)">
                查看<Icon name="chevron" :size="14" />
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-if="!rows.length && !loading" class="empty-state">
      <Icon name="search" :size="36" />
      <h3 v-if="query || status || reviewed || category || mine || initial.has('batch_id') || initial.has('group_id')">
        没有找到匹配的知识
      </h3>
      <template v-else>
        <h3>团队知识库还没有词条</h3>
        <p class="muted">通过「提交改动」导入词条、知识库包或公开资料。</p>
      </template>
    </div>
    <div v-if="loading" class="loading-inline"><span class="spinner"></span>正在读取…</div>
    <div class="pagination">
      <span
        >共 {{ total }} 条 · 第 {{ page }} /
        {{ Math.max(1, Math.ceil(total / 30)) }} 页</span
      >
      <div>
        <button
          class="button small"
          :disabled="page === 1 || loading"
          @click="
            page--;
            load();
          "
        >
          上一页</button
        ><button
          class="button small"
          :disabled="page * 30 >= total || loading"
          @click="
            page++;
            load();
          "
        >
          下一页
        </button>
      </div>
    </div>
  </section>
</template>

<style scoped>
@media (max-width: 720px) {
  .library-heading {
    flex-wrap: wrap;
    align-items: center;
  }
  .library-heading .button,
  .library-categories button {
    min-height: 44px;
  }
  .library-categories {
    gap: 2px;
  }
  .library-categories button {
    flex: 1 0 auto;
    justify-content: center;
    padding-inline: 4px;
    font-size: var(--text-sm);
  }
  .filter-bar select {
    flex: 1 0 40%;
  }
  .table-scroll {
    scrollbar-gutter: auto;
  }
  .table-scroll table {
    min-width: 0;
    display: block;
  }
  thead {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
  }
  tbody {
    display: block;
  }
  tbody tr {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    grid-template-areas: "title status" "category open" "date open";
    padding: 14px;
    gap: 4px 12px;
    align-items: center;
    border-bottom: 1px solid var(--line-1);
  }
  .table-scroll td {
    padding: 0;
    border: 0;
    height: auto;
    overflow-wrap: anywhere;
  }
  .entry-title { grid-area: title; }
  .entry-status { grid-area: status; text-align: right; }
  .entry-category { grid-area: category; }
  .entry-category .cell-note { display: inline; margin-left: 8px; }
  .entry-date { grid-area: date; font-size: var(--text-xs); }
  .entry-open { grid-area: open; text-align: right; }
  .entry-open button { min-height: 44px; }
  .table-title, .table-subtitle { max-width: 100%; }
}
</style>
