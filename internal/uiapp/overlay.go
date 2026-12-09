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
	maxOverlayManualHeight = 720
)

type overlayResizeEdge uint8

const (
	overlayEdgeNone overlayResizeEdge = iota
	overlayEdgeEast
	overlayEdgeWest
	overlayEdgeSouth
	overlayEdgeSouthEast
	overlayEdgeSouthWest
)

type overlayNativeAnchor struct {
	valid   bool
	cursorX int32
	cursorY int32
	left    int32
	top     int32
	right   int32
	bottom  int32
	scale   float64
}

type overlayLayoutSig struct {
	width       int
	fontBits    uint64
	status      string
	peerCount   int
	remoteCount int
	hasErr      bool
	manualH     int
}

type overlayGeometryReq struct {
	valid        bool
	dipW         int
	dipH         int
	usePixelRect bool
	pxX          int32
	pxY          int32
	pxW          int32
	pxH          int32
	moveOrigin   bool
}

type overlayDragState struct {
	active  bool
	edge    overlayResizeEdge
	startW  int
	startH  int
	accumDX float64
	accumDY float64
	native  overlayNativeAnchor
}

var overlayCornerGripSVG = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 12 12"><path d="M10 3L3 10M10 7L7 10" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>`))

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
		a.onOverlayContentChanged()
	}
}

// SetOverlayEnabled toggles the always-on-top latency overlay window and its 1s polling loop.
func (a *AppState) SetOverlayEnabled(enabled bool) {
	a.settings.OverlayEnabled = enabled
	a.persistSettings()

	if enabled {
		a.overlayManualHeight = 0
		a.lastOverlayNaturalH = 0
		a.lastOverlaySig = overlayLayoutSig{}
		a.overlayDrag = overlayDragState{}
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
		a.overlayDrag = overlayDragState{}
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
		targetH := a.overlayManualHeight
		if targetH < overlayWindowMinHeight {
			if a.lastOverlayNaturalH >= overlayWindowMinHeight {
				targetH = a.lastOverlayNaturalH
			} else {
				_, curH := a.overlayWin.Size()
				targetH = curH
				if targetH < overlayWindowMinHeight {
					targetH = overlayHeightForSnapshot(a.settings.FontSize, a.partySnapshot, a.partyErr)
				}
			}
		}
		a.overlayWin.SetSize(clamped, targetH)
	}
	a.invalidateAll()
}

// ResetOverlayAutoHeight clears any manual height override and snaps back to exact content height.
func (a *AppState) ResetOverlayAutoHeight() {
	a.overlayManualHeight = 0
	a.lastOverlaySig = overlayLayoutSig{}
	if a.overlayWin != nil && a.lastOverlayNaturalH >= overlayWindowMinHeight {
		curW, _ := a.overlayWin.Size()
		if curW < config.MinOverlayWidth {
			curW = config.ClampOverlayWidth(a.settings.OverlayWidth)
		}
		a.requestOverlaySize(curW, a.lastOverlayNaturalH, false)
	}
	a.invalidateAll()
}

