import { call } from "mygo-runtime";
import { api } from "./api";
import { confirmedTeamServer } from "./server";

export const maxPushEntries = 2000;

export type PushList = {
  id: string;
  entries: { key: string; title: string; category: string }[];
  skippedSubjects: number;
  skippedNodes: number;
  skippedLegacy: number;
};
export type PushSelection = { id: string; keys: string[] };

export function listStructuredPush() {
  return call<PushList>("shell.ListStructuredPush");
}

export function discardStructuredPush(id: string) {
  return call<void>("shell.DiscardStructuredPush", id);
}

export async function readStructuredPush(selection: PushSelection, team: string, user: string) {
  const { id, keys } = selection;
  if (!id || !keys.length || keys.length > maxPushEntries || !team || !user)
    throw new Error("请重新选择要分享的本机词条");
  // Only the official wire bundles go into the upload. Selection keys, local
  // node mappings and the library path stay on the desktop.
  const json = await call<string>("shell.ReadStructuredPush", id, keys, confirmedTeamServer(), team, user);
  const file = new File([json], "分享词条.finesub.json", { type: "application/json" });
  if (!file.size || file.size > 30 * 1024 * 1024)
    throw new Error("没有可分享内容或超过 30 MB，请重新选择词条");
  return file;
}

export type PushReceipt = {
  id: string;
  path: string;
  created_at: string;
  status: "pending" | "approved" | "needs_changes" | "rejected" | "published" | "superseded";
  release_id: string | null;
};

export function listPushReceipts(page: number) {
  return api<{ items: PushReceipt[]; page: number; has_more: boolean }>(
    "/contributions/receipts?page=" + page,
  );
}

export function bindStructuredReceipt(id: string) {
  return call<{ nodes: number; items: number; unchanged: boolean; changed: number }>(
    "shell.BindStructuredReceipt", confirmedTeamServer(), id,
  );
}
