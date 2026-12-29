<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import Modal from "./Modal.vue";
import Icon from "./Icon.vue";
import LLMModelInput from "./LLMModelInput.vue";
import FormValidation from "./FormValidation.vue";
import {
  getLocalConfig,
  saveLocalConfig,
  testLLMConfig,
  getNonokaStatus,
  pickNonokaDir,
  switchNonokaSlot,
  rollbackNonokaSlot,
  notifyDesktopLocalChanged,
  isCLIProvider,
  providerNames,
  type LLMProviderId,
  type LLMModelQuery,
  type LLMTestResult,
  type LocalConfigView,
  type NonokaStatusView,
} from "../desktopLocal";
import { date } from "../api";

const open = ref(false);
const tab = ref<"llm" | "nonoka">("llm");
const busy = ref(false);
const testing = ref(false);
const switchingSlot = ref("");
const error = ref("");
const notice = ref("");
const testResult = ref<LLMTestResult | null>(null);
const llmForm = ref<HTMLFormElement>();

const cfg = ref<LocalConfigView | null>(null);
const nonoka = ref<NonokaStatusView | null>(null);

const nonokaDir = ref("");
const provider = ref<LLMProviderId>("codex");
const model = ref("");
const baseUrl = ref("");
const apiKey = ref("");
const clearApiKey = ref(false);
const cliPath = ref("");
const codexHome = ref("");
const timeout = ref(180);
const drafts = new Map<LLMProviderId, { model: string; baseUrl: string; cliPath: string }>();

const cliMode = computed(() => isCLIProvider(provider.value));
const basePlaceholder = computed(() => {
  if (provider.value === "gemini") return "https://generativelanguage.googleapis.com/v1beta";
  if (provider.value === "anthropic") return "https://api.anthropic.com/v1";
  return "https://api.openai.com/v1";
});
const modelPlaceholder = computed(() => {
  if (cliMode.value) return "留空使用默认模型";
  if (provider.value === "gemini") return "gemini-2.5-flash";
  if (provider.value === "anthropic") return "claude-sonnet-4-5";
  return "deepseek-chat / gpt-4.1-mini";
});

function cleanBase(value: string) {
  return value.trim().replace(/\/+$/, "");
}

const savedKeyMatches = computed(() => {
  const llm = cfg.value?.llm;
  if (!llm?.hasApiKey) return false;
  const savedBase = llm.apiKeyProvider ? llm.apiKeyBaseUrl : llm.baseUrl;
  return (llm.apiKeyProvider || llm.provider) === provider.value &&
    (savedBase || basePlaceholder.value) === (cleanBase(baseUrl.value) || basePlaceholder.value);
});

// Editing a model, timeout or knowledge directory must not restart discovery.
const modelQuery = computed<LLMModelQuery>(() => ({
  provider: provider.value,
  baseUrl: cliMode.value ? "" : cleanBase(baseUrl.value),
  apiKey: cliMode.value || clearApiKey.value ? "" : apiKey.value.trim(),
  clearApiKey: clearApiKey.value,
  cliPath: cliMode.value ? cliPath.value.trim() : "",
  codexHome: provider.value === "codex" ? codexHome.value.trim() : "",
}));

function selectProvider(event: Event) {
  drafts.set(provider.value, { model: model.value, baseUrl: baseUrl.value, cliPath: cliPath.value });
  provider.value = (event.target as HTMLSelectElement).value as LLMProviderId;
  const draft = drafts.get(provider.value);
  const saved = cfg.value?.llm;
  model.value = draft?.model || "";
  baseUrl.value = draft?.baseUrl ?? (saved?.apiKeyProvider === provider.value ? saved.apiKeyBaseUrl || "" : "");
  cliPath.value = draft?.cliPath || "";
  apiKey.value = "";
  clearApiKey.value = false;
  markEdited();
}

function markEdited() {
  testResult.value = null;
  notice.value = "";
}

function editBaseUrl(event: Event) {
  const next = (event.target as HTMLInputElement).value;
  if ((cleanBase(next) || basePlaceholder.value) !== (cleanBase(baseUrl.value) || basePlaceholder.value)) {
    apiKey.value = "";
    clearApiKey.value = false;
  }
  baseUrl.value = next;
}

function syncForm(view: LocalConfigView) {
  cfg.value = view;
  nonokaDir.value = view.nonokaDir;
  provider.value = view.llm.provider;
  model.value = view.llm.model;
  baseUrl.value = view.llm.baseUrl;
  apiKey.value = "";
  clearApiKey.value = false;
  cliPath.value = view.llm.cliPath;
  codexHome.value = view.llm.codexHome;
  timeout.value = view.llm.timeout || 180;
}