func (a *AppState) onOverlayContentChanged() {
	if a.overlayWin == nil {
		return
	}
	if a.win == nil && a.lastOverlayNaturalH == 0 {
		a.syncOverlayWindowSize()
		return
	}
	a.invalidateOverlay()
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

func (a *AppState) overlayNativeHWND() uintptr {
	if a.overlayWin == nil {
		return 0
	}
	if nh, ok := a.overlayWin.(interface{ NativeHandle() uintptr }); ok {
		return nh.NativeHandle()
	}
	return 0
}

func (a *AppState) enqueueOverlayGeometry(req overlayGeometryReq, persistWidth bool) {
	if a.overlayWin == nil || a.closed.Load() {
		return
	}
	if req.dipW > 0 {
		req.dipW = config.ClampOverlayWidth(req.dipW)
	} else {
		cw, _ := a.overlayWin.Size()
		if cw >= config.MinOverlayWidth {
			req.dipW = config.ClampOverlayWidth(cw)
		} else {
			req.dipW = config.ClampOverlayWidth(a.settings.OverlayWidth)
		}
	}
	if req.dipH < overlayWindowMinHeight {
		if a.lastOverlayNaturalH >= overlayWindowMinHeight {
			req.dipH = a.lastOverlayNaturalH
		} else {
			req.dipH = overlayHeightForSnapshot(a.settings.FontSize, a.partySnapshot, a.partyErr)
		}
	}

	if a.settings.OverlayWidth != req.dipW {
		a.settings.OverlayWidth = req.dipW
		if persistWidth {
			a.persistSettings()
		}
	}

	if a.win == nil {
		cw, ch := a.overlayWin.Size()
		if cw != req.dipW || ch != req.dipH {
			a.overlayWin.SetSize(req.dipW, req.dipH)
		}
		return
	}

	req.valid = true
	a.overlayGeoMu.Lock()
	a.overlayPendingGeo = req
	a.overlayGeoMu.Unlock()

	if !a.overlayResizePending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		a.runOnMain(func() {
			for {
				a.overlayGeoMu.Lock()
				next := a.overlayPendingGeo
				a.overlayPendingGeo = overlayGeometryReq{}
				a.overlayGeoMu.Unlock()

				if !next.valid || a.closed.Load() || a.overlayWin == nil {
					a.overlayResizePending.Store(false)
					a.overlayGeoMu.Lock()
					again := a.overlayPendingGeo.valid
					a.overlayGeoMu.Unlock()
					if !again || !a.overlayResizePending.CompareAndSwap(false, true) {
						return
					}
					continue
				}

				hwnd := a.overlayNativeHWND()
				if next.usePixelRect && hwnd != 0 {
					overlayApplyNativeRect(hwnd, next.pxX, next.pxY, next.pxW, next.pxH, next.moveOrigin)
				} else {
					cw, ch := a.overlayWin.Size()
					if cw != next.dipW || ch != next.dipH {
						a.overlayWin.SetSize(next.dipW, next.dipH)
					}
				}
			}
		})
	}()
}

func (a *AppState) requestOverlaySize(wantW, wantH int, persistWidth bool) {
	a.enqueueOverlayGeometry(overlayGeometryReq{
		dipW: wantW,
		dipH: wantH,
	}, persistWidth)
}

func (a *AppState) requestOverlayNativeRect(pxX, pxY, pxW, pxH int32, dipW, dipH int, moveOrigin bool) {
	a.enqueueOverlayGeometry(overlayGeometryReq{
		dipW:         dipW,
		dipH:         dipH,
		usePixelRect: true,
		pxX:          pxX,
		pxY:          pxY,
		pxW:          pxW,
		pxH:          pxH,
		moveOrigin:   moveOrigin,
	}, false)
}

