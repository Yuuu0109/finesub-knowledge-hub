package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

const localConfigPanel = "本机配置"

var localProviderIDs = []string{"codex", "agy", "openai_compat", "gemini", "anthropic"}
var localProviderLabels = []string{"Codex（订阅）", "Antigravity（订阅）", "OpenAI 兼容 API", "Gemini API", "Anthropic API"}

type localModelForm struct {
	loaded        bool
	saved         LocalLLMConfigView
	input         LocalConfigInput
	timeout       string
	drafts        map[string]LocalConfigInput
	keyGeneration int
	models        []LLMModelOption
	result        LLMTestResult
	notice        string
}

func (f *localModelForm) set(view LocalLLMConfigView) {
	f.saved = view
	f.loaded = true
	f.input = LocalConfigInput{Provider: view.Provider, Model: view.Model, BaseURL: view.BaseURL, CLIPath: view.CLIPath, CodexHome: view.CodexHome, Timeout: view.Timeout}
	f.keyGeneration++
	f.timeout = strconv.Itoa(view.Timeout)
	if f.drafts == nil {
		f.drafts = map[string]LocalConfigInput{}
	}
}

func (f *localModelForm) changeProvider(id string) {
	if id == f.input.Provider {
		return
	}
	old := f.input
	old.APIKey = ""
	old.ClearAPIKey = false
	f.drafts[old.Provider] = old
	f.input = f.drafts[id]
	if f.input.Provider == "" && id == f.saved.APIKeyProvider {
		f.input.BaseURL = f.saved.APIKeyBaseURL
	}
	f.input.Provider = id
	f.resetEndpoint()
}

func (f *localModelForm) resetEndpoint() {
	f.input.APIKey = ""
	f.input.ClearAPIKey = false
	f.keyGeneration++
	f.models = nil
	f.notice = ""
	f.result = LLMTestResult{}
}

func localEndpoint(id, raw string) string {
	return apiBaseURL(id, strings.TrimRight(strings.TrimSpace(raw), "/"))
}

func (f *localModelForm) hasSavedKey() bool {
	return f.saved.HasAPIKey && f.saved.APIKeyProvider == f.input.Provider &&
		localEndpoint(f.input.Provider, f.input.BaseURL) == localEndpoint(f.saved.APIKeyProvider, f.saved.APIKeyBaseURL)
}

func (a *nativeApp) openLocalConfig() {
	if a.busy != "" {
		return
	}
	a.local.panel = localConfigPanel
	a.loadLocalConfig()
}

func (a *nativeApp) loadLocalConfig() {
	a.local.configTab = 0
	a.local.config = localModelForm{}
	var view LocalConfigView
	svc := a.svc
	a.run("正在读取配置", func() error {
		var err error
		view, err = svc.GetLocalConfig()
		return err
	}, func() {
		a.local.config.set(view.LLM)
	})
}

func (a *nativeApp) viewLocalConfig(c *ui.Context) {
	page(c, func() {
		ui.Column(c).MaxWidth(720).FillWidth().AlignSelf(ui.Center).Children(func() {
			card(c, func() { a.localConfigPages(c) })
		})
	})
}

