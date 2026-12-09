package uiapp

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/config"
)

const (
	overlayStateKey        = "gbfr-lobby-browser-overlay-v3"
	overlayWindowMinHeight = 80
)

var azureRegionNames = map[string]string{
	"japaneast":          "日本东部",
	"japanwest":          "日本西部",
	"eastasia":           "香港/东亚",
	"southeastasia":      "新加坡/东南亚",
	"koreacentral":       "韩国中部",
	"koreasouth":         "韩国南部",
	"westus":             "美西",
	"westus2":            "美西 2",
	"westus3":            "美西 3",
	"eastus":             "美东",
	"eastus2":            "美东 2",
	"centralus":          "美中",
	"southcentralus":     "美国中南部",
	"northcentralus":     "美国中北部",
	"westeurope":         "西欧",
	"northeurope":        "北欧",
	"uksouth":            "英国南部",
	"francecentral":      "法国中部",
	"germanywestcentral": "德国中西部",
	"australiaeast":      "澳大利亚东部",
	"brazilsouth":        "巴西南部",
}

// SyncOverlayOnStartup restores the overlay window if it was enabled in saved settings.
func (a *AppState) SyncOverlayOnStartup() {
	if a.settings.OverlayEnabled {
		a.SetOverlayEnabled(true)
	}
}

// SetPartySnapshot updates the cached PlayFab Party snapshot (primarily for tests).
func (a *AppState) SetPartySnapshot(snap *PartySnapshot) {
	if snap == nil {
		a.partySnapshot = nil
	} else {
		cp := *snap
		cp.Peers = append([]PartyPeer(nil), snap.Peers...)
		a.partySnapshot = &cp
		a.partyErr = ""
	}
	if a.overlayWin != nil {
		a.syncOverlayWindowSize()
	}
}

// SetOverlayEnabled toggles the always-on-top latency overlay window and its 1s polling loop.
func (a *AppState) SetOverlayEnabled(enabled bool) {
	a.settings.OverlayEnabled = enabled
	a.persistSettings()

	if enabled {
		if a.overlayWin == nil && a.overlayFactory != nil {
			a.overlayWin = a.overlayFactory()
		}
		if a.overlayWin != nil {
			a.overlayWin.SetOpacity(1.0)
			if nh, ok := a.overlayWin.(interface{ NativeHandle() uintptr }); ok {
				suppressNativeOverlayFrame(nh.NativeHandle())
			}
			a.overlayWin.Show()
			a.syncOverlayWindowSize()
			a.overlayWin.Invalidate()
		}
		a.startOverlayPolling()
	} else {
		a.stopOverlayPolling()
		if a.overlayWin != nil {
			a.persistOverlaySize(a.overlayWin)
			a.overlayWin.Hide()
		}
	}
	a.invalidate()
}

// SetOverlayOpacity updates overlay background opacity (backward-compatible alias for SetOverlayBgOpacity).
func (a *AppState) SetOverlayOpacity(opacity float64) {
	a.SetOverlayBgOpacity(opacity)
}

// AdjustOverlayOpacity nudges overlay background opacity by delta and persists it.
func (a *AppState) AdjustOverlayOpacity(delta float64) {
	a.AdjustOverlayBgOpacity(delta)
}

// SetOverlayTextOpacity updates and persists overlay text opacity (clamped 0.25..1.0).
func (a *AppState) SetOverlayTextOpacity(opacity float64) {
	clamped := config.ClampOverlayTextOpacity(opacity)
	a.settings.OverlayTextOpacity = clamped
	a.persistSettings()
	a.invalidateAll()
}

// AdjustOverlayTextOpacity nudges overlay text opacity by delta and persists it.
func (a *AppState) AdjustOverlayTextOpacity(delta float64) {
	a.SetOverlayTextOpacity(a.settings.OverlayTextOpacity + delta)
}

// SetOverlayBgOpacity updates and persists overlay background box opacity (clamped 0.0..1.0).
func (a *AppState) SetOverlayBgOpacity(opacity float64) {
	clamped := config.ClampOverlayBgOpacity(opacity)
	a.settings.OverlayBgOpacity = clamped
	a.settings.OverlayOpacity = config.ClampOverlayOpacity(clamped)
	a.persistSettings()
	a.invalidateAll()
}

