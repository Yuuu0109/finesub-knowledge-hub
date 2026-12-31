import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from "vue";
import {
  getNonokaStatus, listLocalEntries, notifyDesktopLocalChanged, readLocalEntry, saveLocalEntry,
  switchNonokaSlot, type LocalEntry, type LocalEntryList, type NonokaStatusView,
} from "./desktopLocal";
import { readDraft, removeDraft, writeDraft } from "./workflow";

type Draft = { version: string; content: string };
type Prompt = "discard" | "confirm" | "conflict" | "help" | "";
type Tab = "edit" | "preview" | "diff";

const libraryScope = (key: string) => `finesub-local:${key}`;
const draftKey = (scope: string, id: string) => `${scope}:draft:${id}`;
function sameDraft(a: Draft | null, b: Draft | null) {
  return a?.version === b?.version && a?.content === b?.content;
}

// Local drafts belong to the actual library, independently of the current
// team login or the library's display name. Never send them to the server.
export function useLocalEditor() {
  const status = shallowRef<NonokaStatusView>();
  const library = shallowRef<LocalEntryList>();
  const entry = shallowRef<LocalEntry>();
  const scope = computed(() => libraryScope(library.value?.libraryKey ?? ""));
  const draft = ref("");
  const baseVersion = ref("");
  const dirty = computed(() => !!entry.value && draft.value !== entry.value.content);
  const stale = computed(() => dirty.value && baseVersion.value !== entry.value?.version);
  const tab = ref<Tab>("edit");
  const prompt = ref<Prompt>("");
  const changes = ref<string[]>([]);
  const busy = ref<"loading" | "saving" | "switching" | "">("");
  const error = ref("");
  const restored = ref(false);
  const draftError = ref("");
  const pendingIds = ref(new Set<string>());
  let timer: ReturnType<typeof setTimeout> | undefined;
  let disposed = false;
  let persisted: Draft | null = null;

  function flush() {
    clearTimeout(timer);
    timer = undefined;
    const active = entry.value;
    if (!active) return true;
    const next = dirty.value ? { version: baseVersion.value, content: draft.value } : null;
    draftError.value = "";
    if (sameDraft(next, persisted)) return true;
    const key = draftKey(scope.value, active.id);
    // A second window may have saved its own draft since we opened this
    // entry. Never remove or overwrite text we haven't actually seen.
    const existing = readDraft<Draft>(key);
    if (!sameDraft(existing, persisted) && !sameDraft(existing, next)) {
      if (!next) return true;
      draftError.value = "另一窗口已更改草稿，请先保存当前词条或复制正文。";
      return false;
    }
    if (next) {
      if (!writeDraft(key, next)) {
        draftError.value = "草稿未能保存，请先保存词条或复制正文。";
        return false;
      }
      pendingIds.value.add(active.id);
    } else {
      removeDraft(key);
      pendingIds.value.delete(active.id);
    }
    persisted = next;
    return true;
  }

  function edit(content: string) {
    if (busy.value || library.value?.readOnlyReason) return;
    draft.value = content;
    restored.value = false;
    error.value = "";
    clearTimeout(timer);
    timer = setTimeout(flush, 300);
  }

  function canLeave() {
    if (busy.value === "saving" || busy.value === "switching") return false;
    return flush();
  }

  // Replace the selection only after the read succeeds, so a failed reload
  // never consumes an unsaved draft or puts it under another entry's key.
  function select(next: LocalEntry, discard = false) {
    if (!discard) persisted = readDraft<Draft>(draftKey(scope.value, next.id));
    const cached = discard ? null : persisted;
    entry.value = next;
    restored.value = !!cached && typeof cached.content === "string"
      && !!cached.version && cached.content !== next.content;
    draft.value = restored.value ? cached!.content : next.content;
    baseVersion.value = restored.value ? cached!.version : next.version;
    draftError.value = "";
    if (!restored.value) flush();
    writeDraft(scope.value, { id: next.id });
    tab.value = "edit";
    prompt.value = stale.value ? "conflict" : "";
    updateSummary(next);
  }

  function updateSummary(next: LocalEntry) {
    const list = library.value;
    if (!list) return;
    const { id, category, name, intro } = next;
    library.value = { ...list, entries: list.entries.map(row =>
      row.id === id ? { id, category, name, intro } : row) };
  }

  function clearLibrary() {
    entry.value = undefined;
    library.value = undefined;
    persisted = null;
    draft.value = "";
    restored.value = false;
    pendingIds.value.clear();
    prompt.value = "";
    tab.value = "edit";
  }

  async function readLibrary(current: NonokaStatusView) {
    if (disposed) return;
    // The working library may have changed even if opening its entries fails.
    // Never leave a previous library's document under the new selection.
    if (status.value?.active !== current.active || status.value?.nonokaDir !== current.nonokaDir ||
        !current.hasLiveDb) clearLibrary();
    status.value = current;
    const list = await listLocalEntries();
    if (disposed) return;
    const key = libraryScope(list.libraryKey);
    const last = readDraft<{ id: string }>(key);
    const target = list.entries.find(row => row.id === last?.id)?.id || list.entries[0]?.id;
    if (library.value?.libraryKey !== list.libraryKey || !target) clearLibrary();
    library.value = list;
    const prefix = draftKey(key, "");
    try {
      pendingIds.value = new Set(Object.keys(localStorage)
        .filter(k => k.startsWith(prefix)).map(k => k.slice(prefix.length)));
    } catch { pendingIds.value.clear(); }
    if (target) {
      const next = await readLocalEntry(list.libraryKey, target);
      if (!disposed) select(next);
    }
  }

  async function switchLibrary(name: string) {
    const previous = status.value;
    if (busy.value || !previous || !name || name === previous.active || !flush()) return;
    if (previous.hasLiveDb && (previous.active
      ? !previous.slots.some(slot => slot.name === previous.active)
      : previous.slots.some(slot => slot.name === "personal"))) {
      error.value = "无法确认当前知识库的保存位置，请先在「我的知识库」检查后再切换。";
      return;
    }
    busy.value = "switching";
    error.value = "";
    try {
      let current: NonokaStatusView;
      try {
        current = (await switchNonokaSlot(name)).status;
      } catch (e) {
        // The switch may have committed before the desktop failed to return
        // its status. Reconcile before allowing any further edits.
        const actual = await getNonokaStatus().catch(() => undefined);
        if (!actual || actual.active === previous.active) throw e;
        current = actual;
      }
      notifyDesktopLocalChanged();
      await readLibrary(current);
    } catch (e) {
      error.value = e instanceof Error ? e.message : String(e);
    } finally {
      busy.value = "";
    }
  }

  async function load(id?: string, discard = false) {
    if (busy.value || (!discard && !flush())) return;
    busy.value = "loading";
    error.value = "";
    prompt.value = "";
    try {
      if (id && library.value) {
        const next = await readLocalEntry(library.value.libraryKey, id);
        if (!disposed) select(next, discard);
      } else {
        await readLibrary(await getNonokaStatus());
      }
    } catch (e) {
      error.value = e instanceof Error ? e.message : String(e);
    } finally {
      busy.value = "";
    }
  }

  function reload() {
    if (dirty.value) prompt.value = "discard";
    else void load(entry.value?.id);
  }

  function acceptBase() {
    // The user has compared the draft to the external edit. A further change
    // after this point still has to pass the engine's version check.
    baseVersion.value = entry.value!.version;
    tab.value = "edit";
    flush();
  }

  async function save(confirmed = false) {
    const current = entry.value;
    const list = library.value;
    if (!current || !list || busy.value || !dirty.value || list.readOnlyReason) return;
    if (stale.value) {
      prompt.value = "conflict";
      return;
    }
    flush();
    prompt.value = "";
    error.value = "";
    busy.value = "saving";
    try {
      const result = await saveLocalEntry({
        id: current.id, version: baseVersion.value, libraryKey: list.libraryKey,
        content: draft.value, confirmed,
      });
      if (result.state === "confirm") {
        changes.value = result.changes ?? [];
        prompt.value = "confirm";
      } else if (result.state === "conflict") {
        entry.value = result.entry;
        updateSummary(result.entry);
        if (dirty.value) prompt.value = "conflict";
        else select(result.entry, true);
      } else if (result.state === "saved") {
        select(result.entry, true);
        notifyDesktopLocalChanged();
      }
    } catch (e) {
      error.value = e instanceof Error ? e.message : String(e);
    } finally {
      busy.value = "";
    }
  }

  function leaving(event: Event) {
    if (!canLeave()) event.preventDefault();
  }
  onMounted(() => {
    window.addEventListener("desktop-before-update", leaving);
    window.addEventListener("beforeunload", leaving);
    window.addEventListener("pagehide", flush);
    void load();
  });
  onBeforeUnmount(() => {
    disposed = true;
    flush();
    window.removeEventListener("desktop-before-update", leaving);
    window.removeEventListener("beforeunload", leaving);
    window.removeEventListener("pagehide", flush);
  });

  return {
    status, switchLibrary, library, entry, scope, draft, dirty, stale, tab, prompt, changes,
    busy, error, restored, draftError, pendingIds, canLeave, edit, load, reload, acceptBase, save,
  };
}
