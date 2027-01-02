package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

func (a *nativeApp) accountSuper() bool {
	return a.admin() && a.team != nil && yes(a.user, "is_super_admin")
}

func (a *nativeApp) settingsView(c *ui.Context) {
	s := &a.account
	ui.Row(c).Wrap().Gap(8).Children(func() {
		for _, tab := range []struct{ id, name string }{{"knowledge", "知识库设置"}, {"members", "成员管理"}, {"invites", "团队口令管理"}, {"teams", "团队隔离"}, {"audit", "操作记录"}} {
			if tab.id == "teams" && !a.accountSuper() {
				continue
			}
			if sectionTab(c, tab.name, s.tab == tab.id) {
				a.loadAccountTab(tab.id, 1)
			}
		}
	})
	if s.edit != "" {
		switch s.edit {
		case "admin", "member":
			if a.accountSuper() {
				a.newAccountView(c)
			}
		case "invite", "code", "uses":
			a.inviteForm(c)
		case "create", "update", "admins":
			if a.accountSuper() {
				a.editTeamView(c)
			}
		}
		return
	}
	switch s.tab {
	case "knowledge":
		a.knowledgeSettings(c)
	case "members":
		a.membersView(c)
	case "invites":
		a.invitesView(c)
	case "teams":
		if a.accountSuper() {
			a.managedTeamsView(c)
		}
	case "audit":
		a.accountAudit(c)
	default:
		if action(c, "重新加载设置") {
			a.loadAccountTab("knowledge", 1)
		}
	}
}

func (a *nativeApp) accountProfileName(id string) string {
	if name := str(obj(obj(a.settings, "profiles"), id), "name"); name != "" {
		return name
	}
	return id
}

func (a *nativeApp) accountProfileField(c *ui.Context, id *string) {
	options := slices.Sorted(maps.Keys(obj(a.settings, "profiles")))
	names := make([]string, len(options))
	for i, key := range options {
		names[i] = a.accountProfileName(key)
	}
	name := a.accountProfileName(*id)
	ui.Text(c, "导出兼容规则").FontSize(13).FontWeight(500)
	if selectField(c, &name, names).Label("导出兼容规则").FillWidth().Height(38).Changed() {
		if i := slices.Index(names, name); i >= 0 {
			*id = options[i]
		}
	}
}

func (a *nativeApp) knowledgeSettings(c *ui.Context) {
	s := &a.account
	accountForm(c, func() {
		heading(c, "知识库与兼容设置")
		accountField(c, "知识库名称", "输入名称", &s.name)
		a.accountProfileField(c, &s.profile)
		if s.profile == "finesub-0.9.0" || s.profile == "finesub-0.10.0" {
			if slices.Contains(accountStrings(a.settings["native_profiles"]), s.profile) {
				muted(c, "已配置原生引擎，发布时在临时库校验。")
			} else {
				muted(c, "未配置对应原生引擎。可预审，暂不能批量确认或发布。")
			}
			muted(c, "仅分发独立包，不会覆盖个人库。历史风格请先用原生 migrate-style 核对。")
		}
		bar(c, func() {
			ui.Spacer(c)
			if primary(c, "保存设置") {
				if !validAccountValue(s.name, 1, 100) || s.profile == "" {
					a.toast("请填写知识库名称并选择兼容规则")
					return
				}
				a.updateAccountSetting("PUT", "/settings", object{"name": strings.TrimSpace(s.name), "profile": s.profile}, "知识库设置已保存", nil)
			}
		})
	})
}

func accountFind(items []object, id string) object {
	for _, item := range items {
		if str(item, "id") == id {
			return item
		}
	}
	return nil
}

