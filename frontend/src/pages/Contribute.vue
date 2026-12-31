<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { api, labels, type Release } from "../api";
import { useApp } from "../context";
import Materials from "../components/Materials.vue";
import Comparison from "../components/Comparison.vue";
type Item = {
  path: string;
  action: string;
  warnings: string[];
  errors: string[];
  stamp: string;
  rows: { before: string; after: string; section: string }[];
};
type Preview = {
  can_seed: boolean;
  items: Item[];
  duplicates: number;
  evidence?: string;
  notices: string[];
  origin: { profile?: string; format: string };
  summary: Record<string, number>;
};
const { settings, user, go, refresh } = useApp();
const versions = ref<Release[]>([]),
  base = ref(""),
  category = ref("common");
const selection = ref<{ material: string; title: string; facts: number[] }>();
const mode = ref("file"),
  source = ref(""),
  path = ref(""),
  file = ref<File>();
const canPickFolder = "webkitdirectory" in document.createElement("input");
const folder = ref<File[]>([]),
  pickingFolder = ref(false);
function selectFolder(input: HTMLInputElement) {
  reset();
  folder.value = [];
  const all = Array.from(input.files ?? []);
  const files = all.filter((f) =>
    /^rendered\/(common|streamer|style)\/[^./][^/]*\.md$/.test(
      f.webkitRelativePath,
    ),
  );
  if (
    !files.length ||
    all.some((f) => !f.webkitRelativePath.startsWith("rendered/"))
  )
    error.value =
      "请直接选择含有 common、streamer 或 style 的 rendered 文件夹。";
  else if (files.length > 900) error.value = "超过 900 个文件时，请改用 ZIP。";
  else if (
    files.some((f) => f.size > 2 * 1024 * 1024) ||
    files.reduce((n, f) => n + f.size, 0) > 30 * 1024 * 1024
  )
    error.value = "单个文件上限 2 MB，合计上限 30 MB。";
  else folder.value = files;
  if (error.value) input.value = "";
}
const preview = ref<Preview>(),
  selected = ref<string[]>([]),
  busy = ref(false),
  error = ref(""),
  submitted = ref(0);
const baseline = ref(false),
  checksum = ref("");