// Keep the selected page with the dialog even while a busy operation
// removes its close button and MyGo rebuilds the controls.
func (a *nativeApp) localConfigPages(c *ui.Context) {
	const (
		models = iota
		drafts
		updates
	)
	names := [...]string{models: "本机模型", drafts: "草稿迁移", updates: "软件更新"}
	_, h := c.Size()
	pages := ui.Column(c).FillWidth().Height(min(h-140, 510)).Gap(14)
	tab := &a.local.configTab
	pages.Children(func() {
		parts := ui.SegmentedBase(c, tab, len(names))
		parts.Track.Label("配置分类").FillWidth().Padding(3).Gap(3).Radius(9).Background(sidebarColor).Children(func() {
			for i, name := range names {
				item := parts.Segment(i).Label(name).Grow(1).Height(32).Radius(7).Disabled(a.busy != "")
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
		ui.Column(c.Key(*tab)).FillWidth().Grow(1).MinHeight(0).Gap(12).Children(func() {
			switch *tab {
			case models:
				a.viewLocalModelForm(c)
			case drafts:
				a.viewDraftMigration(c)
			case updates:
				a.viewConfigUpdate(c)
			}
		})
		localPanelBar(c, func() {
			busy := a.busy != ""
			fontLicenseButton(c, busy)
			if *tab != models || !a.local.config.loaded {
				return
			}
			ui.Spacer(c)
			if secondaryButton(c, "检测连接").Disabled(busy).Clicked() {
				a.runLocalConfig(false)
			}
			if primaryButton(c, "保存配置").Disabled(busy).Clicked() {
				a.runLocalConfig(true)
			}
		})
	})
}

func (a *nativeApp) viewDraftMigration(c *ui.Context) {
	scope := a.draftScope()
	ui.Column(c).Grow(1).FillWidth().Center().Gap(12).Children(func() {
		ui.Box(c).Size(56, 56).Center().Radius(14).Background(accentSoft).TextColor(c.Theme().Accent).Children(func() {
			symbol(c, "copy", 26)
		})
		heading(c, "从旧版 FineSub 恢复草稿")
		muted(c, "FineSub-drafts.json · 最大 32 MB")
		if standardControl(primaryButton(c, "导入旧版草稿")).Margin(6, 0).Disabled(a.busy != "").Clicked() {
			a.pickDraftArchive()
		}
		if scope.team != "" && scope.user != "" {
			muted(c, "可导入本机记录和当前账号在本团队的审核草稿。")
		} else {
			muted(c, "当前仅导入本机记录。导入审核草稿需登录对应团队的管理员账号。")
		}
		muted(c, "遇到冲突时保留现稿，原文件不变。")
	})
}

func (a *nativeApp) viewLocalModelForm(c *ui.Context) {
	f := &a.local.config
	busy := a.busy != ""
	if !f.loaded {
		if !busy && action(c, "重新读取配置") {
			a.loadLocalConfig()
		}
		return
	}
	feedback := f.result.Detail != "" || f.notice != ""
	body := localPanelBody(c).Grow(1).Label("本机模型设置")
	if feedback {
		body.Gap(5)
	}
	body.Children(func() { a.localModelFields(c) })
	if feedback {
		localPanelBody(c.Key("feedback")).MaxHeight(78).Shrink(0).Gap(4).Children(func() {
			if f.result.Detail != "" {
				color := c.Theme().Danger
				if f.result.OK {
					color = c.Theme().Success
				}
				ui.Text(c, f.result.Detail).Selectable().TextColor(color)
				if f.result.CLIPath != "" {
					muted(c, f.result.CLIPath)
				}
			}
			if f.notice != "" {
				muted(c, f.notice)
			}
		})
	}
}

func (a *nativeApp) localModelFields(c *ui.Context) {
	f := &a.local.config
	busy := a.busy != ""
	in := &f.input
	idx := slices.Index(localProviderIDs, in.Provider)
	if idx < 0 {
		idx = 0
	}
	provider := localProviderLabels[idx]
	ui.Field(c, "模型提供方", func() {
		if selectField(c, &provider, localProviderLabels).Disabled(busy).Changed() {
			f.changeProvider(localProviderIDs[slices.Index(localProviderLabels, provider)])
		}
	})
	before, timeout := *in, f.timeout
	cli := in.Provider == "codex" || in.Provider == "agy"
	if !cli {
		ui.Field(c, "接口地址", func() {
			if textField(c.Key("address:"+in.Provider), &in.BaseURL).Label("模型接口地址").Placeholder(apiBaseURL(in.Provider, "")).Disabled(busy).Changed() &&
				localEndpoint(in.Provider, before.BaseURL) != localEndpoint(in.Provider, in.BaseURL) {
				f.resetEndpoint()
			}
		})
		hint := "输入本机密钥"
		if f.hasSavedKey() && !in.ClearAPIKey {
			hint = "已保存（" + f.saved.APIKeyMask + "），留空不变"
		}
		ui.Field(c, "API Key", func() {
			textField(c.Key(f.keyGeneration), &in.APIKey).Password().Placeholder(hint).Disabled(busy || in.ClearAPIKey)
		})
		if f.hasSavedKey() && ui.Checkbox(c, &in.ClearAPIKey, "清除已保存的 API Key").Disabled(busy).Changed() {
			in.APIKey = ""
			f.keyGeneration++
		}
	}
	if cli {
		ui.Field(c, "CLI 路径", func() {
			textField(c.Key("cli:"+in.Provider), &in.CLIPath).Placeholder("留空自动查找").Disabled(busy)
		})
		if in.Provider == "codex" {
			ui.Field(c, "CODEX_HOME", func() {
				textField(c, &in.CodexHome).Placeholder("留空使用默认登录目录").Disabled(busy)
			})
		}
	}
	if in.APIKey != before.APIKey || in.ClearAPIKey != before.ClearAPIKey || in.CLIPath != before.CLIPath || in.CodexHome != before.CodexHome {
		f.models = nil
	}
	bar(c, func() {
		ui.Text(c, "模型名称")
		ui.Spacer(c)
		if len(f.models) > 0 {
			muted(c, fmt.Sprintf("%d 个模型", len(f.models)))
		}
		if secondaryButton(c, "刷新模型列表").Disabled(busy || in.ClearAPIKey).Clicked() {
			a.fetchLocalModels(*in)
		}
	})
	// Discovery only runs on explicit refresh. In particular, never execute a
	// partially edited executable path or send a partially entered API key.
	hint := "可手动输入模型 ID"
	if cli {
		hint = "留空使用默认模型"
	}
	options := make([]string, len(f.models))
	for i, m := range f.models {
		options[i] = m.ID
		if m.Name != "" {
			options[i] += " · " + m.Name
		}
	}
	bar(c, func() {
		if ui.Autocomplete(c.Key("model:"+in.Provider), &in.Model, options).Grow(1).Placeholder(hint).Label("输入模型名称").Disabled(busy).Changed() {
			if i := slices.Index(options, in.Model); i >= 0 {
				in.Model = f.models[i].ID
			}
		}
		// Autocomplete only shows matches while typing. The picker also
		// lists all providers' models before a query has been entered.
		if len(options) > 0 {
			choice := "选择模型"
			if selectField(c, &choice, options).Disabled(busy).Changed() {
				if i := slices.Index(options, choice); i >= 0 {
					in.Model = f.models[i].ID
				}
			}
		}
	})
	ui.Field(c, "单次超时（秒）", func() { textField(c, &f.timeout).Placeholder("15 – 900").Disabled(busy) })
	if before != *in || timeout != f.timeout {
		f.notice = ""
		f.result = LLMTestResult{}
	}
}

func (a *nativeApp) fetchLocalModels(input LocalConfigInput) {
	var models []LLMModelOption
	svc := a.svc
	a.task("正在获取模型列表", func() error {
		var err error
		models, err = svc.ListLLMModels(input)
		return err
	}, func(err error) {
		f := &a.local.config
		if f.input != input {
			return
		}
		f.notice = ""
		if err != nil {
			f.notice = err.Error() + "，可手动输入"
			return
		}
		f.models = models
		if len(models) == 0 {
			f.notice = "未获取到模型，可手动输入"
		}
	})
}

func (a *nativeApp) runLocalConfig(save bool) {
	f := &a.local.config
	input := f.input
	seconds, err := strconv.Atoi(strings.TrimSpace(f.timeout))
	if err != nil || seconds < 15 || seconds > 900 {
		a.fail(errors.New("请输入 15 至 900 秒之间的整数"))
		return
	}
	input.Timeout = seconds
	svc := a.svc
	f.result = LLMTestResult{}
	f.notice = ""
	if save {
		var view LocalConfigView
		a.run("正在保存本机配置", func() error {
			var err error
			view, err = svc.SaveLocalConfig(input)
			return err
		}, func() {
			f.set(view.LLM)
			if a.route == "merge" {
				a.ingest.merge.model = strings.TrimSpace(view.LLM.Provider + " " + view.LLM.Model)
			}
			f.notice = "已保存到本机"
		})
	} else {
		var result LLMTestResult
		a.task("正在检测连接", func() error {
			var err error
			result, err = svc.TestLLMConfig(input)
			return err
		}, func(err error) {
			if err != nil {
				result = LLMTestResult{Detail: err.Error()}
			}
			f.result = result
		})
	}
}
