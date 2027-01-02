package main

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type reviewProfile struct {
	entry                                        reviewEntry
	entries                                      []reviewEntry
	visible, intro, program, name, aliases, role string
	sections                                     map[string][]reviewField
	nodeFormat, raw                              bool
	kinds                                        []string
	kind                                         string
}

type reviewField struct {
	key, value string
	nested     bool
}

var profileHeading = regexp.MustCompile(`^#{1,3}\s+(.+)$`)
var profileTag = regexp.MustCompile(`^\[([^\[\]]+)\]\s*(.+)$`)
var profileProgram = regexp.MustCompile(`《[^》]+》`)

func (p *reviewProfile) parse() {
	p.visible = editorPreview(p.entry.Content)
	p.sections = make(map[string][]reviewField)
	section := ""
	for _, raw := range strings.Split(p.visible, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if m := profileHeading.FindStringSubmatch(line); m != nil {
			section = strings.TrimSpace(m[1])
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if p.intro == "" {
			p.intro = line
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "-"))
		f := reviewField{value: line, nested: strings.HasPrefix(raw, "  ") || strings.HasPrefix(raw, "\t")}
		if m := profileTag.FindStringSubmatch(line); m != nil {
			p.nodeFormat = true
			f.key, f.value = m[1], m[2]
		} else if at := strings.IndexAny(line, ":："); at > 0 {
			f.key, f.value = strings.TrimSpace(line[:at]), strings.TrimSpace(strings.TrimLeft(line[at:], ":："))
		}
		if section == "档案" {
			switch f.key {
			case "本名":
				p.name = f.value
			case "别名":
				p.aliases = f.value
			case "人设":
				p.role = f.value
			}
		}
		p.sections[section] = append(p.sections[section], f)
	}
	p.program = profileProgram.FindString(p.intro + "\n" + p.role)
	p.kinds = []string{"全部"}
	p.kind = "全部"
	counts := map[string]int{}
	for i := range p.entries {
		e := &p.entries[i]
		if e.Category == "translation" {
			e.Kind = "翻译纠错"
		}
		if e.Kind == "" {
			e.Kind = "未标注类型"
		}
		if counts[e.Kind] == 0 && e.Kind != "全部" {
			p.kinds = append(p.kinds, e.Kind)
		}
		counts[e.Kind]++
	}
	slices.SortStableFunc(p.kinds[1:], func(left, right string) int { return counts[right] - counts[left] })
}

func (a *nativeApp) loadReviewProfile() {
	target := a.param
	profile := str(a.settings, "profile")
	p := reviewProfile{nodeFormat: profile == "finesub-0.5.1" || profile == "finesub-0.6.0"}
	a.reviewRead(func(api teamAPI) error {
		if target == "" {
			var list reviewList
			if err := api.call("GET", "/entries?category=streamer&limit=100", nil, &list); err != nil {
				return err
			}
			if len(list.Items) == 0 {
				return errors.New("暂无主播档案")
			}
			target = list.Items[0].EntryID
		}
		var detail reviewDetail
		if err := api.call("GET", "/entries/"+url.PathEscape(target), nil, &detail); err != nil {
			return err
		}
		if detail.Entry.EntryID != target || detail.Entry.Category != "streamer" {
			return errors.New("未找到该主播档案")
		}
		p.entry = detail.Entry
		for _, category := range []string{"common", "translation"} {
			var list reviewList
			if err := api.call("GET", "/entries?category="+category+"&limit=100", nil, &list); err != nil {
				return err
			}
			p.entries = append(p.entries, list.Items...)
		}
		p.parse()
		return nil
	}, func() { a.review.profile = p })
}

func reviewFields(c *ui.Context, title string, items []reviewField) {
	if len(items) == 0 {
		return
	}
	reviewPaper(c).Children(func() {
		ui.Text(c, title).FontWeight(600).FontSize(17)
		for _, f := range items {
			if f.key == "固定环节" {
				ui.Text(c, "固定环节").FontWeight(600)
				bar(c, func() {
					for _, segment := range strings.Split(f.value, "、") {
						ui.Text(c, segment).Padding(6, 9).Shrink(1).Background(accentSoft).Radius(6)
					}
				})
				continue
			}
			row := ui.Row(c).Gap(10).AlignItems(ui.Start)
			if f.nested {
				row.Padding(0, 0, 0, 20)
			}
			row.Children(func() {
				if f.key != "" {
					ui.Text(c, f.key).Width(108).FontWeight(600)
				}
				ui.Text(c, f.value).Grow(1).Shrink(1).Selectable()
			})
		}
	})
}

