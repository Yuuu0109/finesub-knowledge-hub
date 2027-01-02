package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

type contributionState struct {
	mode, category, base, current, profile, source, path string
	versions                                             []object
	loaded                                               bool
	files                                                ingestFiles
	material                                             ingestMaterial

	pushAvailable, receiptsOpen bool
	receipts                    ingestReceipts
	bound                       map[string]string
	list                        PushList
	filter                      string
	picked                      map[string]bool

	preview   object
	frozen    uploadForm
	chosen    map[string]bool
	seed      bool
	checksum  string
	submitted string
	uncertain bool
}

type ingestReceipts struct {
	Items []object
	Page  int
	More  *bool `json:"has_more"`
}

func canShareProfile(profile string) bool {
	return profile == "finesub-0.9.0" || profile == "finesub-0.10.0"
}

// Switching tabs keeps the other forms in memory. A successful submission
// only completes the active form, so still offer the remaining drafts.
func (s *contributionState) draftMode() string {
	submitted := ""
	if s.submitted != "" {
		submitted = s.mode
	}
	m := &s.material
	switch {
	case submitted != "file" && len(s.files.files) > 0:
		return "file"
	case submitted != "local" && len(s.picked) > 0:
		return "local"
	case submitted != "delete" && strings.TrimSpace(s.path) != "":
		return "delete"
	case submitted != "material" && (m.ticket != nil || strings.TrimSpace(m.url) != "" || strings.TrimSpace(m.text) != "" ||
		strings.TrimSpace(m.attribution) != "" || strings.TrimSpace(m.revision) != ""):
		return "material"
	}
	return ""
}

func (s *contributionState) unsaved() bool {
	return s.draftMode() != "" || s.submitted == "" && (s.preview != nil || strings.TrimSpace(s.source) != "")
}

func (a *nativeApp) continueContribution() {
	s := &a.ingest.submission
	mode := s.draftMode()
	if mode == "" {
		a.loadContribution()
		return
	}
	if mode == "local" && !s.pushAvailable {
		mode = "file"
	}
	s.mode, s.source, s.submitted = mode, "", ""
	s.seed, s.checksum, s.uncertain, s.chosen = false, "", false, nil
	a.refreshContributionBase()
}

func (a *nativeApp) loadContribution() {
	profile := str(a.settings, "profile")
	if profile == "" {
		profile = str(a.team, "profile")
	}
	s := &a.ingest.submission
	a.discardIngestPush()
	*s = contributionState{mode: "file", category: "common", profile: profile, bound: map[string]string{}}
	a.refreshContributionBase()
}

func (a *nativeApp) discardIngestPush() {
	s := &a.ingest.submission
	if s.list.ID != "" {
		a.svc.DiscardStructuredPush(s.list.ID)
	}
	s.list = PushList{}
	s.picked = map[string]bool{}
	s.filter = ""
}

func (a *nativeApp) chooseContributionMode(mode string) {
	s := &a.ingest.submission
	if s.mode == mode {
		return
	}
	s.mode = mode
	if mode == "local" && s.pushAvailable && s.list.ID == "" {
		a.loadPushEntries()
	}
}

func (s *contributionState) form() (uploadForm, error) {
	fields := map[string]string{"base": s.base, "source": s.source}
	form := uploadForm{Fields: fields}
	if s.mode != "local" && s.base == "" && s.current != "" {
		return form, errors.New("请选择已发布的基准版本")
	}
	switch s.mode {
	case "file":
		if len(s.files.files) == 0 {
			return form, errors.New("请选择要分享的文件")
		}
		form.Files = s.files.files
		if s.files.relativeJSON != "" {
			fields["relative_json"] = s.files.relativeJSON
		} else {
			fields["category"] = s.category
		}
	case "material":
		m := &s.material
		if !m.valid() {
			return form, errors.New("请填写目标条目并选择事实")
		}
		fields["material"], fields["title"] = str(m.ticket, "id"), strings.TrimSpace(m.title)
		form.Values = url.Values{"facts": m.indices()}
	case "delete":
		fields["delete_path"] = strings.TrimSpace(s.path)
		if fields["delete_path"] == "" {
			return form, errors.New("请填写条目路径")
		}
	case "local":
		if !s.pushAvailable || s.list.ID == "" || len(s.picked) == 0 || len(s.picked) > sourceMaxFiles {
			return form, errors.New("请重新选择本机词条")
		}
		fields["base"] = s.current
	default:
		return form, errors.New("请选择提交方式")
	}
	return form, nil
}

