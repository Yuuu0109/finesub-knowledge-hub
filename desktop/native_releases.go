package main

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
)

type releaseState struct {
	history, candidates                             []object
	selected                                        map[string]bool
	local                                           NonokaStatusView
	publishing, exception                           bool
	paused, polling                                 bool
	pollGen                                         uint64
	name, notes, reason, expanded, problem, checked string
	rollback, preview                               object
}

type releaseStatusResponse struct {
	LatestRelease string            `json:"latest_release"`
	Processing    bool              `json:"processing"`
	Statuses      map[string]string `json:"statuses"`
}

func (r *releaseState) processing() bool {
	for _, item := range r.history {
		if s := str(item, "status"); s == "processing" || s == "queued" {
			return true
		}
	}
	return false
}

func (a *nativeApp) applyReleasesSnapshot(history, candidates []object, local NonokaStatusView, localErr error) {
	r := &a.releases
	r.problem = ""
	r.paused = false
	r.history, r.candidates, r.local = history, candidates, local
	keep := map[string]bool{}
	for _, item := range candidates {
		id := str(item, "id")
		if len(releaseReasons(item, "blockers")) == 0 && (r.selected == nil || r.selected[id]) {
			keep[id] = true
		}
	}
	r.selected = keep
	if localErr != nil {
		a.fail(localErr)
	}
}

func (a *nativeApp) refreshReleases() {
	api, admin, svc := a.api, a.admin(), a.svc
	r := &a.releases
	r.paused = false
	r.polling = false
	r.pollGen++
	var history, candidates []object
	var local NonokaStatusView
	var localErr error
	a.task("正在读取团队版本", func() error {
		if err := api.call("GET", "/releases", nil, &history); err != nil {
			return err
		}
		if admin {
			if err := api.call("GET", "/releases/candidates", nil, &candidates); err != nil {
				return err
			}
		}
		local, localErr = svc.NonokaStatus()
		return nil
	}, func(err error) {
		if err != nil {
			r.problem = err.Error()
			r.paused = true
			a.fail(err)
			return
		}
		a.applyReleasesSnapshot(history, candidates, local, localErr)
	})
}

func (a *nativeApp) pollReleases() {
	r := &a.releases
	if a.route != "releases" || a.busy != "" || r.publishing || !r.processing() || r.paused || r.polling {
		return
	}
	var ids []string
	var currentID string
	for _, item := range r.history {
		if yes(item, "current") {
			currentID = str(item, "id")
		}
		if s := str(item, "status"); s == "queued" || s == "processing" {
			if id := str(item, "id"); id != "" {
				ids = append(ids, id)
			}
		}
	}
	r.polling = true
	r.pollGen++
	gen, api, admin, svc := r.pollGen, a.api, a.admin(), a.svc
	teamID := str(a.team, "id")

	run := func() {
		var statusResp releaseStatusResponse
		var history, candidates []object
		var local NonokaStatusView
		var localErr error
		fullRefresh := false

		query := ""
		if len(ids) > 0 {
			query = "?ids=" + url.QueryEscape(strings.Join(ids, ","))
		}
		err := api.call("GET", "/releases/status"+query, nil, &statusResp)
		if err != nil && statusOf(err) == 404 {
			// Fall back silently for older servers without /releases/status.
			fullRefresh = true
			err = nil
		}
		if err == nil && !fullRefresh {
			if statusResp.LatestRelease != currentID || !statusResp.Processing {
				fullRefresh = true
			} else {
				for _, id := range ids {
					st := statusResp.Statuses[id]
					if st != "queued" && st != "processing" {
						fullRefresh = true
						break
					}
				}
			}
		}
		if err == nil && fullRefresh {
			err = api.call("GET", "/releases", nil, &history)
			if err == nil && admin {
				err = api.call("GET", "/releases/candidates", nil, &candidates)
			}
			if err == nil {
				local, localErr = svc.NonokaStatus()
			}
		}
		a.update(func() {
			if a.releases.pollGen != gen || a.route != "releases" || str(a.team, "id") != teamID {
				return
			}
			a.releases.polling = false
			if err != nil {
				a.releases.paused = true
				a.releases.problem = redactTeam(err.Error())
				a.fail(err)
				return
			}
			if fullRefresh {
				a.applyReleasesSnapshot(history, candidates, local, localErr)
				return
			}
			a.releases.problem = ""
			for _, item := range a.releases.history {
				if next, ok := statusResp.Statuses[str(item, "id")]; ok && next != "" {
					item["status"] = next
				}
			}
		})
	}
	if a.win == nil {
		run()
	} else {
		go run()
	}
}

