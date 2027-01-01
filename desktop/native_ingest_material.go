package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

type ingestMaterial struct {
	url, text, attribution, revision string
	permitted                        bool
	ticket                           object
	group, title                     string
	selected                         map[string]bool
}

func (m *ingestMaterial) valid() bool {
	return m.permitted && str(m.ticket, "id") != "" && strings.TrimSpace(m.title) != "" && len(m.indices()) > 0
}

func (m *ingestMaterial) indices() []string {
	var ids []string
	for i, f := range rows(m.ticket, "facts") {
		id := strconv.Itoa(i)
		if str(f, "group") == m.group && m.selected[id] {
			ids = append(ids, id)
		}
	}
	return ids
}

func (m *ingestMaterial) groupTitle(id string) string {
	for _, f := range rows(m.ticket, "facts") {
		if str(f, "group") == id && str(f, "label") == "角色名" {
			return str(f, "value")
		}
	}
	return ""
}
func (m *ingestMaterial) chooseGroup(id string) {
	m.group = id
	m.title = m.groupTitle(id)
	m.selected = map[string]bool{}
}

func (a *nativeApp) viewMaterial(c *ui.Context) {
	m := &a.ingest.submission.material
	if m.ticket == nil {
		ui.TextInput(c, &m.url).Placeholder("原始 HTTPS 网址").Label("原始 HTTPS 网址")
		ui.TextArea(c, &m.text).Placeholder("或粘贴短文本、表格（填写后不抓取网页）").Label("公开资料").Height(94)
		bar(c, func() {
			if action(c, "选择 UTF-8 资料") {
				a.pickIngestFiles("选择公开资料", false, false, materialExt, func(f ingestFiles) {
					if !utf8.Valid(f.files[0].Data) {
						a.fail(errors.New("请使用 UTF-8 编码的文件"))
						return
					}
					m.text = string(f.files[0].Data)
				})
			}
			ui.TextInput(c, &m.revision).Grow(1).Placeholder("修订号（如有）").Label("修订号")
		})
		ui.TextInput(c, &m.attribution).Placeholder("署名、来源和授权说明").Label("许可与署名")
		ui.Checkbox(c, &m.permitted, "资料公开且获准发送到团队服务")
		disabled := !m.permitted || strings.TrimSpace(m.attribution) == "" || strings.TrimSpace(m.text+m.url) == ""
		ui.Button(c, "提取资料").Disabled(disabled).AlignSelf(ui.Start).OnClick(func() {
			payload := object{"url": strings.TrimSpace(m.url), "text": m.text, "attribution": m.attribution, "revision": m.revision, "permitted": m.permitted}
			var ticket object
			a.post("/materials/extract", payload, &ticket, func() {
				facts := rows(ticket, "facts")
				if len(facts) == 0 {
					a.fail(errors.New("未提取到可用字段"))
					return
				}
				m.ticket = ticket
				m.chooseGroup(str(facts[0], "group"))
			})
		})
		return
	}
	level := map[string]string{"official": "官方资料候选", "cited": "带引用百科候选", "unknown": "来源待核实"}[str(m.ticket, "level")]
	bar(c, func() {
		muted(c, strings.TrimSpace(level+" · "+str(m.ticket, "date")+" "+str(m.ticket, "revision")))
		ui.Spacer(c)
		ui.Button(c, "修改资料").OnClick(func() { m.ticket = nil })
	})
	facts := rows(m.ticket, "facts")
	var ids, names []string
	for _, f := range facts {
		id := str(f, "group")
		if slices.Contains(ids, id) {
			continue
		}
		ids = append(ids, id)
		name := m.groupTitle(id)
		if name == "" {
			name = "未注明角色名"
		}
		names = append(names, fmt.Sprintf("%d · %s", len(ids), name))
	}
	if len(ids) > 1 && ingestSelect(c, "选择人物或表格", &m.group, ids, names) {
		m.chooseGroup(m.group)
	}
	ui.TextInput(c, &m.title).Placeholder("目标通用条目名称").Label("目标通用条目")
	for i, f := range facts {
		if str(f, "group") != m.group {
			continue
		}
		desc := fmt.Sprintf("%s · 第 %d 行", str(f, "evidence"), num(f, "position"))
		if yes(f, "cited") {
			desc += " · 有引文标记"
		}
		if n := num(f, "table"); n > 0 {
			desc = fmt.Sprintf("表 %d · %s", n, desc)
		}
		ingestCheck(c, m.selected, strconv.Itoa(i), desc, false)
	}
}
