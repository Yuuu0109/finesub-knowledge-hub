package main

import (
	"embed"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

//go:embed artwork/*.svg artwork/icon.png
var artwork embed.FS

func graphic(name string) []byte {
	data, err := artwork.ReadFile("artwork/" + name)
	if err != nil {
		panic(err)
	}
	return data
}

var logo, logoErr = ui.DecodeBitmap(graphic("icon.png"))
var symbols = map[string]*ui.SVG{}

func symbol(c *ui.Context, name string, size float32) {
	if symbols[name] == nil {
		symbols[name] = ui.MustParseSVG(graphic(name + ".svg"))
	}
	ui.Icon(c, symbols[name]).FontSize(size)
}

func heading(c *ui.Context, s string)      { ui.Text(c, s).Font(displayFont).FontSize(16).FontWeight(600) }
func muted(c *ui.Context, s string)        { ui.Text(c, s).FontSize(13).TextColor(c.Theme().TextMuted) }
func paragraph(c *ui.Context, s string)    { ui.Text(c, s).Selectable().FillWidth() }
func action(c *ui.Context, s string) bool  { return secondaryButton(c, s).Clicked() }
func primary(c *ui.Context, s string) bool { return primaryButton(c, s).Clicked() }
func bar(c *ui.Context, children func()) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(children)
}
func card(c *ui.Context, children func()) {
	panel(c).FillWidth().Padding(16).Gap(10).Children(children)
}
func page(c *ui.Context, children func()) {
	ui.Scroll(c).FillWidth().Grow(1).Gap(14).Padding(1, 8, 10, 0).Children(children)
}

// Share the actual shell dimensions with split panes and responsive toolbars.
func shellSize(c *ui.Context) (sidebar, inset float32) {
	w, _ := c.Size()
	switch {
	case w < 1000:
		return 184, 16
	case w < 1160:
		return 196, 20
	case w <= 1250:
		return 208, 24
	default:
		return 224, 24
	}
}

func contentWidth(c *ui.Context) float32 {
	w, _ := c.Size()
	sidebar, inset := shellSize(c)
	return max(0, w-sidebar-2*inset)
}

func sectionTab(c *ui.Context, title string, selected bool) bool {
	b := compactControl(flatButton(c, title))
	if selected {
		b.Background(paper).Border(1, rule).TextColor(c.Theme().Accent)
	}
	b.Children(func() {
		text := ui.Text(c, title).SingleLine()
		if selected {
			text.FontWeight(600)
		}
	})
	return b.Clicked() && !selected
}

func flatButton(c *ui.Context, title string) ui.Element {
	b := ui.ButtonBase(c).Label(title).AlignItems(ui.Center).Radius(c.Theme().Radius).Gap(9).TextColor(inkSecondary)
	if b.Pressed() {
		b.Background(c.Theme().SurfacePressed)
	} else if b.Hovered() {
		b.Background(c.Theme().SurfaceHover).TextColor(c.Theme().Text)
	}
	return b
}
func (a *nativeApp) titleBar(c *ui.Context) {
	_, inset := shellSize(c)
	ui.Row(c).Height(42).Shrink(0).FillWidth().AlignItems(ui.Center).Background(sidebarColor).Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Height(42).Padding(0, inset).AlignItems(ui.Center).Gap(8).DragWindow().Children(func() {
			ui.Spacer(c)
			if a.team != nil {
				ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(c.Theme().Success)
				ui.Text(c, "已连接").FontSize(12).TextColor(c.Theme().Success).Tooltip(str(a.team, "name"))
			}
		})
		maxed := a.win != nil && a.win.IsMaximized()
		controls := []struct{ title, icon string }{{"最小化", "minus"}, {"最大化", "square"}, {"关闭窗口", "x"}}
		if maxed {
			controls[1].title, controls[1].icon = "还原", "copy"
		}
		for i, item := range controls {
			b := flatButton(c, item.title).Size(46, 42).Center().Radius(0)
			if i == 1 {
				b.MaximizeButton()
			}
			if i == 2 && b.Hovered() {
				b.Background(c.Theme().Danger).TextColor(paper)
			}
			b.Children(func() { symbol(c, item.icon, 16) }).OnClick(func() {
				if a.win == nil {
					return
				}
				switch i {
				case 0:
					a.win.Minimize()
				case 1:
					if maxed {
						a.win.Unmaximize()
					} else {
						a.win.Maximize()
					}
				case 2:
					a.win.Close()
				}
			})
		}
	})
}
func activeSection(route string) string {
	switch route {
	case "mine", "streamer", "review", "quick":
		return "entries"
	case "merge", "imports":
		return "contribute"
	}
	return route
}
func (a *nativeApp) nav(c *ui.Context, route, icon, title string) {
	a.sidebarItem(c, route, icon, title).FillWidth().OnClick(func() { a.goTo(route) })
}