func releaseReasons(o object, key string) []string {
	if list, ok := o[key].([]string); ok {
		return list
	}
	list, _ := o[key].([]any)
	result := make([]string, 0, len(list))
	for _, item := range list {
		result = append(result, fmt.Sprint(item))
	}
	return result
}
func (r *releaseState) selectGroup(target object, checked bool) {
	group := str(target, "group_id")
	for _, item := range r.candidates {
		id := str(item, "id")
		if len(releaseReasons(item, "blockers")) != 0 {
			continue
		}
		if target == nil || id == str(target, "id") || group != "" && group == str(item, "group_id") {
			if checked {
				r.selected[id] = true
			} else {
				delete(r.selected, id)
			}
		}
	}
}
func (r *releaseState) hasPush() bool {
	for _, item := range r.candidates {
		if r.selected[str(item, "id")] && yes(item, "structured_push") {
			return true
		}
	}
	return false
}

var exceptionPattern = regexp.MustCompile("(?m)^\\s*共享例外[：:]")

func (r *releaseState) payload() (object, error) {
	name, notes := strings.TrimSpace(r.name), strings.TrimSpace(r.notes)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		return nil, errors.New("版本名称须为 1 到 120 个字")
	}
	ids := []string{}
	body := object{"name": name, "rollback_id": nil}
	if r.rollback == nil {
		for _, item := range r.candidates {
			if id := str(item, "id"); r.selected[id] && len(releaseReasons(item, "blockers")) == 0 {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			return nil, errors.New("请先选择可发布的改动")
		}
		if len(ids) > 2000 {
			return nil, errors.New("每次最多发布 2000 项变更，请分批发布")
		}
		if exceptionPattern.MatchString(notes) {
			return nil, errors.New("共享例外只能在专用栏中填写")
		}
		if r.hasPush() && r.exception {
			reason := strings.TrimSpace(r.reason)
			if reason == "" || reason == "具体理由" || utf8.RuneCountInString(reason) > 200 || strings.ContainsAny(reason, "\r\n\v\f\u0085\u2028\u2029") {
				return nil, errors.New("请单行填写允许本次共享的实际理由，最多 200 字")
			}
			notes = strings.TrimSpace(notes + "\n共享例外：" + reason)
		}
	} else {
		if r.preview == nil || str(r.preview, "parent_id") == "" {
			return nil, errors.New("请先重新预览回退内容")
		}
		if notes == "" {
			return nil, errors.New("请填写回退原因")
		}
		body["rollback_id"] = str(r.rollback, "id")
		body["expected_parent"] = str(r.preview, "parent_id")
	}
	if utf8.RuneCountInString(notes) > 10000 {
		return nil, errors.New("发布说明与共享例外合计不能超过 10000 字")
	}
	body["notes"], body["revision_ids"] = notes, ids
	return body, nil
}

func (a *nativeApp) publishRelease() {
	r := &a.releases
	if !a.admin() || !r.publishing || r.processing() || r.problem != "" {
		return
	}
	body, err := r.payload()
	if err != nil {
		a.fail(err)
		return
	}
	a.post("/releases", body, nil, func() {
		r.publishing = false
		r.selected = nil
		a.toast("已创建发布任务，正在生成并校验知识库")
		a.refreshReleases()
	})
}

func (a *nativeApp) startPublish(row object) {
	r := &a.releases
	if !a.admin() || r.processing() || r.problem != "" {
		return
	}
	r.name = "知识库 · " + time.Now().Format("2006-01-02")
	r.exception, r.notes, r.reason = false, "", ""
	r.rollback, r.preview = nil, nil
	if row == nil {
		r.publishing = true
		return
	}
	var preview object
	a.get("/releases/"+url.PathEscape(str(row, "id"))+"/rollback-preview", &preview, func() {
		r.publishing = true
		r.rollback, r.preview = row, preview
		name := []rune("回退至 " + str(row, "name"))
		r.name = string(name[:min(len(name), 120)])
	})
}

var releaseHash = regexp.MustCompile("(?i)^[0-9a-f]{64}$")