func (a *nativeApp) previewContribution() {
	s := &a.ingest.submission
	form, err := s.form()
	if err != nil {
		a.fail(err)
		return
	}
	api, svc := a.api, a.svc
	team, user := str(a.team, "id"), str(a.user, "id")
	var preview object
	mode, listID := s.mode, s.list.ID
	var keys []string
	if mode == "local" {
		for _, entry := range s.list.Entries {
			if s.picked[entry.Key] {
				keys = append(keys, entry.Key)
			}
		}
	}
	a.run("正在核对差异", func() error {
		if mode == "local" {
			payload, err := svc.ReadStructuredPush(listID, keys, api.server, team, user)
			if err != nil {
				return err
			}
			if len(payload) == 0 || len(payload) > sourceMaxBytes {
				return errors.New("没有可分享内容或超出 30 MB")
			}
			form.Files = []uploadFile{{Field: "file", Name: "分享词条.finesub.json", Data: []byte(payload)}}
		}
		return api.call("POST", "/contributions/preview", form, &preview)
	}, func() {
		if str(a.team, "id") != team || str(a.user, "id") != user {
			return
		}
		s.preview = preview
		s.frozen = form
		s.chosen = map[string]bool{}
		for _, it := range rows(preview, "items") {
			if str(it, "action") != "deleted" && len(ingestStrings(it["errors"])) == 0 && len(ingestStrings(it["warnings"])) == 0 {
				s.chosen[str(it, "stamp")] = true
			}
		}
		if s.grouped() && len(s.chosen) != len(rows(preview, "items")) {
			clear(s.chosen)
		}
	})
}

func (s *contributionState) grouped() bool {
	return str(obj(s.preview, "origin"), "format") == "FineSub JSONL" && len(rows(s.preview, "items")) > 1
}

func (s *contributionState) eligible() []string {
	var ids []string
	grouped := s.grouped()
	for _, it := range rows(s.preview, "items") {
		if len(ingestStrings(it["errors"])) > 0 {
			if grouped {
				return nil
			}
			continue
		}
		ids = append(ids, str(it, "stamp"))
	}
	return ids
}

func (s *contributionState) confirmedForm(admin bool) (uploadForm, string, error) {
	var blank uploadForm
	var selection []string
	for _, id := range s.eligible() {
		if s.chosen[id] {
			selection = append(selection, id)
		}
	}
	complete := len(selection) == len(rows(s.preview, "items"))
	if len(selection) == 0 || len(selection) != len(s.chosen) || s.grouped() && !complete || s.frozen.Fields == nil {
		return blank, "", errors.New("预览或选择已变化，请重新核对")
	}
	// Clone the fields so a failed baseline attempt cannot change a normal retry.
	form := s.frozen
	form.Fields = map[string]string{}
	for k, v := range s.frozen.Fields {
		form.Fields[k] = v
	}
	selectionJSON, err := json.Marshal(selection)
	if err != nil {
		return blank, "", err
	}
	form.Fields["selection_json"] = string(selectionJSON)
	if s.seed {
		checksum := strings.TrimSpace(s.checksum)
		decoded, err := hex.DecodeString(checksum)
		if !admin || !yes(s.preview, "can_seed") || !complete || strings.TrimSpace(form.Fields["source"]) == "" || err != nil || len(decoded) != 32 {
			return blank, "", errors.New("接入历史基准必须核对来源、勾选全部条目并填写独立的 SHA-256")
		}
		if len(form.Files) != 1 || !strings.EqualFold(sha256Hex(form.Files[0].Data), checksum) {
			return blank, "", errors.New("历史发布包 SHA-256 与文件不符，请核对发布记录")
		}
		form.Fields["trusted_sha256"] = checksum
		return form, "/contributions/baseline", nil
	}
	return form, "/contributions/submit", nil
}

func (a *nativeApp) submitContribution() {
	s := &a.ingest.submission
	form, path, err := s.confirmedForm(a.admin())
	if err != nil {
		a.fail(err)
		return
	}
	submit := func() {
		api := a.api
		var result object
		a.task("正在提交", func() error { return api.call("POST", path, form, &result) }, func(err error) {
			if err != nil {
				s.uncertain = true
				a.fail(err)
				return
			}
			count := num(result, "created")
			switch {
			case yes(result, "replayed"):
				s.submitted = fmt.Sprintf("团队已收到 %d 项改动，无需重复提交", len(rows(result, "pushes")))
			case s.seed:
				s.submitted = fmt.Sprintf("已接入 %d 条已确认记录", count)
			default:
				s.submitted = fmt.Sprintf("已提交 %d 项改动", count)
			}
			switch s.mode {
			case "file":
				s.files = ingestFiles{}
			case "local":
				a.discardIngestPush()
			case "delete":
				s.path = ""
			case "material":
				s.material = ingestMaterial{}
			}
			s.frozen = uploadForm{}
			s.preview = nil
		})
	}
	if s.seed {
		a.confirm("接入历史基准", "确认用已核验的历史发布包初始化空库？全包将直接通过审核。", submit)
	} else {
		submit()
	}
}

