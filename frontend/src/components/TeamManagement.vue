<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { api, post, type TeamInfo } from "../api";
import { useApp } from "../context";
import Icon from "./Icon.vue";
import FormValidation from "./FormValidation.vue";
import Modal from "./Modal.vue";

type Team = TeamInfo & { active: boolean; profile: string };
type Action = "create" | "edit" | "toggle" | "admins";
const { user, settings, people, refresh, refreshTeams, manageTeams, toast } = useApp();
const teams = ref<Team[]>([]);
const busy = ref(false);
const error = ref("");
const action = ref<Action>();
const target = ref<Team>();
const form = ref({ name: "", slug: "", profile: "" });
const selected = ref<string[]>([]);
const authorized = computed(() => user.value?.role === "admin" && user.value.is_super_admin);
const candidates = computed(() => people.value.filter(person =>
  person.role === "admin" && person.active && !person.is_super_admin && person.id !== user.value?.id));
const currentAdmins = computed(() => target.value?.admin_ids ?? []);
const hiddenCount = computed(() => currentAdmins.value.filter(id =>
  id !== user.value?.id && !candidates.value.some(p => p.id === id)).length);
const changed = computed(() => {
  const ids = new Set(selected.value);
  return currentAdmins.value.length !== ids.size || currentAdmins.value.some(id => !ids.has(id));
});
const title = computed(() => {
  switch (action.value) {
    case "create": return "新建隔离团队";
    case "edit": return "编辑团队";
    case "toggle": return target.value?.active ? "停用团队" : "启用团队";
    case "admins": return "分配管理员";
    default: return "";
  }
});
const submitLabel = computed(() => {
  switch (action.value) {
    case "create": return "创建团队";
    case "edit": return "保存修改";
    case "toggle": return target.value?.active ? "确认停用" : "确认启用";
    case "admins": return "保存授权";
    default: return "";
  }
});

function isDefault(row: Team) {
  return row.id === "default" || row.slug === "default";
}
function open(kind: Action, row?: Team) {
  if (busy.value || !authorized.value) return;
  target.value = row;
  action.value = kind;
  form.value = { name: row?.name ?? "", slug: row?.slug ?? "", profile: row?.profile ?? "finesub-0.9.0" };
  selected.value = [...(row?.admin_ids ?? [])];
  error.value = "";
}
function close() {
  action.value = undefined;
  target.value = undefined;
  error.value = "";
  selected.value = [];
}

