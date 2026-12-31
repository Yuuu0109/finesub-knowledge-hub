<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { date } from "../api";
import { getNonokaStorage, removeNonokaCopies, renameNonokaCopy, type NonokaStorageItem } from "../desktopLocal";
import FormValidation from "./FormValidation.vue";
import Icon from "./Icon.vue";
import Modal from "./Modal.vue";

type LibraryRow = NonokaStorageItem & { displayName: string };

const emit = defineEmits<{ close: []; changed: [] }>();
const storage = ref<Awaited<ReturnType<typeof getNonokaStorage>>>();
const selected = ref<string[]>([]);
const plan = ref<{ items: LibraryRow[]; quick: boolean }>();
const editing = ref<{ slot: NonokaStorageItem; label: string; error: string }>();
const busy = ref(false);
const error = ref("");
const notice = ref("");
const order = ref("default");
const types: Record<string, string> = { personal: "个人库", team: "团队库", local: "本机导入", merged: "合并结果" };
// Number duplicate names before sorting or selecting, so the confirmation
// shows the same name as the row without changing the stored label.
const slots = computed<LibraryRow[]>(() => {
  const items = storage.value?.slots ?? [];
  const counts = new Map<string, number>();
  for (const { label } of items) counts.set(label, (counts.get(label) ?? 0) + 1);
  const seen = new Map<string, number>();
  return items.map((slot) => {
    const index = (seen.get(slot.label) ?? 0) + 1;
    seen.set(slot.label, index);
    const displayName = counts.get(slot.label) === 1 ? slot.label : slot.label + "（" + index + "）";
    return { ...slot, displayName };
  });
});
const rows = computed(() => {
  if (order.value === "size") return [...slots.value].sort((a, b) => b.bytes - a.bytes);
  if (order.value === "name") return [...slots.value].sort((a, b) => a.label.localeCompare(b.label, "zh-CN"));
  return slots.value;
});
const eligible = computed(() => slots.value.filter((s) => s.canDelete));
const quick = computed(() => eligible.value.filter((s) => s.canClean));
const chosen = computed(() => eligible.value.filter((s) => selected.value.includes(s.name)));
const partial = computed(() => slots.value.some((s) => s.incomplete));
const sum = (list: NonokaStorageItem[]) => list.reduce((total, slot) => total + slot.bytes, 0);
const groups = computed(() => [
  { title: "可一键清理", size: sum(quick.value), style: "clean" },
  { title: "仅手动删除", size: sum(eligible.value) - sum(quick.value), style: "manual" },
  { title: "已保护", size: (storage.value?.totalBytes ?? 0) - sum(eligible.value), style: "keep" },
]);

function details(slot: NonokaStorageItem) {
  return [types[slot.kind], slot.releaseName, slot.updatedAt && date(slot.updatedAt), !slot.incomplete && slot.files + " 个文件"]
    .filter(Boolean).join(" · ");
}

function size(bytes: number) {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let unit = 0;
  while (bytes >= 1024 && unit < units.length - 1) {
    bytes /= 1024;
    unit++;
  }
  return Number(bytes.toFixed(1)) + " " + units[unit];
}

async function refresh() {
  if (busy.value) return;
  busy.value = true;
  notice.value = error.value = "";
  await reload();
}
onMounted(refresh);

async function reload() {
  selected.value = [];
  try {
    storage.value = await getNonokaStorage();
  } catch (e) {
    storage.value = undefined;
    error.value = [error.value, e instanceof Error ? e.message : String(e)].filter(Boolean).join("。");
  } finally {
    busy.value = false;
  }
}

async function saveName() {
  if (!editing.value || busy.value) return;
  const draft = editing.value;
  const label = draft.label.trim();
  if (!label || label === draft.slot.label) return;
  busy.value = true;
  notice.value = error.value = draft.error = "";
  try {
    await renameNonokaCopy(draft.slot, label);
  } catch (e) {
    draft.error = e instanceof Error ? e.message : String(e);
    busy.value = false;
    return;
  }
  editing.value = undefined;
  notice.value = "已更新本机显示名称";
  emit("changed");
  await reload();
}

async function remove() {
  if (!plan.value || busy.value) return;
  const { items, quick } = plan.value;
  plan.value = undefined;
  busy.value = true;
  notice.value = error.value = "";
  try {
    const result = await removeNonokaCopies(items, quick);
    notice.value = `已删除 ${result.removed} 个知识库，释放 ${size(result.freedBytes)}`;
    error.value = result.warning;
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  }
  // A rejected confirmation may also mean the active or previous slot changed.
  emit("changed");
  await reload();
}
</script>

