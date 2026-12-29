<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { post } from "../api";

type Info = {
  id: string;
  level: "official" | "cited" | "unknown";
  date: string;
  revision: string;
  facts: {
    label: string;
    value: string;
    evidence: string;
    group: number;
    table: number;
    position: number;
    cited: boolean;
  }[];
};
const selection = defineModel<
  { material: string; title: string; facts: number[] } | undefined
>();
const url = ref(""),
  text = ref(""),
  attribution = ref(""),
  revision = ref(""),
  permitted = ref(false);
const result = ref<Info>(),
  chosen = ref<number[]>([]),
  title = ref(""),
  fileName = ref(""),
  busy = ref(false),
  error = ref("");
const group = ref<number>();
const groups = computed(() => [
  ...new Set(result.value?.facts.map((f) => f.group)),
]);
const groupName = (id: number) =>
  result.value?.facts.find((f) => f.group === id && f.label === "角色名")
    ?.value;
function chooseGroup(id: number) {
  group.value = id;
  chosen.value = [];
  title.value = groupName(id) || "";
}
watch([url, text, attribution, revision, permitted], () => {
  result.value = undefined;
  error.value = "";
});
watch([result, chosen, title], () => {
  selection.value =
    result.value && title.value.trim() && chosen.value.length
      ? {
          material: result.value.id,
          title: title.value.trim(),
          facts: chosen.value,
        }
      : undefined;
});
async function extract() {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  result.value = undefined;
  chosen.value = [];
  try {
    const data = await post<Info>("/materials/extract", {
      url: url.value,
      text: text.value,
      attribution: attribution.value,
      revision: revision.value,
      permitted: permitted.value,
    });
    result.value = data;
    chooseGroup(data.facts[0].group);
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
async function read(file?: File) {
  fileName.value = file?.name || "";
  if (!file) return;
  if (file.size > 100000) {
    error.value = "请只选择相关的短文本或表格（100 KB 以内）";
    return;
  }
  try {
    text.value = new TextDecoder("utf-8", { fatal: true }).decode(
      await file.arrayBuffer(),
    );
  } catch {
    error.value = "文件读取失败，请确认使用 UTF-8 编码";
  }
}
</script>
<template>
  <fieldset class="materials" :disabled="busy">
    <p>
      适用于公开的人物资料和百科表格。提取过程不调用模型。仅支持获准使用的短事实，不要粘贴付费内容、私密链接或凭据。
    </p>
    <label
      >原始 HTTPS 网址<input
        type="url"
        v-model.trim="url"
        maxlength="1000"
        placeholder="https://zh.wikipedia.org/wiki/…"
    /></label>
    <label
      >或粘贴资料（填写后不抓取网页）
      <textarea
        v-model="text"
        rows="4"
        maxlength="100000"
        placeholder="角色名：示例&#10;别名：小示例&#10;读音：しれい"
      />
    </label>
    <label>
      也可选择 UTF-8 资料
      <span class="file-picker" :class="{ disabled: busy }">
        <span class="file-picker-btn">选择文件</span>
        <span class="file-picker-name" :class="{ filled: !!fileName }">
          {{ fileName || "未选择文件" }}
        </span>
        <input
          type="file"
          accept=".txt,.html,.htm,.wiki"
          :disabled="busy"
          @change="read(($event.target as HTMLInputElement).files?.[0])"
        />
      </span>
    </label>
    <label
      >许可与署名<input
        v-model.trim="attribution"
        maxlength="180"
        placeholder="来源名称、作者和授权或许可说明"
    /></label>
    <label
      >修订号（如有）<input v-model.trim="revision" maxlength="60"
    /></label>
    <label class="checkbox-label"
      ><input
        type="checkbox"
        v-model="permitted"
      />我已确认资料公开且允许本次使用</label
    >
    <button
      type="button"
      class="button"
      :disabled="busy || !permitted || !attribution || (!url && !text)"
      @click="extract"
    >
      {{ busy ? "提取中…" : text ? "从文本提取" : "读取公开页面" }}
    </button>
    <p v-if="error" class="form-error" role="alert">{{ error }}</p>
    <div v-if="result">
      <p class="callout">
        {{
          {
            official: "官方资料候选",
            cited: "带引用百科候选",
            unknown: "来源待核实",
          }[result.level]
        }}
        · {{ result.date.slice(0, 10) }}
        {{ result.revision ? "· 修订 " + result.revision : "" }}
      </p>
      <label v-if="groups.length > 1"
        >选择资料中的人物或表格
        <select
          :value="group"
          @change="
            chooseGroup(Number(($event.target as HTMLSelectElement).value))
          "
        >
          <option v-for="(g, i) in groups" :key="g" :value="g">
            {{ i + 1 }} · {{ groupName(g) || "未注明角色名" }}
          </option>
        </select>
      </label>
      <label
        >目标通用条目<input
          v-model="title"
          maxlength="100"
          placeholder="已有或新建的条目名"
      /></label>
      <p>
        每次最多提取 20
        条短证据。核对后勾选需要的事实。官方译名不会替换团队定名。
      </p>
      <label
        v-for="(f, i) in result.facts"
        v-show="f.group === group"
        :key="i"
        class="checkbox-label"
      >
        <input type="checkbox" v-model="chosen" :value="i" /> {{ f.evidence }}
        <small
          >{{ f.table ? "表 " + f.table + " · " : "" }}第 {{ f.position }} 行{{
            f.cited ? " · 有引文标记" : ""
          }}</small
        >
      </label>
    </div>
    <details>
      <summary>自由文本或 PDF 如何处理？</summary>
      <p>
        请先在本机整理成 UTF-8 文本。FineSub 0.10 可对已有条目运行
        <code
          >finesub knowledge --root "隔离库目录" ingest --subject "条目名"
          --material "材料.txt"</code
        >
        预演。加
        <code>--execute</code>
        会发送材料和条目给模型并可能收费。仅在确认授权后使用，只把提案中的
        append_lines、create_entry、set_intro 或 retire_entry 按名称操作行保存为
        JSONL，回到“文件与提案”预览。无需添加 <code>--apply</code>。
      </p>
    </details>
  </fieldset>
</template>
<style scoped>
.materials {
  min-width: 0;
  border: 0;
  padding: 0;
  margin: 0;
}
label:not(.checkbox-label) {
  display: grid;
  gap: 6px;
  margin: 14px 0;
}
input:not([type="checkbox"]),
textarea {
  min-width: 0;
  width: 100%;
  max-width: 100%;
}
.checkbox-label {
  margin: 10px 0;
  line-height: 1.6;
  cursor: pointer;
}
p,
small {
  color: var(--ink-3);
  line-height: 1.7;
  margin: 12px 0;
}
.form-error {
  color: var(--red-600);
}
summary {
  cursor: pointer;
  color: var(--brand-700);
  padding: 10px 0;
}
</style>