async function load() {
  if (busy.value || !authorized.value) return;
  busy.value = true;
  error.value = "";
  try {
    teams.value = await api<Team[]>("/teams");
  } catch (e) {
    error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
onMounted(load);
onBeforeUnmount(close);

async function update(row: Team, kind: Exclude<Action, "create">) {
  // PATCH requires the full settings and PUT replaces every grant, even ones
  // not visible in the current team's account picker. Detect stale dialogs.
  teams.value = await api<Team[]>("/teams");
  if (!authorized.value || target.value !== row) throw new Error("当前账号或团队已变化。");
  const latest = teams.value.find(t => t.id === row.id);
  if (!latest || latest.name !== row.name || latest.active !== row.active || latest.profile !== row.profile ||
      latest.current !== row.current)
    throw new Error("团队信息已变化，请关闭弹窗后重新确认。");
  const path = "/teams/" + encodeURIComponent(row.id);
  if (kind === "admins") {
    const ids = latest.admin_ids;
    if (!row.admin_ids || !ids || ids.length !== row.admin_ids.length || ids.some(id => !row.admin_ids?.includes(id)))
      throw new Error("授权名单已变化，请关闭弹窗后重新确认。");
    if (!changed.value) throw new Error("请先调整管理员名单。");
    if (selected.value.length > 100) throw new Error("每个团队最多可提交 100 个管理员授权。");
    await api(path + "/admins", { method: "PUT", body: JSON.stringify({ user_ids: selected.value }) });
    return "管理员授权已保存";
  }
  if (kind === "toggle" && isDefault(row)) throw new Error("不能停用默认团队。");
  const { name, profile } = kind === "edit" ? form.value : latest;
  const active = kind === "toggle" ? !latest.active : latest.active;
  await api(path, { method: "PATCH", body: JSON.stringify({ name, profile, active }) });
  return kind === "edit" ? "团队设置已更新" : active ? "团队已启用" : "团队已停用";
}

async function save() {
  const kind = action.value, row = target.value;
  if (busy.value || !authorized.value || !kind) return;
  busy.value = true;
  error.value = "";
  let message = "";
  try {
    if (kind === "create") {
      await post("/teams", form.value);
      message = "团队知识库已创建";
    } else {
      if (!row) return;
      message = await update(row, kind);
    }
    close();
    const disabledHere = row?.current && kind === "toggle" && row.active;
    await refreshTeams();
    if (disabledHere) {
      toast("当前团队已停用，请重新选择团队");
      manageTeams();
      return;
    }
    if (!authorized.value) return;
    teams.value = await api<Team[]>("/teams");
    if (row?.current && (kind === "edit" || kind === "admins")) await refresh();
    toast(message);
  } catch (e) {
    if (message) toast(message + "，刷新失败，请重新加载团队列表", true);
    else error.value = (e as Error).message;
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <section v-if="authorized" class="panel">
    <div class="panel-heading">
      <h2>团队知识库</h2>
      <div class="heading-actions">
        <button class="icon-button" aria-label="刷新团队列表" :disabled="busy" @click="load">
          <Icon name="refresh" :size="16" />
        </button>
        <button class="button small" :disabled="busy" @click="manageTeams">我的团队</button>
        <button class="button primary small" :disabled="busy" @click="open('create')">
          <Icon name="plus" :size="15" />新建团队
        </button>
      </div>
    </div>
    <p v-if="error && !action" class="form-error" role="alert">{{ error }}</p>
    <div class="table-scroll">
      <table>
        <thead>
          <tr><th>团队</th><th>兼容规则</th><th>状态</th><th>操作</th></tr>
        </thead>
        <tbody>
          <tr v-for="row in teams" :key="row.id">
            <td>
              <strong>{{ row.name }}</strong>
              <span v-if="row.current" class="tag current">当前</span>
              <code class="cell-note">{{ row.slug }}</code>
            </td>
            <td>{{ settings.profiles?.[row.profile]?.name || row.profile }}</td>
            <td><span class="badge" :class="row.active ? 'approved' : 'rejected'">{{ row.active ? "启用" : "停用" }}</span></td>
            <td>
              <div class="tools">
                <button class="text-button" :disabled="busy" @click="open('edit', row)">编辑</button>
                <button v-if="row.admin_ids" class="text-button" :disabled="busy" @click="open('admins', row)">分配管理员</button>
                <button v-if="!isDefault(row)" class="text-button" :disabled="busy" @click="open('toggle', row)">
                  {{ row.active ? "停用" : "启用" }}
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-if="!teams.length && !error" class="empty-small" role="status">{{ busy ? "正在读取团队…" : "暂无团队" }}</p>
  </section>
  <Modal v-if="authorized && action" :title="title" :busy="busy" @close="close">
    <form @submit.prevent="save">
      <p v-if="target" class="target"><strong>{{ target.name }}</strong> · {{ target.slug }}</p>
      <template v-if="action === 'edit' || action === 'create'">
        <label v-if="action === 'create'">团队标识<input
          v-model="form.slug" required pattern="[a-z0-9][a-z0-9_\-]{1,48}" :disabled="busy"
          data-format-hint="团队标识需为 2–49 位，以小写字母或数字开头，可包含下划线和连字符"
          placeholder="例如 team-b" autocomplete="off"
        /></label>
        <label>团队名称<input v-model.trim="form.name" required maxlength="100" :disabled="busy" /></label>
        <label>兼容规则<select v-model="form.profile" :disabled="busy" required>
          <option v-for="(value, key) in settings.profiles" :key="key" :value="key">{{ value.name }}</option>
        </select></label>
        <p v-if="action === 'create'" class="muted small-text">创建后请切换到新团队生成团队口令。</p>
      </template>
      <template v-else-if="action === 'toggle'">
        <p v-if="target?.active">停用后，所有成员将退出该团队，知识库和历史记录保留。{{ target.current ? "你也将退出当前团队。" : "" }}</p>
        <p v-else>启用后，原成员可重新进入该团队。</p>
      </template>
      <template v-else-if="action === 'admins'">
        <p class="muted small-text">从「{{ settings.name }}」选择独立管理员。取消勾选会撤销其在「{{ target?.name }}」的管理权。</p>
        <div v-if="candidates.length" class="admin-list">
          <label v-for="person in candidates" :key="person.id" class="checkbox-label">
            <input type="checkbox" v-model="selected" :value="person.id" :disabled="busy" />
            <strong>{{ person.name }}</strong><span class="muted">{{ person.username }}</span>
          </label>
        </div>
        <p v-else class="empty-small">当前团队暂无可分配的独立管理员</p>
        <p v-if="hiddenCount" class="muted small-text">保留列表外的 {{ hiddenCount }} 项授权。</p>
        <p v-if="currentAdmins.some(id => !selected.includes(id))" class="callout">没有普通成员身份的管理员被撤销授权后，将无法进入该团队。</p>
      </template>
      <FormValidation :error="error" />
      <div class="modal-actions">
        <button type="button" class="button" :disabled="busy" @click="close">取消</button>
        <button class="button primary" :disabled="busy || (action === 'admins' && !changed)">{{ submitLabel }}</button>
      </div>
    </form>
  </Modal>
</template>

<style scoped>
.table-scroll { scrollbar-gutter: auto; }
.table-scroll table { min-width: 0; table-layout: fixed; }
th:first-child { width: 29%; }
th:nth-child(2) { width: 23%; }
th:nth-child(3) { width: 14%; }
td, .target, .admin-list label { overflow-wrap: anywhere; }
.tag { margin-left: 6px; }
.tools { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
.text-button { white-space: nowrap; }
.target { margin-bottom: 18px; }
.admin-list { margin-block: 12px; max-height: 34vh; overflow-y: auto; }
.admin-list label { padding-block: 10px; border-bottom: 1px solid var(--line-1); }
.panel > .form-error { margin: 12px 20px; }
@media (max-width: 1100px) {
  th, td { padding-inline: 10px; }
  .panel-heading { padding-inline: 18px; }
}
</style>
