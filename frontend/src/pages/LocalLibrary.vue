<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import ActionMenu from "../components/ActionMenu.vue";
import Icon from "../components/Icon.vue";
import LearningArchive from "../components/LearningArchive.vue";
import LocalKnowledgeDialog from "../components/LocalKnowledgeDialog.vue";
import NonokaExtract from "../components/NonokaExtract.vue";
import NonokaFolderPicker from "../components/NonokaFolderPicker.vue";
import NonokaSlots from "../components/NonokaSlots.vue";
import { getNonokaStatus, type NonokaStatusView } from "../desktopLocal";

const status = ref<NonokaStatusView | null>(null);
const operation = ref<"merge" | "replace" | "">("");
const switching = ref("");
const loading = ref(false);
const error = ref("");
const notice = ref("");
const archiveOpen = ref(false);
const showArchiveLink = ref(false);
const current = computed(() => status.value?.slots.find((s) => s.active));
const busy = computed(() => loading.value || !!switching.value);

async function load() {
  if (loading.value) return;
  loading.value = true;
  error.value = "";
  try {
    status.value = await getNonokaStatus();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
    status.value = null;
  } finally {
    loading.value = false;
  }
}
onMounted(() => {
  void load();
  window.addEventListener("desktop-local-changed", load);
});
onUnmounted(() => window.removeEventListener("desktop-local-changed", load));
</script>

<template>
  <div class="library-home">
    <div class="page-heading">
      <div>
        <h1>知识库配置</h1>
        <p class="muted small-text">在本机管理 Nonoka 知识库，合并结果可先另存为 ZIP。</p>
      </div>
      <NonokaFolderPicker v-model="status" :busy="busy" @error="error = $event" />
    </div>
    <div class="panel current-panel">
      <div class="library-current">
        <span class="library-icon"><Icon name="book" :size="26" /></span>
        <div class="library-name">
          <div class="library-title">
            <h2 v-if="status?.hasLiveDb">{{ status.activeLabel || "当前知识库" }}</h2>
            <h2 v-else>{{ loading ? "正在读取知识库…" : "未找到本机知识库" }}</h2>
            <span v-if="status?.hasLiveDb" class="badge approved">使用中</span>
            <span v-if="status?.hasUnsavedEdits" class="badge pending">有本地改动</span>
            <span v-else-if="status?.hasLiveDb && current?.subjects" class="muted small-text">{{ current.subjects }} 个词条</span>
          </div>
          <code v-if="status?.hasLiveDb" class="muted small-text">{{ status.nonokaDir }}</code>
          <span v-else-if="status && !loading" class="muted small-text">请选择包含 knowledge.sqlite 的文件夹</span>
        </div>
        <div class="library-actions">
          <button class="icon-button" aria-label="刷新本地知识库" title="刷新本地知识库" :disabled="busy" @click="load">
            <Icon name="refresh" :size="17" />
          </button>
          <button class="button primary" :disabled="busy" @click="operation = 'merge'">
            <Icon name="merge" :size="16" />合并知识库
          </button>
          <ActionMenu label="更多知识库操作" :disabled="busy">
            <NonokaExtract :current="status?.hasLiveDb" :disabled="busy" />
            <button class="button" :disabled="busy" @click="operation = 'replace'">
              <Icon name="swap" :size="16" />替换知识库
            </button>
            <button class="button" :disabled="busy" @click="archiveOpen = true">
              <Icon name="clock" :size="16" />学习归档
            </button>
          </ActionMenu>
        </div>
      </div>
    </div>
    <p v-if="error" role="alert" class="form-error">{{ error }}</p>
    <p v-else-if="notice" role="status" class="green-text">
      {{ notice }}
      <button v-if="showArchiveLink" class="text-button" @click="archiveOpen = true">查看学习归档</button>
    </p>
    <LearningArchive v-if="archiveOpen" @close="archiveOpen = false" />
    <NonokaSlots
      v-model="status"
      v-model:switching="switching"
      class="panel saved-libraries"
      :busy="loading"
      @error="error = $event"
      @notice="notice = $event; showArchiveLink = false"
    />
    <LocalKnowledgeDialog
      v-if="operation"
      :merge="operation === 'merge'"
      :current="!!status?.hasLiveDb"
      @close="operation = ''"
      @applied="notice = $event"
      @archived="showArchiveLink = $event"
    />
  </div>
</template>

<style scoped>
.library-home {
  max-width: 1080px;
  margin-inline: auto;
}
.library-current, .library-title, .library-actions {
  display: flex;
  align-items: center;
  gap: 12px;
}
.library-current {
  padding: 26px 24px;
  gap: 18px;
}
.library-icon {
  display: grid;
  place-items: center;
  flex: none;
  width: 52px;
  height: 52px;
  border-radius: var(--r-lg);
  color: var(--brand-700);
  background: var(--brand-50);
}
.library-name {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}
.library-title {
  flex-wrap: wrap;
  margin-bottom: 5px;
}
.library-name code {
  font-family: var(--font-mono);
}
.current-panel { overflow: visible; }
.library-actions { gap: 8px; }
.library-home > p {
  margin-top: 16px;
  overflow-wrap: anywhere;
}
.library-home .saved-libraries {
  margin-top: 24px;
  padding: 20px 24px;
  gap: 18px;
}
</style>
