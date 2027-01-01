import { call, on } from "mygo-runtime";
import type { Release } from "./api";
import { confirmedTeamServer } from "./server";

export type LLMProviderId = "codex" | "agy" | "openai_compat" | "gemini" | "anthropic";

export type LocalLLMConfigView = {
  provider: LLMProviderId;
  model: string;
  baseUrl: string;
  hasApiKey: boolean;
  apiKeyMask: string;
  apiKeyProvider?: LLMProviderId;
  apiKeyBaseUrl?: string;
  cliPath: string;
  codexHome: string;
  timeout: number;
};

export type LocalConfigView = {
  nonokaDir: string;
  defaultNonokaDir: string;
  effectiveNonokaDir: string;
  llm: LocalLLMConfigView;
};

export type LocalConfigInput = {
  provider: LLMProviderId;
  model: string;
  baseUrl: string;
  apiKey: string;
  clearApiKey: boolean;
  cliPath: string;
  codexHome: string;
  timeout: number;
};

export type LLMTestResult = {
  ok: boolean;
  detail: string;
  cliPath?: string;
};

export type LLMModelOption = {
  id: string;
  name?: string;
};

export type NonokaSlotItem = {
  name: string;
  kind: string;
  label: string;
  releaseName: string;
  profile: string;
  subjects: number;
  bundleSha256: string;
  updatedAt: string;
  active: boolean;
};

export type NonokaStatusView = {
  nonokaDir: string;
  slotsDir: string;
  dirExists: boolean;
  hasLiveDb: boolean;
  active: string;
  activeLabel: string;
  previous: string;
  hasUnsavedEdits: boolean;
  glossaryFiles: number;
  slots: NonokaSlotItem[];
};

export type NonokaApplyResult = {
  active: string;
  previous: string;
  savedPreviousEdits: boolean;
  backedUpPersonal: boolean;
  learning?: { events: number; evidence: number; skipped: number; archived?: number; duplicates?: number };
  bundleSha256?: string;
  subjects?: number;
  status: NonokaStatusView;
};

export type MergeRunnerState = {
  running: boolean;
  sessionId: string;
  teamId: string;
  userId: string;
  provider: string;
  model: string;
  currentPath: string;
  completed: number;
  repaired: number;
  failed: number;
  message: string;
  error?: string;
};

export const providerNames: Record<LLMProviderId, string> = {
  codex: "Codex（订阅）",
  agy: "Antigravity（订阅）",
  openai_compat: "OpenAI 兼容 API",
  gemini: "Gemini API",
  anthropic: "Anthropic API",
};

export function isCLIProvider(provider: string): boolean {
  return provider === "codex" || provider === "agy";
}

export function formatLLMSummary(llm?: LocalLLMConfigView | null): string {
  if (!llm) return "未配置本机模型";
  const label = providerNames[llm.provider] || llm.provider;
  const model = llm.model || (isCLIProvider(llm.provider) ? "默认模型" : llm.provider === "gemini" ? "gemini-2.5-flash" : "未填模型");
  return `${label} · ${model}`;
}

export function openDesktopTools(): void {
  window.dispatchEvent(new Event("open-desktop-tools"));
}

export function notifyDesktopLocalChanged(): void {
  window.dispatchEvent(new Event("desktop-local-changed"));
}

export function getLocalConfig(): Promise<LocalConfigView> {
  return call<LocalConfigView>("shell.GetLocalConfig");
}

export function saveLocalConfig(input: LocalConfigInput): Promise<LocalConfigView> {
  return call<LocalConfigView>("shell.SaveLocalConfig", input);
}

export function testLLMConfig(input: LocalConfigInput): Promise<LLMTestResult> {
  return call<LLMTestResult>("shell.TestLLMConfig", input);
}

export type LLMModelQuery = Pick<
  LocalConfigInput,
  "provider" | "baseUrl" | "apiKey" | "clearApiKey" | "cliPath" | "codexHome"
>;

