package main

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

type editorGeneration struct {
	active, review, checked bool
	showStart               bool
	description             string
	model                   LocalLLMConfigView
	request                 *editorGenerationRequest
	draft                   LocalEntryCreateInput
}

type editorGenerationRequest struct {
	cancel  context.CancelFunc
	stopped bool
}

func (f *editorCreateForm) openGeneration() {
	if f.ai == nil {
		f.ai = &editorGeneration{}
		var lines []string
		if strings.TrimSpace(f.name) != "" {
			lines = append(lines, "名称 "+f.name)
		}
		if strings.TrimSpace(f.intro) != "" {
			lines = append(lines, "简介 "+f.intro)
		}
		if editorCategories[f.tab+1] == "common" && f.kind != "其他" {
			lines = append(lines, "知识类型 "+f.kind)
		}
		f.ai.description = strings.Join(lines, "\n")
	}
	f.ai.active, f.message = true, ""
	f.ai.model = LocalLLMConfigView{}
}

func (g *editorGeneration) stop() {
	if g.request != nil {
		g.request.stopped = true
		g.request.cancel()
		g.request = nil
	}
}

func editorModelLabel(model LocalLLMConfigView) string {
	i := slices.Index(localProviderIDs, model.Provider)
	if i < 0 {
		return "请先配置本机模型"
	}
	name := localProviderLabels[i]
	if model.Model != "" {
		name += " · " + model.Model
	}
	if u, err := url.Parse(model.BaseURL); err == nil && u.Host != "" {
		name += " · " + u.Host
	}
	return name
}

func (a *nativeApp) viewEditorGeneration(c *ui.Context, f *editorCreateForm) {
	g := f.ai
	if a.local.panel != "" {
		// Return to the same description after editing the model configuration.
		return
	}
	var closeForm func()
	if a.busy == "" && a.dialog.yes == nil {
		closeForm = a.requestCloseEditorCreate
	}
	if g.review {
		nativeDialog(c, "草稿预览 · "+label(g.draft.Category), 680, closeForm, func() {
			a.editorDraftReview(c, f)
		})
		return
	}
	if g.model.Provider == "" && f.message == "" {
		view, err := a.svc.GetLocalConfig()
		if err != nil {
			f.message = "无法读取本机模型配置"
		} else {
			g.model = view.LLM
		}
	}
	nativeDialog(c, "AI 生成词条", 590, closeForm, func() {
		running := g.request != nil
		if dialogTabs(c, &f.tab, "词条分类", running, "主播档案", "通用知识", "翻译风格") {
			f.message = ""
		}
		category := editorCategories[f.tab+1]
		hint := "例如，整理游戏《星港日记》中的地名。灯台译作灯塔，是主角第一次登岸的地方。"
		switch category {
		case "streamer":
			hint = "例如，主播星砂每周六做料理直播，说话轻松，常用「みんな、おはよう」开场，译成「大家早上好」。"
		case "style":
			hint = "例如，给直播闲聊用。字幕偏短，精简语气词，熟人间用自然口语，把「ちょっと待って」译成「等一下」。"
		}
		ui.Field(c, "词条描述", func() {
			if ui.TextArea(c, &g.description).Label("词条描述").Placeholder(hint).Height(158).
				FillWidth().Padding(12).AutoFocus().Disabled(running).Changed() {
				f.message = ""
			}
		}).FillWidth()
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			note := editorModelLabel(g.model)
			if g.model.Provider != "" {
				note = "描述和分类模板将发送给 " + note
			}
			ui.Text(c, note).Grow(1).MinWidth(0).FontSize(13).TextColor(c.Theme().TextMuted).MaxLines(2).Tooltip(note)
			if secondaryButton(c, "模型设置").Disabled(running).Clicked() {
				g.model, f.message = LocalLLMConfigView{}, ""
				a.openLocalConfig()
			}
		})
		editorCreateMessage(c, f.message)
		bar(c, func() {
			if running {
				muted(c, "正在生成并校验草稿…")
				ui.Spacer(c)
				if standardControl(secondaryButton(c, "停止生成")).Clicked() {
					g.stop()
				}
				return
			}
			if standardControl(secondaryButton(c, "手动填写")).Clicked() {
				g.active, f.message = false, ""
				return
			}
			ui.Spacer(c)
			generate := "生成草稿"
			if g.draft.Category == category {
				if standardControl(secondaryButton(c, "查看草稿")).Clicked() {
					g.review, g.showStart, f.message = true, true, ""
					return
				}
				generate = "重新生成"
			}
			if standardControl(primaryButton(c, generate)).Disabled(g.model.Provider == "" || strings.TrimSpace(g.description) == "").Clicked() {
				a.generateEditorEntry(f, category)
			}
		})
	})
}

