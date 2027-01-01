<script setup lang="ts">
import { onMounted, ref } from "vue";
import { api, post } from "../api";
import { useApp } from "../context";
import FormValidation from "./FormValidation.vue";
import Icon from "./Icon.vue";
import Modal from "./Modal.vue";

const statuses = { active: "可使用", revoked: "已撤销", expired: "已过期", exhausted: "次数用尽" };
type Invite = {
  id: string;
  hint: string;
  uses: number;
  max_uses: number | null;
  expires_at: number | null;
  created_at: string;
  created_by: string;
  status: keyof typeof statuses;
  members: { id: string; name: string }[];
};
const { settings, user, people, refresh, toast } = useApp();
const rows = ref<Invite[]>([]);
const busy = ref(false);
const error = ref("");
const creating = ref(false);
const revoke = ref<Invite>();
const showing = ref<Invite>();
const closing = ref(false);
const days = ref(7), uses = ref(1);
const permanent = ref(false), unlimited = ref(false);
const code = ref("");
const codeInput = ref<HTMLInputElement>();
const copied = ref("");
const dates = new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium", timeStyle: "short" });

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
function load() {
  run(async () => { rows.value = await api<Invite[]>("/team/invites"); });
}
function start() {
  days.value = 7;
  uses.value = 1;
  permanent.value = unlimited.value = false;
  error.value = copied.value = "";
  creating.value = true;
}
function create() {
  run(async () => {
    const { code: plain, ...row } = await post<Invite & { code: string }>("/team/invites", {
      days: permanent.value ? null : days.value,
      max_uses: unlimited.value ? null : uses.value,
    });
    // The cleartext code is returned once. Never put it in the durable list.
    rows.value.unshift(row);
    code.value = plain;
    creating.value = false;
  });
}
async function copy() {
  if (!code.value) return;
  try {
    await navigator.clipboard.writeText(code.value);
    copied.value = "已复制邀请码";
  } catch {
    codeInput.value?.select();
    copied.value = "已选中邀请码，请按 Ctrl+C 复制。";
  }
}
function revokeInvite() {
  const row = revoke.value;
  if (!row || row.status !== "active") return;
  run(async () => {
    const updated = await post<Invite>("/team/invites/" + row.id + "/revoke");
    rows.value = rows.value.map((item) => item.id === row.id ? updated : item);
    revoke.value = undefined;
    toast("邀请码已撤销");
  });
}
function closeLegacy() {
  if (!user.value?.is_super_admin || !settings.value.legacy_access) return;
  run(async () => {
    await post("/team/legacy-access", { enabled: false, confirm: true });
    closing.value = false;
    settings.value.legacy_access = false;
    toast("已关闭旧口令登录");
    await refresh();
  });
}
function closeDialog() {
  creating.value = closing.value = false;
  revoke.value = undefined;
  code.value = copied.value = error.value = "";
}
onMounted(load);
</script>