export function listLLMModels(input: LLMModelQuery): Promise<LLMModelOption[]> {
  return call<LLMModelOption[]>("shell.ListLLMModels", input);
}

export function getNonokaStatus(): Promise<NonokaStatusView> {
  return call<NonokaStatusView>("shell.NonokaStatus");
}

export type LocalEntrySummary = { id: string; name: string; category: string; intro: string };
export type LocalEntry = LocalEntrySummary & { content: string; version: string };
export type LocalEntryList = {
  libraryKey: string;
  label: string;
  entries: LocalEntrySummary[];
  readOnlyReason?: string;
};
export type LocalEntrySave = {
  state: "saved" | "conflict" | "confirm";
  entry: LocalEntry;
  changes?: string[];
};

export function listLocalEntries(slotName: string) {
  return call<LocalEntryList>("shell.ListLocalEntries", slotName);
}

export function readLocalEntry(slotName: string, libraryKey: string, id: string) {
  return call<LocalEntry>("shell.ReadLocalEntry", slotName, libraryKey, id);
}

export function saveLocalEntry(input: Pick<LocalEntry, "id" | "version" | "content"> & {
  slotName: string;
  libraryKey: string;
  confirmed: boolean;
}) {
  return call<LocalEntrySave>("shell.SaveLocalEntry", input);
}

export function pickNonokaDir(): Promise<NonokaStatusView | null> {
  return call<NonokaStatusView | null>("shell.PickNonokaDir");
}

export type NonokaSourceOrigin = "current" | "file" | "folder";
export type LocalKnowledgePreview = {
  id: string;
  base: string;
  source: string;
  target: string;
  subjects: number;
  added: number;
  identical: number;
  merged: number;
  modelResolved: number;
  modelEligible: number;
  preservesHistory: boolean;
  history?: { revisions: number; events: number; evidence: number; acks: number };
  warnings?: string[];
  conflicts: string[];
  skippedPrivate: number;
};
type LocalDocument = { path: string; body: string; kind: string };
export type LocalChoices = Record<string, "base" | "incoming" | "suggested">;
export type LocalConflict = {
  base: LocalDocument;
  incoming: LocalDocument;
  suggested?: LocalDocument;
  reason?: string;
};

export function previewLocalKnowledge(base: NonokaSourceOrigin | "", incoming: NonokaSourceOrigin, includeLocal: boolean) {
  return call<LocalKnowledgePreview | null>("shell.PreviewLocalKnowledge", base, incoming, includeLocal);
}

export function discardLocalKnowledge(id: string) {
  return call<void>("shell.DiscardLocalKnowledge", id);
}

export function localKnowledgeConflict(id: string, path: string) {
  return call<LocalConflict>("shell.LocalKnowledgeConflict", id, path);
}

export function resolveLocalMerge(id: string) {
  return call<LocalKnowledgePreview>("shell.ResolveLocalMerge", id);
}

export function appendLocalMerge(id: string, choices: LocalChoices, incoming: "file" | "folder") {
  return call<LocalKnowledgePreview | null>("shell.AppendLocalMerge", id, choices, incoming);
}

export function saveLocalMerge(id: string, choices: LocalChoices) {
  return call<string>("shell.SaveLocalMerge", id, choices);
}

export function saveLocalMergeBackup(id: string, choices: LocalChoices) {
  return call<string>("shell.SaveLocalMergeBackup", id, choices);
}

export function applyLocalKnowledge(id: string, choices: LocalChoices) {
  return call<NonokaApplyResult>("shell.ApplyLocalKnowledge", id, choices);
}

export type NonokaSourceSummary = {
  id: string;
  method: "native-sqlite-backup" | "rendered-fallback";
  schema: number;
  exported: number;
  skippedSubjects: number;
  skippedNodes: number;
  skippedPrivateLines: number;
  bytes: number;
};

export function extractNonokaSource(origin: NonokaSourceOrigin, includeLocal: boolean) {
  return call<NonokaSourceSummary | null>("shell.ExtractNonokaSource", origin, includeLocal);
}

