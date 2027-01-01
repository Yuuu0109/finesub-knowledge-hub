<script setup lang="ts">
import { computed, defineAsyncComponent, onMounted, onUnmounted, provide, ref, watch } from "vue";
import { api, post, setCsrf, cancelSessionRequests, date, type AccountInput, type Identity, type LoginInput, type User, type Notice, type TeamInfo } from "./api";
import type { AppContext } from "./context";
import { forgetReviewSession, request, restoreReviewSession, saveReviewSession } from "./transport";
import { confirmTeamServer, DEFAULT_SERVER, needsServerConfirmation, redactDefaultServer } from "./server";
import Icon from "./components/Icon.vue";
import Brand from "./components/Brand.vue";
import Modal from "./components/Modal.vue";
import MessageDialog from "./components/MessageDialog.vue";
import LoginDialog from "./components/LoginDialog.vue";
import TeamDialog from "./components/TeamDialog.vue";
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
const home = "local";
const loginOpen = ref(false);
const serverConfirmationOpen = ref(false);
const account = ref(false);
const accountAuth = ref(false);
const team = ref<TeamInfo | null>(null);
const teams = ref<TeamInfo[]>([]);
const teamOpen = ref(false);
const teamError = ref("");
const legacyLeaveOpen = ref(false);
const upgradeRequested = ref(false);
const cloudKey = ref(0);
// Older servers don't include the team in a passphrase session.
const hasTeam = computed(() => !!user.value && (!account.value || !!team.value));
const signOutLabel = computed(() => user.value?.role === "admin"
  ? "退出管理员登录" : account.value ? "退出账号" : "退出知识库");
const savedAdminUsername = ref("");
const connecting = ref(false);
const loginBusy = ref(false),
  loginError = ref(""),
  legacyTeams = ref<TeamInfo[]>([]),
  multiTeam = ref(false),
  accessConfigured = ref(false),
  initialized = ref(true);
const route = ref(location.hash.slice(2) || home),
  noticeOpen = ref(false),
  globalSearch = ref(""),
  searchInput = ref<HTMLInputElement>();
const entries = ref<{ searchInput?: HTMLInputElement }>();
const toastMessage = ref(""),
  toastError = ref(false);
let toastTimer: ReturnType<typeof setTimeout>,
  poll: ReturnType<typeof setInterval>;
const routePath = computed(() => route.value.split("?")[0] || home);
const editingLocal = computed(() => routePath.value === "local/edit");
const editor = ref<{ canLeave: () => boolean }>();
const routeQuery = computed(() => route.value.split("?").slice(1).join("?"));
const page = computed(() => {
  const target = routePath.value.split("/")[0];
  if (target === "account" && user.value) return target;
  return hasTeam.value && target ? target : home;
}),
  selectedId = computed(() => routePath.value.split("/")[1] || "");
const browsingTeam = computed(() => page.value === "entries" || page.value === "mine");
const ingestPages = new Set(["ingest", "contribute", "merge", "imports"]);
const teamNav = [
  { id: "entries", label: "团队知识库", icon: "book" },
  { id: "contribute", label: "整理与合并", icon: "merge" },
  { id: "releases", label: "共享与同步", icon: "download" },
] as const;
const nav = computed(() => [
  { id: "local", label: "我的知识库", icon: "local" as const },
  { id: "local/edit", label: "编辑知识库", icon: "edit" as const },
  ...(hasTeam.value ? teamNav : []),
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
  if (!message) return;
  toastMessage.value = error ? redactDefaultServer(message) : message;
  toastError.value = error;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (toastMessage.value = ""), 5500);
}
function go(target: string, id?: string, query?: string) {
  location.hash = "/" + target + (id ? "/" + id : "") + (query ? "?" + query : "");
}
function hashChanged() {
  if (editingLocal.value && editor.value && !editor.value.canLeave()) {
    upgradeRequested.value = false;
    history.replaceState(null, "", "#/" + route.value);
    return;
  }
  route.value = location.hash.slice(2) || home;
}
function focusSearch(event: KeyboardEvent) {
  if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "k" && !event.altKey && !document.querySelector("dialog[open]")) {
    event.preventDefault();
    const input = searchInput.value ?? entries.value?.searchInput;
    input?.focus();
    input?.select();
  }
}
function search() {
  go("entries", "", new URLSearchParams({ q: globalSearch.value.trim() }).toString());
}
async function refresh() {
  if (!hasTeam.value) return;
  const key = cloudKey.value;
  const result = await Promise.all([
    api<User[]>("/users"),
    api("/settings"),
    api<Notice[]>("/notices"),
  ]);
  if (cloudKey.value !== key) return;
  people.value = result[0];
  settings.value = result[1];
  notices.value = result[2];
}
provide("app", {
  user, people, settings, go, toast, refresh, account, accountAuth, team, teams,
  upgrade, leave, manageTeams, refreshTeams,
} satisfies AppContext);
function closeLogin() {
  loginOpen.value = false;
  loginError.value = "";
}