func (a *nativeApp) sidebarItem(c *ui.Context, key, icon, title string) ui.Element {
	selected := activeSection(a.route) == key
	switchTeam := key == "teams" && a.team != nil
	b := flatButton(c.Key(key), title).Justify(ui.Start).Height(44).Shrink(0).Padding(0, 14).Gap(10).FontWeight(500)
	if switchTeam {
		b.Label("切换团队").Tooltip("切换团队 · " + title)
	}
	if selected {
		b.Background(paper).Border(1, rule).TextColor(c.Theme().Accent).FontWeight(600)
	} else if b.Hovered() {
		b.Background(paper.Alpha(0.53)).TextColor(c.Theme().Text)
	}
	b.Children(func() {
		ui.Box(c).Size(20, 20).Center().Shrink(0).Children(func() { symbol(c, icon, 20) })
		t := ui.Text(c, title).SingleLine().Grow(1).MinWidth(0)
		if selected {
			t.TextColor(c.Theme().AccentPressed)
		}
		if switchTeam {
			ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() { symbol(c, "arrow-right-left", 16) })
		}
	})
	return b
}

func (a *nativeApp) sidebar(c *ui.Context) {
	width, _ := shellSize(c)
	inset := float32(12)
	if width == 224 {
		inset = 14
	}
	ui.Column(c).Width(width).Shrink(0).FillHeight().Padding(0, inset).Background(sidebarColor).BorderWidth(0, 1, 0, 0).BorderColor(rule).Children(func() {
		ui.Column(c).Height(104).Shrink(0).Justify(ui.Center).DragWindow().Children(func() {
			flatButton(c, "FineSub Knowledge Hub").Justify(ui.Start).Padding(0, 7).FillWidth().Height(64).Children(func() {
				if logoErr == nil {
					ui.Image(c, logo).Size(46, 46).Shrink(0)
				}
				ui.Column(c).Gap(2).Children(func() {
					ui.Text(c, "FineSub").Font(displayFont).FontWeight(600).FontSize(20).TextColor(c.Theme().Text)
					ui.Text(c, "Knowledge Hub").SingleLine().FontSize(12).TextColor(c.Theme().TextMuted)
				})
			}).OnClick(func() { a.goTo("local") })
		})
		ui.Scroll(c).FillWidth().Grow(1).Gap(5).Children(func() {
			a.nav(c, "local", "monitor", "我的知识库")
			a.nav(c, "local/edit", "pencil", "编辑知识库")
			if a.team != nil {
				a.nav(c, "entries", "book-open", "团队知识库")
				a.nav(c, "contribute", "merge", "整理与合并")
				a.nav(c, "releases", "download", "共享与同步")
			}
		})
		a.sidebarFooter(c)
	})
}

func (a *nativeApp) sidebarFooter(c *ui.Context) {
	ui.Row(c.Key("profile")).FillWidth().Shrink(0).AlignItems(ui.Center).Gap(4).Padding(10, 0, 12, 0).Children(func() {
		a.accountButton(c)
		a.sidebarUpdate(c)
	})
}