<template>
  <Teleport to="body">
    <Modal class="copies" title="管理本地知识库" :busy="busy" @close="emit('close')">
      <div class="copy-manager">
        <div class="storage-head">
          <div class="storage-total">
            <span>{{ partial ? "已统计" : "总占用" }}</span>
            <strong>{{ storage ? size(storage.totalBytes) : "—" }}</strong>
            <span v-if="storage" class="muted">{{ slots.length }} 个知识库</span>
          </div>
          <div class="tools">
            <button type="button" class="icon-button" aria-label="刷新知识库列表" :disabled="busy" @click="refresh">
              <Icon name="refresh" :size="16" />
            </button>
            <button type="button" class="button small primary" :disabled="busy || !quick.length"
              title="只清理当前未使用且没有本地改动的团队知识库"
              @click="plan = { items: quick, quick: true }">一键清理</button>
          </div>
        </div>
        <div v-if="storage && slots.length" class="usage">
          <div v-if="storage.totalBytes" class="meter" aria-hidden="true">
            <span v-for="group in groups" :key="group.style" :class="group.style" :style="{ flexGrow: group.size }" />
          </div>
          <div class="legend">
            <span v-for="group in groups" :key="group.style">
              <i :class="group.style" />{{ group.title }} {{ size(group.size) }}
            </span>
          </div>
        </div>
        <p v-if="notice" role="status" class="success">{{ notice }}</p>
        <p v-if="error" role="alert" class="form-error">{{ error }}</p>
        <p v-if="partial" class="muted">无法完整读取的知识库不计入总占用，也不能删除。</p>
        <p v-if="!storage && busy" class="empty-small" role="status">正在统计占用空间…</p>
        <p v-else-if="storage && !slots.length" class="empty-small">暂无本地知识库</p>
        <div v-if="slots.length" class="copy-list">
          <div class="list-header">
            <label class="checkbox-label">
              <input type="checkbox" aria-label="选择全部可删除的知识库" :disabled="busy || !eligible.length"
                :checked="!!eligible.length && chosen.length === eligible.length"
                :indeterminate="!!chosen.length && chosen.length < eligible.length"
                @change="selected = ($event.target as HTMLInputElement).checked ? eligible.map(s => s.name) : []" />
              全选可删除项
            </label>
            <select v-model="order" aria-label="知识库排序">
              <option value="default">默认排序</option>
              <option value="size">按占用从大到小</option>
              <option value="name">按名称排序</option>
            </select>
          </div>
          <div v-for="slot in rows" :key="slot.name" class="copy-row" :class="{ chosen: selected.includes(slot.name) }">
            <input v-model="selected" type="checkbox" :aria-label="'选择 ' + slot.displayName" :value="slot.name"
              :disabled="busy || !slot.canDelete" />
            <div class="info">
              <div class="copy-title">
                <strong>{{ slot.displayName }}</strong>
                <button type="button" class="icon-button rename-button" title="重命名" :aria-label="'重命名 ' + slot.displayName"
                  :disabled="busy" @click="editing = { slot, label: slot.label, error: '' }">
                  <Icon name="edit" :size="14" />
                </button>
                <span v-if="slot.active" class="tag current">使用中</span>
                <span v-if="slot.canClean" class="badge approved">可清理</span>
                <span v-else-if="slot.reason && (slot.incomplete || (!slot.active && slot.kind !== 'personal'))"
                  :class="slot.modified ? 'badge pending' : 'muted'">{{ slot.reason }}</span>
              </div>
              <div class="small-text muted">{{ details(slot) }}</div>
            </div>
            <div class="copy-size">
              <strong>{{ slot.incomplete ? "未知" : size(slot.bytes) }}</strong>
              <span v-if="!slot.incomplete" class="small-text muted">
                <template v-if="slot.baseBytes">原始版 {{ size(slot.baseBytes) }} · </template>本地版 {{ size(slot.liveBytes) }}
              </span>
            </div>
            <button v-if="slot.canDelete" type="button" class="button small" :disabled="busy"
              @click="plan = { items: [slot], quick: false }">删除</button>
            <span v-else class="protect muted"><Icon name="shield" :size="15" />保护中</span>
          </div>
        </div>
        <div v-if="storage" class="storage-foot">
          <details class="location">
            <summary>存放位置</summary>
            <code>{{ storage.slotsDir }}</code>
          </details>
          <span class="muted">已选 {{ chosen.length }} 项 · {{ size(sum(chosen)) }}</span>
          <button type="button" class="button small" :disabled="!chosen.length || busy"
            @click="plan = { items: chosen, quick: false }">删除所选</button>
        </div>
      </div>
    </Modal>
    <Modal v-if="editing" class="message-dialog" title="重命名知识库" :busy="busy" @close="editing = undefined">
      <form @submit.prevent="saveName">
        <label>本机显示名称
          <input v-model="editing.label" required autofocus autocomplete="off" :disabled="busy"
            pattern=".*\S.*" data-format-hint="请输入本机显示名称"
            @focus="($event.target as HTMLInputElement).select()" @input="editing.error = ''" />
        </label>
        <FormValidation :error="editing.error" />
        <div class="modal-actions">
          <button type="button" class="button" :disabled="busy" @click="editing = undefined">取消</button>
          <button type="submit" class="button primary" :disabled="busy || editing.label.trim() === editing.slot.label">
            {{ busy ? "保存中…" : "保存" }}
          </button>
        </div>
      </form>
    </Modal>
    <Modal v-if="plan" :title="plan.quick ? '确认清理知识库' : '确认删除知识库'" @close="plan = undefined">
      <div class="removal">
        <p>将从本机永久删除 {{ plan.items.length }} 个知识库，预计释放 <strong>{{ size(sum(plan.items)) }}</strong>。</p>
        <ul>
          <li v-for="slot in plan.items" :key="slot.name">
            <div class="info">
              <strong>{{ slot.displayName }}</strong>
              <div class="small-text muted">{{ details(slot) }}</div>
            </div>
            <span>{{ size(slot.bytes) }}</span>
          </li>
        </ul>
        <p v-if="plan.items.some(s => !s.canClean)" class="form-error">所选知识库包含本机保存的内容或改动，删除后无法恢复。请先确认已备份。</p>
        <p>原始版和本地版将一起删除，不影响 Nonoka X 当前知识库和云端数据。</p>
        <p v-if="plan.items.some(s => s.previous)">删除后将无法切回上一个知识库。</p>
      </div>
      <div class="modal-actions">
        <button type="button" class="button" autofocus @click="plan = undefined">取消</button>
        <button type="button" class="button primary" @click="remove">{{ plan.quick ? "确认清理" : "确认删除" }}</button>
      </div>
    </Modal>
  </Teleport>
