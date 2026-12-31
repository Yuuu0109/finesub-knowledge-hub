<script setup lang="ts">
import { computed, ref } from "vue";
import { sha256 } from "../checksum";
import type { Release } from "../api";

const props = defineProps<{ versions: Release[]; latest: Release }>();
const checking = ref(false);
const fileName = ref("");
const digest = ref("");
const error = ref("");
const known = computed(() =>
  props.versions.find(
    (row) =>
      row.status === "ready" &&
      row.report.distribution === "independent-package" &&
      row.report.sha256 === digest.value,
  ),
);
async function check(file?: File) {
  fileName.value = file?.name || "";
  if (!file || checking.value) return;
  checking.value = true;
  digest.value = error.value = "";
  try {
    if (file.size > 30 * 1024 * 1024) throw Error("独立团队包上限为 30 MB");
    digest.value = await sha256(await file.arrayBuffer());
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    checking.value = false;
  }
}
</script>

<template>
  <details>
    <summary>核对手上的团队包</summary>
    <p>
      选择以前下载的 ZIP，在本机计算校验值。文件不会上传，也不会写入知识库。
    </p>
    <label class="file-picker" :class="{ disabled: checking }">
      <span class="file-picker-btn">选择文件</span>
      <span class="file-picker-name" :class="{ filled: !!fileName }">
        {{ fileName || "未选择文件" }}
      </span>
      <input
        type="file"
        accept=".zip"
        aria-label="选择本机团队包"
        :disabled="checking"
        @change="check(($event.target as HTMLInputElement).files?.[0])"
      />
    </label>
    <p role="status" class="check-result">
      <template v-if="checking">正在校验…</template>
      <template v-else-if="error">{{ error }}</template>
      <template v-else-if="digest">
        <template v-if="digest === latest.report.sha256"
          >与当前版本一致 · {{ latest.name }}</template
        >
        <template v-else-if="known"
          >这是历史版本 · {{ known.name }}，可下载当前版本。</template
        >
        <template v-else>未匹配近期发布记录，请核实出处，不要应用。</template>
      </template>
    </p>
    <p v-if="latest.profile === 'finesub-0.10.0'">
      独立包可用项目内的 team_library.py 预演。请单独指定空的团队目录，并用
      --status 查询已切换的版本。
    </p>
    <p v-else>如需替换本机 Nonoka 知识库，请在桌面端「共享与同步」中选择对应版本。</p>
    <p>
      团队包需要登录团队知识库下载。FineSub 原生 /snapshot
      默认可匿名读取，验签不能保密。
      私有内容请勿发往公开端点。拉取公开快照时须明确指定服务地址和可信公钥。
    </p>
  </details>
</template>

<style scoped>
details {
  margin-top: 12px;
}
summary {
  color: var(--brand-700);
  cursor: pointer;
  padding: 8px 0;
}
p {
  margin: 8px 0;
  line-height: 1.7;
  color: var(--ink-2);
}
input {
  max-width: 100%;
  width: 100%;
}
.check-result {
  font-weight: 600;
}
</style>
