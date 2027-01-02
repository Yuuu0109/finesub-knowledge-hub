package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const editorWidthKey = "finesub-local-editor-width"

type editorDraft struct {
	Version string `json:"version"`
	Content string `json:"content"`
}

type editorPosition struct {
	ScrollTop float64 `json:"scrollTop"`
}

type editorSelection struct {
	ID string `json:"id"`
}

type editorPreferences struct {
	Width float32 `json:"width"`
}

// Only the editor's own selection changes. Slot activation, rollback and
// writes to the current working directory remain the library manager's job.
type editorState struct {
	slots      []NonokaSlotItem
	slot       string
	library    LocalEntryList
	document   *editorDocument
	create     *editorCreateForm
	pending    map[string]bool
	width      float32
	widthAt    time.Time
	query      string
	category   int
	list       ui.ListState
	visible    []int
	selected   int
	loadingID  string
	readGen    uint64
	cancelRead context.CancelFunc
	message    string
}

type editorDocument struct {
	entry                           LocalEntry
	baseVersion                     string
	stored                          *editorDraft
	body                            *editor.State
	diff                            *editor.DiffState
	content, original, preview      string
	version                         uint64
	count                           int
	tab                             int
	restored, conflict, help, focus bool
	message                         string
	restoreY, scrollY               float64
	draftAt, positionAt             time.Time
}

func editorScope(library string) string { return "finesub-local:" + library }

func (e *editorState) key(kind string) string {
	return editorScope(e.library.LibraryKey) + ":" + kind + ":" + e.document.entry.ID
}

func newEditorDocument(entry LocalEntry, stored *editorDraft, position editorPosition) *editorDocument {
	d := &editorDocument{
		entry: entry, baseVersion: entry.Version, stored: stored,
		original: strings.ReplaceAll(entry.Content, "\r\n", "\n"),
		restoreY: position.ScrollTop,
	}
	d.content = d.original
	if stored != nil && stored.Version != "" {
		if content := strings.ReplaceAll(stored.Content, "\r\n", "\n"); content != d.original {
			d.content, d.baseVersion, d.restored = content, stored.Version, true
		}
	}
	d.conflict = d.stale()
	d.body = &editor.State{
		Buffer: editor.NewBuffer(d.content), Label: "词条正文",
		Font: ui.Font{Family: monoFont, Size: entrySize}, LineHeight: entryLineHeight, TabSize: 4,
		SoftWrap: true, LineNumbers: editor.LineNumbersOff, Whitespace: editor.WhitespaceNone,
		NoFolding: true, NoIndentGuides: true, NoScrollPastEnd: true, NoAutoClose: true, NoActiveLine: true,
	}
	d.version = d.body.Buffer.Version()
	d.count = utf8.RuneCountInString(strings.TrimSpace(d.content))
	return d
}

func (d *editorDocument) dirty() bool { return d.content != d.original }
func (d *editorDocument) stale() bool { return d.dirty() && d.baseVersion != d.entry.Version }

// Read the rope only after a change. A close event can arrive before the
// next frame, so callers saving or leaving also collect any final input.
func (d *editorDocument) collect() bool {
	version := d.body.Buffer.Version()
	if d.version == version {
		return false
	}
	d.content, d.version = d.body.Buffer.String(), version
	d.count = utf8.RuneCountInString(strings.TrimSpace(d.content))
	d.restored, d.preview = false, ""
	if !d.dirty() {
		d.baseVersion = d.entry.Version
	}
	return true
}

func draftValue(d *editorDraft) any {
	if d == nil {
		return nil
	}
	return *d
}

func (a *nativeApp) persistEditorDraft() error {
	e := &a.editor
	d := e.document
	d.draftAt = time.Time{}
	d.collect()
	var next *editorDraft
	if d.dirty() {
		next = &editorDraft{Version: d.baseVersion, Content: d.content}
	}
	if draftValue(next) == draftValue(d.stored) {
		d.message = ""
		return nil
	}
	if err := a.swapState(e.key("draft"), draftValue(d.stored), draftValue(next)); err != nil {
		if next == nil {
			// The editor is clean. If another window replaced the draft, keep
			// its copy and do not prevent leaving a document already on disk.
			d.stored = nil
			e.pending[d.entry.ID] = true
			e.message = "未移除原有草稿。" + err.Error()
			return nil
		}
		d.message = "草稿未同步，请先保存词条或复制正文。" + err.Error()
		return errors.New(d.message)
	}
	d.stored, d.message = next, ""
	e.pending[d.entry.ID] = next != nil
	return nil
}

func (a *nativeApp) rememberEditorPosition() {
	e := &a.editor
	d := e.document
	d.positionAt = time.Time{}
	if err := a.writeState(e.key("position"), editorPosition{d.scrollY}); err != nil {
		a.fail(err)
	}
}

func (a *nativeApp) flushEditor() error {
	if !a.editor.widthAt.IsZero() {
		a.rememberEditorWidth()
	}
	d := a.editor.document
	if d == nil {
		return nil
	}
	if !d.positionAt.IsZero() {
		a.rememberEditorPosition()
	}
	return a.persistEditorDraft()
}

