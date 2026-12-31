<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, onUnmounted, provide, ref, watch } from "vue";
import { api, post, setCsrf, type User, type Notice, type TeamInfo, date } from "./api";
import { desktop, forgetReviewSession, request, restoreReviewSession, saveReviewSession } from "./transport";
import { redactDefaultServer } from "./server";
import Icon from "./components/Icon.vue";
import Brand from "./components/Brand.vue";
import WelcomePanel from "./components/WelcomePanel.vue";
import Modal from "./components/Modal.vue";
import FormValidation from "./components/FormValidation.vue";
import TeamAccessFields from "./components/TeamAccessFields.vue";
const emit = defineEmits<{ signedIn: [value: boolean] }>();
const LocalLibrary = defineAsyncComponent(() => import("./pages/LocalLibrary.vue"));
const LocalEditor = defineAsyncComponent(() => import("./pages/LocalEditor.vue"));
const Entries = defineAsyncComponent(() => import("./pages/Entries.vue"));
const ReviewPage = defineAsyncComponent(() => import("./pages/ReviewPage.vue"));
const Streamer = defineAsyncComponent(() => import("./pages/Streamer.vue"));
const Releases = defineAsyncComponent(() => import("./pages/Releases.vue"));
const Settings = defineAsyncComponent(() => import("./pages/Settings.vue"));
const QuickReview = defineAsyncComponent(() => import("./pages/QuickReview.vue"));
const Triage = defineAsyncComponent(() => import("./pages/Triage.vue"));
const IngestHub = defineAsyncComponent(() => import("./pages/IngestHub.vue"));
const user = ref<User | null>(null),
  people = ref<User[]>([]),
  settings = ref<any>({ name: "FineSub 知识库" }),
  notices = ref<Notice[]>([]);
const home = desktop ? "local" : "entries";
const loginOpen = ref(false);
const asAdmin = ref(false);
const savedAdminUsername = ref("");
const connecting = ref(false);
const loading = ref(!desktop),
  loginBusy = ref(false),
  loginError = ref(""),
  username = ref(""),
  password = ref(""),
  passphrase = ref(""),
  teams = ref<TeamInfo[]>([]),
  multiTeam = ref(false),
  selectedTeam = ref("default"),
  accessConfigured = ref(false),
  initialized = ref(true);
const route = ref(location.hash.slice(2) || home),
  sidebar = ref(false),
  noticeOpen = ref(false),
  globalSearch = ref(""),
  submittedSearch = ref(""),
  searchInput = ref<HTMLInputElement>();
const toastMessage = ref(""),
  toastError = ref(false);
let toastTimer: ReturnType<typeof setTimeout>,
  poll: ReturnType<typeof setInterval>;
const routePath = computed(() => route.value.split("?")[0] || home);
const editingLocal = computed(() => desktop && routePath.value === "local/edit");
const editor = ref<{ canLeave: () => boolean }>();
const editorLabel = ref("");
const compactEditor = ref(false);
const routeQuery = computed(() => route.value.split("?").slice(1).join("?"));
const page = computed(() => !user.value ? home : routePath.value.split("/")[0] || home),
  selectedId = computed(() => routePath.value.split("/")[1] || "");