const readyToSeed = computed(
  () =>
    !baseline.value ||
    (!!source.value.trim() &&
      /^[a-f0-9]{64}$/i.test(checksum.value) &&
      !!preview.value?.can_seed &&
      selected.value.length === preview.value.items.length),
);
watch([baseline, checksum], () => {
  error.value = "";
});
const eligible = computed(
  () => preview.value?.items.filter((i) => !i.errors.length) || [],
);
const grouped = computed(
  () =>
    preview.value?.origin.format === "FineSub JSONL" &&
    preview.value.items.length > 1,
);
const canPreview = computed(() =>
  mode.value === "file"
    ? pickingFolder.value
      ? !!folder.value.length
      : !!file.value
    : mode.value === "material"
      ? !!selection.value
      : !!path.value.trim(),
);
function reset() {
  baseline.value = false;
  checksum.value = "";
  preview.value = undefined;
  selected.value = [];
  submitted.value = 0;
  error.value = "";
}
function startOver() {
  file.value = undefined;
  folder.value = [];
  source.value = path.value = "";
  selection.value = undefined;
  reset();
}
watch([base, mode, category, source, path, file, selection], reset);
watch([mode, pickingFolder], () => {
  file.value = undefined;
  folder.value = [];
  reset();
});
onMounted(async () => {
  try {
    const rows = await api<Release[]>("/releases");
    versions.value = rows.filter((r) => r.status === "ready");
    base.value = versions.value.find((r) => r.current)?.id || "";
  } catch (e) {
    error.value = (e as Error).message;
  }
});
async function send(submit: boolean) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    const form = new FormData();
    form.append("base", base.value);
    form.append("source", source.value);
    if (mode.value === "file" && pickingFolder.value) {
      form.append(
        "relative_json",
        JSON.stringify(folder.value.map((f) => f.webkitRelativePath)),
      );
      folder.value.forEach((f) => form.append("folder", f, f.name));
    } else if (mode.value === "file" && file.value) {
      form.append("file", file.value);
      form.append("category", category.value);
    } else if (mode.value === "material" && selection.value) {
      form.append("material", selection.value.material);
      form.append("title", selection.value.title);
      selection.value.facts.forEach((i) => form.append("facts", String(i)));
    } else form.append("delete_path", path.value.trim());
    if (submit) {
      form.append("selection_json", JSON.stringify(selected.value));
      if (baseline.value) form.append("trusted_sha256", checksum.value);
    }
    const result = await api(
      "/contributions/" +
        (submit ? (baseline.value ? "baseline" : "submit") : "preview"),
      { method: "POST", body: form },
    );
    if (submit) {
      preview.value = undefined;
      selected.value = [];
      submitted.value = result.created;
      await refresh();
    } else {
      preview.value = result;
      selected.value = eligible.value
        .filter((i) => i.action !== "deleted" && !i.warnings.length)
        .map((i) => i.stamp);
      if (
        grouped.value &&
        selected.value.length !== preview.value!.items.length
      )
        selected.value = [];
    }
    window.scrollTo({ top: 0, behavior: "instant" });
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
</script>
<template>
  <section class="contribute">
    <div class="page-heading">
      <h1>提交改动</h1>
      <button
        v-if="user?.role === 'admin'"
        class="button"
        @click="go('imports')"
      >
        兼容导入
      </button>
    </div>
    <section v-if="submitted" class="panel block" role="status">
      <h2 v-if="baseline">已接入 {{ submitted }} 条已确认记录</h2>
      <h2 v-else>已提交 {{ submitted }} 项改动</h2>
      <p v-if="baseline">
        原生校验通过。请在「共享与同步」中核对并发布首个团队版本。
      </p>
      <p v-else>等待管理员确认。你可在「团队知识库」中查看处理结果。</p>
      <div class="line">
        <button
          class="button primary"
          @click="
            go(
              baseline
                ? 'releases'
                : user?.role === 'admin'
                  ? 'quick'
                  : 'entries',
            )
          "
        >
          {{
            baseline
              ? "去发布"
              : user?.role === "admin"
                ? "去确认"
                : "查看知识库"
          }}
        </button>
        <button class="button" @click="startOver">继续提交</button>
      </div>
    </section>
    <template v-else>
      <fieldset v-show="!preview" class="panel block" :disabled="busy">
        <div class="field-grid">
          <label
            >当前知识库<strong>{{ settings.name }}</strong></label
          >
          <label
            >基准版本<select v-model="base">
              <option v-if="!versions.length" value="">首次提交 · 空库</option>
              <option v-for="v in versions" :key="v.id" :value="v.id">
                {{ v.name }} · {{ v.id.slice(0, 8)
                }}{{ v.current ? "（当前）" : "" }}
              </option>
            </select></label
          >
        </div>
        <p>团队规则 · {{ settings.profiles?.[settings.profile]?.name }}</p>
        <div class="line">
          <button
            type="button"
            class="button"
            :aria-pressed="mode === 'file'"
            @click="mode = 'file'"
          >
            文件与提案
          </button>
          <button
            type="button"
            class="button"
            :aria-pressed="mode === 'material'"
            @click="mode = 'material'"
          >
            公开资料
          </button>
          <button
            type="button"
            class="button"
            :aria-pressed="mode === 'delete'"
            @click="mode = 'delete'"
          >
            提议删除
          </button>
        </div>
        <template v-if="mode === 'file'">
          <label v-if="pickingFolder">
            选择已获授权的 rendered 文件夹
            <span class="file-picker" :class="{ disabled: busy }">
              <span class="file-picker-btn">选择文件夹</span>
              <span class="file-picker-name" :class="{ filled: folder.length > 0 }">
                {{ folder.length ? `已选 ${folder.length} 个文件` : "未选择文件夹" }}
              </span>
              <input
                type="file"
                webkitdirectory
                multiple
                :disabled="busy"
                @change="selectFolder($event.target as HTMLInputElement)"
              />
            </span>
          </label>
          <label v-else>
            选择已获授权的导出文件
            <span class="file-picker" :class="{ disabled: busy }">
              <span class="file-picker-btn">选择文件</span>
              <span class="file-picker-name" :class="{ filled: !!file }">
                {{ file ? file.name : "未选择文件" }}
              </span>
              <input
                type="file"
                accept=".md,.zip,.jsonl"
                :disabled="busy"
                @change="file = ($event.target as HTMLInputElement).files?.[0]"
              />
            </span>
          </label>
          <button
            v-if="canPickFolder"
            class="text-button"
            type="button"
            @click="pickingFolder = !pickingFolder"
          >
            {{
              pickingFolder ? "改用单个文件或 ZIP" : "直接选择 rendered 文件夹"
            }}
          </button>
          <p v-if="pickingFolder">
            只读取 common、streamer、style 下的
            Markdown。点预览时将向团队服务发送选中的
            {{ folder.length }} 个文件，请先移除私人资料。
          </p>
          <label v-if="file?.name.toLowerCase().endsWith('.md')"
            >文件分类<select v-model="category">
              <option
                v-for="id in ['common', 'streamer', 'style']"
                :value="id"
                :key="id"
              >
                {{ labels[id] }}
              </option>
            </select></label
          >
          <p v-if="!pickingFolder">
            可用单个 Markdown、保留分类目录的 rendered ZIP 或 FineSub
            JSONL。只选要分享的导出文件，不要上传数据库。缺失文件不会被删除。
          </p>
        </template>
        <Materials v-else-if="mode === 'material'" v-model="selection" />
        <label v-else
          >已发布的条目路径<input
            v-model="path"
            placeholder="例如 common/示例.md"
            maxlength="450"
        /></label>
        <label
          >说明或来源（选填）<input
            v-model="source"
            maxlength="500"
            placeholder="例如第 3 期 02:18，或公开资料链接"
        /></label>
        <button
          class="button primary"
          :disabled="!canPreview || busy"
          @click="send(false)"
        >
          {{ busy ? "处理中…" : "预览差异" }}
        </button>
      </fieldset>
      <p v-if="error" role="alert" class="form-error">{{ error }}</p>
      <section v-if="preview" class="panel block">
        <div class="line preview-head">
          <h2>核对差异</h2>
          <button class="button small" :disabled="busy" @click="reset">
            调整提交
          </button>
        </div>
        <p>
          {{ settings.name }} ·
          {{ base ? "基准 " + base.slice(0, 8) : "首次提交" }}
        </p>
        <p>
          {{ preview.origin.format }} ·
          {{ preview.origin.profile || "版本未声明" }}
          {{ file && mode === "file" ? " · " + file.name : "" }}
        </p>
        <details v-if="preview.evidence" open>
          <summary>将保留的出处与许可</summary>
          <p class="evidence">{{ preview.evidence }}</p>
        </details>
        <p v-else-if="source">说明或来源 · {{ source }}</p>
        <p v-for="note in preview.notices" :key="note" class="callout">
          {{ note }}
        </p>
        <p>
          新增 {{ preview.summary.new || 0 }} · 修改
          {{ preview.summary.changed || 0 }} · 删除
          {{ preview.summary.deleted || 0 }} · 已跳过
          {{ preview.duplicates }} 项重复内容
        </p>
        <p v-if="!preview.items.length" role="status">没有新变化，无需提交。</p>
        <p v-if="grouped" class="callout">
          关联提案需要整组提交，由管理员逐项处理。
        </p>
        <article v-for="item in preview.items" :key="item.stamp">
          <label class="checkbox-label">
            <input
              type="checkbox"
              :disabled="busy || !!item.errors.length || grouped"
              :value="item.stamp"
              v-model="selected"
            />
            {{ item.path }}
            <span class="badge" :class="item.action">{{
              labels[item.action]
            }}</span>
          </label>
          <p v-for="e in item.errors" :key="e" class="form-error">{{ e }}</p>
          <p v-for="w in item.warnings" :key="w" class="callout">{{ w }}</p>
          <details :open="preview.items.length <= 3">
            <summary>{{ item.rows.length }} 处变化</summary>
            <Comparison
              v-for="(row, n) in item.rows"
              :key="n"
              :row="row"
              compact
            />
          </details>
        </article>
        <details
          v-if="preview.can_seed"
          class="seed"
          @toggle="
            if (!($event.target as HTMLDetailsElement).open) baseline = false;
          "
        >
          <summary>已有团队正式发布包？接入历史基准</summary>
          <p>
            仅用于空库。请用上一次团队发布记录中独立保存的 SHA-256
            核对全部条目。普通导出与未审核资料请正常提交。
          </p>
          <p v-if="!source.trim()">请先点“调整提交”，填写历史版本的出处。</p>
          <label class="checkbox-label">
            <input
              type="checkbox"
              v-model="baseline"
              :disabled="busy || !source.trim()"
            />
            我确认全包已由团队审核，接入后免于逐条重审
          </label>
          <label v-if="baseline"
            >历史发布包 SHA-256
            <input
              v-model.trim="checksum"
              maxlength="64"
              autocomplete="off"
              :disabled="busy"
            />
          </label>
        </details>
        <footer v-if="eligible.length">
          <label class="checkbox-label"
            ><input
              type="checkbox"
              :disabled="
                busy || (grouped && eligible.length !== preview.items.length)
              "
              :checked="selected.length === eligible.length"
              @change="
                selected =
                  selected.length === eligible.length
                    ? []
                    : eligible.map((i) => i.stamp)
              "
            />全选可提交项</label
          >
          <button
            class="button primary"
            :disabled="busy || !selected.length || !!error || !readyToSeed"
            @click="send(true)"
          >
            {{ baseline ? "校验并接入历史基准" : "提交审核" }} ·
            {{ selected.length }}
          </button>
        </footer>
      </section>
    </template>
  </section>
