package main

import (
	"bytes"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestNativeBundledMono(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows DirectWrite")
	}
	family, _, _ := strings.Cut(monoFont, ",")
	if family != "JetBrains Mono NL" || strings.Contains(uiFont, family) {
		t.Fatal("JetBrains Mono NL should lead only the monospace stack")
	}
	if !slices.ContainsFunc(ui.FontFamilies(), func(f ui.FontFamily) bool {
		return f.Name == family && f.Registered && f.Monospaced
	}) {
		t.Fatal("JetBrains Mono NL was not registered by the app")
	}
	render := func(weight int) []byte {
		const sample = "iW=>0"
		glyphs := ui.Shape(sample, ui.Font{Family: monoFont, Size: 20, Weight: weight})
		if len(glyphs) != len(sample) {
			t.Fatalf("weight %d: expected unligated glyphs, got %d", weight, len(glyphs))
		}
		for _, g := range glyphs {
			// JetBrains Mono advances each Latin character by 0.6 em.
			if g.Advance != 12 {
				t.Fatalf("weight %d: unexpected advance %g", weight, g.Advance)
			}
		}
		return ui.Render(func(c *ui.Context) {
			ui.Text(c, sample).Font(monoFont).FontSize(20).FontWeight(weight)
		}, 120, 48, 1).Pix
	}
	if bytes.Equal(render(400), render(600)) {
		t.Fatal("regular and semibold rendered identically")
	}
}

func TestNativeFontLicense(t *testing.T) {
	a := localUIFixture(t)
	a.local.panel = localConfigPanel
	a.local.config.set(LocalLLMConfigView{Provider: "codex", Model: "draft"})
	tt := ui.NewTester(a.view, 900, 640)
	if tt.HasText("字体许可") {
		t.Fatal("the model form should not contain the license button")
	}
	localClick(t, tt, "关于本项目")
	if tt.HasText("SIL OPEN FONT LICENSE") {
		t.Fatal("license should be hidden until requested")
	}
	localClick(t, tt, "字体许可")
	saveNativeImage(t, tt, "font-license-900")
	if !slices.ContainsFunc(tt.Texts(), func(s string) bool {
		return strings.Contains(s, "The JetBrains Mono Project Authors") && strings.Contains(s, "SIL OPEN FONT LICENSE Version 1.1")
	}) {
		t.Fatal("missing embedded copyright or license")
	}
	dialog, ok := tt.Find("JetBrains Mono NL 字体许可")
	if !ok {
		t.Fatal("expected a license dialog")
	}
	// Both dialogs label their close button "关闭". Target the inner one.
	tt.ClickAt(dialog.X+dialog.W-34, dialog.Y+32)
	if tt.HasText("SIL OPEN FONT LICENSE") || a.local.panel != localConfigPanel ||
		!tt.HasText("检查更新") || !tt.HasText("字体许可") {
		t.Fatal("closing the license should return to About", dialog, a.local.panel)
	}
	localClick(t, tt, "本机模型")
	if !tt.HasText("保存配置") || a.local.config.input.Model != "draft" {
		t.Fatal("viewing the license lost the model draft")
	}
}
