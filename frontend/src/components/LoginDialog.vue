<script setup lang="ts">
import { ref, watch } from "vue";
import type { LoginInput, User } from "../api";
import FormValidation from "./FormValidation.vue";
import Modal from "./Modal.vue";

const props = defineProps<{
  user: User | null;
  ready: boolean;
  initialized: boolean;
  busy: boolean;
  connecting: boolean;
  error: string;
}>();
const emit = defineEmits<{ submit: [input: LoginInput]; retry: []; close: []; clear: [] }>();
const mode = ref<"account" | "register">("account");
const username = ref("");
const password = ref("");
const invite = ref("");
watch(() => props.error, error => { if (error) password.value = ""; });

function choose(next: typeof mode.value) {
  if (next === mode.value) return;
  mode.value = next;
  username.value = password.value = invite.value = "";
  emit("clear");
}

function submit() {
  if (props.busy || props.connecting || !props.ready) return;
  const credentials = { username: props.user?.username ?? username.value.trim(), password: password.value };
  if (props.user) {
    emit("submit", { mode: "admin", credentials });
  } else if (mode.value === "register") {
    const code = invite.value.trim();
    if (!code) return;
    emit("submit", { mode: "register", credentials: { ...credentials, invite: code } });
  } else {
    emit("submit", { mode: "account", credentials });
  }
}
</script>

<template>
  <Modal :title="user ? '管理员登录' : '登录'" :busy="busy" @close="emit('close')">
    <p v-if="connecting" role="status">正在连接团队…</p>
    <div v-else-if="!ready">
      <p class="callout" role="alert">{{ error || "无法连接团队服务器。" }}</p>
      <div class="modal-actions">
        <button type="button" class="button" @click="emit('close')">取消</button>
        <button type="button" class="button primary" @click="emit('retry')">重新连接</button>
      </div>
    </div>
    <form v-else class="account-login" autocomplete="off" @input="emit('clear')" @submit.prevent="submit">
      <div v-if="!user" class="tabs login-roles" role="group" aria-label="登录方式">
        <button v-for="(label, key) in { account: '账号登录', register: '注册账号' }"
          :key="key" type="button"
          :class="{ active: mode === key }" :aria-pressed="mode === key" :disabled="busy"
          @click="choose(key)">{{ label }}</button>
      </div>
      <template v-if="!user">
        <label>账号
          <input v-model.trim="username" required autocomplete="off" :maxlength="mode === 'register' ? 64 : 80" :disabled="busy"
            :pattern="mode === 'register' ? '[a-zA-Z0-9][a-zA-Z0-9._\\-]{2,63}' : undefined"
            data-format-hint="账号为 3 至 64 位，以字母或数字开头，可含点、下划线和连字符" placeholder="输入账号" />
        </label>
        <label>密码
          <input v-model="password" type="password" required autocomplete="off" :disabled="busy"
            :minlength="mode === 'register' ? 10 : undefined" maxlength="256"
            :placeholder="mode === 'register' ? '至少 10 个字符' : '输入密码'" />
        </label>
        <label v-if="mode === 'register'">团队口令
          <input v-model.trim="invite" required pattern=".*\S.*" data-format-hint="请输入团队口令"
            autocomplete="off" maxlength="128" :disabled="busy" placeholder="输入团队口令" />
        </label>
      </template>
      <p v-else-if="!initialized" class="callout">管理员尚未初始化</p>
      <template v-else>
        <label>管理员账号
          <input :value="user.username" autocomplete="off" readonly :disabled="busy" />
        </label>
        <label>密码
          <input v-model="password" type="password" autocomplete="off" autofocus
            required maxlength="256" placeholder="输入管理员密码" :disabled="busy" />
        </label>
      </template>
      <FormValidation :key="mode" :error="error" />
      <div class="modal-actions">
        <button type="button" class="button" :disabled="busy" @click="emit('close')">取消</button>
        <button class="button primary" :disabled="busy || (!!user && !initialized)">
          {{ mode === "register" ? (busy ? "正在注册…" : "注册") : (busy ? "正在登录…" : "登录") }}
        </button>
      </div>
    </form>
  </Modal>
</template>
