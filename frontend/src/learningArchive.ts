import { call } from "mygo-runtime";

export type LearningArchiveSummary = {
  id: string;
  source: string;
  createdAt: string;
  archived: number;
  duplicates: number;
};

export type LearningArchivePage = {
  total: number;
  items: { kind: string; reason: string; value: string }[];
};

export type LearningArchiveExport = "source" | "details";

export function listLearningArchives() {
  return call<LearningArchiveSummary[]>("shell.ListLearningArchives");
}

export function readLearningArchive(id: string, offset: number, limit: number) {
  return call<LearningArchivePage>("shell.ReadLearningArchive", id, offset, limit);
}

export function saveLearningArchive(id: string, kind: LearningArchiveExport) {
  return call<string>("shell.SaveLearningArchive", id, kind);
}
