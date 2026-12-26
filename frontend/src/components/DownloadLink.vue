<script setup lang="ts">
import { ref } from "vue";
import { call } from "mygo-runtime";
import { desktop } from "../transport";
import { apiResponse } from "../api";
import { downloadFilename } from "../server";
import { useApp } from "../context";
const props = defineProps<{
  path: string;
  filename?: string;
  sha256?: string;
}>();
const busy = ref(false);
const { toast } = useApp();
async function download(event: MouseEvent) {
  if (!desktop && !props.sha256) return;
  event.preventDefault();
  if (busy.value) return;
  busy.value = true;
  try {
    const response = await apiResponse(props.path);
    const bytes = new Uint8Array(await response.arrayBuffer());
    // The name comes from the response header, which the Go-side fetch makes
    // readable; the Go side owns the save dialog and the write.
    const name = downloadFilename(
      response.headers.get("content-disposition"),
      props.filename || "download.zip",
    );
    if (props.sha256) {
      if (!globalThis.crypto?.subtle)
        throw Error("请通过 HTTPS 或本机地址校验下载包");
      const hash = await crypto.subtle.digest("SHA-256", bytes);
      const actual = Array.from(new Uint8Array(hash), (b) =>
        b.toString(16).padStart(2, "0"),
      ).join("");
      if (actual !== props.sha256) throw Error("下载包校验不一致，已停止保存");
      if (!desktop) {
        const link = document.createElement("a");
        link.href = URL.createObjectURL(
          new Blob([bytes], { type: "application/zip" }),
        );
        link.download = name;
        link.click();
        setTimeout(() => URL.revokeObjectURL(link.href), 60000);
        toast("校验通过，已请求浏览器保存独立包");
        return;
      }
    }
    const saved = await call<string>("shell.SaveDownload", name, bytes);
    if (saved) toast("文件已保存");
  } catch (e) {
    toast(e instanceof Error ? e.message : String(e), true);
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <a :href="'/api' + path" :aria-disabled="busy" @click="download"
    ><slot />{{ busy ? " · 正在下载…" : "" }}</a
  >
</template>
