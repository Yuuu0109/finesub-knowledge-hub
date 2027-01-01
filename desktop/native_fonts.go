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

func fontLicenseButton(c *ui.Context, disabled bool) {
	button := flatButton(c, "字体许可").Height(34).Padding(0, 8).Disabled(disabled).Children(func() {
		muted(c, "字体许可")
	})
	open := ui.Local(button, "license", func() bool { return false })
	if button.Clicked() {
		*open = true
	}
	if *open {
		nativeDialog(c, "JetBrains Mono NL 字体许可", 570, func() { *open = false }, func() {
			muted(c, "Regular · SemiBold")
			localPanelBody(c).MaxHeight(380).Label("字体许可正文").Children(func() {
				paragraph(c, monoLicense)
			})
		})
	}
}