func (a *nativeApp) accountButton(c *ui.Context) {
	name, role := "未登录", ""
	if a.user != nil {
		name = strings.TrimSpace(str(a.user, "name"))
		if name == "" {
			name = str(a.user, "username")
		}
		if name == "" {
			name = "用户"
		}
		role = "个人账号"
		if a.team != nil {
			role = accountRole(a.user)
		}
	}
	b := flatButton(c, "用户菜单").Grow(1).MinWidth(0).Height(54).Gap(9).Padding(0, 6).Disabled(a.busy != "")
	open := ui.Local(b, "open", func() bool { return false })
	if b.Clicked() {
		*open = !*open
	}
	if *open {
		b.Background(paper)
	} else if b.Hovered() {
		b.Background(paper.Alpha(0.53))
	}
	b.Expanded(*open).Children(func() {
		ui.Box(c).Size(34, 34).Shrink(0).Radius(17).Center().Background(avatarColor).TextColor(c.Theme().AccentHover).Children(func() {
			if a.user == nil {
				symbol(c, "user-round", 19)
				return
			}
			initial, _ := utf8.DecodeRuneInString(name)
			ui.Text(c, strings.ToUpper(string(initial))).FontSize(14).FontWeight(600)
		})
		ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, name).FontSize(13).FontWeight(600).TextColor(c.Theme().Text).SingleLine().Tooltip(name)
			if role != "" {
				ui.Text(c, role).FontSize(12).TextColor(c.Theme().TextMuted).SingleLine()
			}
		})
		if a.updates.info == nil {
			chevron := ui.Box(c).Size(18, 18).Shrink(0).Center().TextColor(c.Theme().TextMuted)
			if *open {
				chevron.Rotate(180)
			}
			chevron.Children(func() { symbol(c, "chevron-up", 16) })
		}
	})
	ui.PopoverBase(c, b, open, func(panel ui.Element) {
		panel.Width(218).Margin(6, 0, 0, 0).Padding(6).Gap(2).Radius(13).Background(paper).
			Border(1, rule).Shadow(0, 4, 16, 0, warmTheme.Text.Alpha(0.14)).FocusGroup(ui.Vertical)
		a.userMenu(c, open)
	})
}

func (a *nativeApp) userMenu(c *ui.Context, open *bool) {
	item := func(key, icon, title string, run func()) ui.Element {
		b := a.sidebarItem(c, key, icon, title).FillWidth().Height(40).Padding(0, 10).FontSize(13)
		if b.Hovered() {
			b.Background(c.Theme().SurfaceHover)
		}
		return b.OnClick(func() {
			*open = false
			run()
		})
	}
	if a.user == nil {
		item("login", "user-round", "登录", a.openLogin).AutoFocus()
	} else {
		name := str(a.team, "name")
		if name == "" {
			name = "加入团队"
		}
		item("teams", "users", name, func() { a.goTo("teams") }).AutoFocus()
		if a.team != nil && a.admin() {
			item("settings", "shield-check", "管理设置", func() { a.goTo("settings") })
		} else if yes(a.team, "can_manage") {
			item("admin-login", "shield-check", "管理员登录", a.openLogin)
		}
	}
	item("config", "sliders-horizontal", localConfigPanel, a.openLocalConfig)
	if a.user != nil {
		item("account", "user-round", "账号设置", func() { a.goTo("account") })
		title := "退出账号"
		if a.admin() {
			title = "退出管理员登录"
		}
		item("sign-out", "log-out", title, a.signOut)
	}
}

func (a *nativeApp) topBar(c *ui.Context) {
	a.searchFocused = false
	_, inset := shellSize(c)
	compact := contentWidth(c) < 850
	list := a.route == "entries" || a.route == "mine"
	gap := float32(12)
	if compact && list {
		gap = 6
	}
	ui.Row(c).FillWidth().Height(61).Shrink(0).Padding(0, inset).AlignItems(ui.Center).Background(paper).Gap(gap).Children(func() {
		title := routeTitles[a.route]
		if list {
			title = routeTitles["entries"]
		}
		ui.Text(c, title).FontWeight(500).SingleLine().Shrink(0)
		if a.route == "local/edit" {
			a.editorPicker(c)
		} else if list {
			a.reviewLibraryTabs(c)
		}
		ui.Spacer(c)
		if list {
			if action(c, "提交改动") {
				a.goTo("contribute")
			}
			if action(c, "改动审核") {
				a.goTo("quick")
			}
		}
		if a.user != nil && a.team != nil {
			if !list && a.route != "local/edit" {
				size := float32(300)
				if compact {
					size = 224
				}
				a.teamSearchField(c, size)
			}
			flatButton(c, "查看通知").Tooltip("查看通知").Height(34).Padding(0, 6).Gap(4).Children(func() {
				symbol(c, "bell", 18)
				if unread := a.unreadCount(); unread > 0 {
					ui.Text(c, fmt.Sprint(unread)).TextColor(c.Theme().Accent).FontWeight(600)
				}
			}).OnClick(func() { a.goTo("notices") })
		}
	})
	ui.Box(c).Height(1).Shrink(0).FillWidth().Background(rule)
}

