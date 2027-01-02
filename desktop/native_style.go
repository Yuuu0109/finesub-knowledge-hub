package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// Keep the desktop palette and typography in sync with DESIGN.md. MyGo
// uses the bundled JetBrains Mono NL for monospace text and resolves the
// other families on the system, falling back per glyph for mixed scripts.
const (
	uiFont      = "Calibri, Segoe UI, Noto Sans SC, Source Han Sans SC, PingFang SC, Microsoft YaHei UI, Microsoft YaHei, Hiragino Sans GB, sans-serif"
	displayFont = uiFont
	monoFont    = "JetBrains Mono NL, JetBrains Mono, Consolas, Cascadia Mono, Noto Sans SC, Source Han Sans SC, PingFang SC, Microsoft YaHei UI, monospace"

	entrySize       = 14
	entryLineHeight = 1.9
	diffSize        = 12
	diffLineHeight  = 1.75
)

var (
	paper        = ui.Hex("#fffefa")
	surfaceSoft  = ui.Hex("#f9f7f3")
	sidebarColor = ui.Hex("#f0ece5")
	rule         = ui.Hex("#e7e1d8")
	inkSecondary = ui.Hex("#514a43")
	inkFaint     = ui.Hex("#807467")
	accentSoft   = ui.Hex("#fff4e8")
	avatarColor  = ui.Hex("#fbe4c9")
	accentMark   = ui.Hex("#cf782d")
	successSoft  = ui.Hex("#eef3ee")
	warningSoft  = ui.Hex("#fbf3e2")
	dangerSoft   = ui.Hex("#fcefec")

	warmTheme = func() *ui.Theme {
		t := ui.LightTheme()
		t.Font, t.FontSize, t.Radius = uiFont, 14, 8
		t.Background, t.Surface, t.SurfaceHover, t.SurfacePressed = ui.Hex("#f6f4f0"), paper, ui.Hex("#eee9e1"), rule
		t.Border, t.Text, t.TextMuted = ui.Hex("#d5cabc"), ui.Hex("#2c2824"), ui.Hex("#756a60")
		t.Accent, t.AccentHover, t.AccentPressed, t.AccentText = ui.Hex("#a4551b"), ui.Hex("#884318"), ui.Hex("#663516"), paper
		t.Selection, t.Focus = accentMark.Alpha(0.23), t.Accent.Alpha(0.65)
		t.Danger, t.Warning, t.Success = ui.Hex("#a8271c"), ui.Hex("#8a5a1a"), ui.Hex("#3f6b4f")
		t.Inverse, t.InverseText, t.Scrollbar = t.Text, paper, inkFaint.Alpha(0.45)
		return t
	}()
)

// Formatted Markdown, raw text and both editors share the same body face.
// MyGo Markdown expresses heading sizes relative to the body size.
var entryTheme = &markdown.Theme{
	Font: monoFont, FontSize: entrySize, LineHeight: entryLineHeight, Text: warmTheme.Text,
	Headings: [6]markdown.HeadingStyle{
		{Size: 24.0 / entrySize, Weight: 600, Color: warmTheme.Text, Rule: true, Bottom: 1.125},
		{Size: 18.0 / entrySize, Weight: 600, Color: warmTheme.Text, Top: 1.875, Bottom: 0.75},
		{Size: 16.0 / entrySize, Weight: 600, Color: warmTheme.Text, Top: 1.375, Bottom: 0.625},
	},
	CodeFont: monoFont, CodeSize: 1, CodeLineHeight: entryLineHeight,
	Code: warmTheme.AccentHover, CodeBackground: warmTheme.SurfaceHover,
	CodeBlockBackground: surfaceSoft, CodeBlockBorder: rule,
	Rule: rule, TableBorder: rule, BlockSpacing: 0.85,
}

func entryBody(e ui.Element) ui.Element {
	return e.Font(monoFont).FontSize(entrySize).LineHeight(entryLineHeight).TextColor(warmTheme.Text)
}

func entryTitle(c *ui.Context, title string) ui.Element {
	return ui.Text(c, title).Font(displayFont).FontWeight(600).FontSize(16).Grow(1).Tooltip(title)
}

func entryListName(c *ui.Context, name string, selected bool) ui.Element {
	text := ui.Text(c, name).SingleLine()
	if selected {
		text.FontWeight(600).TextColor(warmTheme.Accent)
	}
	return text
}

// Leave background and pressed states to MyGo so disabled, pointer and
// keyboard interactions all use the same theme.
func compactControl(b ui.Element) ui.Element {
	return b.Height(34).Padding(0, 11).Gap(7).FontSize(13).FontWeight(500)
}

func standardControl(b ui.Element) ui.Element {
	return b.Height(38).Padding(0, 15).Gap(7).FontSize(14).FontWeight(500)
}

func secondaryButton(c *ui.Context, label string) ui.Element {
	return compactControl(ui.Button(c, label)).TextColor(inkSecondary)
}

func primaryButton(c *ui.Context, label string) ui.Element {
	return compactControl(ui.PrimaryButton(c, label))
}

func menuButton(c *ui.Context, label string, build func(*ui.Menu)) ui.Element {
	return compactControl(ui.MenuButton(c, label, build)).TextColor(inkSecondary)
}

func selectField(c *ui.Context, selected *string, options []string) ui.Element {
	return compactControl(ui.Select(c, selected, options)).TextColor(inkSecondary)
}

func textField(c *ui.Context, value *string) ui.Element {
	return ui.TextInput(c, value).Height(34).Padding(0, 11)
}

func dialogTabs(c *ui.Context, tab *int, label string, disabled bool, names ...string) bool {
	parts := ui.SegmentedBase(c, tab, len(names))
	parts.Track.Label(label).FillWidth().Padding(3).Gap(3).Radius(9).Background(sidebarColor).Children(func() {
		for i, name := range names {
			item := parts.Segment(i).Label(name).Grow(1).Height(32).Radius(7).Disabled(disabled)
			if *tab == i {
				item.Background(paper).TextColor(c.Theme().Accent)
			} else if item.Hovered() {
				item.Background(surfaceSoft)
			}
			item.Children(func() {
				text := ui.Text(c, name).SingleLine()
				if *tab == i {
					text.FontWeight(600)
				}
			})
		}
	})
	return parts.Track.Changed()
}

func panel(c *ui.Context) ui.Element {
	return ui.Column(c).Radius(8).Background(paper).Border(1, rule)
}

func pageTitle(c *ui.Context, title string) {
	ui.Text(c, title).Font(displayFont).FontSize(24).FontWeight(600)
}

func buttonIcon(c *ui.Context, b ui.Element, icon, label string) ui.Element {
	return b.Label(label).Children(func() {
		symbol(c, icon, 16)
		ui.Text(c, label).SingleLine()
	})
}