func (a *nativeApp) rememberEditorWidth() {
	a.editor.widthAt = time.Time{}
	if err := a.writeState(editorWidthKey, editorPreferences{a.editor.width}); err != nil {
		a.fail(err)
	}
}

func (a *nativeApp) enterEditor() {
	a.loadEditorLibrary("", true)
}

func (a *nativeApp) editorContext() context.Context {
	if a.appCtx != nil {
		return a.appCtx
	}
	return context.Background()
}

// A selection is provisional until its document arrives. Superseding the
// read must restore the actual document even when the next operation fails.
func (e *editorState) cancelEntryRead() {
	e.readGen++
	if e.cancelRead != nil {
		e.cancelRead()
		e.cancelRead = nil
	}
	if e.loadingID != "" {
		e.loadingID = ""
		e.filterEditorEntries()
	}
}

func (a *nativeApp) loadEditorLibrary(slot string, refresh bool) {
	a.openEditorLibrary(slot, refresh, "")
}

func (a *nativeApp) openEditorLibrary(slot string, refresh bool, expected string) {
	if a.busy != "" || a.flushEditor() != nil {
		return
	}
	e := &a.editor
	e.cancelEntryRead()
	e.message = ""
	reopen := refresh && e.library.LibraryKey != ""
	if reopen {
		slot = e.slot
	}
	var library LocalEntryList
	var status NonokaStatusView
	var doc *editorDocument
	var prefs editorPreferences
	var slots []NonokaSlotItem
	pending := make(map[string]bool)
	svc := a.svc
	a.readLibrary(func(ctx context.Context) error {
		var err error
		status, err = svc.NonokaStatus()
		if err != nil {
			return err
		}
		slots = status.Slots
		if status.Active == "" && status.HasLiveDB {
			name := status.ActiveLabel
			if name == "" {
				name = "本机知识库"
			}
			slots = append([]NonokaSlotItem{{Label: name}}, slots...)
		}
		if refresh && !reopen {
			slot = status.Active
			if !status.HasLiveDB && len(slots) > 0 {
				return nil
			}
		}
		if slot == "" && status.Active != "" {
			return errors.New("本机使用的知识库已更改，请重新选择要编辑的知识库。")
		}
		library, err = svc.listLocalEntries(ctx, slot)
		if err != nil {
			return err
		}
		if expected != "" && library.LibraryKey != expected {
			return errors.New("上次编辑的知识库已变化，请重新选择。原草稿已保留。")
		}
		scope := editorScope(library.LibraryKey)
		prefix := scope + ":draft:"
		keys, err := a.stateKeys(prefix)
		if err != nil {
			return err
		}
		for _, k := range keys {
			pending[strings.TrimPrefix(k, prefix)] = true
		}
		if err := a.readState(editorWidthKey, &prefs); err != nil {
			return err
		}
		if len(library.Entries) == 0 {
			return nil
		}
		var last editorSelection
		if err := a.readState(scope, &last); err != nil {
			return err
		}
		id := library.Entries[0].ID
		for _, item := range library.Entries {
			if item.ID == last.ID {
				id = item.ID
				break
			}
		}
		doc, err = a.readEditorDocument(ctx, slot, library.LibraryKey, id)
		return err
	}, func(err error) {
		e.slots = slots
		if err != nil {
			e.message = err.Error()
			return
		}
		// A failed switch must not associate the open draft with another library.
		if e.library.LibraryKey != library.LibraryKey {
			e.query, e.category, e.list = "", 0, ui.ListState{}
		}
		e.slot, e.library, e.pending = slot, library, pending
		e.width = prefs.Width
		a.showEditorDocument(doc)
	})
}

func (a *nativeApp) readEditorDocument(ctx context.Context, slot, library, id string) (*editorDocument, error) {
	entry, err := a.svc.readLocalEntry(ctx, slot, library, id)
	if err != nil {
		return nil, err
	}
	scope := editorScope(library)
	var stored *editorDraft
	if err := a.readState(scope+":draft:"+id, &stored); err != nil {
		return nil, fmt.Errorf("草稿读取失败，已保留原文件。%w", err)
	}
	if stored != nil && stored.Version == "" {
		return nil, errors.New("无法确认草稿版本，已保留原文件")
	}
	var position editorPosition
	if err := a.readState(scope+":position:"+id, &position); err != nil {
		return nil, err
	}
	return newEditorDocument(entry, stored, position), nil
}

