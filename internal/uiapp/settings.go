package uiapp

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/config"
)

type fontPreset struct {
	Label string
	Size  float64
}

var fontPresets = []fontPreset{
	{Label: "小 12", Size: 12},
	{Label: "标准 13", Size: 13},
	{Label: "中 15", Size: 15},
	{Label: "大 17", Size: 17},
	{Label: "特大 20", Size: 20},
}

func (a *AppState) renderSettingsModal(c *ui.Context) {
	ui.Modal(c, &a.settingsOpen, func() {
		winW, winH := c.Size()
		width := float32(480)
		if scaled := 460 * a.fontScale(); scaled > width {
			width = scaled
		}
		if width > 640 {
			width = 640
		}
		if winW > 160 && width > winW-84 {
			width = winW - 84
			if width < 240 {
				width = 240
			}
		}

		modalCol := ui.Column(c).Width(width).Padding(2, 4).Gap(10).Clip()
		if winH > 160 {
			maxH := winH - 84
			if maxH < 180 {
				maxH = 180
			}
			modalCol = modalCol.MaxHeight(maxH)
		}

		modalCol.Children(func() {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, "界面与悬浮窗设置").FontSize(a.fontSize(3)).Bold().TextColor(ColGoldSoft).SingleLine().Ellipsis("…").MinWidth(0)
					ui.Text(c, "调整字体缩放比例及游戏内网络延迟悬浮窗").FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine().Ellipsis("…").MinWidth(0)
				})
				if ui.Button(c, "关闭").Clicked() {
					a.settingsOpen = false
				}
			})

			ui.Box(c).Shrink(0).Height(1).Background(ColGoldDim)

			ui.Scroll(c).Shrink(1).MinHeight(0).KeepScrollbars(true).Children(func() {
				ui.Column(c).Gap(14).Children(func() {
					// Section 1: Font Size
					ui.Column(c).Gap(8).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, "界面字体大小").FontSize(a.fontSize(1)).Bold().TextColor(ColIvory).Grow(1)
							ui.Text(c, formatFontSizePx(a.settings.FontSize)).FontSize(a.fontSize(0)).Bold().TextColor(ColGoldSoft)
						})

						fontVal := a.settings.FontSize
						if ui.Slider(c, &fontVal, config.MinFontSize, config.MaxFontSize).
							Step(0.5).
							Label("界面字体大小").
							Grow(1).
							Changed() {
							a.SetFontSize(fontVal)
						}

						ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
							for _, p := range fontPresets {
								isCurrent := math.Abs(a.settings.FontSize-p.Size) < 0.25
								var btn ui.Element
								if isCurrent {
									btn = ui.PrimaryButton(c, p.Label)
								} else {
									btn = ui.Button(c, p.Label)
								}
								if btn.Clicked() {
									a.SetFontSize(p.Size)
								}
							}
						})
					})

					ui.Box(c).Height(1).Background(ColBorder)

					// Section 2: Latency Overlay
					ui.Column(c).Gap(10).Children(func() {
						ui.Text(c, "房间网络延迟悬浮窗").FontSize(a.fontSize(1)).Bold().TextColor(ColIvory)

						ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
							ui.Text(c, "开启房间延迟悬浮窗").FontSize(a.fontSize(0)).TextColor(ColIvory).Grow(1)
							overlayOn := a.settings.OverlayEnabled
							if ui.Switch(c, &overlayOn).Label("开启房间延迟悬浮窗").Changed() {
								a.SetOverlayEnabled(overlayOn)
							}
						})

						ui.Column(c).Gap(6).Children(func() {
							textOpacityPct := math.Round(a.settings.OverlayTextOpacity * 100)
							ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
								ui.Text(c, "悬浮窗文字透明度").FontSize(a.fontSize(0)).TextColor(ColSilver).Grow(1)
								ui.Textf(c, "%d%%", int(textOpacityPct)).FontSize(a.fontSize(0)).Bold().TextColor(ColGoldSoft)
							})
							if ui.Slider(c, &textOpacityPct, config.MinOverlayTextOpacity*100, config.MaxOverlayTextOpacity*100).
								Step(1).
								Label("悬浮窗文字透明度").
								Grow(1).
								Changed() {
								a.SetOverlayTextOpacity(textOpacityPct / 100.0)
							}
						})

						ui.Column(c).Gap(6).Children(func() {
							bgOpacityPct := math.Round(a.settings.OverlayBgOpacity * 100)
							ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
								ui.Text(c, "悬浮窗背景透明度").FontSize(a.fontSize(0)).TextColor(ColSilver).Grow(1)
								ui.Textf(c, "%d%%", int(bgOpacityPct)).FontSize(a.fontSize(0)).Bold().TextColor(ColGoldSoft)
							})
							if ui.Slider(c, &bgOpacityPct, config.MinOverlayBgOpacity*100, config.MaxOverlayBgOpacity*100).
								Step(1).
								Label("悬浮窗背景透明度").
								Grow(1).
								Changed() {
								a.SetOverlayBgOpacity(bgOpacityPct / 100.0)
							}
						})

						ui.Column(c).Gap(6).Children(func() {
							widthVal := float64(config.ClampOverlayWidth(a.settings.OverlayWidth))
							ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
								ui.Text(c, "悬浮窗宽度").FontSize(a.fontSize(0)).TextColor(ColSilver).Grow(1)
								if a.overlayManualHeight > 0 {
									if ui.Button(c, "恢复自适应高度").Padding(2, 8).Clicked() {
										a.ResetOverlayAutoHeight()
									}
								}
								ui.Textf(c, "%d px", int(math.Round(widthVal))).FontSize(a.fontSize(0)).Bold().TextColor(ColGoldSoft)
							})
							if ui.Slider(c, &widthVal, float64(config.MinOverlayWidth), float64(config.MaxOverlayWidth)).
								Step(4).
								Label("悬浮窗宽度").
								Grow(1).
								Changed() {
								a.SetOverlayWidth(int(math.Round(widthVal)))
							}
						})

						ui.Box(c).Background(ColHeaderBg).Border(1, ColBorder).Radius(6).Padding(8, 10).Children(func() {
							ui.Text(c, "悬浮窗置顶显示，拖动顶部栏可移动，拖拽左右/底部边缘或右下角可调整大小，高度默认自动贴合（手动调整高度后可点“自适应”或双击底边恢复）").
								FontSize(a.fontSize(-1)).TextColor(ColSilver)
						})
					})

					ui.Box(c).Height(1).Background(ColBorder)

					// Section 3: Version & Update Check
					ui.Column(c).Gap(8).Children(func() {
						ui.Text(c, "版本与更新").FontSize(a.fontSize(1)).Bold().TextColor(ColIvory)

						ui.Column(c).Background(ColHeaderBg).Border(1, ColBorder).Radius(6).Padding(10, 12).Gap(8).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
								ui.Text(c, "当前版本").FontSize(a.fontSize(0)).TextColor(ColSilver)
								pillScaled(c, a.appVersion, ColPanelBg, ColGoldSoft, a.fontSize(0))
								ui.Spacer(c)

								if a.updateChecking {
									ui.Spinner(c).Label("正在检测更新")
									ui.Button(c, "检测中…").Disabled(true)
								} else {
									if ui.Button(c, "检测更新").Clicked() {
										a.CheckForUpdates()
									}
									if a.updateHasNew {
										if ui.PrimaryButton(c, "前往下载").Clicked() {
											a.updatePromptOpen = false
											if a.openURL != nil {
												_ = a.openURL(a.updateURL)
											}
										}
									} else if a.updateErr != "" {
										if ui.Button(c, "打开 Releases").Clicked() && a.openURL != nil {
											_ = a.openURL(DefaultReleasesURL)
										}
									}
								}
							})

							if a.updateErr != "" {
								ui.Text(c, a.updateErr).FontSize(a.fontSize(-1)).TextColor(ColErrText)
							} else if a.updateStatus != "" {
								stCol := ColSilver
								if a.updateHasNew {
									stCol = ColOpenText
								}
								txt := ui.Text(c, a.updateStatus).FontSize(a.fontSize(-1)).TextColor(stCol)
								if a.updateHasNew {
									txt.Bold()
								}
							}
						})
					})
				})
			})
		})
	})
}

func formatFontSizePx(sz float64) string {
	rounded := math.Round(sz*10) / 10
	if math.Abs(rounded-math.Round(rounded)) < 0.05 {
		return fmt.Sprintf("%.0f px", rounded)
	}
	return fmt.Sprintf("%.1f px", rounded)
}
