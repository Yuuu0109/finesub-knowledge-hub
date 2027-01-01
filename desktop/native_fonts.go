package main

import (
	_ "embed"
	"log"

	"github.com/egoist/mygo/ui"
)

//go:embed third_party/jetbrains-mono/JetBrainsMonoNL-Regular.ttf
var monoRegular []byte

//go:embed third_party/jetbrains-mono/JetBrainsMonoNL-SemiBold.ttf
var monoSemiBold []byte

//go:embed third_party/jetbrains-mono/OFL.txt
var monoLicense string

// Register before any editor or preview measures text. Keep the fonts' own
// family and weights so the existing monoFont stack also works on failure.
func init() {
	if err := ui.RegisterFont(monoRegular, ""); err != nil {
		log.Printf("注册 JetBrains Mono NL Regular 失败：%v", err)
	}
	if err := ui.RegisterFont(monoSemiBold, ""); err != nil {
		log.Printf("注册 JetBrains Mono NL SemiBold 失败：%v", err)
	}
}

func viewFontLicense(c *ui.Context) {
	localPanelBar(c, func() {
		heading(c, "JetBrains Mono NL")
		ui.Spacer(c)
		muted(c, "Regular · SemiBold")
	})
	localPanelBody(c).Grow(1).Label("字体许可正文").Children(func() {
		paragraph(c, monoLicense)
	})
}
