package main

import (
	"embed"
	"fmt"
	"time"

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

var (
	paper        = ui.Hex("#fffefa")
	sidebarColor = ui.Hex("#f0ece5")
	rule         = ui.Hex("#e7e1d8")
	warmTheme    = func() *ui.Theme {
		t := ui.LightTheme()
		t.Background, t.Surface, t.SurfaceHover, t.SurfacePressed = ui.Hex("#f6f4f0"), paper, ui.Hex("#eee9e1"), ui.Hex("#e7e1d8")
		t.Border, t.Text, t.TextMuted = ui.Hex("#d5cabc"), ui.Hex("#2c2824"), ui.Hex("#756a60")
		t.Accent, t.AccentHover, t.AccentPressed = ui.Hex("#a4551b"), ui.Hex("#884318"), ui.Hex("#743715")
		t.Selection, t.Focus = ui.RGBA(207, 120, 45, 0.23), ui.RGBA(164, 85, 27, 0.65)
		t.Danger, t.Warning, t.Success = ui.Hex("#a8271c"), ui.Hex("#8a5a1a"), ui.Hex("#3f6b4f")
		t.Radius = 8
		return t
	}()
)

func heading(c *ui.Context, s string)      { ui.Text(c, s).FontSize(16).FontWeight(600) }
func muted(c *ui.Context, s string)        { ui.Text(c, s).FontSize(13).TextColor(c.Theme().TextMuted) }
func paragraph(c *ui.Context, s string)    { ui.Text(c, s).Selectable().FillWidth() }
func action(c *ui.Context, s string) bool  { return ui.Button(c, s).MinHeight(34).Clicked() }
func primary(c *ui.Context, s string) bool { return ui.PrimaryButton(c, s).MinHeight(34).Clicked() }
func bar(c *ui.Context, children func()) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Wrap().Children(children)
}
func card(c *ui.Context, children func()) {
	ui.Column(c).FillWidth().Padding(16).Gap(10).Radius(12).Background(paper).Border(1, rule).Children(children)
}
func page(c *ui.Context, children func()) {
	ui.Scroll(c).FillWidth().Grow(1).Gap(14).Padding(1, 8, 10, 1).Children(children)
}

func flatButton(c *ui.Context, title string) ui.Element {
	b := ui.ButtonBase(c).Label(title).AlignItems(ui.Center).Radius(7).Gap(9)
	if b.Hovered() {
		b.Background(ui.Hex("#e7e1d8"))
	}
	return b
}
func (a *nativeApp) titleBar(c *ui.Context) {
	ui.Row(c).Height(42).FillWidth().AlignItems(ui.Center).Background(sidebarColor).Children(func() {
		ui.Row(c).Grow(1).Height(42).Padding(0, 18).AlignItems(ui.Center).DragWindow().Children(func() {
			if a.team != nil {
				muted(c, "已连接  ·  "+str(a.team, "name"))
			}
		})
		if a.updates.info != nil || a.updates.installing {
			if action(c, a.updateLabel()) {
				a.updates.open = true
			}
		}
		flatButton(c, "本机配置").Height(32).Padding(0, 12).Disabled(a.busy != "").Children(func() {
			symbol(c, "sliders-horizontal", 16)
			ui.Text(c, "本机配置").FontSize(13)
		}).OnClick(a.openLocalConfig)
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
	b := flatButton(c.Key(route), title).FillWidth().Height(44).Padding(0, 13)
	selected := activeSection(a.route) == route
	if selected {
		b.Background(paper).TextColor(c.Theme().Accent)
	}
	b.Children(func() {
		symbol(c, icon, 19)
		t := ui.Text(c, title).SingleLine().Shrink(1)
		if selected {
			t.FontWeight(600)
		}
	}).OnClick(func() { a.goTo(route) })
}

func (a *nativeApp) sidebar(c *ui.Context) {
	w, _ := c.Size()
	width := float32(216)
	if w < 1080 {
		width = 190
	}
	ui.Column(c).Width(width).FillHeight().Padding(12, 12, 16, 12).Gap(6).Background(sidebarColor).Children(func() {
		flatButton(c, "FineSub Knowledge Hub").Padding(4, 7).FillWidth().Height(64).Children(func() {
			if logoErr == nil {
				ui.Image(c, logo).Size(44, 44)
			}
			ui.Column(c).Gap(2).Children(func() {
				ui.Text(c, "FineSub").Bold().FontSize(18)
				muted(c, "Knowledge Hub")
			})
		}).OnClick(func() { a.goTo("local") })
		ui.Scroll(c).FillWidth().Grow(1).Gap(5).Children(func() {
			a.nav(c, "local", "monitor", "我的知识库")
			a.nav(c, "local/edit", "pencil", "编辑知识库")
			if a.team != nil {
				ui.Box(c).Height(1).FillWidth().Background(c.Theme().Border)
				a.nav(c, "entries", "book-open", "团队知识库")
				a.nav(c, "contribute", "merge", "整理与合并")
				a.nav(c, "releases", "download", "共享与同步")
			}
		})
		if a.user != nil {
			if a.admin() {
				a.nav(c, "settings", "shield-check", "管理设置")
			}
			name := str(a.team, "name")
			if name == "" {
				name = "加入团队"
			}
			a.nav(c, "teams", "arrow-right-left", name)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				flatButton(c, "账号设置").Grow(1).Shrink(1).Height(42).Padding(0, 12).Children(func() {
					symbol(c, "users", 17)
					ui.Text(c, str(a.user, "name")).SingleLine().Shrink(1)
				}).OnClick(func() {
					if a.canLeave() {
						a.goTo("account")
					}
				})
				title := "退出账号"
				if a.admin() {
					title = "退出管理员登录"
				}
				flatButton(c, title).Tooltip(title).Size(36, 36).Center().Children(func() { symbol(c, "log-out", 17) }).OnClick(a.signOut)
			})
		}
		ui.Text(c, "v"+version).FontSize(12).TextColor(c.Theme().TextMuted).Padding(3, 13)
	})
}

