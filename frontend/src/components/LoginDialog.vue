<script setup lang="ts">
import { computed, ref, watch } from "vue";
import type { LoginInput, TeamInfo, User } from "../api";
import FormValidation from "./FormValidation.vue";
import Modal from "./Modal.vue";
import TeamAccessFields from "./TeamAccessFields.vue";

const props = defineProps<{
  user: User | null;
  account: boolean;
  accountAuth: boolean;
  teams: TeamInfo[];
  multiTeam: boolean;
  accessConfigured: boolean;
  initialized: boolean;
  savedAdmin: string;
  busy: boolean;
  connecting: boolean;
  error: string;
}>();
const emit = defineEmits<{ submit: [input: LoginInput]; retry: []; close: []; clear: [] }>();
const mode = ref<"account" | "register" | "legacy">(props.accountAuth ? "account" : "legacy");
const asAdmin = ref(!!props.user);
const username = ref(props.user ? (props.account ? props.user.username : props.savedAdmin) : "");
const password = ref("");
const passphrase = ref("");
const name = ref("");
const invite = ref("");
const selectedTeam = ref("");
const legacy = computed(() => !!props.user || mode.value === "legacy");
watch(() => props.accountAuth, supported => { mode.value = supported ? "account" : "legacy"; });
watch(() => props.teams, teams => {
  selectedTeam.value = teams[0]?.slug || "default";
  passphrase.value = "";
}, { immediate: true });
watch(() => props.error, error => { if (error) password.value = ""; });
watch(() => props.user, () => { passphrase.value = ""; });

function choose(next: typeof mode.value, admin = false) {
  if (next !== mode.value) passphrase.value = name.value = invite.value = "";
  mode.value = next;
  asAdmin.value = admin;
  username.value = password.value = "";
  emit("clear");
}

function submit() {
  if (props.busy || props.connecting) return;
  const credentials = { username: username.value.trim(), password: password.value };
  if (props.user) {
    emit("submit", { mode: "admin", credentials });
  } else if (mode.value === "legacy") {
    emit("submit", { mode: "legacy", passphrase: passphrase.value, team: selectedTeam.value,
      admin: asAdmin.value ? credentials : undefined });
  } else if (mode.value === "register") {
    emit("submit", { mode: "register", credentials: {
      ...credentials, name: name.value.trim(), invite: invite.value.trim() || undefined,
    } });
  } else {
    emit("submit", { mode: "account", credentials });
  }
}
</script>

<template>
  <Modal :title="user ? '管理员登录' : '登录'" :busy="busy" @close="emit('close')">
    <p v-if="connecting" role="status">正在连接团队…</p>
    <div v-else-if="!user && !accessConfigured && !accountAuth">
      <p class="callout" role="alert">{{ error || "访问口令尚未设置，请联系管理员。" }}</p>
      <div class="modal-actions">
        <button type="button" class="button" @click="emit('close')">取消</button>
        <button type="button" class="button primary" @click="emit('retry')">重新连接</button>
      </div>
    </div>
    <form v-else class="account-login" autocomplete="off" @input="emit('clear')" @submit.prevent="submit">
      <div v-if="!user && accountAuth" class="tabs login-roles" role="group" aria-label="登录方式">
        <button v-for="(label, key) in { account: '账号登录', register: '注册账号', legacy: '团队口令' }"
          v-show="key !== 'legacy' || accessConfigured" :key="key" type="button"
          :class="{ active: mode === key }" :aria-pressed="mode === key" :disabled="busy"
          @click="choose(key)">{{ label }}</button>
      </div>
      <template v-if="!legacy">
        <label>账号
          <input v-model.trim="username" required autocomplete="off" :maxlength="mode === 'register' ? 64 : 80" :disabled="busy"
            :pattern="mode === 'register' ? '[a-zA-Z0-9][a-zA-Z0-9._\\-]{2,63}' : undefined"
            data-format-hint="账号为 3 至 64 位，以字母或数字开头，可含点、下划线和连字符" placeholder="输入账号" />
        </label>
        <label v-if="mode === 'register'">署名
          <input v-model.trim="name" required maxlength="50" :disabled="busy" autocomplete="off" placeholder="输入署名" />
        </label>
        <label>密码
          <input v-model="password" type="password" required autocomplete="off" :disabled="busy"
            :minlength="mode === 'register' ? 10 : undefined" maxlength="256"
            :placeholder="mode === 'register' ? '至少 10 个字符' : '输入密码'" />
        </label>
        <label v-if="mode === 'register'">邀请码（选填）
          <input v-model.trim="invite" autocomplete="off" maxlength="128" :disabled="busy" placeholder="可在注册后加入团队" />
        </label>
      </template>
      <template v-else-if="!user">
        <div class="tabs login-roles" role="group" aria-label="登录身份">
          <button type="button" :class="{ active: !asAdmin }" :aria-pressed="!asAdmin" :disabled="busy" @click="choose('legacy')">普通成员</button>
          <button type="button" :class="{ active: asAdmin }" :aria-pressed="asAdmin" :disabled="busy" @click="choose('legacy', true)">管理员</button>
        </div>
        <TeamAccessFields v-model="passphrase" v-model:team="selectedTeam"
          @update:team="passphrase = username = password = ''" :teams="teams" :multi-team="multiTeam" :busy="busy" />
      </template>
      <p v-if="asAdmin && !initialized" class="callout">管理员尚未初始化</p>
      <template v-else-if="asAdmin">
        <label>管理员账号
          <input v-model="username" autocomplete="off" :autofocus="!!user && !username" required maxlength="80"
            placeholder="输入管理员账号" :disabled="busy" :readonly="account" />
        </label>
        <label>密码
          <input v-model="password" type="password" autocomplete="off" :autofocus="!!user && !!username"
            required maxlength="256" placeholder="输入管理员密码" :disabled="busy" />
        </label>
      </template>
      <FormValidation :key="mode + asAdmin" :error="error" />
      <div class="modal-actions">
        <button type="button" class="button" :disabled="busy" @click="emit('close')">取消</button>
        <button class="button primary" :disabled="busy || (asAdmin && !initialized)">
          {{ mode === "register" ? (busy ? "正在注册…" : "注册") : (busy ? "正在登录…" : "登录") }}
        </button>
      </div>
    </form>
  </Modal>
</template>
