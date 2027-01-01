import { request } from "./transport";
import { redactDefaultServer } from "./server";
export type User = {
  id: string;
  username: string;
  name: string;
  role: "admin" | "member";
  is_super_admin?: boolean;
  active: boolean;
};
export type TeamInfo = {
  id: string;
  slug: string;
  name: string;
  profile?: string;
  latest_release?: string | null;
  active?: boolean;
  can_manage?: boolean;
  admin_ids?: string[];
  current?: boolean;
};
export type Identity = {
  user: User;
  csrf: string;
  account: true;
  team: TeamInfo | null;
  teams: TeamInfo[];
};
export type AccountInput = { username: string; password: string; name: string };
type Credentials = Pick<AccountInput, "username" | "password">;
export type LoginInput =
  | { mode: "account" | "admin"; credentials: Credentials }
  | { mode: "register"; credentials: Credentials & { invite: string } };
export type MergeSession = {
  id: string;
  team_id: string;
  name: string;
  base_release_id: string | null;
  profile: string;
  status: string;
  stats: {
    total_units: number;
    buckets: Record<string, number>;
    ai_status: Record<string, number>;
    unit_status: Record<string, number>;
  };
  sources: {
    id: string;
    code: string;
    label: string;
    contributor_name: string;
    source_kind: string;
    trust_tier: string;
    created_at: string;
  }[];
  created_at: string;
  updated_at: string;
};
export type MergeUnit = {
  id: string;
  session_id: string;
  cluster_key: string;
  category: string;
  target_path: string;
  bucket: string;
  unit_stamp: string;
  conflicts: { section: string; kind: string; key: string; options?: { body: string; evidence_ids: string[] }[]; errors?: string[] }[];
  candidates: {
    reasons: string[];
    titles: string[];
    sources: { source_id: string; code: string; label: string; raw_path: string; title: string }[];
  }[];
  evidence_pool?: Record<string, { source_code: string; label: string; raw_path: string; line: number; section: string; text: string }>;
  deterministic_draft?: string;
  final_content?: string;
  ai_status: string;
  ai_proposal?: any;
  ai_provider_meta?: { engine?: string; model?: string; latency_ms?: number };
  absorb_paths?: string[];
  status: string;
  committed_revision_id?: string | null;
};
export type PushSummary = {
  nodes: number;
  items: number;
  claims: number;
  misheard_count: number;
  links_count: number;
  labels: Record<number, string>;
  misheard: { node: number; value: string }[];
  links: { source: number; rel: "see_also" | "supersedes" | "part_of"; target: number }[];
};
export type Entry = {
  id: string;
  entry_id: string;
  title: string;
  category: string;
  kind: string;
  aliases: string;
  summary: string;
  source: string;
  number: number;
  status: string;
  created_at: string;
  path: string;
  operation: string;
  review_count: number;
  my_review?: boolean;
  assignee_id: string | null;
  published: boolean;
  content?: string;
  current_revision?: string;
  batch_id?: string;
  group_id?: string;
  push_summary?: PushSummary;
};
export type RecordItem = {
  id: string;
  revision_id: string;
  author: string;
  author_id: string;
  parent_id: string | null;
  verdict: string;
  body: string;
  quote: string;
  suggestion: string;
  evidence: string;
  resolution: string;
  resolution_note: string;
  created_at: string;
  stale: boolean;
};
export type Detail = {
  quick_votes?: { part: string; choice: "ok" | "issue" | "unsure"; reason: string }[];
  entry: Entry & { content: string; current_revision: string };
  versions: Entry[];
  diff: string[];
  warnings: string[];
  errors: string[];
  reviews: RecordItem[];
  decisions: {
    revision_id: string;
    status: string;
    reason: string;
    author: string;
    created_at: string;
  }[];
  comparison: { kind: "previous" | "published"; number: number | null; id: string | null };
  related: Entry[];
};
export type ReleaseCandidate = Entry & { blockers: string[]; related: Entry[]; structured_push?: boolean };
export type Batch = {
  id: string;
  name: string;
  status: string;
  source: string;
  created_at: string;
  warnings?: string[];
  items?: ImportItem[];
  job?: { id: string; status: string; error: string };
  assets?: { id: string; filename: string; digest: string }[];
};
export type ImportItem = {
  id: string;
  path: string;
  classification: string;
  warnings: string[];
  error: string;
  grouped: boolean;
  operation: string;
};
export type Release = {
  id: string;
  name: string;
  notes: string;
  status: string;
  created_at: string;
  count: number;
  profile?: string;
  parent_id?: string | null;
  report: {
    sha256?: string;
    nonoka_ready?: boolean;
    nonoka_bundle_sha256?: string;
    nonoka_bundle_size?: number;
    native?: { engine: string; schema: number; subjects: number; style_migrations: string[] };
    verification?: string;
    distribution?: string;
    delta?: { path: string; operation: string; revision_id: string }[];
    warnings?: string[];
    errors?: string[];
    files?: number;
    native_import_requires_compat_tool?: boolean;
  };
  rollback_of: string | null;
  current: boolean;
  job_id: string | null;
};
export type Notice = {
  id: string;
  entry_id: string | null;
  text: string;
  read: boolean;
  created_at: string;
};
export let csrf = "";
let sessionRequests = new AbortController();
export function cancelSessionRequests() {
  sessionRequests.abort(new DOMException("", "AbortError"));
  sessionRequests = new AbortController();
}
export const setCsrf = (token: string) => {
  csrf = token;
};
export async function apiResponse(
  path: string,
  options: RequestInit = {},
): Promise<Response> {
  const headers: Record<string, string> = {
    ...((options.headers as Record<string, string>) ?? {}),
  };
  if (options.body && !(options.body instanceof FormData))
    headers["Content-Type"] = "application/json";
  if (csrf) headers["X-CSRF-Token"] = csrf;
  const session = sessionRequests.signal;
  const signal = AbortSignal.any([session, options.signal ?? AbortSignal.timeout(120_000)]);
  const result = await request(path, { ...options, headers, signal }).finally(() => session.throwIfAborted());
  if (!result.ok) {
    const body = await result.json().catch(() => ({}));
    session.throwIfAborted();
    const detail =
      typeof body.detail === "string"
        ? body.detail
        : Array.isArray(body.detail)
          ? body.detail
              .map((x: any) => `${x.loc?.slice(1).join(".")}: ${x.msg}`)
              .join("；")
          : "请求失败，请稍后重试";
    if (!["/auth/login", "/auth/register", "/auth/sign-in"].includes(path)) {
      if (result.status === 401 || (result.status === 403 && detail.startsWith("会话校验失败")))
        window.dispatchEvent(new Event("session-expired"));
      else if (result.status === 403 || result.status === 409)
        window.dispatchEvent(new Event("session-check"));
    }
    // Keep the same wording when a previously deployed server reports an invite error.
    const message = path === "/auth/register" || path === "/auth/join"
      ? detail.replace(/^邀请码/, "团队口令")
      : detail;
    const error = new Error(redactDefaultServer(message)) as Error & { status?: number };
    error.status = result.status;
    throw error;
  }
  return result;
}
export async function api<T = any>(path: string, options: RequestInit = {}): Promise<T> {
  // MyGo can complete a request after an abort, including while decoding its body.
  const session = sessionRequests.signal;
  const response = await apiResponse(path, options);
  return response.json().finally(() => session.throwIfAborted());
}
export const post = <T = any>(path: string, data: unknown = {}) =>
  api<T>(path, { method: "POST", body: JSON.stringify(data) });