func (a *nativeApp) loadEditorEntry(id string, discard bool) {
	e := &a.editor
	if a.busy != "" || (!discard && a.flushEditor() != nil) {
		return
	}
	slot, library := e.slot, e.library.LibraryKey
	e.cancelEntryRead()
	ctx, cancel := context.WithCancel(a.editorContext())
	e.cancelRead = cancel
	gen := e.readGen
	e.loadingID = id
	e.message = ""
	for idx, entryIdx := range e.visible {
		if e.library.Entries[entryIdx].ID == id {
			e.selected = idx
			break
		}
	}
	run := func() {
		doc, err := a.readEditorDocument(ctx, slot, library, id)
		if ctx.Err() != nil {
			return
		}
		a.update(func() {
			defer cancel()
			if e.readGen != gen || a.route != "local/edit" || e.slot != slot || e.library.LibraryKey != library {
				return
			}
			e.cancelRead = nil
			e.loadingID = ""
			if err != nil {
				e.message = err.Error()
				e.filterEditorEntries()
				return
			}
			if discard && e.document != nil {
				// Delete only the draft the user actually chose to discard.
				if err := a.swapState(e.key("draft"), draftValue(e.document.stored), nil); err != nil {
					e.message = err.Error()
					return
				}
				doc = newEditorDocument(doc.entry, nil, editorPosition{e.document.scrollY})
			}
			a.showEditorDocument(doc)
		})
	}
	if a.win == nil {
		run()
	} else {
		go run()
	}
}

func (a *nativeApp) showEditorDocument(doc *editorDocument) {
	e := &a.editor
	e.document = doc
	if doc != nil {
		e.updateSummary(doc.entry)
		e.pending[doc.entry.ID] = doc.dirty()
		if !doc.dirty() && doc.stored != nil {
			_ = a.persistEditorDraft()
		}
		if err := a.writeState(editorScope(e.library.LibraryKey), editorSelection{doc.entry.ID}); err != nil {
			a.fail(err)
		}
	}
	e.filterEditorEntries()
	if e.selected >= 0 {
		e.list.ScrollIntoView(e.selected)
	}
}

func (e *editorState) updateSummary(entry LocalEntry) {
	for i, item := range e.library.Entries {
		if item.ID == entry.ID {
			entry.Content, entry.Version = "", ""
			e.library.Entries[i] = entry
			break
		}
	}
}

var editorCategories = [...]string{"", "streamer", "common", "style"}

func entryMatchesQuery(entry LocalEntry, query string) bool {
	return query == "" || strings.Contains(strings.ToLower(entry.Name), query) || strings.Contains(strings.ToLower(entry.Intro), query)
}

func (e *editorState) filterEditorEntries() {
	category := editorCategories[e.category]
	query := strings.ToLower(strings.TrimSpace(e.query))
	e.selected, e.visible = -1, e.visible[:0]
	for i, entry := range e.library.Entries {
		if category != "" && category != entry.Category {
			continue
		}
		if !entryMatchesQuery(entry, query) {
			continue
		}
		if e.document != nil && e.document.entry.ID == entry.ID {
			e.selected = len(e.visible)
		}
		e.visible = append(e.visible, i)
	}
}

func (e *editorState) selectionMatchesDocument() bool {
	if e.document == nil || e.loadingID != "" {
		return false
	}
	// Filtering can hide the open document without selecting another one.
	return e.selected < 0 || e.selected < len(e.visible) && e.library.Entries[e.visible[e.selected]].ID == e.document.entry.ID
}

func (a *nativeApp) saveEditor(confirmed bool) {
	e := &a.editor
	d := e.document
	if !e.selectionMatchesDocument() || a.busy != "" || e.library.ReadOnlyReason != "" {
		return
	}
	// Explicit save stays available even when the local draft store failed.
	_ = a.flushEditor()
	if !d.dirty() {
		return
	}
	if d.stale() {
		d.conflict = true
		return
	}
	input := LocalEntrySaveInput{
		SlotName: e.slot, LibraryKey: e.library.LibraryKey, ID: d.entry.ID, Version: d.baseVersion,
		Content: d.content, Confirmed: confirmed,
	}
	svc := a.svc
	e.message = ""
	var result LocalEntrySaveResult
	a.task("正在保存词条", func() error {
		var err error
		result, err = svc.SaveLocalEntry(input)
		return err
	}, func(err error) {
		if err != nil {
			e.message = err.Error()
			return
		}
		switch result.State {
		case "confirm":
			a.confirm("确认保存修改？", strings.Join(result.Changes, "\n"), func() {
				if e.document == d && d.body.Buffer.String() == input.Content {
					a.saveEditor(true)
				}
			})
		case "conflict", "saved":
			d.collect()
			if result.State == "conflict" || d.content != input.Content {
				d.entry = result.Entry
				d.original = strings.ReplaceAll(result.Entry.Content, "\r\n", "\n")
				if d.dirty() {
					d.conflict, d.diff = true, nil
					e.updateSummary(result.Entry)
					e.filterEditorEntries()
					_ = a.persistEditorDraft()
					return
				}
			}
			// A successful engine write may normalize line endings and spacing.
			// Adopt its verified content, not the unnormalized submitted draft.
			saved := newEditorDocument(result.Entry, nil, editorPosition{d.scrollY})
			saved.stored = d.stored
			a.showEditorDocument(saved)
			a.toast("已保存到本机")
		}
	})
}