func (a *AppState) scheduleOverlayFollowUpFrame() {
	if a.win == nil || a.overlayWin == nil || a.closed.Load() {
		return
	}
	if !a.overlayInvalidateDue.CompareAndSwap(false, true) {
		return
	}
	go func() {
		a.runOnMain(func() {
			a.overlayInvalidateDue.Store(false)
			if a.closed.Load() || a.overlayWin == nil {
				return
			}
			a.invalidateOverlay()
		})
	}()
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampInt32(v, lo, hi int32) int32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (a *AppState) handleOverlayResizeGrip(grip ui.Element, edge overlayResizeEdge) {
	dx, dy, dragging := grip.Dragged()
	if !dragging {
		if a.overlayDrag.active && a.overlayDrag.edge == edge {
			a.overlayDrag = overlayDragState{}
			a.persistSettings()
			a.invalidateAll()
		}
		return
	}

	if !a.overlayDrag.active || a.overlayDrag.edge != edge {
		startW := config.ClampOverlayWidth(a.settings.OverlayWidth)
		startH := a.overlayManualHeight
		if startH < overlayWindowMinHeight {
			startH = a.lastOverlayNaturalH
		}
		if a.overlayWin != nil {
			cw, ch := a.overlayWin.Size()
			if cw >= config.MinOverlayWidth {
				startW = config.ClampOverlayWidth(cw)
			}
			if ch >= overlayWindowMinHeight {
				startH = ch
			}
		}
		if startH < overlayWindowMinHeight {
			startH = overlayHeightForSnapshot(a.settings.FontSize, a.partySnapshot, a.partyErr)
		}
		a.overlayDrag = overlayDragState{
			active: true,
			edge:   edge,
			startW: startW,
			startH: startH,
			native: overlayCaptureNativeAnchor(a.overlayNativeHWND()),
		}
	}

	a.overlayDrag.accumDX += float64(dx)
	a.overlayDrag.accumDY += float64(dy)

	hasEast := edge == overlayEdgeEast || edge == overlayEdgeSouthEast
	hasWest := edge == overlayEdgeWest || edge == overlayEdgeSouthWest
	hasSouth := edge == overlayEdgeSouth || edge == overlayEdgeSouthEast || edge == overlayEdgeSouthWest

	if a.overlayDrag.native.valid {
		cx, cy, ok := overlaySampleNativeCursor()
		if !ok {
			return
		}
		nav := a.overlayDrag.native
		dxPx := cx - nav.cursorX
		dyPx := cy - nav.cursorY
		if dxPx == 0 && dyPx == 0 {
			return
		}
		toPx := func(dip int) int32 { return int32(math.Round(float64(dip) * nav.scale)) }
		minWpx, maxWpx := toPx(config.MinOverlayWidth), toPx(config.MaxOverlayWidth)
		minHpx, maxHpx := toPx(overlayWindowMinHeight), toPx(maxOverlayManualHeight)

		left, top, right, bottom := nav.left, nav.top, nav.right, nav.bottom
		moveOrigin := false
		if hasEast {
			wPx := clampInt32((nav.right-nav.left)+dxPx, minWpx, maxWpx)
			right = left + wPx
		} else if hasWest {
			wPx := clampInt32((nav.right-nav.left)-dxPx, minWpx, maxWpx)
			left = right - wPx
			moveOrigin = true
		}

		dipW := config.ClampOverlayWidth(int(math.Round(float64(right-left) / nav.scale)))
		dipH := int(math.Round(float64(bottom-top) / nav.scale))
		if hasSouth {
			if a.overlayManualHeight == 0 && absInt(int(dyPx)) < 3 && (hasEast || hasWest) {
				if a.lastOverlayNaturalH >= overlayWindowMinHeight {
					dipH = a.lastOverlayNaturalH
					bottom = top + toPx(dipH)
				}
			} else {
				hPx := clampInt32((nav.bottom-nav.top)+dyPx, minHpx, maxHpx)
				rawDipH := clampInt(int(math.Round(float64(hPx)/nav.scale)), overlayWindowMinHeight, maxOverlayManualHeight)
				prevManual := a.overlayManualHeight
				if a.lastOverlayNaturalH >= overlayWindowMinHeight && absInt(rawDipH-a.lastOverlayNaturalH) <= 6 {
					a.overlayManualHeight = 0
					dipH = a.lastOverlayNaturalH
					bottom = top + toPx(dipH)
				} else {
					a.overlayManualHeight = rawDipH
					dipH = rawDipH
					bottom = top + hPx
				}
				if (prevManual == 0) != (a.overlayManualHeight == 0) {
					a.scheduleOverlayFollowUpFrame()
				}
			}
		} else if a.overlayManualHeight == 0 && a.lastOverlayNaturalH >= overlayWindowMinHeight {
			dipH = a.lastOverlayNaturalH
			bottom = top + toPx(dipH)
		}

		a.requestOverlayNativeRect(left, top, right-left, bottom-top, dipW, dipH, moveOrigin)
		return
	}

	if dx == 0 && dy == 0 {
		return
	}
	targetW := a.overlayDrag.startW
	if hasEast {
		targetW = config.ClampOverlayWidth(a.overlayDrag.startW + int(math.Round(a.overlayDrag.accumDX)))
	} else if hasWest {
		targetW = config.ClampOverlayWidth(a.overlayDrag.startW - int(math.Round(a.overlayDrag.accumDX)))
	}

	targetH := a.overlayDrag.startH
	if hasSouth {
		if a.overlayManualHeight == 0 && math.Abs(a.overlayDrag.accumDY) < 3 && (hasEast || hasWest) {
			if a.lastOverlayNaturalH >= overlayWindowMinHeight {
				targetH = a.lastOverlayNaturalH
			}
		} else {
			rawH := clampInt(a.overlayDrag.startH+int(math.Round(a.overlayDrag.accumDY)), overlayWindowMinHeight, maxOverlayManualHeight)
			prevManual := a.overlayManualHeight
			if a.lastOverlayNaturalH >= overlayWindowMinHeight && absInt(rawH-a.lastOverlayNaturalH) <= 6 {
				a.overlayManualHeight = 0
				targetH = a.lastOverlayNaturalH
			} else {
				a.overlayManualHeight = rawH
				targetH = rawH
			}
			if (prevManual == 0) != (a.overlayManualHeight == 0) {
				a.scheduleOverlayFollowUpFrame()
			}
		}
	} else if a.overlayManualHeight == 0 && a.lastOverlayNaturalH >= overlayWindowMinHeight {
		targetH = a.lastOverlayNaturalH
	}

	a.requestOverlaySize(targetW, targetH, false)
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
			a.onOverlayContentChanged()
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
	winW, _ := c.Size()

	peerCount := 0
	remoteCount := 0
	if a.partySnapshot != nil && a.partySnapshot.InNetwork {
		peerCount = len(a.partySnapshot.Peers)
		_, remoteCount = orderOverlayPeers(a.partySnapshot.Peers)
	}

	var card ui.Element
	wrap := ui.Column(c.Key("overlay-wrap")).FillWidth().Shrink(0)
	wrap.Children(func() {
		card = ui.Column(c.Key("overlay-card")).FillWidth().Shrink(0).Clip().Background(bgCol(ColOverlayBaseBg)).Radius(10)
		if a.overlayManualHeight > 0 {
			card = card.Height(float32(a.overlayManualHeight))
		}
		if bgAlpha > 0 {
			card = card.Border(1, bgCol(ColGoldDim))
		}
		card.Children(func() {
			// Draggable top bar + quick text/background opacity and close controls
			ui.Row(c).Shrink(0).Background(bgCol(ColHeaderBg)).Padding(5, 10).Gap(4).AlignItems(ui.Center).Children(func() {
				titleText := "GBFR 网络监控"
				if winW > 0 && winW < 380 {
					titleText = "网络监控"
				}
				ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).DragWindow().Children(func() {
					ui.Text(c, titleText).FontSize(a.fontSize(0)).Bold().TextColor(fgCol(ColGoldSoft)).SingleLine().Ellipsis("…").MinWidth(0)
					pillScaled(c, statusText, bgCol(statusBg), fgCol(statusFg), a.fontSize(-2))
					ui.Spacer(c)
				})

				if a.overlayManualHeight > 0 {
					if ui.Button(c, "自适应").Padding(3, 6).Label("恢复高度自动贴合").Clicked() {
						a.ResetOverlayAutoHeight()
					}
				}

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
		})

		// Unclipped 5-zone edge & corner resize handles (leaves top header bar clear).
		east := ui.Box(c.Key("overlay-resize-e")).Absolute().Right(0).Top(34).Bottom(16).Width(8).Cursor(ui.CursorResizeEW)
		a.handleOverlayResizeGrip(east, overlayEdgeEast)

		west := ui.Box(c.Key("overlay-resize-w")).Absolute().Left(0).Top(34).Bottom(16).Width(8).Cursor(ui.CursorResizeEW)
		a.handleOverlayResizeGrip(west, overlayEdgeWest)

		south := ui.Box(c.Key("overlay-resize-s")).Absolute().Left(16).Right(18).Bottom(0).Height(8).Cursor(ui.CursorResizeNS)
		if south.DoubleClicked() {
			a.ResetOverlayAutoHeight()
		}
		a.handleOverlayResizeGrip(south, overlayEdgeSouth)

		southWest := ui.Box(c.Key("overlay-resize-sw")).Absolute().Left(0).Bottom(0).Width(16).Height(16).Cursor(ui.CursorResizeNESW)
		if southWest.DoubleClicked() {
			a.ResetOverlayAutoHeight()
		}
		a.handleOverlayResizeGrip(southWest, overlayEdgeSouthWest)

		gripAlpha := textAlpha * 0.65
		if gripAlpha < 0.35 {
			gripAlpha = 0.35
		}
		southEast := ui.Box(c.Key("overlay-resize-se")).
			Absolute().Right(0).Bottom(0).Width(18).Height(18).
			Cursor(ui.CursorResizeNWSE)
		southEast.Children(func() {
			ui.Image(c, overlayCornerGripSVG).Absolute().Right(3).Bottom(3).Width(11).Height(11).TextColor(ColGoldSoft.Alpha(gripAlpha))
		})
		if southEast.DoubleClicked() {
			a.ResetOverlayAutoHeight()
		}
		a.handleOverlayResizeGrip(southEast, overlayEdgeSouthEast)
	})

	sig := overlayLayoutSig{
		width:       int(math.Round(float64(winW))),
		fontBits:    math.Float64bits(a.settings.FontSize),
		status:      statusText,
		peerCount:   peerCount,
		remoteCount: remoteCount,
		hasErr:      a.partyErr != "",
		manualH:     a.overlayManualHeight,
	}
	if sig != a.lastOverlaySig {
		a.lastOverlaySig = sig
		a.scheduleOverlayFollowUpFrame()
	}

	if b := card.Bounds(); b.H > 0 && a.overlayManualHeight == 0 {
		wantH := int(math.Ceil(float64(b.H)))
		if wantH < overlayWindowMinHeight {
			wantH = overlayWindowMinHeight
		}
		a.lastOverlayNaturalH = wantH
		if a.overlayWin != nil && !a.overlayDrag.active {
			cw, ch := a.overlayWin.Size()
			if cw < config.MinOverlayWidth {
				cw = config.ClampOverlayWidth(a.settings.OverlayWidth)
			}
			if absInt(ch-wantH) > 1 {
				a.requestOverlaySize(cw, wantH, false)
			}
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

	ui.Row(c).Shrink(0).Background(bgCol(ColPanelBg)).Padding(5, 12).Gap(12).Wrap().AlignItems(ui.Center).Children(func() {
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
		ui.Column(c).Shrink(0).Center().Padding(14, 16).Gap(6).Children(func() {
			ui.Text(c, "未加载插件").FontSize(a.fontSize(0)).Bold().TextColor(fgCol(ColGoldSoft))
			ui.Text(c, "启动游戏后将自动部署并接入内置直连插件（无需手动放置 DLL）").
				FontSize(a.fontSize(-1)).TextColor(fgCol(ColSilver))
		})
		return
	}
	if !snap.InNetwork || snap.ConnectionState == "not_in_room" {
		ui.Column(c).Shrink(0).Center().Padding(14, 16).Gap(6).Children(func() {
			ui.Text(c, "当前未在联机房间中").FontSize(a.fontSize(0)).Bold().TextColor(fgCol(ColIvory))
			ui.Text(c, "加入自由大厅或进入任务房间后，将实时显示中继与成员延迟").
				FontSize(a.fontSize(-1)).TextColor(fgCol(ColSilver))
		})
		return
	}
	if len(snap.Peers) == 0 {
		ui.Column(c).Shrink(0).Center().Padding(14, 16).Gap(6).Children(func() {
			ui.Text(c, statusText+" · 暂无其他玩家").FontSize(a.fontSize(0)).Bold().TextColor(fgCol(ColIvory))
			ui.Text(c, "等待其他联机成员接入 PlayFab Party 网络…").
				FontSize(a.fontSize(-1)).TextColor(fgCol(ColSilver))
		})
		return
	}

	orderedPeers, remoteCount := orderOverlayPeers(snap.Peers)

	renderRows := func() {
		ui.Column(c).Shrink(0).Children(func() {
			for idx, peer := range orderedPeers {
				rowBg := ColWindowBg
				if idx%2 == 1 {
					rowBg = ColPanelBg
				}
				ui.Row(c).Shrink(0).Background(bgCol(rowBg)).Padding(4, 12).Gap(8).AlignItems(ui.Center).Children(func() {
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
				ui.Column(c).Shrink(0).Center().Padding(10, 12).Children(func() {
					ui.Text(c, "等待其他联机成员接入…").
						FontSize(a.fontSize(-1)).TextColor(fgCol(ColSilver))
				})
			}
		})
	}

	peersCol := ui.Column(c)
	if a.overlayManualHeight > 0 {
		peersCol = peersCol.Grow(1).Shrink(1).MinHeight(0)
	} else {
		peersCol = peersCol.Shrink(0)
	}
	peersCol.Children(func() {
		ui.Row(c).Shrink(0).Background(bgCol(ColHeaderBg)).Padding(4, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "玩家").FontSize(a.fontSize(-2)).Bold().TextColor(fgCol(ColSilver)).Grow(1).MinWidth(0)
			ui.Text(c, "延迟").FontSize(a.fontSize(-2)).Bold().TextColor(fgCol(ColSilver)).Width(64 * a.fontScale())
			ui.Text(c, "连接状态").FontSize(a.fontSize(-2)).Bold().TextColor(fgCol(ColSilver)).Width(70 * a.fontScale())
			ui.Text(c, "传输方式").FontSize(a.fontSize(-2)).Bold().TextColor(fgCol(ColSilver)).Width(88 * a.fontScale())
		})

		if a.overlayManualHeight > 0 {
			ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).Children(renderRows)
		} else {
			renderRows()
		}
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
