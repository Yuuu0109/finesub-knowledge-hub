<script setup lang="ts">
import { ref } from "vue";
import App from "./App.vue";
import Icon from "./components/Icon.vue";
import { customServer, probeServer, selectServer, scopedDraftKey } from "./transport";
import { DEFAULT_SERVER, normalizeServer, redactDefaultServer } from "./server";
import DesktopUpdate from "./components/DesktopUpdate.vue";
import DesktopLocalTools from "./components/DesktopLocalTools.vue";
import FormValidation from "./components/FormValidation.vue";
import WelcomePanel from "./components/WelcomePanel.vue";
import WindowControls from "./components/WindowControls.vue";
const currentCustomServer = customServer();
const address = ref(currentCustomServer);
const updater = ref<InstanceType<typeof DesktopUpdate>>();
const updateBusy = ref(false);
const serverSetupKey = "finesub-review.server-setup";
const setup = ref(!!sessionStorage.getItem(serverSetupKey));
const signedIn = ref(false);
const busy = ref(false),
  error = ref("");
sessionStorage.removeItem(serverSetupKey);
if (!setup.value) {
  const key = scopedDraftKey("finesub-update-route");
  const resume = localStorage.getItem(key);
  if (resume && /^#\/(local|quick|ingest|contribute|merge|dashboard|entries|mine|review|imports|releases|streamer|settings|account)([/?]|$)/.test(resume))
    location.hash = resume;
  localStorage.removeItem(key);
}
async function connect(event: SubmitEvent) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    const restore = event.submitter?.getAttribute("value") === "default";
    const value = restore ? DEFAULT_SERVER : normalizeServer(address.value);
    await probeServer(value);
    selectServer(value);
    setup.value = false;
  } catch (e) {
    error.value =
      e instanceof Error ? redactDefaultServer(e.message) : "连接失败，请检查服务器地址和网络";
  } finally {
    busy.value = false;
  }
}
function switchServer() {
  if (window.confirm("前往服务器设置？请先保存当前编辑内容。")) {
    sessionStorage.setItem(serverSetupKey, "true");
    location.reload();
  }
}
function backHome() {
  location.hash = "/local";
  setup.value = false;
}
</script>
<template>
  <div class="desktop-bar" :class="{ 'with-sidebar': !setup }">
    <span class="desktop-caption">FineSub <span>Knowledge Hub</span></span>
    <div class="desktop-bar-actions">
      <span v-if="!setup && signedIn" class="server-status"><span></span>已连接</span>
      <DesktopLocalTools
        :can-switch-server="!setup && !updateBusy"
        @switch-server="switchServer"
        @check-update="updater?.openDialog()"
      />
      <DesktopUpdate ref="updater" @busy="updateBusy = $event" />
    </div>
    <WindowControls :close-disabled="updateBusy" />
  </div>
  <div v-if="!setup" class="desktop-connected">
    <App @signed-in="signedIn = $event" />
  </div>
  <main v-else class="entry-screen desktop-connect">
    <div class="entry-layout">
      <WelcomePanel />
      <section class="entry-form desktop-card">
        <div class="entry-form-content">
          <span class="entry-symbol"><Icon name="link" :size="24" /></span>
          <h2>连接团队服务器</h2>
          <form @input="error = ''" @submit.prevent="connect">
            <label for="server-address">服务器地址</label>
            <div class="entry-input">
              <Icon name="link" :size="18" /><input
                id="server-address"
                v-model="address"
                type="url"
                required
                autofocus
                :disabled="busy"
                placeholder="https://hub.example.com"
                autocomplete="off"
                spellcheck="false"
              />
            </div>
            <FormValidation :error="error" />
            <button class="button primary full" :disabled="busy">
              <span v-if="busy" class="spinner"></span
              >{{ busy ? "正在连接…" : "连接"
              }}<Icon v-if="!busy" name="arrow" :size="18" />
            </button>
            <div class="server-actions">
              <button type="button" class="text-button" :disabled="busy" @click="backHome">返回我的知识库</button>
              <button v-if="currentCustomServer" type="submit" value="default" formnovalidate class="text-button" :disabled="busy">恢复默认</button>
            </div>
          </form>
        </div>

      </section>
    </div>
  </main>
</template>

<style scoped>
.server-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 12px;
  margin-top: 14px;
}
</style>

