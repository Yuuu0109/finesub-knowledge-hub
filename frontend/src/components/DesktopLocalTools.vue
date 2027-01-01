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
  isCLIProvider,
  providerNames,
  type LLMProviderId,
  type LLMModelQuery,
  type LLMTestResult,
  type LocalConfigView,
} from "../desktopLocal";

const emit = defineEmits<{ checkUpdate: [] }>();
const open = ref(false);
const busy = ref(false);
const testing = ref(false);
const error = ref("");
const notice = ref("");
const testResult = ref<LLMTestResult | null>(null);
const llmForm = ref<HTMLFormElement>();

const cfg = ref<LocalConfigView | null>(null);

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

// Editing a model or timeout must not restart discovery.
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

async function openDialog() {
  drafts.clear();
  cfg.value = null;
  notice.value = "";
  testResult.value = null;
  open.value = true;
  busy.value = true;
  error.value = "";
  try {
    syncForm(await getLocalConfig());
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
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
    notice.value = "已保存到本机";
    window.dispatchEvent(new Event("desktop-model-changed"));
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

onMounted(() => window.addEventListener("open-desktop-tools", openDialog));
onUnmounted(() => window.removeEventListener("open-desktop-tools", openDialog));
</script>

<template>
  <button
    type="button"
    class="desktop-tool-button"
    aria-label="本机配置"
    title="本机配置"
    @click="openDialog"
  >
    <Icon name="settings" :size="16" />
    <span>本机配置</span>
  </button>

  <Teleport to="body">
    <Modal v-if="open" title="本机配置" :busy="busy || testing" @close="closeDialog">
      <div class="local-tools">
        <div class="local-toolbar">
          <h3>本机模型</h3>
          <button type="button" class="text-button" :disabled="busy || testing" @click="emit('checkUpdate')">
            <Icon name="download" :size="16" />检查更新
          </button>
        </div>

        <p v-if="notice" class="local-notice" role="status">
          <span class="badge approved">{{ notice }}</span>
        </p>

        <form ref="llmForm" class="local-form" @input="markEdited" @submit.prevent="save">
          <label>
            模型提供方
            <select :value="provider" :disabled="busy || testing" @input.stop @change="selectProvider">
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
      </div>
    </Modal>
  </Teleport>
</template>

<style scoped>
.local-tools {
  display: grid;
  gap: 16px;
}
.local-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.advanced-opts {
  border-top: 1px solid var(--line-1);
  padding-top: 8px;
}
.advanced-opts summary {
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
.mono-path {
  font-family: var(--font-mono);
}
.mono-path {
  display: block;
  font-size: var(--text-xs);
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
.location {
  min-width: 0;
}
.location .mono-path {
  margin: 8px 0;
}
</style>