func (a *nativeApp) editorDraftReview(c *ui.Context, f *editorCreateForm) {
	g := f.ai
	d := &g.draft
	_, h := c.Size()
	ui.Column(c.Key(g)).FillWidth().Height(min(h-140, 640)).Gap(12).Children(func() {
		changed, _ := editorCreateFields(c, d.Category, &d.Name, &d.Intro, &d.Kind)
		bar(c, func() {
			ui.Text(c, "词条正文").FontWeight(500)
			ui.Spacer(c)
			if g.checked {
				muted(c, "已通过 FineSub 格式校验")
			} else {
				muted(c, "创建时将重新校验")
			}
		})
		body := entryBody(ui.TextArea(c, &d.Body)).Label("词条正文草稿").FillWidth().Grow(1).MinHeight(90).Padding(12)
		if g.showStart {
			body.SetTextSelection(0, 0)
			g.showStart = false
		}
		if body.Changed() || changed {
			f.message, g.checked = "", false
		}
		editorCreateMessage(c, f.message)
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			editorDestination(c, a.editor.library.Label)
			if standardControl(secondaryButton(c, "返回描述")).Disabled(a.busy != "").Clicked() {
				g.review, f.message = false, ""
				return
			}
			disabled := a.busy != "" || strings.TrimSpace(d.Name) == "" || strings.TrimSpace(d.Intro) == "" || strings.TrimSpace(d.Body) == ""
			if standardControl(primaryButton(c, "创建并编辑")).Disabled(disabled).Clicked() {
				a.createEditorEntry()
			}
		})
	})
}

func (a *nativeApp) generateEditorEntry(f *editorCreateForm, category string) {
	g := f.ai
	if g.request != nil || a.busy != "" || a.editor.create != f {
		return
	}
	localConfigMu.Lock()
	cfg, err := loadLocalConfigLocked()
	localConfigMu.Unlock()
	if err != nil {
		f.message = "无法读取本机模型配置"
		return
	}
	if model := toLocalConfigView(cfg).LLM; model != g.model {
		g.model = model
		f.message = "本机模型配置已变化，请核对后重新生成"
		return
	}
	parent := a.appCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	req := &editorGenerationRequest{cancel: cancel}
	g.request, f.message = req, ""
	description := g.description
	run := func() {
		draft, err := generateEditorDraft(ctx, cfg.LLM, category, description)
		cancel()
		a.update(func() {
			// A stopped request may return after the next one has started.
			if g.request != req || a.editor.create != f || a.route != "local/edit" {
				return
			}
			g.request = nil
			if errors.Is(err, context.Canceled) {
				if !req.stopped {
					f.message = "生成已中断，请重试"
				}
				return
			}
			if err != nil {
				f.message = err.Error()
				if draft.Body == "" || g.draft.Category == category {
					return
				}
			}
			g.draft, g.review, g.checked, g.showStart = draft, true, err == nil, true
		})
	}
	if a.win == nil {
		run()
	} else {
		go run()
	}
}
