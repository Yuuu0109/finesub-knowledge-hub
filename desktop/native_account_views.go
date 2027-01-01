package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

var (
	accountRegistration = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{2,63}$")
	accountCreation     = regexp.MustCompile("^[A-Za-z0-9_.-]{3,80}$")
	accountSlug         = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{1,48}$")
)

func validAccountValue(value string, least, most int) bool {
	n := utf8.RuneCountInString(strings.TrimSpace(value))
	return n >= least && n <= most
}

func accountField(c *ui.Context, label, hint string, v *string) ui.Element {
	ui.Text(c, label).Bold()
	return ui.TextInput(c.Key(label), v).Label(label).Placeholder(hint).FillWidth()
}

func (a *nativeApp) viewAccount(c *ui.Context) {
	page(c, func() {
		switch a.route {
		case "login":
			a.loginView(c)
		case "account":
			if a.user != nil {
				a.personalView(c)
			}
		case "teams":
			if a.user != nil {
				a.teamsView(c)
			}
		case "notices":
			if a.team != nil {
				a.noticesView(c)
			}
		case "settings":
			if a.admin() && a.team != nil {
				a.settingsView(c)
			}
		}
	})
}

func (a *nativeApp) loginView(c *ui.Context) {
	s := &a.account
	ui.Column(c).MaxWidth(420).FillWidth().Margin(16, ui.Auto).Children(func() {
		card(c, func() {
			if s.connecting {
				muted(c, "正在连接团队…")
				return
			}
			if !s.ready {
				if s.connectionError != "" {
					paragraph(c, s.connectionError)
				}
				if action(c, "重新连接") {
					a.connectAccount(true)
				}
				return
			}
			button := "登录"
			if a.user != nil {
				heading(c, "管理员登录")
				if !s.initialized {
					muted(c, "管理员尚未初始化")
					return
				}
				if !yes(a.team, "can_manage") || a.admin() {
					muted(c, "当前账号无需确认管理权限")
					return
				}
				muted(c, "管理员账号  "+str(a.user, "username"))
			} else {
				mode := 0
				if s.register {
					mode = 1
				}
				if ui.Segmented(c, &mode, "账号登录", "注册账号").Label("登录方式").Changed() {
					a.clearAccountForms()
					s.register = mode == 1
				}
				accountField(c, "账号", "输入账号", &s.username).AutoFocus()
			}
			hint := "输入密码"
			if s.register {
				hint = "至少 10 个字符"
				button = "注册"
			}
			submit := accountField(c, "密码", hint, &s.password).Password().Submitted()
			if s.register {
				submit = accountField(c, "团队口令", "输入团队口令", &s.invite).Submitted()
			}
			bar(c, func() {
				ui.Spacer(c)
				if action(c, "取消") {
					a.goTo("local")
					return
				}
				if primary(c, button) || submit {
					a.submitLogin()
				}
			})
		})
	})
}

func (a *nativeApp) loginRequest() (string, object, error) {
	s := &a.account
	name := strings.TrimSpace(s.username)
	path := "/auth/sign-in"
	if a.user != nil {
		if !yes(a.team, "can_manage") || a.admin() || !s.initialized {
			return "", nil, errors.New("当前账号没有团队管理权限")
		}
		name = str(a.user, "username")
		path = "/auth/login"
	}
	if !validAccountValue(name, 1, 80) || !validAccountValue(s.password, 1, 256) {
		return "", nil, errors.New("请输入账号和密码")
	}
	body := object{"username": name, "password": s.password}
	if a.user == nil && s.register {
		if !accountRegistration.MatchString(name) {
			return "", nil, errors.New("账号为 3 至 64 位，以字母或数字开头，可含点、下划线和连字符")
		}
		if !validAccountValue(s.password, 10, 256) {
			return "", nil, errors.New("密码至少 10 个字符")
		}
		if !validAccountValue(s.invite, 1, 128) {
			return "", nil, errors.New("请输入团队口令")
		}
		path = "/auth/register"
		body["invite"] = strings.TrimSpace(s.invite)
	}
	return path, body, nil
}

func (a *nativeApp) submitLogin() {
	if !a.account.ready || a.account.connecting || a.busy != "" {
		return
	}
	path, body, err := a.loginRequest()
	if err != nil {
		a.fail(err)
		return
	}
	a.accountAction(path, body)
}