export function saveNonokaSource(id: string) {
  return call<string>("shell.SaveNonokaSource", id);
}

export function discardNonokaSource(id: string) {
  return call<void>("shell.DiscardNonokaSource", id);
}

export async function readNonokaSource(summary: NonokaSourceSummary): Promise<File> {
  // MyGo marshals Go []byte as Base64. Only request the sanitized ZIP on explicit selection.
  const encoded = await call<string>("shell.ReadNonokaSource", summary.id);
  const raw = atob(encoded);
  if (raw.length !== summary.bytes) throw new Error("提取包长度不一致，请重新提取");
  const bytes = new Uint8Array(raw.length);
  for (let i = 0; i < raw.length; i++) bytes[i] = raw.charCodeAt(i);
  return new File([bytes], "知识库提取.zip", { type: "application/zip" });
}

export function applyNonokaRelease(releaseId: string, expectedSha256: string, slotName = ""): Promise<NonokaApplyResult> {
  return call<NonokaApplyResult>("shell.ApplyNonokaRelease", confirmedTeamServer(), releaseId, expectedSha256, slotName);
}

function nonokaPackageInput(row: Release) {
  return {
    releaseId: row.id,
    releaseName: row.name,
    profile: row.profile || "",
    sha256: row.report.sha256,
    subjects: row.count,
    independent: row.report.distribution === "independent-package",
  };
}

export function previewTeamMerge(row: Release, includeLocal: boolean) {
  return call<LocalKnowledgePreview>("shell.PreviewTeamMerge", confirmedTeamServer(), nonokaPackageInput(row), includeLocal);
}

export function applyNonokaPackage(row: Release, team: { slug?: string; name?: string }): Promise<NonokaApplyResult> {
  return call<NonokaApplyResult>("shell.ApplyNonokaPackage", confirmedTeamServer(), {
    ...nonokaPackageInput(row),
    teamSlug: team.slug || "default",
    teamName: team.name || "团队知识库",
  });
}

export function switchNonokaSlot(slotName: string): Promise<NonokaApplyResult> {
  return call<NonokaApplyResult>("shell.SwitchNonokaSlot", slotName);
}

export type NonokaStorageItem = Pick<NonokaSlotItem, "name" | "kind" | "label" | "releaseName" | "updatedAt" | "active"> & {
  previous: boolean;
  modified: boolean;
  canDelete: boolean;
  canClean: boolean;
  reason: string;
  revision: string;
  bytes: number;
  baseBytes: number;
  liveBytes: number;
  files: number;
  incomplete: boolean;
};

export function getNonokaStorage() {
  return call<{ slotsDir: string; totalBytes: number; slots: NonokaStorageItem[] }>("shell.NonokaStorage");
}

export function renameNonokaCopy(slot: NonokaStorageItem, label: string) {
  return call<void>("shell.RenameNonokaCopy", slot.name, slot.label, label);
}

export function removeNonokaCopies(slots: NonokaStorageItem[], quick: boolean) {
  const items = slots.map(({ name, revision }) => ({ name, revision }));
  return call<{ removed: number; freedBytes: number; warning: string }>("shell.RemoveNonokaCopies", { items, quick });
}

export function getMergeRunnerState(teamId: string, userId: string): Promise<MergeRunnerState> {
  return call<MergeRunnerState>("shell.GetMergeRunnerState", confirmedTeamServer(), teamId, userId);
}

export function startMergeRunner(sessionId: string, teamId: string, userId: string): Promise<MergeRunnerState> {
  return call<MergeRunnerState>("shell.StartMergeRunner", confirmedTeamServer(), sessionId, teamId, userId);
}

export function stopMergeRunner(sessionId: string, teamId: string, userId: string): Promise<MergeRunnerState> {
  return call<MergeRunnerState>("shell.StopMergeRunner", confirmedTeamServer(), sessionId, teamId, userId);
}

export function subscribeMergeProgress(handler: (state: MergeRunnerState) => void): () => void {
  return on<MergeRunnerState>("desktop-merge-progress", handler);
}