function resetCloud() {
  cancelSessionRequests();
  cloudKey.value++;
  legacyLeaveOpen.value = false;
  upgradeRequested.value = false;
  notices.value = [];
  noticeOpen.value = false;
  globalSearch.value = "";
  settings.value = { name: "FineSub 知识库" };
  people.value = [];
  toastMessage.value = "";
}

function replaceCloudRoute(target: string) {
  if (routePath.value === home || editingLocal.value) return;
  // Change route synchronously so a new team never loads the previous entry or search.
  history.replaceState(null, "", "#/" + target);
  route.value = target;
}

function clearAccount() {
  resetCloud();
  user.value = null;
  account.value = false;
  team.value = null;
  teams.value = [];
  savedAdminUsername.value = "";
  setCsrf("");
  teamOpen.value = false;
  closeLogin();
  replaceCloudRoute(home);
}

async function forgetSession(adminOnly = false) {
  try {
    await forgetReviewSession(adminOnly);
  } catch {
    toast("清除本机登录记录失败，请检查应用数据目录权限", true);
  }
}

function openLogin() {
  if (needsServerConfirmation()) {
    serverConfirmationOpen.value = true;
    return;
  }
  loginError.value = "";
  loginOpen.value = true;
  if (!user.value) void connect();
}
function acceptTeamServer() {
  serverConfirmationOpen.value = false;
  try {
    confirmTeamServer();
  } catch {
    toast("无法保存服务器地址，未连接团队服务器", true);
    return;
  }
  openLogin();
}
function setIdentity(result: Identity) {
  const teamChanged = !!user.value && team.value?.id !== result.team?.id;
  const lostAdmin = user.value?.role === "admin" && result.user.role !== "admin";
  const changed = teamChanged || user.value?.id !== result.user.id ||
    user.value?.role !== result.user.role || !!user.value?.is_super_admin !== !!result.user.is_super_admin ||
    account.value !== !!result.account;
  if (changed) resetCloud();
  account.value = !!result.account;
  teams.value = result.teams || [];
  team.value = result.team ? { ...teams.value.find(t => t.id === result.team?.id), ...result.team } : null;
  user.value = result.user;
  setCsrf(result.csrf);
  if (changed && team.value)
    settings.value = { name: team.value.name, team_id: team.value.id, profile: team.value.profile };
  if (routePath.value !== "account") {
    if (!hasTeam.value) replaceCloudRoute(home);
    else if (teamChanged || (page.value === "settings" && lostAdmin))
      replaceCloudRoute("entries");
  }
  return changed;
}
async function saveSession(adminUsername = "") {
  savedAdminUsername.value = adminUsername;
  try {
    await saveReviewSession(adminUsername);
  } catch {
    toast(adminUsername ? "已登录，但未能保存管理员账号" : "已登录，但未能保存成员登录状态", true);
  }
}
async function remember(result: Identity) {
  setIdentity(result);
  await saveSession(result.user.role === "admin" ? result.user.username : "");
}
async function signIn(input: LoginInput) {
  if (loginBusy.value || connecting.value) return;
  loginBusy.value = true;
  loginError.value = "";
  const previousKey = cloudKey.value;
  try {
    if (input.mode === "legacy") {
      await remember(await post("/auth/enter", { passphrase: input.passphrase, team: input.team }));
      if (input.admin) await remember(await post("/auth/login", input.admin));
    } else {
      const path = { account: "sign-in", register: "register", admin: "login" }[input.mode];
      await remember(await post("/auth/" + path, input.credentials));
    }
    closeLogin();
  } catch (e) {
    loginError.value = (e as Error).message;
    // Both an incorrect admin password and a revoked member can return 401.
    const status = (e as { status?: number }).status;
    if (user.value && (status === 401 || status === 403 || status === 409))
      await refreshTeams().catch(() => {});
  } finally {
    loginBusy.value = false;
  }
  // The passphrase may have succeeded even if the admin password was rejected.
  if (user.value && cloudKey.value !== previousKey)
    await refresh().catch((e) => toast(e.message, true));
}
async function leave() {
  clearAccount();
  await forgetSession();
}
function requestSignOut() {
  if (accountAuth.value && !account.value && user.value?.role === "member")
    legacyLeaveOpen.value = true;
  else void signOut();
}
function upgradeBeforeLeaving() {
  legacyLeaveOpen.value = false;
  upgradeRequested.value = true;
  go("account");
}
async function signOut() {
  if (loginBusy.value) return;
  legacyLeaveOpen.value = false;
  loginBusy.value = true;
  const admin = user.value?.role === "admin";
  try {
    if (admin) {
      setIdentity(await post("/auth/logout"));
      await refresh().catch((e) => toast(e.message, true));
    } else {
      await post("/auth/leave");
      await leave();
    }
    replaceCloudRoute(home);
  } catch (e) {
    clearAccount();
    toast(admin ? "已在本机退出管理员，联网后可恢复成员身份" : "已在本机退出，服务器暂时无法确认退出状态", true);
    await forgetSession(admin);
  } finally {
    loginBusy.value = false;
  }
}
async function revokeSession() {
  await leave();
  toast("登录已失效，请重新登录", true);
}