func (a *nativeApp) topBar(c *ui.Context) {
	a.searchFocused = false
	ui.Row(c).FillWidth().Height(62).Padding(0, 22).AlignItems(ui.Center).Background(paper).Gap(12).Children(func() {
		ui.Text(c, routeTitles[a.route]).FontSize(17).FontWeight(600)
		if a.route == "local/edit" {
			a.editorPicker(c)
		}
		ui.Spacer(c)
		if a.user == nil {
			if a.route != "login" && action(c, "登录") {
				a.goTo("login")
			}
			return
		}
		if a.team == nil {
			return
		}
		if !a.admin() && yes(a.team, "can_manage") && a.route != "login" && action(c, "管理员登录") {
			a.goTo("login")
		}
		if a.route != "entries" && a.route != "mine" && a.route != "local/edit" {
			input := ui.TextInput(c, &a.search).Placeholder("搜索知识库    Ctrl K").Label("搜索知识库").Width(190)
			if c.Shortcut(ui.Cmd, ui.KeyK) {
				input.Focus()
			}
			a.searchFocused = input.Focused()
			if input.Submitted() {
				a.searchTeam()
			}
		}
		flatButton(c, "查看通知").Tooltip("查看通知").Height(34).Padding(0, 8).Children(func() {
			symbol(c, "bell", 18)
			if unread := a.unreadCount(); unread > 0 {
				ui.Text(c, fmt.Sprint(unread)).TextColor(c.Theme().Accent).Bold()
			}
		}).OnClick(func() { a.goTo("notices") })
		role := "普通成员"
		if a.admin() {
			role = "团队管理员"
			if yes(a.user, "is_super_admin") {
				role = "超级管理员"
			}
		}
		muted(c, role)
	})
}
func (a *nativeApp) view(c *ui.Context) {
	c.SetTheme(warmTheme)
	ui.Column(c).Fill().Background(warmTheme.Background).Children(func() {
		a.titleBar(c)
		ui.Row(c).FillWidth().Grow(1).Children(func() {
			a.sidebar(c)
			ui.Column(c).Grow(1).FillHeight().Children(func() {
				a.topBar(c)
				ui.Column(c.Key(a.route + "/" + a.param)).FillWidth().Grow(1).Gap(14).Padding(22).Children(func() {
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
	})
	a.viewLocalOverlay(c)
	a.viewUpdate(c)
	if ask := a.dialog; ask.yes != nil {
		nativeDialog(c, ask.title, 510, func() { a.dialog = confirmation{} }, func() {
			ui.Scroll(c).MaxHeight(300).Shrink(1).Children(func() { paragraph(c, ask.body) })
			bar(c, func() {
				ui.Spacer(c)
				if ui.Button(c, "取消").AutoFocus().Clicked() {
					a.dialog = confirmation{}
				}
				if primary(c, "确认") {
					a.dialog = confirmation{}
					ask.yes()
				}
			})
		})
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
			ui.Box(c).PassThrough().Absolute().Left(0).Top(0).Width(w).Height(h - 24).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				ui.Text(c, msg).MaxWidth(w-80).MaxLines(6).TextColor(paper).Padding(10, 16).Radius(8).Background(bg)
			})
		})
	}
}

func nativeDialog(c *ui.Context, title string, width float32, close func(), content func()) {
	w, h := c.Size()
	ui.Overlay(c, func() {
		backdrop := ui.Box(c.Key("dialog:" + title)).Absolute().Left(0).Top(0).Bottom(0).Right(0).Modal().Center().Background(ui.RGBA(44, 40, 36, 0.32))
		if close != nil && backdrop.OverlayShortcut(0, ui.KeyEscape) {
			close()
			return
		}
		backdrop.Children(func() {
			ui.Column(c).Role(ui.RoleDialog).Label(title).Padding(22).Gap(16).Width(min(w-48, width)).MaxHeight(h - 48).Background(paper).Radius(16).Children(func() {
				heading(c, title)
				content()
			})
		})
	})
}
