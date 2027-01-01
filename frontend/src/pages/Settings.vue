<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { api, post, date, roleLabel, type User, type AccountInput } from "../api";
import { useApp } from "../context";
import Icon from "../components/Icon.vue";
import Modal from "../components/Modal.vue";
import FormValidation from "../components/FormValidation.vue";
import TeamMembers from "../components/TeamMembers.vue";
import TeamInvites from "../components/TeamInvites.vue";
import TeamManagement from "../components/TeamManagement.vue";
defineProps<{ accountOnly?: boolean }>();
const { user, settings, toast, refresh, team, leave, refreshTeams, manageTeams } = useApp();
const members = ref<InstanceType<typeof TeamMembers>>();
const canCreateUser = computed(() => user.value?.role === "admin" && user.value.is_super_admin);
const busy = ref(false),
  userOpen = ref<"admin" | "member">(),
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
    toast("昵称已保存");
  });
}
const newUser = ref<AccountInput>({ username: "", name: "", password: "" }),
  password = ref({ current: "", password: "" }),
  logs = ref<any[]>([]),
  auditPage = ref(1);
watch(() => settings.value.name, value => { name.value = value; });
watch(() => settings.value.profile, value => { profile.value = value; });
const accountTitle = computed(() => userOpen.value === "member" ? "创建成员账号" : "创建管理员账号");
const actions: Record<string, string> = {
  "auth.login": "登录",
  "auth.password": "修改密码",
  "account.register": "注册个人账号",
  "access.name": "修改昵称",
  "user.create": "创建账号",
  "user.update": "调整账号",
  "settings.update": "更新设置",
  "team.create": "创建团队",
  "team.update": "更新团队",
  "team.admins": "调整团队管理员",
  "team.member.role": "调整成员角色",
  "team.legacy_grant.archive": "归档已失效的旧管理员授权",
  "member.update": "调整成员状态",
  "invite.create": "创建团队口令",
  "invite.redeem": "使用团队口令加入团队",
  "invite.revoke": "撤销团队口令",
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
async function act(fn: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true;
  formError.value = "";
  try {
    await fn();
    if (team.value) await refresh();
  } catch (e) {
    if (userOpen.value) formError.value = (e as Error).message;
    else toast((e as Error).message, true);
  } finally {
    busy.value = false;
  }
}
function openUser(kind: "admin" | "member") {
  newUser.value = { username: "", name: "", password: "" };
  formError.value = "";
  userOpen.value = kind;
}
function closeUser() {
  userOpen.value = undefined;
  newUser.value = { username: "", name: "", password: "" };
}
function saveUser() {
  const role = userOpen.value;
  if (!role || !canCreateUser.value) return;
  act(async () => {
    await post("/users", { ...newUser.value, role });
    toast(role === "member" ? "成员账号已创建" : "管理员账号已创建");
    closeUser();
    await members.value?.reload();
  });
}
function saveSettings() {
  act(async () => {
    await api("/settings", {
      method: "PUT",
      body: JSON.stringify({ name: name.value, profile: profile.value }),
    });
    toast("知识库设置已保存");
    await refreshTeams();
  });
}
async function changePassword() {
  if (busy.value) return;
  busy.value = true;
  try {
    await post("/auth/password", password.value);
    password.value = { current: "", password: "" };
    await leave();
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
      <h1>{{ accountOnly ? "账号与登录安全" : "管理设置" }}</h1>
    </div>
    <div v-if="!accountOnly && canCreateUser && tab === 'members'" class="heading-actions">
      <button class="button" :disabled="busy" @click="openUser('member')">
        创建成员账号
      </button>
      <button class="button primary" :disabled="busy" @click="openUser('admin')">
        <Icon name="plus" :size="17" />创建管理员账号
      </button>
    </div>
  </div>
  <template v-if="!accountOnly && user?.role === 'admin'"
    ><div class="settings-tabs tabs">
      <button :class="{ active: tab === 'knowledge' }" @click="tab = 'knowledge'">
        知识库设置</button
      ><button :class="{ active: tab === 'members' }" @click="tab = 'members'">
        成员管理</button
      ><button :class="{ active: tab === 'invites' }" @click="tab = 'invites'">
        团队口令管理</button
      ><button
        v-if="user?.is_super_admin"
        :class="{ active: tab === 'teams' }"
        @click="tab = 'teams'"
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
    <TeamInvites v-else-if="tab === 'invites'" :key="settings.team_id" />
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
    <TeamManagement v-else-if="tab === 'teams' && user?.is_super_admin" :key="settings.team_id" />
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
          {{ user?.username }}
          <template v-if="team && user"> · {{ roleLabel(user) }}</template>
        </span>
      </div>
    </div>
    <form @submit.prevent="saveMemberName">
      <label
        >昵称<input
          v-model="memberName"
          required
          maxlength="80"
          placeholder="输入昵称"
      /></label>
      <FormValidation />
      <div class="heading-actions">
        <button class="button primary" :disabled="busy">保存昵称</button>
        <button v-if="!team" type="button" class="button" @click="manageTeams">我的团队</button>
      </div>
    </form>
    <form @submit.prevent="changePassword">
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
  <Modal v-if="userOpen" :title="accountTitle"
    :busy="busy" @close="closeUser">
    <form @submit.prevent="saveUser">
      <label
        >账号<input
          v-model.trim="newUser.username"
          required
          pattern="[A-Za-z0-9_.\-]{3,80}"
          maxlength="80"
          data-format-hint="账号需为 3–80 位，仅可使用字母、数字、点、下划线或连字符"
          placeholder="3–80 位字母、数字、点、下划线或连字符"
          autocomplete="off" /></label
      ><label
        >昵称<input
          v-model.trim="newUser.name"
          required
          maxlength="80"
          placeholder="输入昵称" /></label
      ><label
        >初始密码<input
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
        <button class="button primary" :disabled="busy">创建账号</button>
      </div>
    </form></Modal
  >
</template>
