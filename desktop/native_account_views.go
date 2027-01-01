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
	ui.Text(c, label).FontSize(13).FontWeight(500)
	return ui.TextInput(c.Key(label), v).Label(label).Placeholder(hint).FillWidth().Height(38)
}

// Give forms a comfortable line length and keep data tables full width.
func accountForm(c *ui.Context, body func()) {
	ui.Column(c).FillWidth().MaxWidth(660).Padding(20).Gap(12).Radius(12).
		Background(paper).Border(1, rule).Children(body)
}

func accountTable(c *ui.Context, body func()) {
	ui.Column(c).FillWidth().Background(paper).Border(1, rule).Radius(12).
		Gap(1).Dividers(1, rule).Children(body)
}

func accountLine(c *ui.Context, body func()) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Padding(12, 16).Children(body)
}

func accountRowAction(c *ui.Context, label string) bool {
	return ui.Button(c, label).FontSize(13).Padding(6, 8).MinHeight(32).Clicked()
}

func accountHeader(c *ui.Context, body func()) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Padding(10, 16).
		Background(c.Theme().SurfaceHover).FontSize(13).TextColor(c.Theme().TextMuted).Children(body)
}

func accountTitle(c *ui.Context, name string) ui.Element {
	return ui.Text(c, name).FontWeight(600).MaxLines(2).Tooltip(name)
}

func accountCaption(c *ui.Context, text string) ui.Element {
	return ui.Text(c, text).FontSize(13).TextColor(c.Theme().TextMuted).SingleLine().Tooltip(text)
}

func accountStateText(c *ui.Context, title string, ok bool) ui.Element {
	color := c.Theme().TextMuted
	if ok {
		color = c.Theme().Success
	}
	return ui.Text(c, title).FontSize(13).TextColor(color)
}

