<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { api, post, date, type User, type TeamInfo, type AccountInput } from "../api";
import { useApp } from "../context";
import Icon from "../components/Icon.vue";
import Modal from "../components/Modal.vue";
import FormValidation from "../components/FormValidation.vue";
import TeamMembers from "../components/TeamMembers.vue";
import TeamInvites from "../components/TeamInvites.vue";
const props = defineProps<{ accountOnly?: boolean; upgradeRequested?: boolean }>();
const emit = defineEmits<{ upgradeOpened: [] }>();
const { user, settings, toast, refresh, accountAuth, account, team, upgrade, leave, refreshTeams, manageTeams } = useApp();
const members = ref<InstanceType<typeof TeamMembers>>();
const canUpgrade = computed(() => accountAuth.value && !account.value
  && user.value?.passcode_member && user.value.role === "member");
const canCreateUser = computed(() => user.value?.role === "admin"
  && (!accountAuth.value || user.value.is_super_admin));
const busy = ref(false),
  userOpen = ref<"create" | "upgrade">(),
  formError = ref(""),
  tab = ref("knowledge"),
  name = ref(settings.value.name),
  profile = ref(settings.value.profile);
const memberName = ref(user.value?.name || "");
async function saveMemberName() {
  await act(async () => {
    const current = user.value;
    const result = await post<User>("/auth/name", { name: memberName.value.trim() });
    if (!current || current.id !== user.value?.id) return;
    user.value.name = memberName.value = result.name;
    toast("成员署名已保存");
  });
}
const newUser = ref<AccountInput>({ username: "", name: "", password: "" }),
  password = ref({ current: "", password: "" }),
  logs = ref<any[]>([]),
  auditPage = ref(1),
  teamList = ref<TeamInfo[]>([]),
  newTeam = ref({ slug: "", name: "", profile: "finesub-0.9.0" }),
  teamPassphrase = ref(""),
  teamOpen = ref(false);
const usernameRule = computed(() => userOpen.value === "upgrade"
  ? { pattern: "[a-zA-Z0-9][a-zA-Z0-9._\\-]{2,63}", hint: "账号为 3 至 64 位，以字母或数字开头，可含点、下划线和连字符" }
  : { pattern: "[A-Za-z0-9_.\\-]{3,80}", hint: "账号需为 3–80 位，仅可使用字母、数字、点、下划线或连字符" });