const ingestPages = new Set(["ingest", "contribute", "merge", "imports"]);
const teamNav = [
  { id: "entries", label: "团队知识库", icon: "book" },
  { id: "contribute", label: "整理与合并", icon: "merge" },
  { id: "releases", label: "共享与同步", icon: "download" },
] as const;
const nav = computed(() => [
  ...(desktop ? [
    { id: "local", label: "我的知识库", icon: "local" as const },
    { id: "local/edit", label: "编辑知识库", icon: "edit" as const },
  ] : []),
  ...(user.value ? teamNav : []),
]);
watch(user, value => emit("signedIn", !!value));
// Keep old bookmarks and saved update routes under the new sections.
const section = computed(() => {
  if (editingLocal.value) return "local/edit";
  if (ingestPages.has(page.value)) return "contribute";
  if (["quick", "dashboard", "review", "streamer", "mine"].includes(page.value)) return "entries";
  return page.value;
});
const title = computed(() => {
  const subpages: Record<string, string> = {
    quick: "改动审核", dashboard: "改动审核", review: "词条详情",
    settings: "管理设置", account: "账号设置",
  };
  return subpages[page.value] || nav.value.find((n) => n.id === section.value)?.label || "知识库中心";
});
const unread = computed(() => notices.value.filter((n) => !n.read).length);
function toast(message: string, error = false) {
  toastMessage.value = desktop && error ? redactDefaultServer(message) : message;
  toastError.value = error;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (toastMessage.value = ""), 5500);
}
function go(target: string, id?: string, query?: string) {
  location.hash = "/" + target + (id ? "/" + id : "") + (query ? "?" + query : "");
  sidebar.value = false;
}
function hashChanged() {
  if (editingLocal.value && editor.value && !editor.value.canLeave()) {
    history.replaceState(null, "", "#/" + route.value);
    return;
  }
  editorLabel.value = "";
  route.value = location.hash.slice(2) || home;
}
function closeSidebar(event: KeyboardEvent) {
  if (event.key === "Escape") sidebar.value = false;
  if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "k" && !event.altKey && !document.querySelector("dialog[open]")) {
    event.preventDefault();
    searchInput.value?.focus();
    searchInput.value?.select();
  }
}
function search() {
  submittedSearch.value = globalSearch.value.trim();
  go("entries", "", new URLSearchParams({ q: submittedSearch.value }).toString());
}
async function refresh() {
  if (!user.value) return;
  const id = user.value.id;
  const result = await Promise.all([
    api<User[]>("/users"),
    api("/settings"),
    api<Notice[]>("/notices"),
  ]);
  if (user.value?.id !== id) return;
  people.value = result[0];
  settings.value = result[1];
  notices.value = result[2];
}
provide("app", { user, people, settings, go, toast, refresh });
function closeLogin() {
  loginOpen.value = false;
  username.value = password.value = passphrase.value = "";
  loginError.value = "";
}

function clearAccount() {
  user.value = null;
  savedAdminUsername.value = "";
  setCsrf("");
  notices.value = [];
  noticeOpen.value = false;
  closeLogin();
  asAdmin.value = false;
  globalSearch.value = submittedSearch.value = "";
  settings.value = { name: "FineSub 知识库" };
  people.value = [];
  toastMessage.value = "";
  if (desktop) go(home);
}

async function forgetSession(adminOnly = false) {
  if (!desktop) return;
  try {
    await forgetReviewSession(adminOnly);
  } catch {
    toast("清除本机登录记录失败，请检查应用数据目录权限", true);
  }
}