<template>
  <section class="panel">
    <div class="panel-heading">
      <h2>{{ settings.name }} <span class="count-chip">{{ rows.length }}</span></h2>
      <div class="tools">
        <button class="icon-button" aria-label="刷新邀请码" title="刷新邀请码" :disabled="busy" @click="load">
          <Icon name="refresh" :size="16" />
        </button>
        <button class="button primary small" :disabled="busy" @click="start">
          <Icon name="plus" :size="15" />创建邀请码
        </button>
      </div>
    </div>
    <p v-if="error && !creating && !revoke && !closing" class="form-error" role="alert">{{ error }}</p>
    <div v-if="rows.length" class="table-scroll">
      <table>
        <thead>
          <tr><th>邀请码</th><th>有效期至</th><th>已用次数</th><th>状态</th><th>操作</th></tr>
        </thead>
        <tbody>
          <tr v-for="row in rows" :key="row.id">
            <td>
              <code>••••{{ row.hint }}</code>
              <small class="cell-note">
                {{ people.find((person) => person.id === row.created_by)?.name || "管理员" }} ·
                {{ dates.format(new Date(row.created_at)) }}
              </small>
            </td>
            <td>{{ row.expires_at == null ? "永久有效" : dates.format(row.expires_at * 1000) }}</td>
            <td>{{ row.uses }} / {{ row.max_uses ?? "不限" }}</td>
            <td>
              <span class="badge" :class="row.status === 'active' ? 'approved' : 'rejected'">{{ statuses[row.status] }}</span>
            </td>
            <td>
              <div class="tools">
                <button class="text-button" :disabled="busy" @click="showing = row">查看使用者</button>
                <button v-if="row.status === 'active'" class="text-button" :disabled="busy"
                  @click="error = ''; revoke = row">撤销</button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-else-if="!error" class="empty-small" role="status">{{ busy ? "正在读取邀请码…" : "暂无邀请码" }}</p>
    <div v-if="settings.legacy_access" class="permission-note">
      <Icon name="key" :size="16" />
      <span>当前团队仍允许旧口令登录。</span>
      <button v-if="user?.is_super_admin" class="text-button" :disabled="busy"
        @click="error = ''; closing = true">关闭旧口令</button>
    </div>
  </section>
  <Modal v-if="creating" title="创建邀请码" :busy="busy" @close="closeDialog">
    <form @submit.prevent="create">
      <div class="limit">
        <label>有效天数<input type="number" v-model.number="days" required min="1" max="36500"
          :disabled="permanent || busy" /></label>
        <label class="checkbox-label"><input type="checkbox" v-model="permanent" :disabled="busy" />不限天数</label>
      </div>
      <div class="limit">
        <label>使用次数<input type="number" v-model.number="uses" required min="1" max="1000000"
          :disabled="unlimited || busy" /></label>
        <label class="checkbox-label"><input type="checkbox" v-model="unlimited" :disabled="busy" />不限次数</label>
      </div>
      <FormValidation :error="error" />
      <div class="modal-actions">
        <button type="button" class="button" :disabled="busy" @click="closeDialog">取消</button>
        <button class="button primary" :disabled="busy">生成邀请码</button>
      </div>
    </form>
  </Modal>
  <Modal v-if="code" title="邀请码已创建" @close="closeDialog">
    <label>邀请码<input ref="codeInput" :value="code" readonly autocomplete="off"
      @focus="codeInput?.select()" /></label>
    <p class="muted small-text">完整邀请码只显示一次，请复制后再关闭。</p>
    <p v-if="copied" role="status">{{ copied }}</p>
    <div class="modal-actions">
      <button class="button" @click="closeDialog">完成</button>
      <button class="button primary" @click="copy"><Icon name="restore" :size="16" />复制邀请码</button>
    </div>
  </Modal>
  <Modal v-if="showing" title="邀请码使用者" @close="showing = undefined">
    <p class="muted">尾号 {{ showing.hint }} · 已使用 {{ showing.uses }} 次</p>
    <div v-for="member in showing.members" :key="member.id" class="inline-person">
      <span class="avatar small">{{ member.name.slice(0, 1) }}</span>
      <strong>{{ member.name }}</strong>
    </div>
    <p v-if="!showing.members.length" class="empty-small">暂无使用者</p>
    <div class="modal-actions"><button class="button" @click="showing = undefined">完成</button></div>
  </Modal>
  <Modal v-if="revoke || closing" :title="closing ? '关闭旧口令' : '撤销邀请码'" :busy="busy" @close="closeDialog">
    <p v-if="closing">关闭后，不能再用旧口令加入「{{ settings.name }}」。已登录的旧成员仍可升级为个人账号。</p>
    <p v-else>尾号 {{ revoke?.hint }} 的邀请码将立即失效，已加入的成员不受影响。</p>
    <p v-if="error" class="form-error" role="alert">{{ error }}</p>
    <div class="modal-actions">
      <button class="button" :disabled="busy" @click="closeDialog">取消</button>
      <button class="button primary" :disabled="busy" @click="closing ? closeLegacy() : revokeInvite()">
        {{ closing ? "确认关闭" : "确认撤销" }}
      </button>
    </div>
  </Modal>
</template>

<style scoped>
.table-scroll { scrollbar-gutter: auto; }
.table-scroll table { min-width: 0; table-layout: fixed; }
th:first-child { width: 26%; }
th:nth-child(2) { width: 21%; }
th:nth-child(3) { width: 14%; }
th:nth-child(4) { width: 13%; }
td, h2 { overflow-wrap: anywhere; }
.tools, .limit { display: flex; align-items: center; gap: 12px; }
.tools { flex-wrap: wrap; }
.limit { margin: 8px 0 18px; align-items: flex-end; gap: 20px; }
.limit label:first-child { flex: 1; min-width: 0; }
.limit .checkbox-label { min-height: var(--control-h); }
.inline-person, p { margin-top: 12px; overflow-wrap: anywhere; }
.cell-note { overflow-wrap: anywhere; }
.text-button { white-space: nowrap; }
.permission-note { align-items: center; }
@media (max-width: 1100px) {
  th, td { padding-inline: 10px; }
  .tools { gap: 6px; }
}
</style>