// AdjustOverlayBgOpacity nudges overlay background box opacity by delta and persists it.
func (a *AppState) AdjustOverlayBgOpacity(delta float64) {
	a.SetOverlayBgOpacity(a.settings.OverlayBgOpacity + delta)
}

// SetOverlayWidth updates and persists the overlay window width (clamped 320..960).
func (a *AppState) SetOverlayWidth(width int) {
	clamped := config.ClampOverlayWidth(width)
	a.settings.OverlayWidth = clamped
	a.persistSettings()
	if a.overlayWin != nil {
		_, curH := a.overlayWin.Size()
		if curH < overlayWindowMinHeight {
			curH = overlayHeightForSnapshot(a.settings.FontSize, a.partySnapshot, a.partyErr)
		}
		a.overlayWin.SetSize(clamped, curH)
	}
	a.invalidateAll()
}

func (a *AppState) persistOverlaySize(w overlayWindowHandle) {
	if w == nil {
		return
	}
	width, height := w.Size()
	changed := false
	if width >= config.MinOverlayWidth {
		clampedW := config.ClampOverlayWidth(width)
		if a.settings.OverlayWidth != clampedW {
			a.settings.OverlayWidth = clampedW
			changed = true
		}
	}
	if height >= config.MinOverlayHeight && a.settings.OverlayHeight != height {
		a.settings.OverlayHeight = height
		changed = true
	}
	if changed {
		a.persistSettings()
	}
}

// minOverlayHeightForFourRows returns the minimum overlay window height needed
// to render the header, 1-line summary, table header, and 4 party rows without clipping.
func minOverlayHeightForFourRows(fontSize float64) int {
	fs := config.ClampFontSize(fontSize)
	h := int(math.Ceil(fs*11.0 + 54))
	if h < config.MinOverlayHeight {
		return config.MinOverlayHeight
	}
	return h
}

// overlayHeightForSnapshot computes the tight HWND height for the current overlay state
// so no empty transparent box sits below placeholder text or fewer than 4 players.
func overlayHeightForSnapshot(fontSize float64, snap *PartySnapshot, partyErr string) int {
	fs := config.ClampFontSize(fontSize)
	if partyErr != "" || snap == nil || !snap.OK || !snap.PartyHooked || snap.ConnectionState == "plugin_unready" ||
		!snap.InNetwork || snap.ConnectionState == "not_in_room" || len(snap.Peers) == 0 {
		h := int(math.Ceil(fs*4.4 + 78))
		if h < overlayWindowMinHeight {
			return overlayWindowMinHeight
		}
		return h
	}

	_, remoteCount := orderOverlayPeers(snap.Peers)
	if remoteCount == 0 {
		h := int(math.Ceil(fs*7.4 + 74))
		if h < overlayWindowMinHeight {
			return overlayWindowMinHeight
		}
		return h
	}

	fourH := minOverlayHeightForFourRows(fs)
	rows := len(snap.Peers)
	if rows >= 4 {
		return fourH
	}
	rowH := int(math.Floor(fs*1.35 + 10))
	h := fourH - (4-rows)*rowH
	if h < overlayWindowMinHeight {
		return overlayWindowMinHeight
	}
	return h
}

func (a *AppState) syncOverlayWindowSize() {
	wantH := overlayHeightForSnapshot(a.settings.FontSize, a.partySnapshot, a.partyErr)
	w := config.ClampOverlayWidth(a.settings.OverlayWidth)
	if a.overlayWin != nil {
		curW, curH := a.overlayWin.Size()
		if curW >= config.MinOverlayWidth {
			w = config.ClampOverlayWidth(curW)
		}
		if curW != w || curH != wantH {
			a.overlayWin.SetSize(w, wantH)
		}
	}
}