async function upgrade(input: AccountInput) {
  if (loginBusy.value) throw new Error("正在处理登录，请稍后重试");
  loginBusy.value = true;
  try {
    await remember(await post("/auth/upgrade", input));
    await refresh().catch((e) => toast(e.message, true));
  } finally {
    loginBusy.value = false;
  }
}
function manageTeams() {
  if (!account.value || loginBusy.value) return;
  teamError.value = "";
  teamOpen.value = true;
}
async function changeTeam(action: "join" | "switch" | "refresh", value = "") {
  if (loginBusy.value || !account.value) return;
  loginBusy.value = true;
  teamError.value = "";
  try {
    if (action === "refresh") return await refreshTeams();
    const body = action === "join" ? { code: value } : { team_id: value };
    await remember(await post("/auth/" + action, body));
    teamOpen.value = false;
    await refresh().catch((e) => toast(e.message, true));
  } catch (e) {
    teamError.value = (e as Error).message;
  } finally {
    loginBusy.value = false;
  }
}

async function refreshTeams() {
  if (!user.value) return;
  const key = cloudKey.value;
  const busy = loginBusy.value;
  const stale = () => cloudKey.value !== key || (!busy && loginBusy.value);
  const result = await request("/auth/me", { signal: AbortSignal.timeout(15000) });
  if (stale()) return;
  if (result.status === 401) return revokeSession();
  if (!result.ok) throw new Error("无法校验登录状态，请稍后重试");
  const body: Identity = await result.json();
  if (stale()) return;
  if (setIdentity(body)) {
    closeLogin();
    await refresh().catch((e) => toast(e.message, true));
  }
}
let checking = false;
async function checkSession(event: Event) {
  if (checking || !user.value) return;
  const key = cloudKey.value;
  checking = true;
  try {
    // A poll using the previous cookie can fail during a switch. Let the
    // switch finish saving its new cookie before deciding to revalidate.
    if (loginBusy.value)
      await new Promise<void>(resolve => watch(loginBusy, () => resolve(), { once: true }));
    if (key === cloudKey.value) await refreshTeams();
  } catch {
    if (cloudKey.value === key && event.type === "session-expired") clearAccount();
  } finally {
    checking = false;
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
  if (connecting.value || needsServerConfirmation()) return;
  connecting.value = true;
  loginError.value = "";
  accessConfigured.value = false;
  accountAuth.value = false;
  try {
    const saved = await restoreReviewSession().catch(() => {
      toast("无法读取本机登录记录，请重新登录", true);
      return null;
    });
    if (!saved && !loginOpen.value) return;
    const signal = AbortSignal.timeout(15000);
    const b = await api("/bootstrap", { signal });
    initialized.value = b.initialized ?? true;
    accountAuth.value = !!b.account_auth;
    multiTeam.value = !!b.multi_team;
    legacyTeams.value = b.teams || [];
    accessConfigured.value = !!b.access_configured || legacyTeams.value.some((t) => t.access_configured);
    if (saved) {
      const response = await request("/auth/me", { signal });
      if (response.ok) {
        setIdentity(await response.json());
        savedAdminUsername.value = saved.adminUsername || "";
        closeLogin();
        await refresh().catch((e) => toast(e.message, true));
        return;
      }
      if (response.status === 401) await forgetSession();
      else throw new Error("无法校验登录状态，请稍后重试");
      if (!loginOpen.value) toast("登录已失效，请重新登录", true);
    }
  } catch (e) {
    accessConfigured.value = false;
    accountAuth.value = false;
    loginError.value = (e as Error).message;
    if (!loginOpen.value) toast(loginError.value, true);
  } finally {
    connecting.value = false;
  }
}

onMounted(() => {
  window.addEventListener("hashchange", hashChanged);
  window.addEventListener("keydown", focusSearch);
  window.addEventListener("session-expired", checkSession);
  window.addEventListener("session-check", checkSession);
  void connect();
  poll = setInterval(() => {
    const key = cloudKey.value;
    if (hasTeam.value)
      api<Notice[]>("/notices")
        .then((n) => { if (cloudKey.value === key) notices.value = n; })
        .catch(() => {});
  }, 30000);
});
onUnmounted(() => {
  clearInterval(poll);
  clearTimeout(toastTimer);
  window.removeEventListener("hashchange", hashChanged);
  window.removeEventListener("keydown", focusSearch);
  window.removeEventListener("session-expired", checkSession);
  window.removeEventListener("session-check", checkSession);
});
</script>
<template>
  <div class="app-shell">
    <aside id="app-navigation" class="sidebar">
      <div class="sidebar-header">
        <button class="brand-home" aria-label="返回我的知识库" @click="go(home)">
          <Brand />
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
          v-if="account"
          class="sidebar-action team-switch"
          :title="team ? '切换团队 · ' + team.name : '加入团队'"
          :aria-label="team ? '切换团队' : '加入团队'"
          :disabled="loginBusy"
          @click="manageTeams"
        >
          <Icon name="users" /><span>{{ team?.name || '加入团队' }}</span>
          <Icon v-if="team" name="swap" :size="16" />
        </button>
        <button
          v-if="hasTeam && user.role === 'admin'"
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
                !hasTeam ? "个人账号" : user.role === "admin" ? "管理员" : "普通成员"
              }}</small></span
            ></button
          ><button
            class="icon-button"
            :aria-label="signOutLabel"
            :title="signOutLabel"
            :disabled="loginBusy"
            @click="requestSignOut"
          >
            <Icon name="logout" :size="17" />
          </button>
        </div>
      </div>
    </aside>
    <div class="main-shell">
      <header class="topbar">
        <div class="topbar-title">
          <strong>{{ title }}</strong>
          <div v-if="editingLocal" id="editor-library-picker"></div>
          <div v-else-if="browsingTeam" class="heading-actions">
            <button class="button small" @click="go('quick')"
              :title="user?.role === 'admin' ? '处理待确认的改动' : '查看改动并反馈'">
              <Icon name="check" :size="16" />改动审核
            </button>
            <button class="button primary small" @click="go('contribute')">
              <Icon name="upload" :size="16" />提交改动
            </button>
          </div>
        </div>
        <div v-if="user && hasTeam" class="topbar-actions">
          <button
            v-if="user.role !== 'admin' && (!account || team?.can_manage)"
            class="button small"
            :disabled="loginBusy"
            @click="openLogin"
          >
            管理员登录
          </button>
          <form
            v-if="!editingLocal && !browsingTeam"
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
        <button v-else-if="!user" class="button small" :disabled="loginBusy" @click="openLogin">
          <Icon name="users" :size="16" />登录
        </button>
      </header>
      <main v-if="page === 'local'" class="page" :class="{ 'editor-page': editingLocal }">
        <LocalEditor v-if="editingLocal" ref="editor" />
        <LocalLibrary v-else />
      </main>
      <main
        v-else-if="user"
        :key="cloudKey"
        class="page"
        :class="{ 'review-layout': page === 'review', 'editor-page': browsingTeam }"
      >
        <Triage v-if="(page === 'quick' || page === 'dashboard') && user.role === 'admin'" />
        <QuickReview v-else-if="page === 'quick' || page === 'dashboard'" />
        <IngestHub
          v-else-if="ingestPages.has(page)"
          :tab="page === 'merge' ? 'merge' : page === 'imports' ? 'imports' : 'contribute'"
          :batch-id="page === 'imports' ? selectedId : ''"
        />
        <Entries
          v-else-if="browsingTeam"
          ref="entries"
          :key="route"
          :mine="page === 'mine'"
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
          :upgrade-requested="page === 'account' && upgradeRequested"
          @upgrade-opened="upgradeRequested = false"
        />
        <div v-else class="empty-state">
          <Icon name="file" :size="36" />
          <h2>页面不存在</h2>
          <button class="button" @click="go(home)">返回知识库</button>
        </div>
      </main>
    </div>
    <MessageDialog
      v-if="serverConfirmationOpen"
      icon="shield"
      title="切换团队服务器？"
      :message="`此版本的服务器与原设置不同。切换后，登录信息和你提交的知识库内容将发送到 ${DEFAULT_SERVER}。`"
      confirm-label="确认切换"
      @close="serverConfirmationOpen = false"
      @confirm="acceptTeamServer"
    />
    <LoginDialog v-if="loginOpen" :user="user" :account="account" :account-auth="accountAuth"
      :teams="legacyTeams" :multi-team="multiTeam" :access-configured="accessConfigured"
      :initialized="initialized" :saved-admin="savedAdminUsername" :busy="loginBusy"
      :connecting="connecting" :error="loginError"
      @submit="signIn" @retry="connect" @close="closeLogin" @clear="loginError = ''" />
    <TeamDialog v-if="teamOpen && account" :team="team" :teams="teams" :busy="loginBusy" :error="teamError"
      @join="changeTeam('join', $event)" @switch="changeTeam('switch', $event)"
      @refresh="changeTeam('refresh')" @close="teamOpen = false" @clear="teamError = ''" />
    <Modal v-if="legacyLeaveOpen" class="message-dialog" title="退出知识库？"
      aria-describedby="legacy-leave-warning" @close="legacyLeaveOpen = false">
      <template #icon><Icon name="shield" /></template>
      <p id="legacy-leave-warning">退出后，再用同一口令登录也无法找回当前身份的投稿和回执。先升级为个人账号可以保留这些记录。</p>
      <div class="modal-actions">
        <button type="button" class="button" autofocus @click="legacyLeaveOpen = false">取消</button>
        <button type="button" class="button" @click="signOut">仍然退出</button>
        <button type="button" class="button primary" @click="upgradeBeforeLeaving">先升级</button>
      </div>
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

<style scoped>
.team-switch span {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.team-switch:has(+ .sidebar-action) { margin-bottom: 5px; }
</style>

