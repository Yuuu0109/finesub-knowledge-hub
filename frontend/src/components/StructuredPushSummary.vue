<script setup lang="ts">
import { computed, ref } from "vue";
import type { PushSummary } from "../api";

const props = defineProps<{ summary: PushSummary; compact?: boolean }>();
const relations = { see_also: "另见", supersedes: "取代", part_of: "属于" };
const total = computed(() => props.summary.misheard_count + props.summary.links_count);
const expanded = ref(!props.compact && total.value <= 6);
const page = ref(1);
const size = 25;
const offset = computed(() => (page.value - 1) * size);
// Resolve the shared labels only for visible rows. One long name can occur
// in thousands of relationships in a single contribution.
const words = computed(() => props.summary.misheard.slice(offset.value, offset.value + size));
const links = computed(() => {
  const start = offset.value - props.summary.misheard.length;
  return props.summary.links.slice(Math.max(0, start), Math.max(0, start + size));
});
function name(id: number) {
  return ("#" + id + " " + (props.summary.labels[id] || "")).trim();
}
</script>

<template>
  <details v-if="total" class="push-summary" :open="expanded"
    @toggle="expanded = ($event.currentTarget as HTMLDetailsElement).open">
    <summary>误听词 {{ summary.misheard_count }} 条 · 内部关系 {{ summary.links_count }} 条</summary>
    <template v-if="expanded">
      <p class="muted">只增补缺少的误听词和关系，保留已有设置。新增误听词默认关闭模糊匹配。</p>
      <div class="additions">
        <p v-for="(row, i) in words" :key="'word' + i">
          {{ name(row.node) }} <b>误听词</b> {{ row.value }}
        </p>
        <p v-for="(row, i) in links" :key="'link' + i">
          {{ name(row.source) }} <b>{{ relations[row.rel] || row.rel }}</b> {{ name(row.target) }}
        </p>
      </div>
      <div v-if="total > size" class="tools">
        <button type="button" class="button small" :disabled="page <= 1" @click="page--">上一页</button>
        <span>{{ page }} / {{ Math.ceil(total / size) }}</span>
        <button type="button" class="button small" :disabled="page * size >= total" @click="page++">下一页</button>
      </div>
    </template>
  </details>
</template>

<style scoped>
.push-summary {
  flex-basis: 100%;
  min-width: 0;
  margin: 10px 0;
  font-size: var(--text-sm);
  overflow-wrap: anywhere;
  cursor: auto;
}
summary { color: var(--brand-700); cursor: pointer; }
p { margin: 6px 0; }
.additions { max-height: 224px; overflow: auto; }
.additions p { border-top: 1px solid var(--line-1); padding-top: 6px; white-space: pre-wrap; }
b { color: var(--brand-700); }
.tools { display: flex; gap: 8px; align-items: center; margin-top: 8px; }
</style>