func (a *nativeApp) membersView(c *ui.Context) {
	s := &a.account
	bar(c, func() {
		textField(c, &s.search).Grow(1).Label("搜索成员").Placeholder("搜索昵称或账号")
		if action(c, "刷新成员") {
			a.loadAccountTab("members", 1)
		}
		if a.accountSuper() {
			if action(c, "创建成员账号") {
				s.edit = "member"
			}
			if primary(c, "创建管理员账号") {
				s.edit = "admin"
			}
		}
	})
	q := strings.ToLower(strings.TrimSpace(s.search))
	var visible []object
	users := map[string]object{}
	for _, p := range a.people {
		// Without a global role, /users.active describes access to this
		// team. A suspended member can still have a valid personal account.
		if role := str(p, "role"); role == "admin" || role == "member" {
			users[str(p, "id")] = p
		}
	}
	for _, m := range s.members {
		if q == "" || strings.Contains(strings.ToLower(str(m, "name")+" "+str(m, "username")), q) {
			visible = append(visible, m)
		}
	}
	compact := contentWidth(c)-8 < 850
	actions, username := float32(284), float32(148)
	if compact {
		actions, username = 188, 96
	}
	if !a.accountSuper() {
		actions = 104
	}
	const role, state = 78, 96
	accountTable(c, func() {
		accountLine(c, func() {
			accountTitle(c, s.name).Grow(1)
			muted(c, fmt.Sprintf("%d 人", len(visible)))
		})
		accountHeader(c, func() {
			ui.Text(c, "成员").Grow(1)
			ui.Text(c, "账号").Width(username)
			ui.Text(c, "团队角色").Width(role)
			ui.Text(c, "状态").Width(state)
			ui.Text(c, "操作").Width(actions)
		})
		if len(visible) == 0 {
			accountLine(c, func() { muted(c, "暂无匹配的成员") })
		}
		for _, m := range visible {
			id := str(m, "id")
			status := "正常"
			if !yes(m, "account_active") {
				status = "账号已全局停用"
			} else if !yes(m, "active") {
				status = "已停用"
			}
			name := str(m, "name")
			if id == str(a.user, "id") {
				name += "（我）"
			}
			accountLine(c.Key(id), func() {
				ui.Column(c).Grow(1).Gap(5).Children(func() {
					accountTitle(c, name)
					if date := accountDate(object{"created_at": m["joined_at"]}); date != "" {
						accountCaption(c, date+" 加入").FontSize(12)
					}
				})
				accountCaption(c, str(m, "username")).Width(username).TextColor(c.Theme().Text)
				ui.Text(c, accountRole(m)).Width(role).FontSize(13)
				accountStateText(c, status, status == "正常").Width(state)
				ui.Row(c).Width(actions).Wrap().Gap(6).Children(func() {
					for _, op := range accountMemberActions(a.user, m, users[id]) {
						if accountRowAction(c, op.label) {
							a.askAccountChange(m, users[id], op)
						}
					}
				})
			})
		}
	})
}

type accountOperation struct{ kind, label string }

// A team role is not necessarily the account role. An author-only /users
// record intentionally omits account fields and must never allow global edits.
func accountMemberActions(me, member, account object) []accountOperation {
	if str(me, "role") != "admin" || str(me, "id") == str(member, "id") || yes(member, "is_super_admin") {
		return nil
	}
	var ops []accountOperation
	enabled := yes(member, "account_active") && account["active"] != false
	if enabled && str(member, "role") == "member" && yes(member, "has_membership") {
		label := "恢复成员"
		if yes(member, "active") {
			label = "停用成员"
		}
		ops = append(ops, accountOperation{"membership", label})
	}
	if !yes(me, "is_super_admin") {
		return ops
	}
	if enabled && yes(member, "active") {
		label := "设为管理员"
		if str(member, "role") == "admin" {
			label = "取消管理员"
		}
		ops = append(ops, accountOperation{"role", label})
	}
	active, ok := account["active"].(bool)
	role := str(account, "role")
	if ok && !yes(account, "is_super_admin") && str(member, "id") == str(account, "id") &&
		str(account, "username") != "" && str(account, "username") == str(member, "username") &&
		(role == "member" || role == "admin") && member["account_active"] == active {
		label := "全局恢复账号"
		if active {
			label = "全局停用账号"
		}
		ops = append(ops, accountOperation{"global", label})
	}
	return ops
}