func (a *AppState) scheduleOverlayGeometry(wantW, wantH int) {
	if a.overlayWin == nil || a.closed.Load() {
		return
	}
	curW, curH := a.overlayWin.Size()
	w := curW
	if wantW > 0 {
		w = config.ClampOverlayWidth(wantW)
	} else if w < config.MinOverlayWidth {
		w = config.ClampOverlayWidth(a.settings.OverlayWidth)
	}
	h := curH
	if wantH > 0 {
		h = wantH
		if h < overlayWindowMinHeight {
			h = overlayWindowMinHeight
		}
	} else if h < overlayWindowMinHeight {
		h = overlayHeightForSnapshot(a.settings.FontSize, a.partySnapshot, a.partyErr)
	}
	if w == curW && h == curH {
		return
	}
	if wantW > 0 && a.settings.OverlayWidth != w {
		a.settings.OverlayWidth = w
		a.persistSettings()
	}
	if a.win == nil {
		a.overlayWin.SetSize(w, h)
		return
	}
	if !a.overlayResizePending.CompareAndSwap(false, true) {
		return
	}
	go func(targetW, targetH int) {
		a.runOnMain(func() {
			defer a.overlayResizePending.Store(false)
			if a.closed.Load() || a.overlayWin == nil {
				return
			}
			cw, ch := a.overlayWin.Size()
			if cw != targetW || ch != targetH {
				a.overlayWin.SetSize(targetW, targetH)
			}
		})
	}(w, h)
}

func (a *AppState) createDefaultOverlayWindow() overlayWindowHandle {
	w := config.ClampOverlayWidth(a.settings.OverlayWidth)
	h := overlayHeightForSnapshot(a.settings.FontSize, a.partySnapshot, a.partyErr)
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "GBFR 房间延迟监控",
		Width:           w,
		Height:          h,
		MinWidth:        config.MinOverlayWidth,
		MinHeight:       overlayWindowMinHeight,
		Frameless:       true,
		DisableShadow:   true,
		DisableResize:   true,
		CornerRadius:    0,
		Transparent:     true,
		AlwaysOnTop:     true,
		Panel:           true,
		SkipTaskbar:     true,
		BackgroundColor: "#00000000",
		Opacity:         1.0,
		StateKey:        overlayStateKey,
		Content:         ui.View(a.OverlayView),
	})
	suppressNativeOverlayFrame(win.NativeHandle())
	win.OnResize(func() {
		a.persistOverlaySize(win)
	})
	win.OnClosed(func() {
		if a.closed.Load() {
			return
		}
		a.stopOverlayPolling()
		a.overlayWin = nil
		if a.settings.OverlayEnabled {
			a.settings.OverlayEnabled = false
			a.persistSettings()
			a.invalidate()
		}
	})
	return win
}

func (a *AppState) startOverlayPolling() {
	if a.party == nil || a.closed.Load() {
		return
	}
	a.overlayPollMu.Lock()
	if a.overlayPollingOn {
		a.overlayPollMu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	a.stopOverlayPoll = stopCh
	a.overlayPollingOn = true
	a.overlayPollMu.Unlock()

	go func() {
		a.pollPartyOnce(stopCh)
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-a.stopAuto:
				return
			case <-ticker.C:
				if a.closed.Load() {
					return
				}
				a.pollPartyOnce(stopCh)
			}
		}
	}()
}

func (a *AppState) stopOverlayPolling() {
	a.overlayPollMu.Lock()
	if a.overlayPollingOn && a.stopOverlayPoll != nil {
		close(a.stopOverlayPoll)
		a.stopOverlayPoll = nil
		a.overlayPollingOn = false
	}
	a.overlayPollMu.Unlock()
}

func (a *AppState) pollPartyOnce(stopCh <-chan struct{}) {
	if a.party == nil || a.closed.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	defer cancel()
	snap, err := a.party.GetPartyStatus(ctx)
	if a.closed.Load() {
		return
	}
	select {
	case <-stopCh:
		return
	default:
	}

	mygo.RunOnMain(func() {
		if a.closed.Load() || !a.settings.OverlayEnabled {
			return
		}
		if err != nil {
			a.partyErr = err.Error()
			a.partySnapshot = nil
			a.syncOverlayWindowSize()
		} else {
			a.partyErr = ""
			a.SetPartySnapshot(snap)
		}
		a.invalidateOverlay()
	})
}

