<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { api, date, type User } from "../api";
import { useApp } from "../context";
import Icon from "./Icon.vue";
import Modal from "./Modal.vue";

type Member = User & { joined_at?: string; has_membership?: boolean; account_active?: boolean };
type Action = "membership" | "role" | "global";
const { accountAuth, settings, user, people, toast, refresh } = useApp();
const rows = ref<Member[]>([]);
const search = ref("");
const busy = ref(false);
const error = ref("");
const confirm = ref<{ person: Member; action: Action }>();
const current = computed(() => accountAuth.value ? rows.value : people.value);
const visible = computed<Member[]>(() => {
  const term = search.value.trim().toLowerCase();
  return current.value.filter((row) => !term || row.name.toLowerCase().includes(term)
    || (!row.passcode_member && row.username?.toLowerCase().includes(term)));
});
// Team membership and an independent administrator account have separate
// active flags. Never send a team role to the global account endpoint.
const administrators = computed(() => new Map(people.value
  .filter((person) => person.role === "admin")
  .map((person) => [person.id, person])));
function actions(person: Member): Action[] {
  if (person.id === user.value?.id || person.is_super_admin) return [];
  const result: Action[] = [];
  const admin = administrators.value.get(person.id);
  if (accountAuth.value && person.role === "member" && admin?.active !== false && person.account_active !== false)
    result.push("membership");
  if (user.value?.is_super_admin) {
    if (accountAuth.value && person.active && person.account_active !== false && !person.passcode_member) result.push("role");
    if (admin && !admin.is_super_admin) result.push("global");
  }
  return result;
}
function operation(person: Member, action: Action) {
  const team = settings.value.name;
  if (action === "global") {
    const active = person.account_active ?? administrators.value.get(person.id)?.active;
    return {
      label: active ? "全局停用账号" : "全局恢复账号",
      confirm: active ? "确认全局停用" : "确认全局恢复",
      message: `此操作影响「${person.name}」在所有团队的登录权限。`,
    };
  }
  if (action === "role") return {
    label: person.role === "admin" ? "取消管理员" : "设为管理员",
    confirm: person.role === "admin" ? "确认免职" : "确认任命",
    message: person.role === "admin" && person.has_membership === false
      ? `「${person.name}」没有普通成员身份，免职后将无法访问「${team}」。`
      : `将「${person.name}」在「${team}」的角色改为${person.role === "admin" ? "普通成员" : "管理员"}。`,
  };
  return {
    label: person.active ? "停用成员" : "恢复成员",
    confirm: person.active ? "确认停用" : "确认恢复",
    message: `${person.active ? "停用" : "恢复"}「${person.name}」在「${team}」的访问权限，其他团队不受影响。`,
  };
}
const pending = computed(() => confirm.value && operation(confirm.value.person, confirm.value.action));

async function load() {
  if (accountAuth.value) rows.value = await api<Member[]>("/team/members");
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
// Servers predating team memberships only support changing the account itself.
function canEditLegacy(person: Member) {
  return !accountAuth.value && user.value?.role === "admin"
    && person.id !== user.value.id && !person.is_super_admin;
}
function editLegacy(person: Member, select?: HTMLSelectElement) {
  if (!canEditLegacy(person) || (select && person.passcode_member)) return;
  const role = select?.value ?? person.role;
  if (select) select.value = person.role;
  run(async () => {
    await api("/users/" + person.id, {
      method: "PATCH",
      body: JSON.stringify({ active: select ? person.active : !person.active, role }),
    });
    toast(select ? "角色已更新，成员需重新登录" : person.active ? "账号已停用，现有会话已失效" : "账号已启用");
    await refresh();
  });
}
function apply() {
  if (!accountAuth.value || !confirm.value) return;
  const { person, action } = confirm.value;
  if (!actions(person).includes(action)) return;
  run(async () => {
    const path = "/team/members/" + person.id;
    if (action === "global") {
      const admin = administrators.value.get(person.id)!;
      await api("/users/" + person.id, {
        method: "PATCH", body: JSON.stringify({ active: !(person.account_active ?? admin.active), role: "admin" }),
      });
    } else if (action === "role") {
      await api(path + "/role", {
        method: "PATCH", body: JSON.stringify({ role: person.role === "admin" ? "member" : "admin" }),
      });
    } else {
      await api(path, { method: "PATCH", body: JSON.stringify({ active: !person.active }) });
    }
    confirm.value = undefined;
    toast(action === "role" ? "团队角色已更新" : action === "global" ? "管理员账号状态已更新" : "成员状态已更新");
    await reload();
  });
}
onMounted(() => run(load));
defineExpose({ reload: () => run(load) });
</script>

<template>
  <section class="panel">
    <div class="filter-bar">
      <div class="search-field">
        <Icon name="search" :size="18" />
        <input type="search" v-model="search" aria-label="搜索成员" placeholder="搜索署名或账号" />
      </div>
      <span class="filter-count">{{ settings.name }} · {{ visible.length }} 人</span>
      <button class="icon-button" aria-label="刷新成员" title="刷新成员" :disabled="busy"
        @click="run(reload)">
        <Icon name="refresh" :size="17" />
      </button>
    </div>
    <p v-if="error && !confirm" role="alert" class="form-error">{{ error }}</p>
    <div class="table-scroll">
      <table :class="{ 'legacy-roles': !accountAuth }">
        <thead>
          <tr><th>成员</th><th>账号</th><th>{{ accountAuth ? "团队角色" : "角色" }}</th><th>状态</th><th>操作</th></tr>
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
            <td>{{ person.passcode_member ? (accountAuth ? "旧口令成员" : "口令进入") : person.username }}</td>
            <td v-if="accountAuth">{{ person.is_super_admin ? "超级管理员" : person.role === "admin" ? "管理员" : "普通成员" }}</td>
            <td v-else>
              <select :value="person.role" :aria-label="person.name + '的角色'"
                :disabled="busy || person.passcode_member || !canEditLegacy(person)"
                @change="editLegacy(person, $event.target as HTMLSelectElement)">
                <option value="member">普通成员</option>
                <option value="admin">管理员</option>
              </select>
            </td>
            <td>
              <span class="badge" :class="person.active ? 'approved' : 'rejected'">
                {{ person.active ? "正常" : person.account_active === false ? "账号已全局停用" : "已停用" }}
              </span>
            </td>
            <td>
              <div v-if="accountAuth" class="member-actions">
                <button v-for="action in actions(person)" :key="action" class="text-button"
                  :disabled="busy" @click="error = ''; confirm = { person, action }">
                  {{ operation(person, action).label }}
                </button>
              </div>
              <button v-else-if="canEditLegacy(person)" class="text-button" :disabled="busy"
                @click="editLegacy(person)">{{ person.active ? "停用账号" : "启用账号" }}</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-if="!visible.length && !error" class="empty-small" role="status">
      {{ busy ? "正在读取成员…" : search ? "未找到匹配的成员" : "暂无成员" }}
    </p>
    <Modal v-if="pending" :title="pending.label" :busy="busy" @close="confirm = undefined">
      <p>{{ pending.message }}</p>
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
.legacy-roles th:nth-child(3) { width: 22%; }
.legacy-roles th:nth-child(4) { width: 13%; }
td { overflow-wrap: anywhere; }
.member-actions { display: flex; flex-wrap: wrap; gap: 6px; }
.text-button { white-space: nowrap; }
@media (max-width: 1100px) {
  th, td { padding-inline: 10px; }
  .inline-person { gap: 6px; }
  .badge { white-space: normal; }
}
</style>
