package main

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

type ingestMerge struct {
	sessions, units                     []object
	session                             object
	name, stage, bucket                 string
	file                                uploadFile
	label, contributor, category, trust string
	runner                              MergeRunnerState
	model                               string
	editing                             object
	draft                               string
	titles                              map[string]string
	stopping                            bool
}

func (m *ingestMerge) clearSource() {
	m.file = uploadFile{}
	m.category, m.trust = "common", "member_library"
	m.label, m.contributor = "", ""
}

func (m *ingestMerge) pickSource(file uploadFile) {
	m.clearSource()
	m.file = file
	m.label = file.Name
	if i := strings.LastIndex(m.label, "."); i > 0 {
		m.label = m.label[:i]
	}
}

func (a *nativeApp) loadMergeSessions() {
	m := &a.ingest.merge
	team, user := str(a.team, "id"), str(a.user, "id")
	svc, api := a.svc, a.api
	var sessions []object
	var config LocalConfigView
	a.run("正在加载汇总任务", func() error {
		config, _ = svc.GetLocalConfig()
		return api.call("GET", "/merge-sessions", nil, &sessions)
	}, func() {
		m.sessions = sessions
		m.runner = svc.GetMergeRunnerState(api.server, team, user)
		m.model = strings.TrimSpace(config.LLM.Provider + " " + config.LLM.Model)
		if len(sessions) == 0 {
			m.session = nil
			m.units = nil
			return
		}
		id := str(m.session, "id")
		if id == "" {
			id = m.runner.SessionID
		}
		if !slices.ContainsFunc(sessions, func(s object) bool { return str(s, "id") == id }) {
			id = str(sessions[0], "id")
		}
		a.openMergeSession(id)
	})
}

func (m *ingestMerge) unsaved() bool {
	if m.editing == nil {
		return false
	}
	if m.titles != nil {
		for _, src := range mergeSplitSources(m.editing) {
			if m.titles[str(src, "source_id")] != str(src, "title") {
				return true
			}
		}
		return false
	}
	base := str(m.editing, "final_content")
	if base == "" {
		base = str(m.editing, "deterministic_draft")
	}
	return m.draft != base
}

func (a *nativeApp) openMergeSession(id string) {
	m := &a.ingest.merge
	var result object
	a.get("/merge-sessions/"+url.PathEscape(id)+"/units", &result, func() {
		session := obj(result, "session")
		if str(session, "team_id") != str(a.team, "id") || str(session, "id") != id {
			a.fail(errors.New("团队已变化，请重新打开汇总"))
			return
		}
		if id != str(m.session, "id") || str(session, "status") == "committed" {
			m.clearSource()
			m.stage, m.bucket = "all", "all"
			m.editing = nil
		}
		m.session, m.units = session, rows(result, "items")
		for i, s := range m.sessions {
			if str(s, "id") == id {
				m.sessions[i] = session
			}
		}
		if len(m.filtered()) == 0 {
			m.stage, m.bucket = "all", "all"
		}
	})
}

func (a *nativeApp) reindexMerge(upload bool) {
	m := &a.ingest.merge
	id := str(m.session, "id")
	if !a.admin() || id == "" || str(m.session, "status") == "committed" {
		return
	}
	path := "/merge-sessions/" + url.PathEscape(id)
	index := func() {
		api := a.api
		a.task("正在整理来源", func() error { return api.call("POST", path+"/index", nil, nil) }, func(err error) {
			if err != nil {
				if upload {
					err = fmt.Errorf("资料已上传，整理失败。请刷新后点击重新整理，勿重复上传。%w", err)
				}
				a.fail(err)
				return
			}
			m.units = nil
			a.openMergeSession(id)
		})
	}
	next := func() {
		if !upload {
			index()
			return
		}
		form := uploadForm{Fields: map[string]string{"category": m.category, "label": strings.TrimSpace(m.label), "contributor_name": strings.TrimSpace(m.contributor), "trust_tier": m.trust}, Files: []uploadFile{m.file}}
		var result object
		a.post(path+"/sources", form, &result, func() {
			m.clearSource()
			a.toast(fmt.Sprintf("已上传 %d 个词条", num(result, "docs")))
			index()
		})
	}
	if len(m.units) > 0 {
		a.confirm("重新整理来源", "将用所有来源重建汇总词条，当前任务里未提交的编辑与拆分会丢失。确认继续？", next)
	} else {
		next()
	}
}