// OverlayView renders the transparent always-on-top room latency monitor panel.
func (a *AppState) OverlayView(c *ui.Context) {
	textAlpha := float32(config.ClampOverlayTextOpacity(a.settings.OverlayTextOpacity))
	bgAlpha := float32(config.ClampOverlayBgOpacity(a.settings.OverlayBgOpacity))
	c.SetTheme(GBFROverlayTheme(a.settings.FontSize, float64(textAlpha), float64(bgAlpha)))

	bgCol := func(col ui.Color) ui.Color { return col.Alpha(bgAlpha) }
	fgCol := func(col ui.Color) ui.Color { return col.Alpha(textAlpha) }

	statusText, statusBg, statusFg := overlayStatusInfo(a.partySnapshot, a.partyErr)

	maxCardH := float32(minOverlayHeightForFourRows(a.settings.FontSize))
	panel := ui.Column(c.Key("overlay-card")).FillWidth().MaxHeight(maxCardH).Clip().Background(bgCol(ColOverlayBaseBg)).Radius(10)
	if bgAlpha > 0 {
		panel = panel.Border(1, bgCol(ColGoldDim))
	}
	panel.Children(func() {
		// Draggable top bar + quick text/background opacity and close controls
		ui.Row(c).Shrink(0).Background(bgCol(ColHeaderBg)).Padding(5, 10).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Gap(8).AlignItems(ui.Center).DragWindow().Children(func() {
				ui.Text(c, "GBFR 网络监控").FontSize(a.fontSize(0)).Bold().TextColor(fgCol(ColGoldSoft)).SingleLine()
				pillScaled(c, statusText, bgCol(statusBg), fgCol(statusFg), a.fontSize(-2))
				ui.Spacer(c)
			})

			modeLabel := "底"
			activeOpacity := a.settings.OverlayBgOpacity
			if a.overlayTextMode {
				modeLabel = "字"
				activeOpacity = a.settings.OverlayTextOpacity
			}
			if ui.Button(c, modeLabel).Padding(3, 8).Label("切换透明度调整目标").Clicked() {
				a.overlayTextMode = !a.overlayTextMode
				a.invalidateOverlay()
			}
			if ui.Button(c, "-").Padding(3, 8).Label("降低透明度").Clicked() {
				if a.overlayTextMode {
					a.AdjustOverlayTextOpacity(-0.10)
				} else {
					a.AdjustOverlayBgOpacity(-0.10)
				}
			}
			ui.Textf(c, "%d%%", int(math.Round(activeOpacity*100))).
				FontSize(a.fontSize(-2)).TextColor(fgCol(ColSilver)).SingleLine()
			if ui.Button(c, "+").Padding(3, 8).Label("提高透明度").Clicked() {
				if a.overlayTextMode {
					a.AdjustOverlayTextOpacity(0.10)
				} else {
					a.AdjustOverlayBgOpacity(0.10)
				}
			}
			if ui.Button(c, "×").Padding(3, 8).Label("关闭悬浮窗").Clicked() {
				a.SetOverlayEnabled(false)
			}
		})

		ui.Box(c).Shrink(0).Height(1).Background(bgCol(ColGoldDim))

		// Compact 1-line summary bar
		a.renderOverlaySummary(c, bgAlpha, textAlpha)

		ui.Box(c).Shrink(0).Height(1).Background(bgCol(ColBorder))

		// Peer table / state view
		a.renderOverlayPeers(c, statusText, bgAlpha, textAlpha)

		// Invisible right-edge resize handle for frameless WS_POPUP width adjustment.
		grip := ui.Box(c.Key("overlay-resize-ew")).Absolute().Right(0).Top(0).Width(6).FillHeight().Cursor(ui.CursorResizeEW)
		if dx, _, ok := grip.Dragged(); ok && dx != 0 {
			baseW := a.settings.OverlayWidth
			if a.overlayWin != nil {
				if cw, _ := a.overlayWin.Size(); cw >= config.MinOverlayWidth {
					baseW = cw
				}
			}
			a.scheduleOverlayGeometry(baseW+int(math.Round(float64(dx))), 0)
		}
	})

	if b := panel.Bounds(); b.H > 0 && a.overlayWin != nil {
		wantH := int(math.Ceil(float64(b.H)))
		if cw, ch := a.overlayWin.Size(); cw > 0 && wantH >= overlayWindowMinHeight && ch != wantH {
			a.scheduleOverlayGeometry(cw, wantH)
		}
	}
}