function chooseRole(admin: boolean) {
  asAdmin.value = admin;
  loginError.value = "";
  username.value = admin && user.value ? savedAdminUsername.value : "";
  password.value = "";
}
function openLogin() {
  chooseRole(!!user.value);
  loginOpen.value = true;
  if (!user.value) void connect();
}
function setIdentity(result: { user: User; csrf: string }) {
  user.value = result.user;
  setCsrf(result.csrf);
}
async function saveSession(adminUsername = "") {
  if (!desktop) return;
  savedAdminUsername.value = adminUsername;
  try {
    await saveReviewSession(adminUsername);
  } catch {
    toast(adminUsername ? "已登录，但未能保存管理员账号" : "已登录，但未能保存成员登录状态", true);
  }
}
async function enterTeam() {
  setIdentity(await post("/auth/enter", {
    passphrase: passphrase.value,
    team: selectedTeam.value || "default",
  }));
  passphrase.value = "";
  await saveSession();
}
async function signIn() {
  if (loginBusy.value || connecting.value) return;
  loginBusy.value = true;
  loginError.value = "";
  const previousId = user.value?.id;
  try {
    if (!user.value) await enterTeam();
    if (asAdmin.value) {
      const result = await post("/auth/login", {
        username: username.value,
        password: password.value,
      });
      password.value = "";
      setIdentity(result);
      await saveSession(result.user.username);
    }
    closeLogin();
  } catch (e) {
    loginError.value = (e as Error).message;
    password.value = "";
    // Both an incorrect admin password and a revoked member can return 401.
    if (desktop && user.value && asAdmin.value && (e as { status?: number }).status === 401) {
      const member = user.value;
      const response = await request("/auth/me", { signal: AbortSignal.timeout(15000) }).catch(() => null);
      if (user.value === member && response?.status === 401) await revokeSession();
    }
  } finally {
    loginBusy.value = false;
  }
  // The passphrase may have succeeded even if the admin password was rejected.
  if (user.value && user.value.id !== previousId)
    await refresh().catch((e) => toast(e.message, true));
}
async function signOut() {
  if (loginBusy.value) return;
  loginBusy.value = true;
  const admin = user.value?.role === "admin";
  try {
    if (admin) {
      setIdentity(await post("/auth/logout"));
      await refresh().catch((e) => toast(e.message, true));
    } else {
      await post("/auth/leave");
      clearAccount();
      await forgetSession();
    }
    go(home);
  } catch (e) {
    if (!desktop) {
      toast((e as Error).message, true);
      return;
    }
    clearAccount();
    toast(admin ? "已在本机退出管理员，联网后可恢复成员身份" : "已在本机退出，服务器暂时无法确认退出状态", true);
    await forgetSession(admin);
  } finally {
    loginBusy.value = false;
  }
}
async function revokeSession() {
  clearAccount();
  await forgetSession();
  if (desktop) toast("登录已失效，请重新登录", true);
}
async function expired() {
  if (!user.value) return;
  const id = user.value.id;
  closeLogin();
  try {
    const result = await request("/auth/me");
    if (user.value?.id !== id) return;
    if (result.status === 401) {
      await revokeSession();
      return;
    }
    if (!result.ok) throw new Error();
    const body = await result.json();
    if (user.value?.id !== id) return;
    setIdentity(body);
    go(home);
    await refresh();
  } catch {
    if (user.value?.id === id) clearAccount();
  }
}
async function markRead() {
  try {
    await post("/notices/read");
    await refresh();
  } catch (e) {
    toast((e as Error).message, true);
  }
}
async function connect() {
  if (connecting.value) return;
  connecting.value = true;
  loginError.value = "";
  accessConfigured.value = false;
  try {
    let restore = !desktop;
    let adminUsername = "";
    if (desktop) {
      try {
        const saved = await restoreReviewSession();
        restore = !!saved;
        adminUsername = saved?.adminUsername || "";
      } catch {
        toast("无法读取本机登录记录，请重新登录", true);
      }
      if (!restore && !loginOpen.value) return;
    }
    const signal = AbortSignal.timeout(15000);
    const b = await api("/bootstrap", { signal });
    initialized.value = b.initialized;
    multiTeam.value = !!b.multi_team;
    teams.value = b.teams || [];
    accessConfigured.value = b.access_configured || teams.value.some((t) => t.access_configured);
    if (teams.value.length && !teams.value.some((t) => t.slug === selectedTeam.value)) {
      selectedTeam.value = teams.value[0].slug;
    }
    if (restore && (desktop || accessConfigured.value)) {
      const response = await request("/auth/me", { signal });
      if (response.ok) {
        setIdentity(await response.json());
        savedAdminUsername.value = adminUsername;
        closeLogin();
        await refresh().catch((e) => toast(e.message, true));
        return;
      }
      if (response.status === 401) await forgetSession();
      else throw new Error("无法校验登录状态，请稍后重试");
      if (desktop && !loginOpen.value) toast("登录已失效，请重新登录", true);
    }
  } catch (e) {
    accessConfigured.value = false;
    loginError.value = (e as Error).message;
    if (desktop && !loginOpen.value) toast(loginError.value, true);
  } finally {
    loading.value = false;
    connecting.value = false;
  }
}