</template>
<style scoped>
.evidence {
  white-space: pre-line;
  overflow-wrap: anywhere;
}
.contribute {
  max-width: 900px;
  margin: auto;
  overflow-wrap: anywhere;
}
.block {
  padding: 24px;
  min-width: 0;
  margin: 16px 0;
  overflow: visible;
}
.field-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 18px;
}
.field-grid label {
  min-width: 0;
}
.field-grid strong {
  font-size: var(--text-xl);
  line-height: 2;
}
.line,
footer {
  display: flex;
  gap: 8px;
  align-items: center;
  flex-wrap: wrap;
}
.line button[aria-pressed="true"] {
  background: var(--brand-50);
  border-color: var(--brand-300);
  color: var(--brand-800);
}
p {
  line-height: 1.7;
  color: var(--ink-3);
  margin: 10px 0;
}
p.form-error {
  color: var(--red-600);
}
fieldset label {
  display: grid;
  gap: 6px;
  margin: 15px 0;
}
fieldset input,
select {
  min-width: 0;
  width: 100%;
  max-width: 100%;
}
article {
  border-top: 1px solid var(--line-1);
  padding: 14px 0;
}
summary {
  color: var(--brand-700);
  cursor: pointer;
  padding: 9px 0;
}
.seed {
  margin: 10px 0 18px;
  padding: 10px 14px;
  background: var(--brand-50);
  border-radius: var(--r-md);
}
.seed label {
  margin: 10px 0;
}
.seed input:not([type="checkbox"]) {
  width: 100%;
  margin-top: 6px;
}
.preview-head {
  justify-content: space-between;
}
footer {
  padding: 12px 0;
  background: var(--surface-1);
  justify-content: space-between;
  border-top: 1px solid var(--line-1);
}
@media (max-width: 620px) {
  .block {
    padding: 14px;
  }
  .field-grid {
    display: block;
  }
  .line .button,
  footer .button {
    min-height: 44px;
  }
  footer {
    padding-bottom: calc(12px + env(safe-area-inset-bottom));
  }
}
</style>