func (a *nativeApp) teamSearchField(c *ui.Context, width float32) {
	ui.Box(c).Width(width).Height(38).MinWidth(176).Shrink(1).Children(func() {
		input := textField(c, &a.search).Label("搜索知识库").Placeholder("搜索知识库").Fill().Padding(0, 54, 0, 36)
		ui.Box(c).Absolute().Left(12).Top(0).Bottom(0).Center().TextColor(c.Theme().TextMuted).PassThrough().Children(func() {
			symbol(c, "search", 16)
		})
		ui.Text(c, "Ctrl K").Absolute().Right(12).Top(8).Height(22).Padding(2, 5).Radius(4).Border(1, rule).FontSize(12).TextColor(c.Theme().TextMuted).PassThrough()
		if c.Shortcut(ui.Cmd, ui.KeyK) {
			input.Focus()
		}
		a.searchFocused = input.Focused()
		if input.Submitted() {
			a.searchTeam()
		}
	})
}

func (a *nativeApp) view(c *ui.Context) {
	c.SetTheme(warmTheme)
	_, inset := shellSize(c)
	ui.Row(c).Fill().Background(warmTheme.Background).FontFeatures("tnum").Children(func() {
		a.sidebar(c)
		ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			a.titleBar(c)
			a.topBar(c)
			ui.Column(c.Key(a.route + "/" + a.param)).FillWidth().Grow(1).Gap(12).Padding(inset).Children(func() {
				switch a.route {
				case "local", "config":
					a.viewLocal(c)
				case "local/edit":
					a.viewEditor(c)
				case "entries", "mine", "quick", "review", "streamer":
					a.viewReview(c)
				case "contribute", "merge", "imports":
					a.viewIngest(c)
				case "releases":
					a.viewReleases(c)
				default:
					a.viewAccount(c)
				}
			})
		})
	})
	a.viewLocalOverlay(c)
	a.viewLoginDialog(c)
	a.viewUpdate(c)
	if ask := a.dialog; ask.yes != nil {
		nativeDialog(c, ask.title, 510, func() { a.dialog = confirmation{} }, func() {
			ui.Scroll(c).MaxHeight(300).Shrink(1).Children(func() { paragraph(c, ask.body) })
			bar(c, func() {
				ui.Spacer(c)
				if standardControl(secondaryButton(c, "取消")).AutoFocus().Clicked() {
					a.dialog = confirmation{}
				}
				if standardControl(primaryButton(c, "确认")).Clicked() {
					a.dialog = confirmation{}
					ask.yes()
				}
			})
		})
	}
	// The update dialog already blocks input and shows download progress.
	if a.updates.open && a.updates.installing {
		return
	}
	if a.busy != "" || a.message != "" && time.Now().Before(a.messageUntil) {
		ui.Overlay(c, func() {
			w, h := c.Size()
			msg := a.message
			bg := warmTheme.Text
			if a.busy != "" {
				msg = a.busy + "…"
			} else {
				c.After(time.Until(a.messageUntil))
				if a.problem {
					bg = warmTheme.Danger
				}
			}
			if a.busy != "" {
				ui.Box(c.Key("working")).Absolute().Left(0).Top(0).Width(w).Height(h).Modal()
			}
			ui.Box(c).PassThrough().Absolute().Left(0).Top(8).Width(w).AlignItems(ui.Center).Children(func() {
				ui.Text(c, msg).MaxWidth(min(w-80, 620)).MaxLines(6).TextColor(paper).Padding(9, 16).Radius(8).Background(bg)
			})
		})
	}
}

func nativeDialog(c *ui.Context, title string, width float32, close func(), content func()) {
	w, h := c.Size()
	ui.Overlay(c, func() {
		backdrop := ui.Box(c.Key("dialog:" + title)).Absolute().Left(0).Top(0).Bottom(0).Right(0).Modal().Center().Background(c.Theme().Text.Alpha(0.32))
		if close != nil && backdrop.OverlayShortcut(0, ui.KeyEscape) {
			close()
			return
		}
		backdrop.Children(func() {
			ui.Column(c).Role(ui.RoleDialog).Label(title).Padding(22).Gap(16).Width(min(w-48, width)).MaxHeight(h - 48).Background(paper).Radius(18).Children(func() {
				ui.Text(c, title).Font(displayFont).FontSize(16).FontWeight(600).SingleLine().Margin(0, 36, 0, 0)
				if close != nil {
					flatButton(c, "关闭").Tooltip("关闭").Absolute().Top(14).Right(16).Size(36, 36).Center().Children(func() {
						symbol(c, "x", 18)
					}).OnClick(close)
				}
				content()
			})
		})
	})
}