onMounted(() => {
  window.addEventListener("hashchange", hashChanged);
  window.addEventListener("keydown", closeSidebar);
  window.addEventListener("session-expired", expired);
  void connect();
  poll = setInterval(() => {
    const id = user.value?.id;
    if (id)
      api<Notice[]>("/notices")
        .then((n) => { if (user.value?.id === id) notices.value = n; })
        .catch(() => {});
  }, 30000);
});
onUnmounted(() => {
  clearInterval(poll);
  clearTimeout(toastTimer);
  window.removeEventListener("hashchange", hashChanged);
  window.removeEventListener("keydown", closeSidebar);
  window.removeEventListener("session-expired", expired);
});
</script>
<template>
  <div v-if="loading" class="boot">
    <span class="spinner"></span>正在打开知识库
  </div>
  <main v-else-if="!desktop && !user" class="entry-screen login-screen">
    <div class="entry-layout">
      <WelcomePanel />
      <section class="entry-form login-form">
        <div class="entry-form-content">
          <span class="entry-symbol"><Icon name="key" :size="24" /></span>
          <h2>进入知识库</h2>
          <form v-if="accessConfigured" @input="loginError = ''" @submit.prevent="signIn">
            <TeamAccessFields
              v-model="passphrase"
              v-model:team="selectedTeam"
              :teams="teams"
              :multi-team="multiTeam"
              :busy="loginBusy"
            />
            <FormValidation :error="loginError" />
            <button class="button primary full" :disabled="loginBusy">
              <span v-if="loginBusy" class="spinner"></span>
              {{ loginBusy ? "正在进入…" : "进入知识库"
              }}<Icon v-if="!loginBusy" name="arrow" :size="18" />
            </button>
          </form>
          <div v-else class="callout">
            {{ loginError || "访问口令尚未设置，请联系管理员。" }}
          </div>
        </div>
      </section>
    </div>
  </main>
  <div v-else class="app-shell" :class="{ 'compact-editor': editingLocal && compactEditor }">
    <div v-if="sidebar" class="sidebar-overlay" @click="sidebar = false"></div>
    <aside id="app-navigation" class="sidebar" :class="{ expanded: sidebar }">
      <div class="sidebar-header">
        <button
          class="brand-home"
          :aria-label="desktop ? '返回我的知识库' : '返回团队知识库'"
          @click="go(home)"
        >
          <Brand :subtitle="desktop ? 'Knowledge Hub' : ''" />
        </button>
        <button class="icon-button mobile-only" aria-label="关闭导航" @click="sidebar = false">
          <Icon name="close" :size="18" />
        </button>
      </div>
      <nav aria-label="主导航">
        <button
          v-for="item in nav"
          :key="item.id"
          :title="item.id === 'entries' ? settings.name : undefined"
          :class="{ active: section === item.id }"
          :aria-current="section === item.id ? 'page' : undefined"
          @click="go(item.id)"
        >
          <Icon :name="item.icon" /><span>{{ item.label }}</span>
        </button>
      </nav>
      <div v-if="user" class="sidebar-bottom">
        <button
          v-if="user.role === 'admin'"
          class="sidebar-action"
          :class="{ active: page === 'settings' }"
          @click="go('settings')"
        >
          <Icon name="settings" /><span>管理设置</span>
        </button>
        <div class="user-card">
          <button class="user-identity" @click="go('account')">
            <span class="avatar">{{ user.name.slice(0, 1) }}</span
            ><span
              ><strong>{{ user.name }}</strong
              ><small>{{
                user.role === "admin" ? "管理员" : "普通成员"
              }}</small></span
            ></button
          ><button
            class="icon-button"
            :aria-label="
              user.role === 'admin' ? '退出管理员登录' : '退出知识库'
            "
            :title="user.role === 'admin' ? '退出管理员登录' : '退出知识库'"
            :disabled="loginBusy"
            @click="signOut"
          >
            <Icon name="logout" :size="17" />
          </button>
        </div>
      </div>
    </aside>
    <div class="main-shell">
      <header class="topbar">
        <div class="topbar-title">
          <button
            class="icon-button mobile-only"
            aria-label="打开导航"
            aria-controls="app-navigation"
            :aria-expanded="sidebar"
            @click="sidebar = true"
          >
            <Icon name="menu" />
          </button>
          <template v-if="editingLocal">
            <button
              class="icon-button editor-sidebar-toggle"
              :aria-label="compactEditor ? '展开主导航' : '收起主导航'"
              :title="compactEditor ? '展开主导航' : '收起主导航'"
              aria-controls="app-navigation"
              :aria-expanded="!compactEditor"
              @click="compactEditor = !compactEditor"
            ><Icon :name="compactEditor ? 'expand' : 'collapse'" :size="18" /></button>
            <button class="text-button" @click="go('local')"><Icon name="back" :size="16" />返回</button>
            <strong class="editor-label">{{ editorLabel || '编辑知识库' }}</strong>
          </template>
          <strong v-else>{{ title }}</strong>
        </div>
        <div v-if="user" class="topbar-actions">
          <button
            v-if="user.role !== 'admin'"
            class="button small"
            :disabled="loginBusy"
            @click="openLogin"
          >
            管理员登录
          </button>
          <form
            v-if="!editingLocal"
            class="global-search"
            @submit.prevent="search"
          >
            <Icon name="search" :size="17" /><input
              ref="searchInput"
              v-model="globalSearch"
              aria-label="搜索知识库"
              placeholder="搜索知识库"
              aria-keyshortcuts="Control+K Meta+K"
            /><kbd aria-hidden="true">Ctrl K</kbd>
          </form>
          <button
            class="icon-button notification-button"
            aria-label="查看通知"
            @click="noticeOpen = true"
          >
            <Icon name="bell" /><span
              v-if="unread"
              class="notification-dot"
            ></span></button
          ><span class="role-chip">{{
            user.role === "admin" ? "管理员" : "普通成员"
          }}</span>
        </div>
        <button v-else class="button small" :disabled="loginBusy" @click="openLogin">
          <Icon name="users" :size="16" />登录
        </button>
      </header>
      <main v-if="desktop && page === 'local'" class="page" :class="{ 'editor-page': editingLocal }">
        <LocalEditor v-if="editingLocal" ref="editor" @label="editorLabel = $event" />
        <LocalLibrary v-else />
      </main>
      <main
        v-else-if="user"
        :key="user.id"
        class="page"
        :class="{ 'review-layout': page === 'review' }"
      >
        <Triage v-if="(page === 'quick' || page === 'dashboard') && user.role === 'admin'" />
        <QuickReview v-else-if="page === 'quick' || page === 'dashboard'" />
        <IngestHub
          v-else-if="ingestPages.has(page)"
          :tab="page === 'merge' ? 'merge' : page === 'imports' ? 'imports' : 'contribute'"
          :batch-id="page === 'imports' ? selectedId : ''"
        />
        <Entries
          v-else-if="page === 'entries' || page === 'mine'"
          :key="route"
          :mine="page === 'mine'"
          :search="submittedSearch"
          :initial-status="page === 'entries' ? selectedId : ''"
          :initial-query="routeQuery"
        /><ReviewPage
          v-else-if="page === 'review'"
          :key="selectedId"
          :entry-id="selectedId"
          :queue-query="routeQuery"
        /><Streamer
          v-else-if="page === 'streamer'"
          :key="selectedId"
          :entry-id="selectedId"
        /><Releases v-else-if="page === 'releases'" /><Settings
          v-else-if="
            (page === 'settings' && user.role === 'admin') || page === 'account'
          "
          :key="page"
          :account-only="page === 'account'"
        />
        <div v-else class="empty-state">
          <Icon name="file" :size="36" />
          <h2>页面不存在</h2>
          <button class="button" @click="go(home)">返回知识库</button>
        </div>
      </main>
    </div>
    <Modal v-if="loginOpen" :title="user ? '管理员登录' : '登录'" :busy="loginBusy" @close="closeLogin">
      <p v-if="connecting" role="status">正在连接团队…</p>
      <div v-else-if="!user && !accessConfigured">
        <p class="callout" role="alert">{{ loginError || "访问口令尚未设置，请联系管理员。" }}</p>
        <div class="modal-actions">
          <button type="button" class="button" @click="closeLogin">取消</button>
          <button type="button" class="button primary" @click="connect">重新连接</button>
        </div>
      </div>
      <form v-else class="account-login" :autocomplete="desktop ? 'off' : undefined" @input="loginError = ''" @submit.prevent="signIn">
        <template v-if="!user">
          <div class="tabs login-roles" role="group" aria-label="登录身份">
            <button type="button" :class="{ active: !asAdmin }" :aria-pressed="!asAdmin" :disabled="loginBusy" @click="chooseRole(false)">普通成员</button>
            <button type="button" :class="{ active: asAdmin }" :aria-pressed="asAdmin" :disabled="loginBusy" @click="chooseRole(true)">管理员</button>
          </div>
          <TeamAccessFields
            v-model="passphrase"
            v-model:team="selectedTeam"
            @update:team="passphrase = username = password = ''"
            :teams="teams"
            :multi-team="multiTeam"
            :busy="loginBusy"
          />
        </template>
        <p v-if="asAdmin && !initialized" class="callout">管理员尚未初始化</p>
        <template v-else-if="asAdmin">
          <label>管理员账号
            <input v-model="username" :autocomplete="desktop ? 'off' : 'username'" :autofocus="!!user && !savedAdminUsername" required maxlength="80"
              placeholder="输入管理员账号" :disabled="loginBusy" />
          </label>
          <label>密码
            <input v-model="password" type="password" :autocomplete="desktop ? 'off' : 'current-password'"
              :autofocus="!!user && !!savedAdminUsername" required maxlength="256"
              placeholder="输入管理员密码" :disabled="loginBusy" />
          </label>
        </template>
        <FormValidation :key="String(asAdmin)" :error="loginError" />
        <div class="modal-actions">
          <button type="button" class="button" :disabled="loginBusy" @click="closeLogin">取消</button>
          <button class="button primary" :disabled="loginBusy || (asAdmin && !initialized)">
            {{ loginBusy ? "正在登录…" : "登录" }}
          </button>
        </div>
      </form>
    </Modal>
    <Modal v-if="user && noticeOpen" title="通知" @close="noticeOpen = false"
      ><div class="toolbar">
        <span class="muted">{{ unread }} 条未读</span
        ><button class="text-button" @click="markRead">全部标为已读</button>
      </div>
      <div v-if="!notices.length" class="empty-small">暂时没有通知。</div>
      <button
        v-for="notice in notices"
        :key="notice.id"
        class="notice-row"
        :class="{ unread: !notice.read }"
        @click="
          () => {
            if (notice.entry_id) {
              go('review', notice.entry_id);
              noticeOpen = false;
            }
          }
        "
      >
        <span>{{ notice.text }}</span
        ><small>{{ date(notice.created_at) }}</small>
      </button></Modal
    >
  </div>
  <div
    v-if="toastMessage"
    class="toast"
    :class="{ error: toastError }"
    role="status"
  >
    <Icon :name="toastError ? 'message' : 'check'" :size="18" />{{
      toastMessage
    }}
  </div>
</template>

