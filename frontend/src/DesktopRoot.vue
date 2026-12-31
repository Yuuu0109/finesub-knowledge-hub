<script setup lang="ts">
import { onMounted, onUnmounted, ref } from "vue";
import { call } from "mygo-runtime";
import App from "./App.vue";
import { scopedDraftKey } from "./transport";
import DesktopUpdate from "./components/DesktopUpdate.vue";
import DesktopLocalTools from "./components/DesktopLocalTools.vue";
import MessageDialog from "./components/MessageDialog.vue";
import WindowControls from "./components/WindowControls.vue";
const updater = ref<InstanceType<typeof DesktopUpdate>>();
const updateBusy = ref(false);
const notice = ref<"blocked" | "link">();
const signedIn = ref(false);

const key = scopedDraftKey("finesub-update-route");
const resume = localStorage.getItem(key);
if (resume && /^#\/(local|quick|ingest|contribute|merge|dashboard|entries|mine|review|imports|releases|streamer|settings|account)([/?]|$)/.test(resume))
  location.hash = resume;
localStorage.removeItem(key);

function openExternal(event: MouseEvent) {
  if (event.defaultPrevented || !(event.target instanceof Element)) return;
  const link = event.target.closest<HTMLAnchorElement>("a[href]");
  if (!link) return;
  const url = new URL(link.href);
  if (url.origin === location.origin) return;
  event.preventDefault();
  if (["https:", "http:"].includes(url.protocol)) {
    void call("shell.OpenExternal", url.href).catch(() => { notice.value = "link"; });
  }
}

function openEditMenu(event: MouseEvent) {
  if (event.defaultPrevented) return;
  event.preventDefault();
  const { target, clientX, clientY } = event;
  if (!(target instanceof Element)) return;

  const show = (kind: "text" | "password" | "selection", selected = false) =>
    call("shell.ShowEditMenu", kind, selected, Math.round(clientX), Math.round(clientY));
  if (target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement) {
    if (target.matches(":disabled")) return;
    if (target.type === "password") {
      if (!target.readOnly) void show("password");
      return;
    }
    if (target instanceof HTMLInputElement && !["text", "search", "url", "tel", "email", "number"].includes(target.type)) return;
    // Number and email fields do not expose selectionStart/End.
    const selected = target.selectionStart === null
      ? document.activeElement === target && !!window.getSelection()?.toString()
      : target.selectionStart !== target.selectionEnd;
    if (!target.readOnly) void show("text", selected);
    else if (selected) void show("selection");
    return;
  }
  const selection = window.getSelection();
  if (selection && !selection.isCollapsed && selection.containsNode(target, true)) void show("selection");
}

onMounted(() => {
  document.addEventListener("click", openExternal);
  document.addEventListener("contextmenu", openEditMenu);
});
onUnmounted(() => {
  document.removeEventListener("click", openExternal);
  document.removeEventListener("contextmenu", openEditMenu);
});
</script>
<template>
  <div class="desktop-bar">
    <span class="desktop-caption">FineSub <span>Knowledge Hub</span></span>
    <div class="desktop-bar-actions">
      <span v-if="signedIn" class="server-status"><span></span>已连接</span>
      <DesktopLocalTools @check-update="updater?.openDialog()" />
      <DesktopUpdate ref="updater" @busy="updateBusy = $event" />
    </div>
    <WindowControls :close-disabled="updateBusy" @close-blocked="notice = 'blocked'" />
  </div>
  <MessageDialog
    v-if="notice === 'blocked'"
    icon="shield"
    title="暂时无法离开"
    message="操作未完成或草稿未能保存，请稍后重试。"
    @close="notice = undefined"
  />
  <MessageDialog
    v-if="notice === 'link'"
    icon="link"
    title="无法打开链接"
    message="请复制链接地址，在浏览器中打开。"
    @close="notice = undefined"
  />
  <div class="desktop-connected">
    <App @signed-in="signedIn = $event" />
  </div>
</template>