func (a *AppState) renderOverlaySummary(c *ui.Context, bgAlpha, textAlpha float32) {
	bgCol := func(col ui.Color) ui.Color { return col.Alpha(bgAlpha) }
	fgCol := func(col ui.Color) ui.Color { return col.Alpha(textAlpha) }

	regionText := "—"
	relayRTTText := "—"
	relayRTTColor := ColSilver
	playerCountText := "—"

	if a.partySnapshot != nil && a.partySnapshot.InNetwork {
		regionText = formatAzureRegionShort(a.partySnapshot.Region)
		if a.partySnapshot.RelayRTTMs >= 0 {
			relayRTTText = fmt.Sprintf("%d ms", a.partySnapshot.RelayRTTMs)
			relayRTTColor = latencyColor(a.partySnapshot.RelayRTTMs)
		}
		playerCountText = fmt.Sprintf("%d人", len(a.partySnapshot.Peers))
	}

	ui.Row(c).Shrink(0).Background(bgCol(ColPanelBg)).Padding(5, 12).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "区域:").FontSize(a.fontSize(-2)).TextColor(fgCol(ColSilver)).SingleLine()
			ui.Text(c, regionText).FontSize(a.fontSize(-1)).Bold().TextColor(fgCol(ColIvory)).SingleLine()
		})
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "中继:").FontSize(a.fontSize(-2)).TextColor(fgCol(ColSilver)).SingleLine()
			ui.Text(c, relayRTTText).FontSize(a.fontSize(-1)).Bold().TextColor(fgCol(relayRTTColor)).SingleLine()
		})
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "人数:").FontSize(a.fontSize(-2)).TextColor(fgCol(ColSilver)).SingleLine()
			ui.Text(c, playerCountText).FontSize(a.fontSize(-1)).Bold().TextColor(fgCol(ColIvory)).SingleLine()
		})
	})
}

func (a *AppState) renderOverlayPeers(c *ui.Context, statusText string, bgAlpha, textAlpha float32) {
	bgCol := func(col ui.Color) ui.Color { return col.Alpha(bgAlpha) }
	fgCol := func(col ui.Color) ui.Color { return col.Alpha(textAlpha) }

	snap := a.partySnapshot
	if snap == nil || !snap.OK || !snap.PartyHooked || snap.ConnectionState == "plugin_unready" {
		ui.Column(c).Center().Padding(14, 16).Gap(6).Children(func() {
			ui.Text(c, "未加载插件").FontSize(a.fontSize(0)).Bold().TextColor(fgCol(ColGoldSoft))
			ui.Text(c, "请先启动游戏并加载 plugin\\xinput9_1_0.dll").
				FontSize(a.fontSize(-1)).TextColor(fgCol(ColSilver))
		})
		return
	}
	if !snap.InNetwork || snap.ConnectionState == "not_in_room" {
		ui.Column(c).Center().Padding(14, 16).Gap(6).Children(func() {
			ui.Text(c, "当前未在联机房间中").FontSize(a.fontSize(0)).Bold().TextColor(fgCol(ColIvory))
			ui.Text(c, "加入自由大厅或进入任务房间后，将实时显示中继与成员延迟").
				FontSize(a.fontSize(-1)).TextColor(fgCol(ColSilver))
		})
		return
	}
	if len(snap.Peers) == 0 {
		ui.Column(c).Center().Padding(14, 16).Gap(6).Children(func() {
			ui.Text(c, statusText+" · 暂无其他玩家").FontSize(a.fontSize(0)).Bold().TextColor(fgCol(ColIvory))
			ui.Text(c, "等待其他联机成员接入 PlayFab Party 网络…").
				FontSize(a.fontSize(-1)).TextColor(fgCol(ColSilver))
		})
		return
	}

	orderedPeers, remoteCount := orderOverlayPeers(snap.Peers)

	ui.Column(c).Shrink(1).MinHeight(0).Children(func() {
		ui.Row(c).Shrink(0).Background(bgCol(ColHeaderBg)).Padding(4, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "玩家").FontSize(a.fontSize(-2)).Bold().TextColor(fgCol(ColSilver)).Grow(1).MinWidth(0)
			ui.Text(c, "延迟").FontSize(a.fontSize(-2)).Bold().TextColor(fgCol(ColSilver)).Width(64 * a.fontScale())
			ui.Text(c, "连接状态").FontSize(a.fontSize(-2)).Bold().TextColor(fgCol(ColSilver)).Width(70 * a.fontScale())
			ui.Text(c, "传输方式").FontSize(a.fontSize(-2)).Bold().TextColor(fgCol(ColSilver)).Width(88 * a.fontScale())
		})

		ui.Scroll(c).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Children(func() {
				for idx, peer := range orderedPeers {
					rowBg := ColWindowBg
					if idx%2 == 1 {
						rowBg = ColPanelBg
					}
					ui.Row(c).Background(bgCol(rowBg)).Padding(4, 12).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, formatPeerLabel(peer)).
							FontSize(a.fontSize(-1)).TextColor(fgCol(ColIvory)).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

						rttText, rttCol := peerLatencyDisplay(peer)
						ui.Text(c, rttText).
							FontSize(a.fontSize(-1)).Bold().TextColor(fgCol(rttCol)).SingleLine().Width(64 * a.fontScale())

						peerStateText, peerStateCol := peerConnectionStatus(peer, snap.ConnectionState)
						ui.Text(c, peerStateText).
							FontSize(a.fontSize(-1)).TextColor(fgCol(peerStateCol)).SingleLine().Width(70 * a.fontScale())

						ui.Box(c).Width(88 * a.fontScale()).Children(func() {
							badgeText, badgeBg, badgeFg := transportBadge(peer)
							pillScaled(c, badgeText, bgCol(badgeBg), fgCol(badgeFg), a.fontSize(-2))
						})
					})
				}

				if remoteCount == 0 {
					ui.Column(c).Center().Padding(10, 12).Children(func() {
						ui.Text(c, "等待其他联机成员接入…").
							FontSize(a.fontSize(-1)).TextColor(fgCol(ColSilver))
					})
				}
			})
		})
	})
}