const actions: Record<string, string> = {
  "auth.login": "登录",
  "auth.password": "修改密码",
  "account.register": "注册个人账号",
  "account.upgrade": "升级为个人账号",
  "access.enter": "口令进入",
  "access.name": "修改成员署名",
  "user.create": "创建账号",
  "user.update": "调整账号",
  "settings.update": "更新设置",
  "team.create": "创建团队",
  "team.update": "更新团队",
  "team.passphrase": "更换团队口令",
  "team.admins": "调整团队管理员",
  "team.member.role": "调整成员角色",
  "team.legacy_access.close": "关闭旧口令",
  "team.legacy_grant.archive": "归档已失效的旧管理员授权",
  "member.update": "调整成员状态",
  "invite.create": "创建邀请码",
  "invite.redeem": "使用邀请码加入团队",
  "invite.revoke": "撤销邀请码",
  "nonoka.download": "下载 Nonoka 包",
  "merge.create": "新建汇总任务",
  "merge.source.add": "上传汇总资料",
  "merge.index": "整理汇总资料",
  "merge.proposal": "提交模型提案",
  "merge.split": "按来源拆分词条",
  "merge.commit": "提交汇总结果",
  "import.upload": "上传知识",
  "import.confirm": "确认导入",
  "entry.revise": "修订正文",
  "entry.assign": "分配审核",
  "review.record": "提交审核记录",
  "quick.vote": "快速回答",
  "quick.undo": "撤回回答",
  "quick.reopen": "收到新异议，重新待审",
  "quick.bulk": "批量确认",
  "quick.edit": "修改后确认",
  "contribution.submit": "提交改动",
  "contribution.baseline": "接入历史正式版本",
  "team.download": "下载团队包",
  "review.resolve": "处理成员意见",
  "review.decide": "管理员确认处理结果",
  "release.request": "创建发布任务",
  "release.complete": "完成发布",
  "release.compensate": "按历史版本生成补偿修订",
  "release.download": "下载发布包",
  "job.retry": "重试后台任务",
};
async function act(fn: () => Promise<void>, reload = true) {
  if (busy.value) return;
  busy.value = true;
  formError.value = "";
  try {
    await fn();
    if (reload && (!accountAuth.value || team.value)) await refresh();
  } catch (e) {
    if (userOpen.value || teamOpen.value) formError.value = (e as Error).message;
    else toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}
function openUser(kind: "create" | "upgrade") {
  newUser.value = { username: "", name: kind === "upgrade" ? memberName.value : "", password: "" };
  formError.value = "";
  userOpen.value = kind;
}
watch(() => props.upgradeRequested, (requested) => {
  if (!requested) return;
  if (canUpgrade.value) openUser("upgrade");
  emit("upgradeOpened");
}, { immediate: true });
function closeUser() {
  userOpen.value = undefined;
  newUser.value = { username: "", name: "", password: "" };
}
function saveUser() {
  const upgrading = userOpen.value === "upgrade";
  if (upgrading ? !canUpgrade.value : !canCreateUser.value) return;
  act(async () => {
    if (upgrading) {
      await upgrade(newUser.value);
      memberName.value = user.value?.name || "";
    } else {
      await post("/users", { ...newUser.value, role: "admin" });
      await members.value?.reload();
      toast("管理员账号已创建");
    }
    closeUser();
  }, !upgrading);
}
function saveSettings() {
  act(async () => {
    await api("/settings", {
      method: "PUT",
      body: JSON.stringify({ name: name.value, profile: profile.value }),
    });
    toast("知识库设置已保存");
  });
}
async function changePassword() {
  if (busy.value) return;
  busy.value = true;
  try {
    await post("/auth/password", password.value);
    password.value = { current: "", password: "" };
    if (account.value) await leave();
    else window.dispatchEvent(new Event("session-expired"));
    toast("密码已更新，请重新登录");
  } catch (e) {
    toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}
async function loadAudit() {
  try {
    logs.value = await api("/audit?page=" + auditPage.value);
  } catch (e) {
    toast((e as Error).message, true);
  }
}
async function loadTeams() {
  try {
    teamList.value = await api<TeamInfo[]>("/teams");
  } catch (e) {
    toast((e as Error).message, true);
  }
}
function closeTeam() {
  teamOpen.value = false;
  teamPassphrase.value = "";
}
function createTeam() {
  if (!user.value?.is_super_admin) return;
  act(async () => {
    const body = accountAuth.value ? newTeam.value : { ...newTeam.value, passphrase: teamPassphrase.value };
    await post("/teams", body);
    closeTeam();
    newTeam.value = { slug: "", name: "", profile: "finesub-0.9.0" };
    await Promise.all([loadTeams(), account.value && refreshTeams()]);
    toast("团队知识库已创建");
  });
}
/** 日志详情按键值行展示，超长值截断，完整内容留在 title 里。 */
function detailText(value: unknown) {
  const text = typeof value === "string" ? value : (JSON.stringify(value) ?? "");
  return text.length > 80 ? text.slice(0, 80) + "…" : text;
}
function detailTitle(value: unknown) {
  return typeof value === "string" ? value : (JSON.stringify(value) ?? "");
}
</script>
<template>
  <div class="page-heading">
    <div>
      <h1>
        {{
          accountOnly
            ? user?.passcode_member
              ? "我的署名"
              : "账号与登录安全"
            : "管理设置"
        }}
      </h1>
    </div>
    <button
      v-if="!accountOnly && canCreateUser && tab === 'members'"
      class="button primary"
      :disabled="busy" @click="openUser('create')"
    >
      <Icon name="plus" :size="17" />创建管理员账号
    </button>
  </div>
  <template v-if="!accountOnly && user?.role === 'admin'"
    ><div class="settings-tabs tabs">
      <button :class="{ active: tab === 'knowledge' }" @click="tab = 'knowledge'">
        知识库设置</button
      ><button :class="{ active: tab === 'members' }" @click="tab = 'members'">
        成员管理</button
      ><button v-if="accountAuth" :class="{ active: tab === 'invites' }" @click="tab = 'invites'">
        邀请码管理</button
      ><button
        v-if="user?.is_super_admin"
        :class="{ active: tab === 'teams' }"
        @click="
          tab = 'teams';
          loadTeams();
        "
      >
        团队隔离</button
      ><button
        :class="{ active: tab === 'audit' }"
        @click="
          tab = 'audit';
          loadAudit();
        "
      >
        操作记录
      </button>
    </div>
    <TeamMembers v-if="tab === 'members'" ref="members" :key="settings.team_id" />
    <TeamInvites v-else-if="tab === 'invites' && accountAuth" :key="settings.team_id" />
    <section v-else-if="tab === 'knowledge'" class="panel settings-form">
      <h2>知识库与兼容设置</h2>
      <form @submit.prevent="saveSettings">
        <label
          >知识库名称<input v-model="name" required maxlength="100" /></label
        ><label
          >导出兼容规则<select v-model="profile">
            <option
              v-for="(value, key) in settings.profiles"
              :key="key"
              :value="key"
            >
              {{ value.name }}
            </option>
          </select></label
        >
        <p v-if="['finesub-0.9.0', 'finesub-0.10.0'].includes(profile)" class="callout">
          {{ settings.native_profiles?.includes(profile) ? "已配置原生引擎，发布时在临时库校验。" : "未配置对应原生引擎。可预审，暂不能批量确认或发布。" }}
          仅分发独立包，不会覆盖个人库。历史风格请先用原生 migrate-style 核对。
        </p>
        <FormValidation />
        <button class="button primary" :disabled="busy">保存设置</button>
      </form>
    </section>
    <section v-else-if="tab === 'teams' && user?.is_super_admin" class="panel">
      <div class="panel-heading">
        <h2>团队知识库</h2>
        <div class="heading-actions">
          <button v-if="account" class="button small" @click="manageTeams">我的团队</button>
          <button class="button primary small" :disabled="busy" @click="formError = ''; teamOpen = true">
            <Icon name="plus" :size="15" />新建团队
          </button>
        </div>
      </div>
      <div class="table-scroll team-list">
        <table>
          <thead>
            <tr>
              <th>标识</th>
              <th>名称</th>
              <th>规则</th>
              <th>状态</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="t in teamList" :key="t.id">
              <td><code>{{ t.slug }}</code></td>
              <td><strong>{{ t.name }}</strong><span v-if="t.current" class="tag">当前</span></td>
              <td>{{ t.profile }}</td>
              <td><span class="badge" :class="t.active ? 'approved' : 'rejected'">{{ t.active ? "启用" : "停用" }}</span></td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
    <section v-else class="panel">
      <div class="table-scroll">
        <table>
          <thead>
            <tr>
              <th>时间</th>
              <th>操作人</th>
              <th>操作</th>
              <th>详情</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="log in logs" :key="log.id">
              <td class="nowrap">{{ date(log.created_at) }}</td>
              <td>{{ log.actor }}</td>
              <td class="nowrap">{{ actions[log.action] || log.action }}</td>
              <td>
                <dl
                  v-if="log.detail && Object.keys(log.detail).length"
                  class="audit-fields"
                >
                  <template v-for="(value, key) in log.detail" :key="key">
                    <dt>{{ key }}</dt>
                    <dd
                      :class="{ 'audit-text': typeof value !== 'number' }"
                      :title="detailTitle(value)"
                    >{{ detailText(value) }}</dd>
                  </template>
                </dl>
                <span v-else class="muted">—</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="pagination">
        <span>第 {{ auditPage }} 页</span>
        <div>
          <button
            class="button small"
            :disabled="auditPage === 1"
            @click="
              auditPage--;
              loadAudit();
            "
          >
            上一页</button
          ><button
            class="button small"
            :disabled="logs.length < 50"
            @click="
              auditPage++;
              loadAudit();
            "
          >
            下一页
          </button>
        </div>
      </div>
    </section></template
  >
  <section v-else class="panel settings-form">
    <div class="inline-person">
      <span class="avatar">{{ user?.name.slice(0, 1) }}</span>
      <div>
        <h2>{{ user?.name }}</h2>
        <span class="muted">
          {{ user?.passcode_member ? "旧口令成员" : user?.username }}
          <template v-if="team"> · {{ user?.role === "admin" ? "管理员" : "普通成员" }}</template>
        </span>
      </div>
    </div>
    <form v-if="user?.passcode_member || account" @submit.prevent="saveMemberName">
      <label
        >成员署名<input
          v-model="memberName"
          required
          maxlength="80"
          placeholder="昵称"
      /></label>
      <FormValidation />
      <div class="heading-actions">
        <button class="button primary" :disabled="busy">保存署名</button>
        <button v-if="canUpgrade" type="button" class="button" :disabled="busy" @click="openUser('upgrade')">
          升级为个人账号
        </button>
        <button v-else-if="account && !team" type="button" class="button" @click="manageTeams">我的团队</button>
      </div>
    </form>
    <form v-if="!user?.passcode_member" @submit.prevent="changePassword">
      <h3>修改密码</h3>
      <label
        >当前密码<input
          v-model="password.current"
          type="password"
          autocomplete="current-password"
          required /></label
      ><label
        >新密码<input
          v-model="password.password"
          type="password"
          autocomplete="new-password"
          minlength="10"
          maxlength="256"
          required
          placeholder="至少 10 个字符"
      /></label>
      <FormValidation />
      <p class="muted small-text">修改后会退出此账号的所有登录会话。</p>
      <button class="button primary" :disabled="busy">
        修改密码并重新登录
      </button>
    </form>
  </section>
  <Modal v-if="userOpen" :title="userOpen === 'upgrade' ? '升级为个人账号' : '创建管理员账号'"
    :busy="busy" @close="closeUser">
    <form @submit.prevent="saveUser">
      <p v-if="userOpen === 'upgrade'" class="callout">升级后用账号和密码登录，保留当前成员的投稿和审核记录。</p>
      <label
        >账号<input
          v-model.trim="newUser.username"
          required
          :pattern="usernameRule.pattern"
          :maxlength="userOpen === 'upgrade' ? 64 : 80"
          :data-format-hint="usernameRule.hint"
          :placeholder="userOpen === 'upgrade' ? '3–64 位，以字母或数字开头' : '3–80 位字母、数字、点、下划线或连字符'"
          autocomplete="off" /></label
      ><label
        >显示名称<input
          v-model.trim="newUser.name"
          required
          :maxlength="userOpen === 'upgrade' ? 50 : 80"
          placeholder="成员的名称" /></label
      ><label
        >{{ userOpen === "upgrade" ? "密码" : "初始密码" }}<input
          v-model="newUser.password"
          type="password"
          required
          minlength="10"
          maxlength="256"
          autocomplete="new-password"
          placeholder="至少 10 个字符"
      /></label>
      <FormValidation :error="formError" />
      <div class="modal-actions">
        <button type="button" class="button" :disabled="busy" @click="closeUser">取消</button>
        <button class="button primary" :disabled="busy">{{ userOpen === "upgrade" ? "确认升级" : "创建账号" }}</button>
      </div>
    </form></Modal
  >
  <Modal v-if="teamOpen && user?.is_super_admin" title="新建隔离团队" :busy="busy" @close="closeTeam">
    <form @submit.prevent="createTeam">
      <label>团队标识<input
        v-model="newTeam.slug"
        required
        pattern="[a-z0-9][a-z0-9_\-]{1,48}"
        data-format-hint="团队标识需为 2–49 位，以小写字母或数字开头，可包含下划线和连字符"
        placeholder="例如 team-b"
        autocomplete="off"
      /></label>
      <label>团队名称<input v-model="newTeam.name" required maxlength="100" /></label>
      <label>兼容规则<select v-model="newTeam.profile">
        <option v-for="(value, key) in settings.profiles" :key="key" :value="key">{{ value.name }}</option>
      </select></label>
      <p v-if="accountAuth" class="muted small-text">新成员通过邀请码加入。{{ account ? "创建后请切换到新团队生成邀请码。" : "使用账号登录后，可切换团队生成邀请码。" }}</p>
      <label v-else>访问口令<input v-model="teamPassphrase" type="password" required minlength="10" maxlength="256" autocomplete="new-password" /></label>
      <FormValidation :error="formError" />
      <div class="modal-actions">
        <button type="button" class="button" :disabled="busy" @click="closeTeam">取消</button>
        <button class="button primary" :disabled="busy">创建团队</button>
      </div>
    </form>
  </Modal>
</template>

<style scoped>
.team-list table { min-width: 0; }
.team-list td { overflow-wrap: anywhere; }
</style>
