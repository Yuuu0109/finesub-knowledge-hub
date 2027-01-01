import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from "vue";
import {
  getNonokaStatus, listLocalEntries, notifyDesktopLocalChanged, readLocalEntry, saveLocalEntry,
  type LocalEntry, type LocalEntryList, type NonokaStatusView,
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
  const library = shallowRef<LocalEntryList & { slotName: string }>();
  const selected = computed(() => library.value?.slotName ?? status.value?.active ?? "");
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

  async function readLibrary(slotName: string) {
    const list = await listLocalEntries(slotName);
    if (disposed) return;
    const key = libraryScope(list.libraryKey);
    const last = readDraft<{ id: string }>(key);
    const target = list.entries.find(row => row.id === last?.id)?.id || list.entries[0]?.id;
    // Only commit the editor selection once both reads succeed. The previous
    // document and its draft stay together if opening the new library fails.
    const next = target ? await readLocalEntry(slotName, list.libraryKey, target) : undefined;
    if (disposed) return;
    if (!next) clearLibrary();
    library.value = { ...list, slotName };
    const prefix = draftKey(key, "");
    try {
      pendingIds.value = new Set(Object.keys(localStorage)
        .filter(k => k.startsWith(prefix)).map(k => k.slice(prefix.length)));
    } catch { pendingIds.value.clear(); }
    if (next) select(next);
  }

  async function switchLibrary(name: string) {
    if (busy.value || name === selected.value || !flush()) return;
    busy.value = "switching";
    error.value = "";
    try {
      await readLibrary(name);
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
        const next = await readLocalEntry(library.value.slotName, library.value.libraryKey, id);
        if (!disposed) select(next, discard);
      } else {
        const current = await getNonokaStatus();
        if (disposed) return;
        status.value = current;
        if (!library.value && !current.hasLiveDb && current.slots.length) return;
        // An unnamed working library has no fixed slot to reopen after an
        // activation in another window. Never redirect it to the new one.
        if (library.value?.slotName === "" && current.active) {
          error.value = "本机使用的知识库已更改，请重新选择要编辑的知识库。";
          return;
        }
        await readLibrary(selected.value);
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
        slotName: list.slotName, id: current.id, version: baseVersion.value, libraryKey: list.libraryKey,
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
    status, selected, switchLibrary, library, entry, scope, draft, dirty, stale, tab, prompt, changes,
    busy, error, restored, draftError, pendingIds, canLeave, edit, load, reload, acceptBase, save,
  };
}