func (a *nativeApp) personalView(c *ui.Context) {
	s := &a.account
	ui.Column(c).Gap(14).MaxWidth(560).FillWidth().Children(func() {
		card(c, func() {
			heading(c, str(a.user, "name"))
			role := "个人账号"
			if a.team != nil {
				role = accountRole(a.user)
			}
			muted(c, str(a.user, "username")+" · "+role)
			submit := accountField(c, "昵称", "输入昵称", &s.nickname).Submitted()
			bar(c, func() {
				if primary(c, "保存昵称") || submit {
					name := strings.TrimSpace(s.nickname)
					if !validAccountValue(name, 1, 80) {
						a.toast("请输入 1 至 80 个字符的昵称")
						return
					}
					a.invalidateAccountReads()
					var user object
					a.post("/auth/name", object{"name": name}, &user, func() {
						if str(user, "id") != str(a.user, "id") {
							return
						}
						s.nickname = str(user, "name")
						a.user["name"] = s.nickname
						for _, person := range a.people {
							if str(person, "id") == str(user, "id") {
								person["name"] = s.nickname
							}
						}
						a.toast("昵称已保存")
					})
				}
				if action(c, "我的团队") {
					a.goTo("teams")
				}
			})
		})
		card(c, func() {
			heading(c, "修改密码")
			accountField(c, "当前密码", "输入当前密码", &s.currentPassword).Password()
			enter := accountField(c, "新密码", "至少 10 个字符", &s.password).Password().Submitted()
			muted(c, "修改后会退出此账号的所有登录会话。")
			if primary(c, "修改密码并重新登录") || enter {
				if !validAccountValue(s.currentPassword, 1, 256) || !validAccountValue(s.password, 10, 256) {
					a.toast("请输入当前密码及 10 至 256 个字符的新密码")
					return
				}
				body := object{"current": s.currentPassword, "password": s.password}
				s.currentPassword, s.password = "", ""
				a.invalidateAccountReads()
				a.post("/auth/password", body, nil, func() { a.dropAccount(false, "密码已更新，请重新登录") })
			}
		})
	})
}

func (a *nativeApp) teamsView(c *ui.Context) {
	s := &a.account
	card(c, func() {
		bar(c, func() {
			heading(c, "已加入的团队")
			ui.Spacer(c)
			if action(c, "刷新团队列表") {
				a.revalidateAccount()
			}
		})
		if len(a.teams) == 0 {
			muted(c, "还没有加入团队")
		}
		for _, team := range a.teams {
			id := str(team, "id")
			bar(c.Key(id), func() {
				ui.Text(c, str(team, "name")).Grow(1).Bold()
				if id == str(a.team, "id") {
					muted(c, "当前团队")
					return
				}
				if action(c, "切换") {
					a.accountAction("/auth/switch", object{"team_id": id})
				}
			})
		}
	})
	card(c, func() {
		enter := accountField(c, "团队口令", "输入团队口令", &s.invite).Submitted()
		bar(c, func() {
			if primary(c, "加入团队") || enter {
				if !validAccountValue(s.invite, 1, 128) {
					a.toast("请输入团队口令")
					return
				}
				a.accountAction("/auth/join", object{"code": strings.TrimSpace(s.invite)})
			}
		})
	})
}

func (a *nativeApp) noticesView(c *ui.Context) {
	bar(c, func() {
		heading(c, fmt.Sprintf("%d 条未读", a.unreadCount()))
		ui.Spacer(c)
		if action(c, "刷新") {
			a.refreshNotices(false)
		}
		if action(c, "全部标为已读") {
			a.refreshNotices(true)
		}
	})
	if len(a.account.notices) == 0 {
		muted(c, "暂时没有通知。")
	}
	for _, notice := range a.account.notices {
		n := notice
		card(c.Key(str(n, "id")), func() {
			bar(c, func() {
				if !yes(n, "read") {
					ui.Text(c, "未读").Bold()
				}
				muted(c, accountDate(n))
				ui.Spacer(c)
				if id := str(n, "entry_id"); id != "" && action(c, "查看词条") {
					a.goTo("review", id)
				}
			})
			paragraph(c, str(n, "text"))
		})
	}
}