func verifyGlobalAccount(api teamAPI, me, m, account object) error {
	var users, members []object
	if err := api.call("GET", "/users", nil, &users); err != nil {
		return err
	}
	if err := api.call("GET", "/team/members", nil, &members); err != nil {
		return err
	}
	id := str(m, "id")
	latest, who := accountFind(members, id), accountFind(users, id)
	for _, op := range accountMemberActions(me, latest, who) {
		if op.kind == "global" && str(who, "role") == str(account, "role") && who["active"] == account["active"] &&
			str(who, "username") == str(m, "username") && str(who, "name") == str(m, "name") {
			return nil
		}
	}
	return errors.New("账号信息或权限已变化，请刷新成员列表后重新确认")
}

func (a *nativeApp) askAccountChange(m, account object, op accountOperation) {
	me := a.user
	if !slices.Contains(accountMemberActions(me, m, account), op) {
		return
	}
	id := url.PathEscape(str(m, "id"))
	who := "「" + str(m, "name") + "」（" + str(m, "username") + "）"
	path := "/team/members/" + id
	body := object{"active": !yes(m, "active")}
	msg := who + " 在「" + str(a.team, "name") + "」的访问权限将改变，其他团队不受影响。"
	var verify func(teamAPI) error
	switch op.kind {
	case "role":
		role := "admin"
		msg = "确认在「" + str(a.team, "name") + "」将 " + who + " 设为管理员？"
		if str(m, "role") == "admin" {
			role = "member"
			msg = "确认取消 " + who + " 在当前团队的管理权限？"
			if !yes(m, "has_membership") {
				msg += "此账号没有普通成员身份，免职后将无法访问该团队。"
			}
		}
		path += "/role"
		body = object{"role": role}
	case "global":
		msg = "将恢复 " + who + " 在所有团队的登录权限。各团队单独停用的成员身份仍保持停用。"
		if yes(account, "active") {
			msg = "停用 " + who + " 将使其在所有团队的登录立即失效，恢复前无法重新登录。"
		}
		path = "/users/" + id
		body = object{"active": !yes(account, "active"), "role": str(account, "role")}
		verify = func(api teamAPI) error { return verifyGlobalAccount(api, me, m, account) }
	}
	a.confirm(op.label, msg, func() {
		if !slices.Contains(accountMemberActions(a.user, m, account), op) {
			return
		}
		a.updateAccountSetting("PATCH", path, body, "成员设置已更新", verify)
	})
}

func (a *nativeApp) newAccountView(c *ui.Context) {
	s := &a.account
	accountForm(c, func() {
		title := "创建成员账号"
		if s.edit == "admin" {
			title = "创建管理员账号"
		}
		heading(c, title)
		accountField(c, "账号", "3 至 80 位字母、数字、点、下划线或连字符", &s.username)
		accountField(c, "昵称", "输入昵称", &s.nickname)
		enter := accountField(c, "初始密码", "至少 10 个字符", &s.password).Password().Submitted()
		bar(c, func() {
			ui.Spacer(c)
			if action(c, "取消") {
				s.edit, s.nickname, s.username, s.password = "", "", "", ""
				return
			}
			if primary(c, "创建账号") || enter {
				name := strings.TrimSpace(s.username)
				if !accountCreation.MatchString(name) || !validAccountValue(s.nickname, 1, 80) || !validAccountValue(s.password, 10, 256) {
					a.toast("请核对账号格式、昵称和初始密码")
					return
				}
				body := object{"username": name, "name": strings.TrimSpace(s.nickname), "password": s.password, "role": s.edit}
				s.password = ""
				a.updateAccountSetting("POST", "/users", body, "账号已创建", nil)
			}
		})
	})
}