func mergeStage(u object) string {
	status, ai := str(u, "status"), str(u, "ai_status")
	if status == "committed" || status == "skipped" {
		return "done"
	}
	if status == "open" && (ai == "pending" || ai == "leased") {
		return "model"
	}
	if status != "ready" {
		return "manual"
	}
	if needs, ok := u["needs_manual_review"].(bool); ok {
		if needs {
			return "manual"
		}
		return "ready"
	}
	// Older servers omit these flags. Fall back to the original workbench's
	// checks instead of treating missing eligibility fields as approval.
	for _, c := range rows(u, "conflicts") {
		if str(c, "kind") == "entity" || str(c, "kind") == "absorption" {
			return "manual"
		}
	}
	proposal := obj(u, "ai_proposal")
	if str(proposal, "reviewed_by") == "" && (len(rows(proposal, "unresolved_choices")) > 0 || str(u, "bucket") == "entity_ambiguity" && str(obj(proposal, "entity_decision"), "verdict") != "same_entity") {
		return "manual"
	}
	return "ready"
}

func mergeDirect(u object) bool {
	if mergeStage(u) != "ready" {
		return false
	}
	if ok, exists := u["can_auto_approve"].(bool); exists {
		return ok
	}
	return str(u, "ai_status") == "not_needed" || str(u, "ai_status") == "completed"
}

func mergeStageLabel(u object) string {
	switch mergeStage(u) {
	case "manual":
		if str(u, "ai_status") == "failed" {
			return "模型处理失败，待确认"
		}
		return "待人工确认"
	case "model":
		if str(u, "ai_status") == "leased" {
			return "模型处理中"
		}
		return "待模型处理"
	case "ready":
		if mergeDirect(u) {
			return "已就绪"
		}
		return "需提交审核"
	default:
		return label(str(u, "status"))
	}
}

func (m *ingestMerge) filtered() []object {
	groups := map[string][]object{}
	for _, unit := range m.units {
		if m.bucket != "all" && str(unit, "bucket") != m.bucket {
			continue
		}
		stage := mergeStage(unit)
		groups[stage] = append(groups[stage], unit)
	}
	if m.stage != "all" {
		return groups[m.stage]
	}
	var items []object
	for _, stage := range []string{"manual", "model", "ready", "done"} {
		items = append(items, groups[stage]...)
	}
	return items
}

func mergeSplitSources(unit object) []object {
	var src []object
	seen := map[string]bool{}
	for _, candidate := range rows(unit, "candidates") {
		for _, s := range rows(candidate, "sources") {
			id, path := str(s, "source_id"), str(s, "raw_path")
			if id == "" || path == "" || str(s, "title") == "" || seen[id] || len(src) > 0 && path != str(src[0], "raw_path") {
				return nil
			}
			seen[id] = true
			src = append(src, s)
		}
	}
	if len(src) < 2 {
		return nil
	}
	return src
}

func mergeTitles(titles map[string]string) (map[string]string, error) {
	result := map[string]string{}
	seen := map[string]bool{}
	for id, title := range titles {
		title = strings.TrimSpace(title)
		key := strings.ToLower(title)
		if title == "" {
			return nil, errors.New("请为每个来源填写词条名")
		}
		if seen[key] {
			return nil, errors.New("各来源的词条名须不同，可以保留一个原名")
		}
		seen[key] = true
		result[id] = title
	}
	return result, nil
}

func (a *nativeApp) resolveMergeUnit(unit object, method string) {
	m := &a.ingest.merge
	id := str(m.session, "id")
	payload := object{"action": method}
	switch method {
	case "edit":
		payload["content"] = m.draft
	case "split":
		titles, err := mergeTitles(m.titles)
		if err != nil {
			a.fail(err)
			return
		}
		payload["split_titles"] = titles
	}
	path := "/merge-sessions/" + url.PathEscape(id) + "/units/" + url.PathEscape(str(unit, "id")) + "/resolve"
	api := a.api
	a.run("正在保存", func() error { return api.call("PATCH", path, payload, nil) }, func() {
		m.editing, m.titles, m.draft = nil, nil, ""
		if method == "split" {
			m.bucket = "all"
			a.toast("已按来源拆分，请核对各词条")
		}
		a.openMergeSession(id)
	})
}

func (a *nativeApp) startIngestRunner() {
	m := &a.ingest.merge
	id, team, user := str(m.session, "id"), str(a.team, "id"), str(a.user, "id")
	if id == "" || team == "" || user == "" || str(m.session, "team_id") != team || !a.admin() {
		a.fail(errors.New("团队或身份已变化，请重新打开任务"))
		return
	}
	svc, server := a.svc, a.api.server
	a.confirm("开始本机汇总", "将使用本机模型配置处理本任务的词条、候选与证据。所用服务可能收到这些内容并产生费用，确认已获授权？", func() {
		var state MergeRunnerState
		a.run("正在启动模型", func() error {
			var err error
			state, err = svc.StartMergeRunner(server, id, team, user)
			return err
		}, func() {
			if state.TeamID == team && state.UserID == user {
				m.runner = state
				m.stopping = false
			}
		})
	})
}