func (a *nativeApp) viewContribution(c *ui.Context) {
	s := &a.ingest.submission
	if s.receiptsOpen {
		a.viewReceipts(c)
		return
	}
	if s.preview != nil {
		a.viewContributionPreview(c)
		return
	}
	render := func(body func()) {
		if s.loaded && s.submitted == "" && s.mode == "local" {
			ingestPanel(c, body)
		} else {
			page(c, func() { card(c, body) })
		}
	}
	render(func() {
		if !s.loaded {
			if a.busy == "" && action(c, "重新读取基准版本") {
				a.loadContribution()
			}
			return
		}
		if s.submitted != "" {
			heading(c, s.submitted)
			if s.mode == "local" {
				muted(c, "团队正式发布后，可在发布回执中绑定到本机词条。")
			}
			bar(c, func() {
				if s.seed {
					if primary(c, "去发布") {
						a.goTo("releases")
					}
				} else if a.admin() {
					if primary(c, "去确认") {
						a.goTo("quick")
					}
				} else if primary(c, "查看知识库") {
					a.goTo("entries")
				}
				if action(c, "继续提交") {
					a.continueContribution()
				}
			})
			return
		}
		bar(c, func() {
			ingestPath(c, str(a.settings, "name")).FontWeight(600)
			if canShareProfile(s.profile) {
				title := "发布回执"
				if !s.pushAvailable {
					title = "检查投稿支持"
				}
				if action(c, title) {
					a.loadReceipts(1, true)
				}
			}
			if action(c, "刷新基准") {
				a.refreshContributionBase()
			}
		})
		if len(s.versions) > 0 || (s.mode != "local" && s.base != "") {
			bar(c, func() {
				muted(c, "基准版本")
				if s.mode == "local" {
					muted(c, "当前发布 · "+ingestShort(s.current))
					return
				}
				ids, names := []string{}, []string{}
				for _, v := range s.versions {
					id := str(v, "id")
					title := str(v, "name") + " · " + ingestShort(id)
					if yes(v, "current") {
						title += "（当前）"
					}
					ids = append(ids, id)
					names = append(names, title)
				}
				// The server only lists recent releases. Never display its first
				// option as the selected baseline when this draft has another one.
				if !slices.Contains(ids, s.base) {
					title := "历史基准 · " + ingestShort(s.base)
					if s.base == "" {
						title = "请选择基准版本"
					}
					ids = append(ids, s.base)
					names = append(names, title)
				}
				ingestSelect(c, "基准版本", &s.base, ids, names)
			})
		} else {
			muted(c, "首次提交 · 空库")
		}
		ui.Row(c).Gap(8).Wrap().Children(func() {
			for _, mode := range []struct{ key, title string }{{"file", "文件与提案"}, {"local", "本机词条"}, {"material", "公开资料"}, {"delete", "提议删除"}} {
				if mode.key == "local" && !s.pushAvailable {
					continue
				}
				if sectionTab(c, mode.title, s.mode == mode.key) {
					a.chooseContributionMode(mode.key)
				}
			}
		})
		switch s.mode {
		case "file":
			bar(c, func() {
				if action(c, "选择文件") {
					a.pickIngestFiles("选择已获授权的文件", false, false, contributionExt, func(f ingestFiles) { s.files = f })
				}
				if action(c, "选择 rendered 文件夹") {
					a.pickIngestFiles("选择 rendered 文件夹", true, false, nil, func(f ingestFiles) { s.files = f })
				}
				if s.files.relativeJSON == "" && len(s.files.files) == 1 && strings.HasSuffix(strings.ToLower(s.files.files[0].Name), ".md") {
					ingestCategory(c, &s.category, false)
				}
			})
			ui.Text(c, s.files.description()).MaxLines(2).Tooltip(s.files.description()).TextColor(c.Theme().TextMuted).FontSize(13)
			if s.files.relativeJSON != "" {
				muted(c, "仅发送 common、streamer、style 下的 Markdown，请先移除私人资料。")
			} else {
				muted(c, "支持 Markdown、rendered ZIP 和 FineSub JSONL。预览会将文件发送至团队。")
			}
		case "delete":
			textField(c, &s.path).Label("已发布的条目路径").Placeholder("已发布的条目路径，例如 common/示例.md")
		case "local":
			a.viewPushPicker(c)
		case "material":
			a.viewMaterial(c)
		}
		_, err := s.form()
		title := "预览差异"
		if s.mode == "local" {
			title = fmt.Sprintf("发送至团队预览 · %d", len(s.picked))
		}
		bar(c, func() {
			textField(c, &s.source).Grow(1).Label("说明或来源").Placeholder("说明或来源（选填）")
			primaryButton(c, title).Disabled(err != nil).OnClick(a.previewContribution)
		})
	})
}

func (a *nativeApp) refreshContributionBase() {
	s := &a.ingest.submission
	var versions []object
	a.get("/releases", &versions, func() {
		first := !s.loaded
		s.loaded = true
		s.versions = nil
		s.current = ""
		for _, v := range versions {
			if str(v, "status") == "ready" {
				s.versions = append(s.versions, v)
				if yes(v, "current") {
					s.current = str(v, "id")
				}
			}
		}
		// Refresh the current release for local pushes without silently
		// rebasing a retained file, material or deletion proposal.
		if first || s.draftMode() == "" {
			s.base = s.current
		}
		if first && canShareProfile(s.profile) {
			a.loadReceipts(1, false)
		}
	})
}