export function roleLabel(user: User) {
  if (user.role !== "admin") return "普通成员";
  return user.is_super_admin ? "超级管理员" : "团队管理员";
}
export const labels: Record<string, string> = {
  pending: "待确认",
  approved: "已通过",
  rejected: "已驳回",
  needs_changes: "待补充",
  queued: "排队中",
  processing: "处理中",
  preview: "待确认",
  confirmed: "已导入",
  failed: "失败",
  ready: "已发布",
  approve: "建议通过",
  changes: "建议修改",
  reject: "建议驳回",
  evidence: "证据不足",
  reply: "回复",
  open: "未处理",
  accepted: "已采纳",
  partial: "部分采纳",
  declined: "未采纳",
  more_evidence: "待补证",
  new: "新增",
  changed: "修改",
  duplicate: "重复",
  invalid: "无法导入",
  renamed: "重命名",
  deleted: "删除",
  common: "通用知识",
  streamer: "主播档案",
  style: "翻译风格",
  translation: "翻译纠错",
  pure_new: "新增",
  additive_clean: "补充",
  field_conflict: "内容冲突",
  entity_ambiguity: "疑似重名",
  unstructured_note: "待整理笔记",
  not_needed: "无需模型",
  leased: "本机处理中",
  completed: "模型已完成",
  committed: "已入审",
  skipped: "已跳过",
  collecting: "收集中",
  analyzing: "待模型汇总",
  partially_committed: "部分已入审",
};
export function date(value?: string) {
  return value
    ? new Date(value).toLocaleString("zh-CN", {
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      })
    : "—";
}
