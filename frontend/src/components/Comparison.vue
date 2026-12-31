<script setup lang="ts">
defineProps<{
  row: { before: string; after: string; section: string };
  compact?: boolean;
}>();
</script>

<template>
  <section class="comparison" :class="{ compact }">
    <div class="caption">
      <span>{{ row.section }}</span>
      <span
        class="badge"
        :class="!row.after ? 'deleted' : row.before ? 'changed' : 'new'"
      >
        {{ !row.after ? "删除" : row.before ? "修改" : "新增" }}
      </span>
    </div>
    <div class="pair">
      <div v-if="row.before" class="former">
        <small>原内容</small>
        <p>{{ row.before }}</p>
      </div>
      <div v-if="row.after" class="proposed">
        <small>{{ row.before ? "拟改为" : "拟新增" }}</small>
        <p>{{ row.after }}</p>
      </div>
    </div>
  </section>
</template>

<style scoped>
.comparison {
  margin: 22px 0;
}
.caption,
.pair {
  display: flex;
  gap: 10px;
  align-items: center;
}
.caption {
  color: var(--ink-2);
  margin-bottom: 10px;
  font-weight: 600;
}
.pair {
  align-items: stretch;
}
.pair > div {
  flex: 1;
  min-width: 0;
  padding: 18px 20px;
  border-radius: var(--r-sm);
  border-left: 4px solid;
}
.former {
  background: var(--surface-2);
  color: var(--ink-3);
  border-left-color: var(--line-2);
}
.proposed {
  background: var(--green-50);
  color: var(--green-700);
  border-left-color: var(--green-600);
}
small {
  font-size: var(--text-xs);
  font-weight: 600;
}
.pair p {
  font-family: var(--font-serif);
  font-variant-numeric: normal;
  color: var(--ink-1);
  font-size: var(--text-xl);
  font-weight: 500;
  line-height: 1.65;
  white-space: pre-wrap;
  margin: 6px 0 0;
  overflow-wrap: anywhere;
}
.compact {
  margin: 12px 0;
}
.compact p {
  font: var(--text-md)/1.6 var(--font-sans);
}
.compact .pair > div {
  padding: 10px 14px;
}
@media (max-width: 680px) {
  .comparison {
    margin: 15px 0;
  }
  .pair {
    flex-direction: column;
  }
  .pair > div {
    padding: 12px 14px;
  }
  .pair p {
    font-size: var(--text-emphasis);
    margin-top: 3px;
  }
}
</style>