func overlayStatusInfo(snap *PartySnapshot, errText string) (string, ui.Color, ui.Color) {
	if errText != "" || snap == nil || !snap.OK || !snap.PartyHooked || snap.ConnectionState == "plugin_unready" {
		return "未加载插件", ColPanelBg, ColSilver
	}
	if !snap.InNetwork || snap.ConnectionState == "not_in_room" {
		return "未在房间", ColPassBg, ColPassText
	}
	if snap.ConnectionState == "connecting" {
		return "连接中", ColPassBg, ColPassText
	}
	return "已连接", ColOpenBg, ColOpenText
}

// orderOverlayPeers places remote teammates first (sorted by known Slot 0..3
// ascending, then connected UniqueID > 0 ascending, then connecting UniqueID == 0
// in stable order) and local endpoint(s) last so "(本机)" never pushes a remote teammate below the fold.
func orderOverlayPeers(peers []PartyPeer) ([]PartyPeer, int) {
	remote := make([]PartyPeer, 0, len(peers))
	local := make([]PartyPeer, 0, 1)
	for _, p := range peers {
		if p.Local {
			local = append(local, p)
		} else {
			remote = append(remote, p)
		}
	}
	sort.SliceStable(remote, func(i, j int) bool {
		a, b := remote[i], remote[j]
		aHasSlot := a.Slot >= 0
		bHasSlot := b.Slot >= 0
		if aHasSlot != bHasSlot {
			return aHasSlot
		}
		if aHasSlot && a.Slot != b.Slot {
			return a.Slot < b.Slot
		}
		aHasUID := a.UniqueID > 0
		bHasUID := b.UniqueID > 0
		if aHasUID != bHasUID {
			return aHasUID
		}
		if aHasUID && a.UniqueID != b.UniqueID {
			return a.UniqueID < b.UniqueID
		}
		return false
	})
	ordered := make([]PartyPeer, 0, len(peers))
	ordered = append(ordered, remote...)
	ordered = append(ordered, local...)
	return ordered, len(remote)
}

