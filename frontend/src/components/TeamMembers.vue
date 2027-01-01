<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { api, date, roleLabel, type User } from "../api";
import { useApp } from "../context";
import Icon from "./Icon.vue";
import Modal from "./Modal.vue";

type Member = User & { joined_at: string; has_membership: boolean; account_active: boolean };
type Action = "membership" | "role" | "global";
const { settings, user, people, toast, refresh } = useApp();
const rows = ref<Member[]>([]);
const search = ref("");
const busy = ref(false);
const error = ref("");
const confirm = ref<{ person: Member; action: Action; accountRole?: User["role"] }>();
const visible = computed<Member[]>(() => {
  const term = search.value.trim().toLowerCase();
  return rows.value.filter((row) => !term || row.name.toLowerCase().includes(term)
    || row.username.toLowerCase().includes(term));
});
// Only /users supplies the global role. Team administrators can be ordinary
// accounts, and historical authors in /users have no account fields.
const accounts = computed(() => new Map(people.value
  .filter((person) => person.role === "admin" || person.role === "member")
  .map((person) => [person.id, person])));
function globalAccount(person: Member) {
  if (user.value?.role !== "admin" || !user.value.is_super_admin
    || person.id === user.value.id || person.is_super_admin) return;
  const account = accounts.value.get(person.id);
  if (!account || account.is_super_admin
    || !account.username || account.username !== person.username
    || typeof account.active !== "boolean" || account.active !== person.account_active) return;
  return account;
}
function actions(person: Member): Action[] {
  if (user.value?.role !== "admin" || person.id === user.value.id || person.is_super_admin) return [];
  const result: Action[] = [];
  const enabled = person.account_active !== false && accounts.value.get(person.id)?.active !== false;
  if (enabled && person.role === "member") result.push("membership");
  if (user.value.is_super_admin) {
    if (enabled && person.active) result.push("role");
    if (globalAccount(person)) result.push("global");
  }
  return result;
}
function ask(person: Member, action: Action) {
  if (busy.value || !actions(person).includes(action)) return;
  error.value = "";
  confirm.value = { person, action, accountRole: globalAccount(person)?.role };
}
function operation(person: Member, action: Action) {
  const team = settings.value.name;
  if (action === "global") {
    const active = person.account_active;
    const who = `「${person.name}」（${person.username}）`;
    return {
      label: active ? "全局停用账号" : "全局恢复账号",
      confirm: active ? "确认全局停用" : "确认全局恢复",
      message: active
        ? `停用 ${who} 将使该账号在所有团队的登录立即失效，恢复前无法重新登录。`
        : `恢复 ${who} 在所有团队的登录权限。各团队单独停用的成员身份仍保持停用。`,
    };
  }
  if (action === "role") return {
    label: person.role === "admin" ? "取消管理员" : "设为管理员",
    confirm: person.role === "admin" ? "确认免职" : "确认任命",
    message: person.role === "admin" && person.has_membership === false
      ? `「${person.name}」没有普通成员身份，免职后将无法访问「${team}」。`
      : `将「${person.name}」在「${team}」的角色改为${person.role === "admin" ? "普通成员" : "团队管理员"}。`,
  };
  return {
    label: person.active ? "停用成员" : "恢复成员",
    confirm: person.active ? "确认停用" : "确认恢复",
    message: `${person.active ? "停用" : "恢复"}「${person.name}」在「${team}」的访问权限，其他团队不受影响。`,
  };
}
const pending = computed(() => confirm.value && operation(confirm.value.person, confirm.value.action));