func releasePackage(row, team object) NonokaPackageInput {
	report := obj(row, "report")
	return NonokaPackageInput{
		ReleaseID: str(row, "id"), ReleaseName: str(row, "name"), Profile: str(row, "profile"),
		SHA256: str(report, "sha256"), Subjects: num(row, "count"), Independent: str(report, "distribution") == "independent-package",
		TeamSlug: str(team, "slug"), TeamName: str(team, "name"),
	}
}
func releaseBlocker(row object) string {
	if str(row, "status") != "ready" {
		return "发布包尚未生成"
	}
	report := obj(row, "report")
	hash := str(report, "sha256")
	if yes(report, "nonoka_ready") {
		hash = str(report, "nonoka_bundle_sha256")
	} else {
		if yes(report, "native_import_requires_compat_tool") {
			return "此版本需要专用兼容工具"
		}
		if num(row, "count") == 0 {
			return "空知识库不能替换本机库"
		}
	}
	if !releaseHash.MatchString(hash) {
		return "缺少有效的发布包校验值"
	}
	return ""
}
func (a *nativeApp) applyRelease(row object) {
	svc, server := a.svc, a.api.server
	input := releasePackage(row, a.team)
	var result NonokaApplyResult
	if row != nil && releaseBlocker(row) != "" {
		a.toast(releaseBlocker(row))
		return
	}
	title := "切回个人库"
	if row != nil {
		title = "替换为 " + input.ReleaseName
	}
	a.confirm(title, "请先退出 Nonoka X。当前知识库和本机改动将先保存到本机，再切换工作库。", func() {
		a.run("正在切换知识库", func() error {
			var err error
			report := obj(row, "report")
			switch {
			case row == nil:
				result, err = svc.SwitchNonokaSlot("personal")
			case yes(report, "nonoka_ready"):
				result, err = svc.ApplyNonokaRelease(server, input.ReleaseID, str(report, "nonoka_bundle_sha256"), "")
			default:
				result, err = svc.ApplyNonokaPackage(server, input)
			}
			return err
		}, func() {
			a.releases.local = result.Status
			a.showLocalResult(result)
			a.toast("已切换到 " + result.Status.ActiveLabel)
		})
	})
}

func (a *nativeApp) downloadRelease(row object, bundle bool) {
	api := a.api
	input := releasePackage(row, a.team)
	endpoint, hash := "download", input.SHA256
	if input.Independent {
		endpoint = "package"
	}
	if bundle {
		endpoint = "nonoka-bundle"
		hash = str(obj(row, "report"), "nonoka_bundle_sha256")
	}
	if !releaseHash.MatchString(hash) {
		a.fail(errors.New("缺少有效的发布包校验值"))
		return
	}
	var saved string
	a.run("正在下载并校验", func() error {
		data, name, err := api.download("/releases/" + url.PathEscape(input.ReleaseID) + "/" + endpoint)
		if err != nil {
			return err
		}
		if !strings.EqualFold(sha256Hex(data), hash) {
			return errors.New("发布包校验失败，未保存文件")
		}
		saved, err = a.svc.SaveDownload(name, data)
		return err
	}, func() {
		if saved != "" {
			a.toast("已保存到 " + saved)
		}
	})
}

func (a *nativeApp) checkPackage() {
	a.releases.checked = ""
	var digest string
	a.run("正在核对团队包", func() error {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "选择本机团队包", Filters: []mygo.FileFilter{{Name: "团队包", Extensions: []string{"zip"}}}})
		if err != nil || len(paths) == 0 {
			return err
		}
		f, err := os.Open(paths[0])
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if info.Size() > 30<<20 || !info.Mode().IsRegular() {
			return errors.New("请选择 30 MB 以内的团队包")
		}
		data, err := io.ReadAll(io.LimitReader(f, (30<<20)+1))
		if err != nil {
			return err
		}
		if int64(len(data)) != info.Size() {
			return errors.New("读取期间文件大小发生变化，请重新选择")
		}
		digest = sha256Hex(data)
		return nil
	}, func() {
		if digest == "" {
			return
		}
		a.releases.checked = digest
	})
}

func (r *releaseState) packageMatch() string {
	message := "未匹配近期发布记录，请先核实出处"
	for _, item := range r.history {
		input := releasePackage(item, nil)
		if input.Independent && str(item, "status") == "ready" && strings.EqualFold(r.checked, input.SHA256) {
			if yes(item, "current") {
				return "与当前版本一致 · " + input.ReleaseName
			}
			message = "历史版本 · " + input.ReleaseName
		}
	}
	return message
}