func formatAzureRegion(region string) string {
	r := strings.TrimSpace(strings.ToLower(region))
	if r == "" {
		return "—"
	}
	if label, ok := azureRegionNames[r]; ok {
		return fmt.Sprintf("%s (%s)", label, r)
	}
	return region
}

func formatAzureRegionShort(region string) string {
	r := strings.TrimSpace(strings.ToLower(region))
	if r == "" {
		return "—"
	}
	if label, ok := azureRegionNames[r]; ok {
		return label
	}
	return strings.TrimSpace(region)
}

func latencyColor(ms int) ui.Color {
	switch {
	case ms < 0:
		return ColSilver
	case ms <= 60:
		return ColOpenText
	case ms <= 120:
		return ColPassText
	default:
		return ColLockText
	}
}

func peerLatencyDisplay(peer PartyPeer) (string, ui.Color) {
	if peer.Local {
		return "本机", ColSilver
	}
	if peer.RTTMs >= 0 {
		return fmt.Sprintf("%d ms", peer.RTTMs), latencyColor(peer.RTTMs)
	}
	return "—", ColSilver
}

func peerConnectionStatus(peer PartyPeer, netState string) (string, ui.Color) {
	if peer.Local {
		if strings.EqualFold(strings.TrimSpace(netState), "connecting") {
			return "连接中", ColPassText
		}
		return "已连接", ColOpenText
	}
	return peerConnectionLabel(peer.ConnectionState)
}

func peerConnectionLabel(state string) (string, ui.Color) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "connected":
		return "已连接", ColOpenText
	case "connecting":
		return "连接中", ColPassText
	default:
		return "未知", ColSilver
	}
}

func transportBadge(peer PartyPeer) (string, ui.Color, ui.Color) {
	if peer.Local {
		return "本地端点", ColTypeQuestBg, ColIvory
	}
	ct := strings.ToLower(strings.TrimSpace(peer.ConnectionType))
	if peer.IsRelay || ct == "relay" {
		return "Azure 中继", ColSteamBg, ColAzure
	}
	if ct == "direct" {
		return "直连 P2P", ColOpenBg, ColOpenText
	}
	return "未知", ColPanelBg, ColSilver
}

func formatPeerPlatform(platform string) string {
	p := strings.TrimSpace(platform)
	switch strings.ToLower(p) {
	case "":
		return ""
	case "0", "windows", "win":
		return "Windows"
	case "1", "steam":
		return "Steam"
	case "2", "ps4", "playstation4":
		return "PS4"
	case "3", "ps5", "playstation5":
		return "PS5"
	case "4", "xbox":
		return "Xbox"
	case "5", "switch", "switch2", "switch 2", "ns2":
		return "Switch 2"
	default:
		return p
	}
}

func shortenEntityID(eid string) string {
	runes := []rune(strings.TrimSpace(eid))
	if len(runes) <= 10 {
		return string(runes)
	}
	return string(runes[:8]) + "…"
}

func formatPeerLabel(peer PartyPeer) string {
	nickname := strings.TrimSpace(peer.InGameName)
	if nickname == "" {
		nickname = strings.TrimSpace(peer.Name)
	}
	if nickname == "" {
		nickname = strings.TrimSpace(peer.PlatformName)
	}
	platform := formatPeerPlatform(peer.Platform)

	hasRealName := nickname != ""
	parts := make([]string, 0, 4)
	if peer.Local {
		if hasRealName {
			parts = append(parts, nickname)
		} else {
			parts = append(parts, "本机玩家")
		}
	} else {
		switch {
		case hasRealName:
			parts = append(parts, nickname)
		case shortenEntityID(peer.EntityID) != "":
			parts = append(parts, shortenEntityID(peer.EntityID))
		default:
			parts = append(parts, "玩家")
		}
	}

	if peer.Leader {
		parts = append(parts, "[房主]")
	}
	if platform != "" {
		parts = append(parts, "["+platform+"]")
	}
	if peer.Local {
		parts = append(parts, "(本机)")
	} else if !hasRealName && peer.UniqueID > 0 {
		parts = append(parts, fmt.Sprintf("#%d", peer.UniqueID))
	}
	return strings.Join(parts, " ")
}