function buildInput() {
  return {
    nonokaDir: nonokaDir.value.trim(),
    provider: provider.value,
    model: model.value.trim(),
    baseUrl: baseUrl.value.trim(),
    apiKey: apiKey.value.trim(),
    clearApiKey: clearApiKey.value,
    cliPath: cliPath.value.trim(),
    codexHome: codexHome.value.trim(),
    timeout: Number(timeout.value) || 180,
  };
}

async function loadAll() {
  busy.value = true;
  error.value = "";
  try {
    syncForm(await getLocalConfig());
    nonoka.value = await getNonokaStatus();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}

async function openDialog(initialTab: "llm" | "nonoka" = "llm") {
  drafts.clear();
  cfg.value = null;
  tab.value = initialTab;
  error.value = "";
  notice.value = "";
  testResult.value = null;
  open.value = true;
  await loadAll();
}

function closeDialog() {
  open.value = false;
  apiKey.value = "";
  drafts.clear();
}

async function save() {
  busy.value = true;
  error.value = "";
  notice.value = "";
  try {
    const updated = await saveLocalConfig(buildInput());
    syncForm(updated);
    nonoka.value = await getNonokaStatus();
    notice.value = "已保存到本机";
    notifyDesktopLocalChanged();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}

async function runTest() {
  if (!llmForm.value?.reportValidity()) return;
  testing.value = true;
  error.value = "";
  notice.value = "";
  testResult.value = null;
  try {
    testResult.value = await testLLMConfig(buildInput());
  } catch (e) {
    testResult.value = { ok: false, detail: e instanceof Error ? e.message : String(e) };
  } finally {
    testing.value = false;
  }
}

async function chooseNonokaDir() {
  busy.value = true;
  error.value = "";
  notice.value = "";
  try {
    const updated = await pickNonokaDir();
    syncForm(updated);
    nonoka.value = await getNonokaStatus();
    notice.value = "已更新 Nonoka 路径";
    notifyDesktopLocalChanged();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}

async function restoreDefaultDir() {
  nonokaDir.value = "";
  await save();
}

async function switchTo(slotName: string) {
  switchingSlot.value = slotName;
  error.value = "";
  notice.value = "";
  try {
    const res = await switchNonokaSlot(slotName);
    nonoka.value = res.status;
    notice.value = res.savedPreviousEdits
      ? `已切换至 ${res.status.activeLabel || res.active}（原改动已自动保存）`
      : `已切换至 ${res.status.activeLabel || res.active}`;
    notifyDesktopLocalChanged();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    switchingSlot.value = "";
  }
}

async function rollbackSlot() {
  switchingSlot.value = "__rollback__";
  error.value = "";
  notice.value = "";
  try {
    const res = await rollbackNonokaSlot();
    nonoka.value = res.status;
    notice.value = `已回退至 ${res.status.activeLabel || res.active}`;
    notifyDesktopLocalChanged();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    switchingSlot.value = "";
  }
}

function handleOpenEvent(event: Event) {
  const detail = (event as CustomEvent<{ tab?: "llm" | "nonoka" }>).detail;
  void openDialog(detail?.tab === "nonoka" ? "nonoka" : "llm");
}

onMounted(() => window.addEventListener("open-desktop-tools", handleOpenEvent));
onUnmounted(() => window.removeEventListener("open-desktop-tools", handleOpenEvent));
</script>

<template>
  <button
    type="button"
    class="desktop-tool-button"
    title="模型和知识库设置"
    @click="openDialog('llm')"
  >
    <Icon name="settings" :size="14" />
    <span>本机配置</span>
  </button>

  <Teleport to="body">
    <Modal v-if="open" title="本机配置" :busy="busy || testing || !!switchingSlot" @close="closeDialog">
      <div class="local-tools">
        <div class="tabs local-tabs" role="tablist" aria-label="本机配置分类">
          <button
            type="button"
            role="tab"
            :aria-selected="tab === 'llm'"
            :class="{ active: tab === 'llm' }"
            @click="tab = 'llm'; error = ''; notice = ''"
          >
            本机模型
          </button>
          <button
            type="button"
            role="tab"
            :aria-selected="tab === 'nonoka'"
            :class="{ active: tab === 'nonoka' }"
            @click="tab = 'nonoka'; error = ''; notice = ''"
          >
            Nonoka 知识库
          </button>
        </div>

        <p v-if="error && tab === 'nonoka'" class="form-error" role="alert">{{ error }}</p>
        <p v-if="notice" class="local-notice" role="status">
          <span class="badge approved">{{ notice }}</span>
        </p>

        <form v-if="tab === 'llm'" ref="llmForm" class="local-form" @input="markEdited" @submit.prevent="save">
          <label>
            模型提供方
            <select :value="provider" :disabled="busy || testing" @change="selectProvider">
              <option v-for="(label, id) in providerNames" :key="id" :value="id">
                {{ label }}
              </option>
            </select>
          </label>

          <template v-if="!cliMode">
            <label>
              接口地址
              <input
                :value="baseUrl"
                @input="editBaseUrl"
                class="mono-input"
                type="url"
                :disabled="busy || testing"
                :placeholder="basePlaceholder"
                autocomplete="off"
                spellcheck="false"
              />
            </label>

            <label>
              API Key
              <input
                v-model="apiKey"
                class="mono-input"
                type="password"
                :disabled="busy || testing || clearApiKey"
                :placeholder="savedKeyMatches && !clearApiKey ? `已保存（${cfg?.llm.apiKeyMask}），留空不变` : '输入本机密钥'"
                autocomplete="new-password"
              />
            </label>
            <label v-if="savedKeyMatches" class="checkbox-label">
              <input v-model="clearApiKey" type="checkbox" :disabled="busy || testing" />
              清除已保存的 API Key
            </label>
          </template>

          <LLMModelInput
            v-if="cfg || !busy"
            v-model="model"
            :query="modelQuery"
            :saved-cli-path="cfg?.llm.provider === provider ? cfg.llm.cliPath : ''"
            :disabled="busy || testing"
            :placeholder="modelPlaceholder"
            @update:model-value="markEdited"
          />

          <details class="advanced-opts">
            <summary>高级选项</summary>
            <div class="advanced-fields">
              <template v-if="cliMode">
                <label>
                  CLI 路径（选填）
                  <input
                    v-model="cliPath"
                    class="mono-input"
                    :disabled="busy || testing"
                    placeholder="留空自动查找"
                    autocomplete="off"
                    spellcheck="false"
                  />
                </label>
                <label v-if="provider === 'codex'">
                  CODEX_HOME（选填）
                  <input
                    v-model="codexHome"
                    class="mono-input"
                    :disabled="busy || testing"
                    placeholder="留空使用默认登录目录"
                    autocomplete="off"
                    spellcheck="false"
                  />
                </label>
              </template>
              <label class="timeout-field">
                单次超时（秒）
                <input
                  v-model.number="timeout"
                  class="mono-input"
                  type="number"
                  min="15"
                  max="900"
                  :disabled="busy || testing"
                />
              </label>
            </div>
          </details>

          <FormValidation :error="error" />

          <div
            v-if="testResult"
            class="test-result"
            :class="testResult.ok ? 'ok' : 'fail'"
            role="status"
          >
            <span class="badge" :class="testResult.ok ? 'approved' : 'rejected'">
              {{ testResult.detail }}
            </span>
            <details v-if="testResult.cliPath" class="location">
              <summary>程序位置</summary>
              <code class="mono-path">{{ testResult.cliPath }}</code>
            </details>
          </div>

          <div class="modal-actions">
            <button type="button" class="button" :disabled="busy || testing" @click="runTest">
              {{ testing ? "检测中…" : "检测连接" }}
            </button>
            <button type="submit" class="button primary" :disabled="busy || testing">
              {{ busy ? "保存中…" : "保存配置" }}
            </button>
          </div>
        </form>

        <div v-else class="nonoka-panel">
          <div class="path-row">
            <div class="path-meta">
              <span class="field-label">Nonoka 知识库目录</span>
              <code class="mono-path">{{ nonoka?.nonokaDir || cfg?.effectiveNonokaDir || "—" }}</code>
            </div>
            <div class="tools">
              <button type="button" class="button small" :disabled="busy || !!switchingSlot" @click="chooseNonokaDir">
                选择目录
              </button>
              <button
                v-if="cfg?.nonokaDir"
                type="button"
                class="text-button"
                :disabled="busy || !!switchingSlot"
                @click="restoreDefaultDir"
              >
                恢复默认
              </button>
            </div>
          </div>

          <div v-if="nonoka" class="status-strip">
            <span class="badge" :class="nonoka.hasLiveDb ? 'approved' : 'needs_changes'">
              {{ nonoka.hasLiveDb ? (nonoka.activeLabel ? `当前：${nonoka.activeLabel}` : "检测到未纳管知识库") : "未发现 knowledge.sqlite" }}
            </span>
            <span v-if="nonoka.hasUnsavedEdits" class="badge pending">有未同步改动</span>
            <span class="muted small-text mono-num">glossary {{ nonoka.glossaryFiles }} 份受保护</span>
          </div>

          <div class="slot-section">
            <div class="slot-head">
              <h3>已保存槽位</h3>
              <button
                v-if="nonoka?.previous"
                type="button"
                class="text-button"
                :disabled="busy || !!switchingSlot"
                @click="rollbackSlot"
              >
                {{ switchingSlot === "__rollback__" ? "回退中…" : "回退上一槽位" }}
              </button>
            </div>

            <div v-if="nonoka?.slots.length" class="slot-list">
              <div v-for="slot in nonoka.slots" :key="slot.name" class="slot-row">
                <div class="slot-info">
                  <div class="slot-title">
                    <strong>{{ slot.label }}</strong>
                    <span class="tag">{{ slot.name }}</span>
                    <span v-if="slot.active" class="tag current">使用中</span>
                  </div>
                  <div class="slot-meta muted small-text">
                    <span v-if="slot.releaseName">{{ slot.releaseName }}</span>
                    <span v-if="slot.subjects" class="mono-num">{{ slot.subjects }} 词条</span>
                    <span v-if="slot.updatedAt">{{ date(slot.updatedAt) }}</span>
                  </div>
                </div>
                <button
                  v-if="!slot.active"
                  type="button"
                  class="button small"
                  :disabled="busy || !!switchingSlot"
                  @click="switchTo(slot.name)"
                >
                  {{ switchingSlot === slot.name ? "切换中…" : "切换" }}
                </button>
              </div>
            </div>
            <p v-else class="empty-small slot-empty">
              暂无已纳管槽位。在「发布版本」点击「一键替换到本机 Nonoka」时会自动备份原个人库。
            </p>
          </div>
        </div>
      </div>
    </Modal>
  </Teleport>
</template>

<style scoped>
.desktop-tool-button {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  border: 0;
  background: transparent;
  color: var(--ink-2);
  padding: 0 8px;
  border-radius: var(--r-sm);
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
}
.desktop-tool-button:hover {
  background: var(--surface-1);
  color: var(--ink-1);
}
.local-tools {
  display: grid;
  gap: 16px;
}
.local-tabs {
  border-bottom: 1px solid var(--line-1);
  margin: -4px 0 0;
}
.local-tabs button {
  padding: 10px 0;
  transition: none;
}
.local-tabs button.active {
  color: var(--brand-600);
  border-bottom-color: var(--brand-500);
}
.advanced-opts {
  border-top: 1px solid var(--line-1);
  padding-top: 8px;
}
.advanced-opts summary {
  cursor: pointer;
  font-size: var(--text-xs);
  color: var(--ink-3);
  padding: 2px 0;
}
.advanced-fields {
  display: grid;
  gap: 12px;
  padding-top: 10px;
}
.advanced-fields > label {
  margin: 0;
}
.local-notice {
  padding: 8px 12px;
  background: var(--green-50);
  border: 1px solid var(--green-100);
  border-radius: var(--r-md);
}
.local-form {
  display: grid;
  gap: 14px;
}
.local-form > label {
  margin: 0;
}
.timeout-field {
  max-width: 180px;
}
.mono-input,
.mono-path,
.mono-num {
  font-family: var(--font-mono);
}
.mono-path {
  display: block;
  font-size: 12px;
  color: var(--ink-2);
  overflow-wrap: anywhere;
  line-height: 1.5;
}
.test-result {
  display: grid;
  gap: 6px;
  padding: 10px 12px;
  border-radius: var(--r-md);
  border: 1px solid var(--line-1);
  background: var(--surface-2);
}
.test-result.ok {
  border-color: var(--green-100);
  background: var(--green-50);
}
.test-result.fail {
  border-color: var(--red-100);
  background: var(--red-50);
}
.nonoka-panel {
  display: grid;
  gap: 16px;
}
.path-row {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.path-meta {
  flex: 1;
  min-width: 200px;
  display: grid;
  gap: 4px;
}
.field-label {
  font-size: var(--text-xs);
  font-weight: 500;
  color: var(--ink-3);
}
.status-strip {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}
.slot-section {
  display: grid;
  gap: 10px;
  padding-top: 14px;
  border-top: 1px solid var(--line-1);
}
.slot-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.slot-head h3 {
  font-size: var(--text-sm);
}
.slot-list {
  display: grid;
}
.slot-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 0;
  border-top: 1px solid var(--line-1);
}
.slot-row:first-child {
  border-top: 0;
  padding-top: 2px;
}
.slot-info {
  min-width: 0;
  display: grid;
  gap: 4px;
}
.slot-title {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
  font-size: var(--text-sm);
}
.slot-meta {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.slot-empty {
  padding: 8px 0;
}
</style>