func (a *nativeApp) reviewProfileView(c *ui.Context) {
	p := &a.review.profile
	e := p.entry
	bar(c, func() {
		if action(c, "返回团队库") {
			a.goTo("entries", "", a.query)
		}
		ui.Spacer(c)
		if action(c, "刷新") {
			a.loadReviewProfile()
		}
		if e.ID != "" && primary(c, "审核 / 修订档案") {
			a.goTo("review", e.EntryID, "category=streamer")
		}
	})
	if e.ID == "" {
		return
	}
	page(c, func() {
		card(c, func() {
			ui.Row(c).Gap(16).AlignItems(ui.Center).Children(func() {
				if name := []rune(strings.TrimSpace(e.Title)); len(name) > 0 {
					ui.Text(c, string(name[0])).FontSize(25).FontWeight(600).TextColor(c.Theme().Accent).Padding(16).Background(accentSoft).Radius(30)
				}
				ui.Column(c).Grow(1).Shrink(1).Gap(5).Children(func() {
					muted(c, "主播档案")
					ui.Text(c, e.Title).FontWeight(600).FontSize(20).Selectable()
					if p.name != "" {
						muted(c, p.name)
					}
					if p.role != "" {
						paragraph(c, p.role)
					}
				})
			})
			if p.aliases != "" {
				paragraph(c, "观众爱称   "+p.aliases)
			}
			if p.intro != "" && !p.nodeFormat {
				paragraph(c, p.intro)
			}
		})
		if p.nodeFormat {
			card(c, func() {
				heading(c, "当前主播档案")
				markdown.View(c, p.visible, &a.review.md)
			})
		} else {
			reviewFields(c, "基本信息", p.sections["基本信息"])
			program := "节目内容"
			if p.program != "" {
				program = "节目" + p.program
			}
			reviewFields(c, program, p.sections["直播内容"])
			timeline := func() { reviewFields(c, "年表", p.sections["重要经历"]) }
			extra := func() {
				reviewFields(c, "说话风格", p.sections["说话风格"])
				reviewFields(c, "人际关系", p.sections["人际关系"])
			}
			if contentWidth(c)-8 >= 800 && len(p.sections["重要经历"]) > 0 && len(p.sections["说话风格"])+len(p.sections["人际关系"]) > 0 {
				ui.Row(c).Gap(12).AlignItems(ui.Start).Children(func() {
					ui.Column(c).Grow(1).Basis(0).Gap(12).Children(timeline)
					ui.Column(c).Grow(1).Basis(0).Gap(12).Children(extra)
				})
			} else {
				timeline()
				extra()
			}
		}
		if !p.nodeFormat && len(p.sections["直播内容"])+len(p.sections["重要经历"]) == 0 {
			markdown.View(c, p.visible, &a.review.md)
		}
		card(c, func() {
			bar(c, func() {
				heading(c, fmt.Sprintf("知识库词条 · %d", len(p.entries)))
				ui.Spacer(c)
				selectField(c, &p.kind, p.kinds).Label("词条类型").MaxWidth(260)
			})
			for _, item := range p.entries {
				if p.kind != "全部" && p.kind != item.Kind {
					continue
				}
				ui.Column(c.Key(item.ID)).Gap(4).Children(func() {
					ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
						ui.Text(c, item.Title).Grow(1).Shrink(1).FontWeight(600).MaxLines(2).Tooltip(item.Title)
						meta := reviewMeta(item.Kind, reviewBadge(item), fmt.Sprintf("%d 条审核", item.Count))
						ui.Text(c, meta).FontSize(13).TextColor(c.Theme().TextMuted).MaxWidth(240).SingleLine().Tooltip(meta)
						if action(c, "详情") {
							a.goTo("review", item.EntryID, url.Values{"category": {item.Category}}.Encode())
						}
					})
					if item.Summary != "" {
						ui.Text(c, item.Summary).TextColor(c.Theme().TextMuted).MaxLines(3)
					}
					ui.Divider(c)
				})
			}
		})
		card(c, func() {
			heading(c, "档案元数据")
			if meta := reviewMeta(e.Path, e.versionLabel(), reviewDate(e.Created), reviewBadge(e)); meta != "" {
				paragraph(c, meta)
			}
			ui.Checkbox(c, &p.raw, "查看档案词条原文（Markdown）")
			if p.raw {
				entryBody(ui.Text(c, e.Content)).FillWidth().Selectable()
			}
		})
	})
}
