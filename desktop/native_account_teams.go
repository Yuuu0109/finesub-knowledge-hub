package main

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func accountStrings(raw any) []string {
	if ids, ok := raw.([]string); ok {
		return slices.Clone(ids)
	}
	list, _ := raw.([]any)
	var ids []string
	for _, v := range list {
		if id, ok := v.(string); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

func sameAccountIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

func isDefaultTeam(team object) bool {
	return str(team, "id") == "default" || str(team, "slug") == "default"
}

func verifyAccountTeam(api teamAPI, original object, grants bool) error {
	var teams []object
	if err := api.call("GET", "/teams", nil, &teams); err != nil {
		return err
	}
	current := accountFind(teams, str(original, "id"))
	if current == nil || str(current, "name") != str(original, "name") || current["active"] != original["active"] ||
		str(current, "profile") != str(original, "profile") || current["current"] != original["current"] {
		return errors.New("团队信息已变化，请刷新列表后重新确认")
	}
	if grants && (current["admin_ids"] == nil || original["admin_ids"] == nil ||
		!sameAccountIDs(accountStrings(current["admin_ids"]), accountStrings(original["admin_ids"]))) {
		return errors.New("授权名单已变化，请刷新列表后重新确认")
	}
	return nil
}

func (a *nativeApp) managedTeamsView(c *ui.Context) {
	s := &a.account
	bar(c, func() {
		heading(c, "团队知识库")
		ui.Spacer(c)
		if action(c, "刷新团队列表") {
			a.loadAccountTab("teams", 1)
		}
		if action(c, "我的团队") {
			a.goTo("teams")
		}
		if primary(c, "新建团队") {
			s.edit, s.teamName, s.slug, s.teamProfile = "create", "", "", "finesub-0.9.0"
			s.target = nil
		}
	})
	const state, actions = 78, 260
	accountTable(c, func() {
		accountHeader(c, func() {
			ui.Text(c, "团队名称与标识").Grow(1)
			ui.Text(c, "状态").Width(state)
			ui.Text(c, "操作").Width(actions)
		})
		if len(s.managed) == 0 {
			accountLine(c, func() { muted(c, "暂无团队") })
		}
		for _, team := range s.managed {
			id := str(team, "id")
			accountLine(c.Key(id), func() {
				ui.Column(c).Grow(1).Gap(4).Children(func() {
					accountTitle(c, str(team, "name"))
					accountCaption(c, str(team, "slug")+" · "+a.accountProfileName(str(team, "profile")))
				})
				ui.Column(c).Width(state).Gap(4).Children(func() {
					if yes(team, "active") {
						accountStateText(c, "已启用", true)
					} else {
						accountStateText(c, "已停用", false)
					}
					if yes(team, "current") {
						muted(c, "当前团队")
					}
				})
				ui.Row(c).Width(actions).Gap(6).Wrap().Children(func() {
					if accountRowAction(c, "编辑") {
						s.edit, s.target = "update", team
						s.teamName, s.teamProfile = str(team, "name"), str(team, "profile")
					}
					if team["admin_ids"] != nil && accountRowAction(c, "分配管理员") {
						s.edit, s.target = "admins", team
						s.selected = accountStrings(team["admin_ids"])
					}
					if !isDefaultTeam(team) {
						label := "启用团队"
						if yes(team, "active") {
							label = "停用团队"
						}
						if accountRowAction(c, label) {
							a.askToggleTeam(team, label)
						}
					}
				})
			})
		}
	})
}

func (a *nativeApp) askToggleTeam(team object, label string) {
	if !a.accountSuper() || isDefaultTeam(team) {
		return
	}
	message := "启用后，原成员可重新进入该团队。"
	if yes(team, "active") {
		message = "停用后，所有成员将退出该团队，知识库和历史记录保留。"
		if yes(team, "current") {
			message += "你也将退出当前团队。"
		}
	}
	a.confirm(label, "「"+str(team, "name")+"」"+message, func() {
		if !a.accountSuper() {
			return
		}
		path := "/teams/" + url.PathEscape(str(team, "id"))
		body := object{"name": str(team, "name"), "profile": str(team, "profile"), "active": !yes(team, "active")}
		a.updateAccountSetting("PATCH", path, body, "团队状态已更新", func(api teamAPI) error { return verifyAccountTeam(api, team, false) })
	})
}

func (a *nativeApp) editTeamView(c *ui.Context) {
	s := &a.account
	accountForm(c, func() {
		switch s.edit {
		case "create":
			heading(c, "新建隔离团队")
			accountField(c, "团队标识", "例如 team-b", &s.slug)
		case "update":
			heading(c, "编辑团队 · "+str(s.target, "slug"))
		case "admins":
			accountTitle(c, "分配管理员 · "+str(s.target, "name")).FontSize(16)
			a.grantView(c)
		}
		if s.edit != "admins" {
			accountField(c, "团队名称", "输入团队名称", &s.teamName)
			a.accountProfileField(c, &s.teamProfile)
			if s.edit == "create" {
				muted(c, "创建后请切换到新团队生成团队口令。")
			}
		}
		bar(c, func() {
			ui.Spacer(c)
			if action(c, "取消") {
				s.edit = ""
				s.target = nil
				s.selected = nil
				return
			}
			if primary(c, map[string]string{"create": "创建团队", "update": "保存修改", "admins": "保存授权"}[s.edit]) {
				a.saveTeam()
			}
		})
	})
}

func (a *nativeApp) grantView(c *ui.Context) {
	s := &a.account
	muted(c, "从当前团队选择独立管理员。取消勾选会撤销其在目标团队的管理权。")
	visible := 0
	hidden := len(accountStrings(s.target["admin_ids"]))
	for _, person := range a.people {
		id := str(person, "id")
		if str(person, "role") != "admin" || !yes(person, "active") || yes(person, "is_super_admin") || id == str(a.user, "id") {
			continue
		}
		visible++
		if slices.Contains(accountStrings(s.target["admin_ids"]), id) {
			hidden--
		}
		checked := slices.Contains(s.selected, id)
		if ui.Checkbox(c.Key(id), &checked, str(person, "name")+" · "+str(person, "username")).Changed() {
			if checked {
				s.selected = append(s.selected, id)
			} else {
				s.selected = slices.DeleteFunc(s.selected, func(v string) bool { return v == id })
			}
		}
	}
	if visible == 0 {
		muted(c, "当前团队暂无可分配的独立管理员")
	}
	if hidden > 0 {
		muted(c, fmt.Sprintf("保留列表外的 %d 项授权。", hidden))
	}
	for _, id := range accountStrings(s.target["admin_ids"]) {
		if !slices.Contains(s.selected, id) {
			muted(c, "没有普通成员身份的管理员被撤销授权后，将无法进入该团队。")
			break
		}
	}
}

func (a *nativeApp) saveTeam() {
	if !a.accountSuper() {
		return
	}
	s := &a.account
	team := s.target
	path := "/teams/" + url.PathEscape(str(team, "id"))
	if s.edit == "admins" {
		if team["admin_ids"] == nil || sameAccountIDs(accountStrings(team["admin_ids"]), s.selected) {
			a.toast("请先调整管理员名单")
			return
		}
		if len(s.selected) > 100 {
			a.toast("每个团队最多可提交 100 个管理员授权")
			return
		}
		// Start with all grants, including those not shown in this team's picker.
		ids := append([]string{}, s.selected...)
		a.updateAccountSetting("PUT", path+"/admins", object{"user_ids": ids}, "管理员授权已保存", func(api teamAPI) error { return verifyAccountTeam(api, team, true) })
		return
	}
	name := strings.TrimSpace(s.teamName)
	if !validAccountValue(name, 1, 100) || s.teamProfile == "" {
		a.toast("请填写团队名称并选择兼容规则")
		return
	}
	body := object{"name": name, "profile": s.teamProfile}
	if s.edit == "create" {
		slug := strings.TrimSpace(s.slug)
		if !accountSlug.MatchString(slug) {
			a.toast("标识需为 2 至 49 位，以小写字母或数字开头，可含下划线和连字符")
			return
		}
		body["slug"] = slug
		a.updateAccountSetting("POST", "/teams", body, "团队知识库已创建", nil)
		return
	}
	if s.edit != "update" || team == nil {
		return
	}
	body["active"] = yes(team, "active")
	a.updateAccountSetting("PATCH", path, body, "团队设置已更新", func(api teamAPI) error { return verifyAccountTeam(api, team, false) })
}

var accountInviteStatus = map[string]string{"active": "可使用", "revoked": "已撤销", "expired": "已过期", "exhausted": "次数用尽"}

func (a *nativeApp) invitesView(c *ui.Context) {
	s := &a.account
	bar(c, func() {
		accountTitle(c, s.name).Grow(1)
		if action(c, "刷新团队口令") {
			a.loadAccountTab("invites", 1)
		}
		if primary(c, "创建团队口令") {
			s.edit, s.days, s.uses = "invite", "7", "1"
			s.permanent, s.unlimited = false, false
		}
	})
	const code, status, actions = 84, 94, 160
	accountTable(c, func() {
		accountHeader(c, func() {
			ui.Text(c, "团队口令").Width(code)
			ui.Text(c, "状态与次数").Width(status)
			ui.Text(c, "创建与有效期").Grow(1)
			ui.Text(c, "操作").Width(actions)
		})
		if len(s.invites) == 0 {
			accountLine(c, func() { muted(c, "暂无团队口令") })
		}
		for _, row := range s.invites {
			id, state := str(row, "id"), str(row, "status")
			accountLine(c.Key(id), func() {
				ui.Text(c, "••••"+str(row, "hint")).FontWeight(600).Width(code)
				limit, expiry := "不限", "永久有效"
				if row["max_uses"] != nil {
					limit = str(row, "max_uses")
				}
				if row["expires_at"] != nil {
					expiry = "有效期至 " + time.Unix(int64(num(row, "expires_at")), 0).Local().Format("2006-01-02 15:04")
				}
				owner := str(accountFind(a.people, str(row, "created_by")), "name")
				if owner == "" {
					owner = "管理员"
				}
				ui.Column(c).Width(status).Gap(4).Children(func() {
					accountStateText(c, accountInviteStatus[state], state == "active")
					accountCaption(c, str(row, "uses")+" / "+limit)
				})
				ui.Column(c).Grow(1).Gap(4).Children(func() {
					accountCaption(c, accountDate(row)+" · "+owner).TextColor(c.Theme().Text)
					accountCaption(c, expiry)
				})
				ui.Row(c).Width(actions).Gap(6).Wrap().Children(func() {
					if accountRowAction(c, "查看使用者") {
						s.target, s.edit = row, "uses"
					}
					if state == "active" && accountRowAction(c, "撤销") {
						a.confirm("撤销团队口令", "尾号 "+str(row, "hint")+" 的团队口令将立即失效，已加入的成员不受影响。", func() {
							a.updateAccountSetting("POST", "/team/invites/"+url.PathEscape(id)+"/revoke", object{}, "团队口令已撤销", nil)
						})
					}
				})
			})
		}
	})
}

func (a *nativeApp) inviteForm(c *ui.Context) {
	s := &a.account
	accountForm(c, func() {
		switch s.edit {
		case "uses":
			heading(c, "团队口令使用者")
			muted(c, "尾号 "+str(s.target, "hint")+" · 已使用 "+str(s.target, "uses")+" 次")
			members := rows(s.target, "members")
			if len(members) == 0 {
				muted(c, "暂无使用者")
			}
			for _, p := range members {
				ui.Text(c, str(p, "name"))
			}
			bar(c, func() {
				ui.Spacer(c)
				if action(c, "完成") {
					s.edit = ""
					s.target = nil
				}
			})
		case "code":
			heading(c, "团队口令已创建")
			textField(c, &s.code).FillWidth().Height(38).Label("团队口令").ReadOnly(true)
			muted(c, "完整团队口令只显示一次，请复制后再关闭。")
			bar(c, func() {
				ui.Spacer(c)
				if action(c, "完成") {
					s.edit = ""
					s.code = ""
					return
				}
				if primary(c, "复制团队口令") {
					mygo.Clipboard.WriteText(s.code)
					a.toast("已复制团队口令")
				}
			})
		case "invite":
			heading(c, "创建团队口令")
			accountField(c, "有效天数", "1 至 36500", &s.days).Disabled(s.permanent)
			ui.Checkbox(c, &s.permanent, "不限天数")
			accountField(c, "使用次数", "1 至 1000000", &s.uses).Disabled(s.unlimited)
			ui.Checkbox(c, &s.unlimited, "不限次数")
			bar(c, func() {
				ui.Spacer(c)
				if action(c, "取消") {
					s.edit = ""
					return
				}
				if primary(c, "生成团队口令") {
					a.createInvite()
				}
			})
		}
	})
}

func (a *nativeApp) createInvite() {
	if !a.admin() || a.team == nil {
		return
	}
	s := &a.account
	body := object{"days": nil, "max_uses": nil}
	if !s.permanent {
		days, err := strconv.Atoi(strings.TrimSpace(s.days))
		if err != nil || days < 1 || days > 36500 {
			a.toast("有效天数应为 1 至 36500")
			return
		}
		body["days"] = days
	}
	if !s.unlimited {
		uses, err := strconv.Atoi(strings.TrimSpace(s.uses))
		if err != nil || uses < 1 || uses > 1000000 {
			a.toast("使用次数应为 1 至 1000000")
			return
		}
		body["max_uses"] = uses
	}
	var row object
	a.post("/team/invites", body, &row, func() {
		s.code = str(row, "code")
		delete(row, "code")
		s.invites = append([]object{row}, s.invites...)
		s.edit = "code"
	})
}