func (a *nativeApp) accountAudit(c *ui.Context) {
	s := &a.account
	bar(c, func() {
		muted(c, fmt.Sprintf("第 %d 页", s.auditPage))
		ui.Spacer(c)
		if secondaryButton(c, "上一页").Disabled(s.auditPage <= 1).Clicked() {
			a.loadAccountTab("audit", s.auditPage-1)
		}
		if secondaryButton(c, "下一页").Disabled(len(s.logs) < 50).Clicked() {
			a.loadAccountTab("audit", s.auditPage+1)
		}
	})
	accountTable(c, func() {
		if len(s.logs) == 0 {
			accountLine(c, func() { muted(c, "暂无操作记录") })
		}
		for _, log := range s.logs {
			panel := ui.Column(c.Key(str(log, "id"))).FillWidth().Gap(8).Padding(12, 16)
			expanded := ui.Local(panel, "expanded", func() bool { return false })
			panel.Children(func() {
				title := str(log, "action")
				if text := auditActionNames[title]; text != "" {
					title = text
				}
				detail := obj(log, "detail")
				var lines []string
				for _, key := range slices.Sorted(maps.Keys(detail)) {
					v := detail[key]
					value, ok := v.(string)
					if !ok {
						data, _ := json.Marshal(v)
						value = string(data)
					}
					lines = append(lines, key+"  "+value)
				}
				all := strings.Join(lines, "\n")
				long := utf8.RuneCountInString(all) > 42 || strings.Count(all, "\n") > 1
				ui.Row(c).FillWidth().Gap(14).AlignItems(ui.Center).Children(func() {
					accountTitle(c, title).MaxWidth(240)
					accountCaption(c, str(log, "actor")).Grow(1)
					muted(c, accountDate(log))
					if long {
						button := "展开详情"
						if *expanded {
							button = "收起详情"
						}
						if accountRowAction(c, button) {
							*expanded = !*expanded
						}
					}
				})
				if all != "" {
					if long && !*expanded {
						ui.Text(c, all).FontSize(13).TextColor(c.Theme().TextMuted).MaxLines(2).FillWidth()
					} else {
						paragraph(c, all)
					}
				}
			})
		}
	})
}

var auditActionNames = map[string]string{
	"auth.login":                "登录",
	"auth.password":             "修改密码",
	"account.register":          "注册个人账号",
	"access.name":               "修改昵称",
	"user.create":               "创建账号",
	"user.update":               "调整账号",
	"settings.update":           "更新设置",
	"team.create":               "创建团队",
	"team.update":               "更新团队",
	"team.admins":               "调整团队管理员",
	"team.member.role":          "调整成员角色",
	"team.legacy_grant.archive": "归档已失效的旧管理员授权",
	"member.update":             "调整成员状态",
	"invite.create":             "创建团队口令",
	"invite.redeem":             "使用团队口令加入团队",
	"invite.revoke":             "撤销团队口令",
	"nonoka.download":           "下载 Nonoka 包",
	"merge.create":              "新建汇总任务",
	"merge.source.add":          "上传汇总资料",
	"merge.index":               "整理汇总资料",
	"merge.proposal":            "提交模型提案",
	"merge.split":               "按来源拆分词条",
	"merge.commit":              "提交汇总结果",
	"import.upload":             "上传知识",
	"import.confirm":            "确认导入",
	"entry.revise":              "修订正文",
	"entry.assign":              "分配审核",
	"review.record":             "提交审核记录",
	"quick.vote":                "快速回答",
	"quick.undo":                "撤回回答",
	"quick.reopen":              "收到新异议，重新待审",
	"quick.bulk":                "批量确认",
	"quick.edit":                "修改后确认",
	"contribution.submit":       "提交改动",
	"contribution.baseline":     "接入历史正式版本",
	"team.download":             "下载团队包",
	"review.resolve":            "处理成员意见",
	"review.decide":             "管理员确认处理结果",
	"release.request":           "创建发布任务",
	"release.complete":          "完成发布",
	"release.compensate":        "按历史版本生成补偿修订",
	"release.download":          "下载发布包",
	"job.retry":                 "重试后台任务",
}
