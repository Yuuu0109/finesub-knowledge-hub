<script setup lang="ts">
import { ref } from "vue";
import { saveDesktopDownload } from "../transport";
import { apiResponse } from "../api";
import { downloadFilename } from "../server";
import { useApp } from "../context";
import { sha256 } from "../checksum";
const props = defineProps<{
  path: string;
  filename?: string;
  sha256?: string;
}>();
const busy = ref(false);
const { toast } = useApp();
async function download() {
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
      const actual = await sha256(bytes.buffer);
      if (actual !== props.sha256) throw Error("下载包校验不一致，已停止保存");
    }
    const saved = await saveDesktopDownload(name, bytes);
    if (saved) toast("文件已保存");
  } catch (e) {
    toast(e instanceof Error ? e.message : String(e), true);
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <a :href="'/api' + path" :aria-disabled="busy" @click.prevent="download"
    ><slot />{{ busy ? " · 正在下载…" : "" }}</a
  >
</template>