func (a *nativeApp) viewAccount(c *ui.Context) {
	page(c, func() {
		switch a.route {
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

func (a *nativeApp) viewLoginDialog(c *ui.Context) {
	if !a.account.loginOpen {
		return
	}
	title := "登录"
	if a.user != nil {
		title = "管理员登录"
	}
	nativeDialog(c, title, 560, a.closeLogin, func() {
		_, h := c.Size()
		ui.Box(c).Height(1).Margin(0, -22).Background(rule)
		ui.Scroll(c).FillWidth().MaxHeight(h - 160).Shrink(1).Gap(20).Children(func() {
			a.loginView(c)
		})
	})
}

func loginTab(c *ui.Context, title string, selected bool) bool {
	b := ui.ButtonBase(c).Label(title).Height(52).AlignItems(ui.Center)
	b.Children(func() {
		label := ui.Text(c, title).FontSize(14).FontWeight(600).SingleLine().TextColor(c.Theme().TextMuted)
		if selected || b.Hovered() {
			label.TextColor(c.Theme().Accent)
		}
		if selected {
			ui.Box(c).Absolute().Bottom(0).Left(0).Right(0).Height(2).Background(c.Theme().Accent)
		}
	})
	return b.Clicked() && !selected
}

func loginField(c *ui.Context, label, hint string, value *string) ui.Element {
	var input ui.Element
	ui.Column(c.Key(label)).FillWidth().Gap(7).Children(func() {
		input = accountField(c, label, hint, value)
	})
	return input
}

func (a *nativeApp) loginView(c *ui.Context) {
	s := &a.account
	f := &s.login
	button := "登录"
	submit := false
	ready := s.ready && !s.connecting
	switch {
	case s.connecting:
		muted(c, "正在连接团队…")
	case !s.ready:
		if s.connectionError != "" {
			paragraph(c, s.connectionError)
		}
	case a.user != nil && !s.initialized:
		muted(c, "管理员尚未初始化")
		ready = false
	case a.user != nil && (!yes(a.team, "can_manage") || a.admin()):
		muted(c, "当前账号无需确认管理权限")
		ready = false
	case a.user != nil:
		accountCaption(c, "管理员账号  "+str(a.user, "username"))
		submit = loginField(c, "密码", "输入密码", &f.password).Password().AutoFocus().Submitted()
	default:
		ui.Row(c).Gap(24).FillWidth().Label("登录方式").Children(func() {
			ui.Box(c).Absolute().Bottom(0).Left(0).Right(0).Height(1).Background(rule)
			if loginTab(c, "账号登录", !f.register) {
				*f = loginFields{}
			}
			if loginTab(c, "注册账号", f.register) {
				*f = loginFields{register: true}
			}
		})
		loginField(c, "账号", "输入账号", &f.username).AutoFocus()
		hint := "输入密码"
		if f.register {
			hint = "至少 10 个字符"
			button = "注册"
		}
		submit = loginField(c, "密码", hint, &f.password).Password().Submitted()
		if f.register {
			submit = loginField(c, "团队口令", "输入团队口令", &f.invite).Submitted()
		}
	}
	ui.Row(c).FillWidth().Gap(8).Margin(4, 0, 0, 0).Children(func() {
		ui.Spacer(c)
		if ui.Button(c, "取消").Size(60, 38).Clicked() {
			a.closeLogin()
			return
		}
		if !s.ready && !s.connecting && ui.PrimaryButton(c, "重新连接").Height(38).Clicked() {
			a.connectAccount(true)
		}
		if ready && (ui.PrimaryButton(c, button).Size(60, 38).Clicked() || submit) {
			a.submitLogin()
		}
	})
}

func (a *nativeApp) loginRequest() (string, object, error) {
	s := &a.account.login
	name := strings.TrimSpace(s.username)
	path := "/auth/sign-in"
	if a.user != nil {
		if !yes(a.team, "can_manage") || a.admin() || !a.account.initialized {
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
	if !a.account.loginOpen || !a.account.ready || a.account.connecting || a.busy != "" {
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
	accountForm(c, func() {
		role := "个人账号"
		if a.team != nil {
			role = accountRole(a.user)
		}
		ui.Row(c).Gap(12).Children(func() {
			ui.Box(c).Size(42, 42).Radius(21).Center().Background(ui.Hex("#f8e8d8")).Children(func() {
				initial, _ := utf8.DecodeRuneInString(str(a.user, "name"))
				if initial != utf8.RuneError {
					ui.Text(c, strings.ToUpper(string(initial))).TextColor(c.Theme().Accent).Bold().FontSize(17)
				}
			})
			ui.Column(c).Grow(1).Gap(3).Children(func() {
				accountTitle(c, str(a.user, "name")).FontSize(16)
				accountCaption(c, str(a.user, "username")+" · "+role)
			})
			if action(c, "我的团队") {
				a.goTo("teams")
			}
		})
		ui.Row(c).Gap(12).AlignItems(ui.End).Children(func() {
			var submit bool
			ui.Column(c).Grow(1).Gap(8).Children(func() {
				submit = accountField(c, "昵称", "输入昵称", &s.nickname).Submitted()
			})
			if ui.PrimaryButton(c, "保存昵称").Height(38).Clicked() || submit {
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
		})
		ui.Box(c).Height(1).Background(rule).Margin(6, 0)
		heading(c, "修改密码")
		var enter bool
		ui.Row(c).Gap(16).Children(func() {
			ui.Column(c).Grow(1).Gap(8).Children(func() {
				accountField(c, "当前密码", "输入当前密码", &s.currentPassword).Password()
			})
			ui.Column(c).Grow(1).Gap(8).Children(func() {
				enter = accountField(c, "新密码", "至少 10 个字符", &s.password).Password().Submitted()
			})
		})
		bar(c, func() {
			muted(c, "修改后会退出此账号的所有登录会话。")
			ui.Spacer(c)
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
	accountForm(c, func() {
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
				accountTitle(c, str(team, "name")).Grow(1)
				if id == str(a.team, "id") {
					accountStateText(c, "当前团队", true)
					return
				}
				if action(c, "切换") {
					a.accountAction("/auth/switch", object{"team_id": id})
				}
			})
		}
		ui.Box(c).Height(1).Background(rule).Margin(6, 0)
		enter := accountField(c, "团队口令", "输入团队口令", &s.invite).Submitted()
		bar(c, func() {
			ui.Spacer(c)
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
	accountTable(c, func() {
		if len(a.account.notices) == 0 {
			accountLine(c, func() { muted(c, "暂时没有通知。") })
		}
		for _, n := range a.account.notices {
			accountLine(c.Key(str(n, "id")), func() {
				ui.Column(c).Grow(1).Gap(6).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if !yes(n, "read") {
							ui.Text(c, "未读").FontSize(13).TextColor(c.Theme().Accent).Bold()
						}
						muted(c, accountDate(n))
					})
					paragraph(c, str(n, "text"))
				})
				if id := str(n, "entry_id"); id != "" && accountRowAction(c, "查看词条") {
					a.goTo("review", id)
				}
			})
		}
	})
}