</template>

<style scoped>
.modal.copies { width: min(820px, calc(100vw - 32px)); }
.copy-manager, .removal { display: grid; gap: 16px; font-size: var(--text-sm); }
.storage-head, .storage-total, .tools, .legend, .legend span, .list-header,
.copy-title, .protect, .storage-foot, .removal li {
  display: flex;
  align-items: center;
  gap: 8px;
}
.storage-head, .list-header, .removal li { justify-content: space-between; }
.storage-head, .storage-total, .legend, .copy-title, .storage-foot { flex-wrap: wrap; }
.storage-total { align-items: baseline; gap: 12px; }
.storage-total strong { font-size: 24px; color: var(--ink-1); line-height: 1.25; }
.meter { display: flex; height: 8px; overflow: hidden; border-radius: var(--r-sm); }
.clean { background: var(--green-600); }
.manual { background: var(--brand-500); }
.keep { background: var(--ink-4); }
.legend { margin-top: 10px; gap: 6px 20px; }
.legend i { height: 9px; width: 9px; border-radius: 2px; }
.success { color: var(--green-600); }
.copy-list {
  border: 1px solid var(--line-1);
  border-radius: var(--r-md);
  max-height: min(49dvh, 440px);
  overflow: auto;
  overscroll-behavior: contain;
}
.list-header { position: sticky; top: 0; z-index: 1; background: var(--surface-2); padding: 8px 14px; }
.list-header select { height: var(--control-compact-h); font-size: var(--text-sm); width: 148px; }
.copy-row {
  display: grid;
  grid-template-columns: 16px minmax(0, 1fr) auto 66px;
  align-items: center;
  gap: 14px;
  padding: 13px 14px;
  border-top: 1px solid var(--line-1);
}
.copy-row:hover { background: var(--surface-2); }
.copy-row.chosen { background: var(--brand-50); }
.info, .copy-size { display: grid; gap: 3px; overflow-wrap: anywhere; }
.copy-size { text-align: right; }
.copy-row strong, .removal strong { font-size: var(--text-base); color: var(--ink-1); }
.rename-button { width: 26px; height: 26px; margin-inline: -4px; }
.protect { gap: 4px; justify-content: center; font-size: var(--text-xs); }
.storage-foot { gap: 12px; }
.location { flex: 1; min-width: 92px; }
code { display: block; overflow-wrap: anywhere; color: var(--ink-3); font: var(--text-xs)/1.5 var(--font-mono); }
.removal ul { margin: 0; padding: 0; max-height: 30dvh; overflow: auto; }
.removal li { padding: 10px 0; border-block-start: 1px solid var(--line-1); overflow-wrap: anywhere; }
.removal li span { white-space: nowrap; }
@media (max-width: 680px) {
  .copy-row { grid-template-columns: 16px minmax(0, 1fr) 66px; gap: 8px; padding: 12px 10px; }
  .copy-size { grid-area: 2 / 2 / 3 / 4; text-align: left; display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px; }
  .list-header { padding: 8px 10px; flex-wrap: wrap; }
}
</style>