async function load() {
  rows.value = await api<Member[]>("/team/members");
}
async function reload() {
  await Promise.all([load(), refresh()]);
}
async function run(task: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    await task();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}
function apply() {
  if (!confirm.value) return;
  const request = confirm.value;
  const { person, action } = request;
  if (action !== "global" && !actions(person).includes(action)) return;
  run(async () => {
    const path = "/team/members/" + person.id;
    if (action === "global") {
      // PATCH /users also writes the global role. Recheck both lists before
      // submitting so a stale confirmation cannot demote an administrator.
      await reload();
      if (confirm.value !== request) return;
      const member = rows.value.find((row) => row.id === person.id);
      const account = member && globalAccount(member);
      if (!account || account.role !== request.accountRole || account.active !== person.account_active
        || account.username !== person.username || account.name !== person.name) {
        confirm.value = undefined;
        throw new Error("账号信息或权限已变化，请刷新成员列表后重新确认。");
      }
      await api("/users/" + account.id, {
        method: "PATCH", body: JSON.stringify({ active: !account.active, role: account.role }),
      });
    } else if (action === "role") {
      await api(path + "/role", {
        method: "PATCH", body: JSON.stringify({ role: person.role === "admin" ? "member" : "admin" }),
      });
    } else {
      await api(path, { method: "PATCH", body: JSON.stringify({ active: !person.active }) });
    }
    confirm.value = undefined;
    toast(action === "role" ? "团队角色已更新" : action === "global" ? "全局账号状态已更新" : "成员状态已更新");
    await reload();
  });
}
onMounted(() => run(load));
onBeforeUnmount(() => { confirm.value = undefined; });
defineExpose({ reload: () => run(load) });
</script>

<template>
  <section class="panel">
    <div class="filter-bar">
      <div class="search-field">
        <Icon name="search" :size="18" />
        <input type="search" v-model="search" aria-label="搜索成员" placeholder="搜索昵称或账号" />
      </div>
      <span class="filter-count">{{ settings.name }} · {{ visible.length }} 人</span>
      <button class="icon-button" aria-label="刷新成员" title="刷新成员" :disabled="busy"
        @click="run(reload)">
        <Icon name="refresh" :size="17" />
      </button>
    </div>
    <p v-if="error && !confirm" role="alert" class="form-error">{{ error }}</p>
    <div class="table-scroll">
      <table>
        <thead>
          <tr><th>成员</th><th>账号</th><th>团队角色</th><th>状态</th><th>操作</th></tr>
        </thead>
        <tbody>
          <tr v-for="person in visible" :key="person.id">
            <td>
              <div class="inline-person">
                <span class="avatar small">{{ person.name.slice(0, 1) }}</span>
                <strong>{{ person.name }}</strong>
                <span v-if="person.id === user?.id" class="tag">我</span>
              </div>
              <small v-if="person.joined_at" class="cell-note">{{ date(person.joined_at) }} 加入</small>
            </td>
            <td>{{ person.username }}</td>
            <td>{{ roleLabel(person) }}</td>
            <td>
              <span class="badge" :class="person.active ? 'approved' : 'rejected'">
                {{ person.active ? "正常" : person.account_active === false ? "账号已全局停用" : "已停用" }}
              </span>
            </td>
            <td>
              <div class="member-actions">
                <button v-for="action in actions(person)" :key="action" class="text-button"
                  :disabled="busy" @click="ask(person, action)">
                  {{ operation(person, action).label }}
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-if="!visible.length && !error" class="empty-small" role="status">
      {{ busy ? "正在读取成员…" : search ? "未找到匹配的成员" : "暂无成员" }}
    </p>
    <Modal v-if="pending" :title="pending.label" :busy="busy" @close="confirm = undefined">
      <p class="confirm-message">{{ pending.message }}</p>
      <p v-if="error" role="alert" class="form-error">{{ error }}</p>
      <div class="modal-actions">
        <button class="button" :disabled="busy" @click="confirm = undefined">取消</button>
        <button class="button primary" :disabled="busy" @click="apply">{{ pending.confirm }}</button>
      </div>
    </Modal>
  </section>
</template>

<style scoped>
.table-scroll { scrollbar-gutter: auto; }
.table-scroll table { min-width: 0; table-layout: fixed; }
th:first-child { width: 27%; }
th:nth-child(2) { width: 18%; }
th:nth-child(3) { width: 15%; }
th:nth-child(4) { width: 18%; }
td, .confirm-message { overflow-wrap: anywhere; }
.member-actions { display: flex; flex-wrap: wrap; gap: 6px; }
.text-button { max-width: 100%; white-space: normal; }
@media (max-width: 1100px) {
  th, td { padding-inline: 10px; }
  th:first-child { width: 25%; }
  th:nth-child(2) { width: 16%; }
  th:nth-child(3) { width: 14%; }
  th:nth-child(4) { width: 15%; }
  .inline-person { gap: 6px; }
  .badge { white-space: normal; }
}
</style>
