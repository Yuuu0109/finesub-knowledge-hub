<script setup lang="ts">
import { computed, defineAsyncComponent } from "vue";
import { useApp } from "../context";

const props = defineProps<{
  tab?: "contribute" | "merge" | "imports";
  batchId?: string;
}>();

const Contribute = defineAsyncComponent(() => import("./Contribute.vue"));
const MergeWorkbench = defineAsyncComponent(() => import("./MergeWorkbench.vue"));
const Imports = defineAsyncComponent(() => import("./Imports.vue"));

const { user, go } = useApp();
const admin = computed(() => user.value?.role === "admin");
const current = computed<"contribute" | "merge" | "imports">(() => {
  if (props.tab === "merge" && admin.value) return "merge";
  if (props.tab === "imports" && admin.value) return "imports";
  return "contribute";
});

const tabs = computed(() => [
  { id: "contribute" as const, label: "提交改动" },
  ...(admin.value
    ? [
        { id: "merge" as const, label: "多源汇总" },
        { id: "imports" as const, label: "导入批次" },
      ]
    : []),
]);
</script>

<template>
  <section class="ingest-hub">
    <nav v-if="tabs.length > 1" class="queue-tabs hub-tabs" aria-label="整理与合并方式">
      <button
        v-for="t in tabs"
        :key="t.id"
        :class="{ active: current === t.id }"
        :aria-current="current === t.id ? 'page' : undefined"
        @click="go(t.id)"
      >
        {{ t.label }}
      </button>
    </nav>
    <MergeWorkbench v-if="current === 'merge'" />
    <Imports v-else-if="current === 'imports'" :batch-id="batchId" />
    <Contribute v-else />
  </section>
</template>

<style scoped>
.hub-tabs {
  margin-bottom: 18px;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--line-1);
}
</style>
