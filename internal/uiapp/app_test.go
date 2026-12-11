package uiapp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/config"
	"gbfr-lobby-browser/internal/gamedata"
	"gbfr-lobby-browser/internal/gamejoin"
	"gbfr-lobby-browser/internal/playfab"
)

type mockBridge struct {
	mu           sync.Mutex
	ready        bool
	joined       chan string
	joinedTarget chan JoinTarget
	joinTimeout  chan time.Duration
	joinErr      error
}

func (m *mockBridge) CheckHealth(_ context.Context) (*gamejoin.HealthStatus, error) {
	return &gamejoin.HealthStatus{OK: true, Ready: m.ready, CbID: 0x151, HasHook: true}, nil
}

func (m *mockBridge) JoinSession(_ context.Context, sessionID string) error {
	m.mu.Lock()
	ch := m.joined
	err := m.joinErr
	m.mu.Unlock()
	if ch != nil {
		ch <- sessionID
	}
	return err
}

func (m *mockBridge) JoinLobby(ctx context.Context, target JoinTarget) error {
	m.mu.Lock()
	ch := m.joined
	tch := m.joinedTarget
	dch := m.joinTimeout
	err := m.joinErr
	m.mu.Unlock()
	if dch != nil {
		if dl, ok := ctx.Deadline(); ok {
			dch <- time.Until(dl)
		}
	}
	if ch != nil {
		ch <- target.SessionID
	}
	if tch != nil {
		tch <- target
	}
	return err
}

type mockPartyMonitor struct {
	mu    sync.Mutex
	calls atomic.Int32
	snap  *PartySnapshot
	err   error
}

func (m *mockPartyMonitor) GetPartyStatus(_ context.Context) (*PartySnapshot, error) {
	m.calls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snap, m.err
}

type mockOverlayWindow struct {
	mu          sync.Mutex
	visible     bool
	closed      bool
	opacity     float64
	width       int
	height      int
	invalidated int
}

func (w *mockOverlayWindow) Show() {
	w.mu.Lock()
	w.visible = true
	w.mu.Unlock()
}

func (w *mockOverlayWindow) Hide() {
	w.mu.Lock()
	w.visible = false
	w.mu.Unlock()
}

func (w *mockOverlayWindow) Close() {
	w.mu.Lock()
	w.visible = false
	w.closed = true
	w.mu.Unlock()
}

func (w *mockOverlayWindow) Invalidate() {
	w.mu.Lock()
	w.invalidated++
	w.mu.Unlock()
}

func (w *mockOverlayWindow) SetOpacity(v float64) {
	w.mu.Lock()
	w.opacity = v
	w.mu.Unlock()
}

func (w *mockOverlayWindow) Size() (int, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.width, w.height
}

func (w *mockOverlayWindow) SetSize(width, height int) {
	w.mu.Lock()
	w.width = width
	w.height = height
	w.mu.Unlock()
}

func sampleLobbies() []playfab.Lobby {
	return []playfab.Lobby{
		{
			LobbyID:          "lobby-open-steam",
			SessionID:        "AAAABBBBCCCCDDDD",
			ConnectionString: "conn-open-steam",
			CurrentPlayers:   2,
			MaxPlayers:       4,
			MembershipLock:   "Unlocked",
			IsQuestMatch:     false,
			QuestID:          4223776,
			QuestHex:         "407320",
			QuestName:        "终末的幻象",
			DifficultyLabel:  "PROUD",
			Level:            100,
			Power:            34500,
			Region:           1,
			RegionLabel:      "日本",
			LeaderName:       "Gran",
			LeaderPlatform:   1,
			PlatformLabel:    "Steam",
		},
		{
			LobbyID:         "lobby-locked-ps5",
			SessionID:       "1111222233334444",
			CurrentPlayers:  3,
			MaxPlayers:      4,
			MembershipLock:  "Locked",
			IsLocked:        true,
			InProgress:      true,
			IsQuestMatch:    false,
			QuestID:         4240148,
			QuestHex:        "40B314",
			QuestName:       "任务 #40B314",
			DifficultyLabel: "INFINITY",
			Level:           110,
			Power:           45000,
			Region:          0,
			RegionLabel:     "全区/不限",
			LeaderName:      "Djeeta",
			LeaderPlatform:  3,
			PlatformLabel:   "PS5",
		},
		{
			LobbyID:          "lobby-quest-hidden",
			SessionID:        "9999888877776666",
			ConnectionString: "conn-quest-hidden",
			CurrentPlayers:   1,
			MaxPlayers:       4,
			MembershipLock:   "Unlocked",
			IsQuestMatch:     true,
			QuestID:          4240148,
			QuestHex:         "40B314",
			QuestName:        "隐藏的任务匹配",
			DifficultyLabel:  "PROUD",
			Level:            100,
			Power:            35000,
			Region:           1,
			RegionLabel:      "日本",
			LeaderName:       "Katalina",
			LeaderPlatform:   1,
			PlatformLabel:    "Steam",
		},
	}
}

func TestAppViewFiltersJoinAndCopy(t *testing.T) {
	var copied string
	bridge := &mockBridge{
		ready:        true,
		joined:       make(chan string, 2),
		joinedTarget: make(chan JoinTarget, 2),
		joinTimeout:  make(chan time.Duration, 2),
	}
	app := NewAppState(AppOptions{
		Bridge:       bridge,
		CopyFn:       func(s string) { copied = s },
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()

	app.SetBridgeReady(true)
	app.SetLobbies(sampleLobbies(), 293)

	if len(app.viewLobbies) != 2 || app.viewLobbies[0].SessionID != "AAAABBBBCCCCDDDD" {
		t.Fatalf("expected unlocked free lobby plus quest-match lobby by default, got %+v", app.viewLobbies)
	}

	tester := ui.NewTester(app.View, 1260, 760)
	if !tester.HasText("联机大厅搜索器") {
		t.Fatalf("expected header title to render")
	}
	if !tester.HasText("任务匹配") {
		t.Fatalf("expected quest-match category pill / filter in UI")
	}
	if !tester.HasText("全部房间") || !tester.HasText("自由大厅") {
		t.Fatalf("expected room mode segmented filter in filter bar")
	}
	if !tester.HasText("进程内直连已就绪") {
		t.Fatalf("expected ready bridge badge in header")
	}
	if !tester.HasText("设置") {
		t.Fatalf("expected settings button in header")
	}
	if !tester.HasText("终末的幻象") {
		t.Fatalf("expected quest name in table")
	}

	if err := tester.Click("复制"); err != nil {
		t.Fatalf("click copy button failed: %v", err)
	}
	if copied != "AAAABBBBCCCCDDDD" {
		t.Fatalf("copied = %q, want AAAABBBBCCCCDDDD", copied)
	}

	copied = ""
	if err := tester.Click("加入"); err != nil {
		t.Fatalf("click join button failed: %v", err)
	}
	if copied != "AAAABBBBCCCCDDDD" {
		t.Fatalf("expected join to copy backup session ID, got %q", copied)
	}
	select {
	case target := <-bridge.joinedTarget:
		if target.SessionID != "AAAABBBBCCCCDDDD" || target.ConnectionString != "conn-open-steam" || target.LobbyID != "lobby-open-steam" || target.IsQuestMatch {
			t.Fatalf("bridge joined target = %+v", target)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for bridge.JoinLobby")
	}
	select {
	case d := <-bridge.joinTimeout:
		if d <= 0 || d > 5*time.Second {
			t.Fatalf("expected ~3s timeout for free lobby join, got %v", d)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for free lobby join timeout")
	}
	if tester.HasText("仅查看") {
		t.Fatalf("quest-match lobbies should allow one-click join, not show 仅查看")
	}

	// Switch room mode segmented filter to 任务匹配 and verify quest-match join works end-to-end.
	segQuest, ok := tester.AccessByRole(ui.RoleRadio, "任务匹配")
	if !ok {
		t.Fatalf("expected RoleRadio for 任务匹配")
	}
	tester.ClickAt(segQuest.Bounds.X+segQuest.Bounds.W/2, segQuest.Bounds.Y+segQuest.Bounds.H/2)
	tester.Frame()
	if len(app.viewLobbies) != 1 || !app.viewLobbies[0].IsQuestMatch {
		t.Fatalf("expected only quest-match lobby when filtered to 任务匹配, got %+v", app.viewLobbies)
	}
	app.selectedIdx = 0
	tester.Frame()
	if !tester.HasText("直接加入房间") {
		t.Fatalf("expected footer primary button 直接加入房间 for selected quest-match lobby")
	}

	copied = ""
	select {
	case <-bridge.joined:
	default:
	}
	if err := tester.Click("加入"); err != nil {
		t.Fatalf("click quest-match join button failed: %v", err)
	}
	if copied != "" {
		t.Fatalf("quest-match join should not overwrite clipboard with session ID, got %q", copied)
	}
	select {
	case target := <-bridge.joinedTarget:
		if !target.IsQuestMatch || target.LobbyID != "lobby-quest-hidden" ||
			target.ConnectionString != "conn-quest-hidden" || target.QuestID != 4240148 {
			t.Fatalf("unexpected quest-match joined target = %+v", target)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for quest-match bridge.JoinLobby")
	}
	select {
	case d := <-bridge.joinTimeout:
		if d < 20*time.Second || d > 26*time.Second {
			t.Fatalf("expected ~25s timeout for quest-match join, got %v", d)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for quest-match join timeout")
	}

	segFree, ok := tester.AccessByRole(ui.RoleRadio, "自由大厅")
	if !ok {
		t.Fatalf("expected RoleRadio for 自由大厅")
	}
	tester.ClickAt(segFree.Bounds.X+segFree.Bounds.W/2, segFree.Bounds.Y+segFree.Bounds.H/2)
	tester.Frame()
	if len(app.viewLobbies) != 1 || app.viewLobbies[0].IsQuestMatch {
		t.Fatalf("expected only free lobby when filtered to 自由大厅, got %+v", app.viewLobbies)
	}

	segAll, ok := tester.AccessByRole(ui.RoleRadio, "全部房间")
	if !ok {
		t.Fatalf("expected RoleRadio for 全部房间")
	}
	tester.ClickAt(segAll.Bounds.X+segAll.Bounds.W/2, segAll.Bounds.Y+segAll.Bounds.H/2)
	tester.Frame()
	if len(app.viewLobbies) != 2 {
		t.Fatalf("expected 2 unlocked lobbies when filtered back to 全部房间, got %+v", app.viewLobbies)
	}

	// Toggle off "仅可加入(未锁)" to reveal locked PS5 free lobby as well
	if err := tester.Click("仅可加入(未锁)"); err != nil {
		t.Fatalf("click filter checkbox failed: %v", err)
	}
	tester.Frame()
	if len(app.viewLobbies) != 3 {
		t.Fatalf("expected 3 lobbies after unlocking filter, got %d", len(app.viewLobbies))
	}
	if !tester.HasText("Djeeta") {
		t.Fatalf("expected PS5 host Djeeta to appear")
	}
	if !tester.HasText("Katalina") {
		t.Fatalf("expected quest-match host Katalina to stay visible")
	}

	// Cooldown banner should show and preserve existing lobbies
	app.SetCooldown(25 * time.Second)
	tester.Frame()
	if !tester.HasText("频率限制冷却中") {
		t.Fatalf("expected cooldown banner to render")
	}
	if !tester.HasText("终末的幻象") {
		t.Fatalf("expected existing lobby rows to stay visible during cooldown")
	}
}

func TestFontSizeScalingAndSettingsModal(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	mockOverlay := &mockOverlayWindow{width: 440, height: 260, opacity: 0.85}

	app := NewAppState(AppOptions{
		Settings:     config.DefaultSettings(),
		SaveSettings: func(s config.Settings) error { return config.SaveTo(settingsPath, s) },
	})
	defer app.Shutdown()
	app.overlayFactory = func() overlayWindowHandle { return mockOverlay }
	app.overlayWin = mockOverlay

	app.SetFontSize(20)
	if app.theme.FontSize != 20 {
		t.Fatalf("theme.FontSize = %v, want 20", app.theme.FontSize)
	}
	if app.tableState.RowHeight != 55 {
		t.Fatalf("tableState.RowHeight = %v, want 55", app.tableState.RowHeight)
	}
	mockOverlay.mu.Lock()
	inv := mockOverlay.invalidated
	mockOverlay.mu.Unlock()
	if inv == 0 {
		t.Fatalf("expected SetFontSize to invalidate overlay window")
	}

	app.SetFontSize(7)
	if app.theme.FontSize != 10 || app.tableState.RowHeight != 30 {
		t.Fatalf("clamped min font size got font=%v rowH=%v, want 10 and 30", app.theme.FontSize, app.tableState.RowHeight)
	}

	app.SetFontSize(28)
	if app.theme.FontSize != 22 || app.tableState.RowHeight != 60 {
		t.Fatalf("clamped max font size got font=%v rowH=%v, want 22 and 60", app.theme.FontSize, app.tableState.RowHeight)
	}

	app.SetFontSize(13)
	app.SetLobbies(sampleLobbies(), 10)
	tester := ui.NewTester(app.View, 1260, 760)

	if err := tester.Click("设置"); err != nil {
		t.Fatalf("click settings button failed: %v", err)
	}
	tester.Frame()

	for _, expected := range []string{
		"界面与悬浮窗设置",
		"界面字体大小",
		"开启房间延迟悬浮窗",
		"悬浮窗文字透明度",
		"悬浮窗背景透明度",
		"悬浮窗宽度",
		"悬浮窗置顶显示，拖动顶部栏可移动，拖拽左右/底部边缘或右下角可调整大小，高度默认自动贴合（手动调整高度后可点“自适应”或双击底边恢复）",
		"版本与更新",
		"当前版本",
		DefaultAppVersion,
		"检测更新",
	} {
		if !tester.HasText(expected) {
			t.Fatalf("expected settings modal text %q", expected)
		}
	}

	if err := tester.Click("大 17"); err != nil {
		t.Fatalf("click font preset 大 17 failed: %v", err)
	}
	tester.Frame()
	if app.Settings().FontSize != 17 || app.tableState.RowHeight != 46 {
		t.Fatalf("preset 大 17 gave font=%v rowH=%v", app.Settings().FontSize, app.tableState.RowHeight)
	}
	if !tester.HasText("17 px") {
		t.Fatalf("expected 17 px readout in modal")
	}

	saved, err := config.LoadFrom(settingsPath)
	if err != nil {
		t.Fatalf("LoadFrom saved settings failed: %v", err)
	}
	if saved.FontSize != 17 {
		t.Fatalf("persisted FontSize = %v, want 17", saved.FontSize)
	}

	// Toggle overlay switch in modal
	sw, ok := tester.AccessByRole(ui.RoleSwitch, "开启房间延迟悬浮窗")
	if !ok {
		t.Fatalf("expected RoleSwitch for 开启房间延迟悬浮窗")
	}
	tester.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	tester.Frame()
	if !app.Settings().OverlayEnabled {
		t.Fatalf("expected OverlayEnabled=true after toggling switch")
	}
	mockOverlay.mu.Lock()
	visAfterSwitch := mockOverlay.visible
	mockOverlay.mu.Unlock()
	if !visAfterSwitch {
		t.Fatalf("expected overlay window to show when switch toggled on")
	}

	if err := tester.Click("关闭"); err != nil {
		t.Fatalf("click close settings modal failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("界面与悬浮窗设置") {
		t.Fatalf("expected settings modal to close")
	}
}

func TestOverlayLifecycleOpacityAndPolling(t *testing.T) {
	party := &mockPartyMonitor{
		snap: &PartySnapshot{
			OK:              true,
			PartyHooked:     true,
			InNetwork:       false,
			ConnectionState: "not_in_room",
			RelayRTTMs:      -1,
		},
	}
	mockOverlay := &mockOverlayWindow{width: 440, height: 260}
	var savedMu sync.Mutex
	var lastSaved config.Settings

	app := NewAppState(AppOptions{
		Party:    party,
		Settings: config.DefaultSettings(),
		SaveSettings: func(s config.Settings) error {
			savedMu.Lock()
			lastSaved = s
			savedMu.Unlock()
			return nil
		},
	})
	defer app.Shutdown()
	app.overlayFactory = func() overlayWindowHandle { return mockOverlay }

	// Enable overlay -> window shown at full per-pixel alpha (opacity 1.0), polling starts
	app.SetOverlayEnabled(true)

	mockOverlay.mu.Lock()
	vis := mockOverlay.visible
	op := mockOverlay.opacity
	mockOverlay.mu.Unlock()
	if !vis || math.Abs(op-1.0) > 0.001 {
		t.Fatalf("overlay after enable: visible=%v opacity=%v (want per-pixel opacity 1.0)", vis, op)
	}

	deadline := time.Now().Add(1 * time.Second)
	for party.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if party.calls.Load() == 0 {
		t.Fatalf("expected PartyMonitor.GetPartyStatus to be polled when overlay enabled")
	}

	// Adjust background and text opacity independently and check clamping & invalidation
	mockOverlay.mu.Lock()
	invBefore := mockOverlay.invalidated
	mockOverlay.mu.Unlock()

	app.SetOverlayBgOpacity(0.40)
	if math.Abs(app.Settings().OverlayBgOpacity-0.40) > 0.001 || math.Abs(app.Settings().OverlayTextOpacity-1.0) > 0.001 {
		t.Fatalf("expected bg=0.40 text=1.0, got %+v", app.Settings())
	}

	app.SetOverlayBgOpacity(-0.20)
	if app.Settings().OverlayBgOpacity != 0.0 {
		t.Fatalf("expected bg opacity clamped to 0.0, got %v", app.Settings().OverlayBgOpacity)
	}

	app.SetOverlayTextOpacity(0.60)
	if math.Abs(app.Settings().OverlayTextOpacity-0.60) > 0.001 || app.Settings().OverlayBgOpacity != 0.0 {
		t.Fatalf("expected text=0.60 bg=0.0, got %+v", app.Settings())
	}

	app.SetOverlayTextOpacity(0.10)
	if app.Settings().OverlayTextOpacity != 0.25 {
		t.Fatalf("expected text opacity clamped to 0.25, got %v", app.Settings().OverlayTextOpacity)
	}

	mockOverlay.mu.Lock()
	invAfter := mockOverlay.invalidated
	opAfter := mockOverlay.opacity
	mockOverlay.mu.Unlock()
	if invAfter <= invBefore || math.Abs(opAfter-1.0) > 0.001 {
		t.Fatalf("expected overlay invalidated with window opacity still 1.0, inv=%d->%d op=%v", invBefore, invAfter, opAfter)
	}

	// Disable overlay -> window hidden, polling stops
	app.SetOverlayEnabled(false)
	mockOverlay.mu.Lock()
	vis = mockOverlay.visible
	mockOverlay.mu.Unlock()
	if vis {
		t.Fatalf("expected overlay window hidden after disable")
	}

	savedMu.Lock()
	disabledSaved := !lastSaved.OverlayEnabled
	savedMu.Unlock()
	if !disabledSaved {
		t.Fatalf("expected OverlayEnabled=false to be persisted")
	}
}

func TestOverlayViewStatesAndControls(t *testing.T) {
	mockOverlay := &mockOverlayWindow{width: 440, height: 260}
	app := NewAppState(AppOptions{
		Settings: config.Settings{
			FontSize:       13,
			OverlayEnabled: true,
			OverlayOpacity: 0.85,
			OverlayWidth:   440,
			OverlayHeight:  260,
		},
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()
	app.overlayWin = mockOverlay

	tester := ui.NewTester(app.OverlayView, 440, 260)

	// 1. plugin_unready
	app.SetPartySnapshot(&PartySnapshot{
		OK:              true,
		PartyHooked:     false,
		InNetwork:       false,
		ConnectionState: "plugin_unready",
		RelayRTTMs:      -1,
	})
	tester.Frame()
	if !tester.HasText("GBFR 网络监控") || !tester.HasText("未加载插件") {
		t.Fatalf("expected plugin_unready state to render")
	}
	if !tester.HasText("自动部署") {
		t.Fatalf("expected plugin_unready hint to explain automatic built-in plugin deployment")
	}
	if tester.HasText("gbfr_join_bridge.dll") {
		t.Fatalf("unexpected stale reference to gbfr_join_bridge.dll")
	}

	// 2. not_in_room
	app.SetPartySnapshot(&PartySnapshot{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       false,
		ConnectionState: "not_in_room",
		RelayRTTMs:      -1,
	})
	tester.Frame()
	if !tester.HasText("未在房间") || !tester.HasText("当前未在联机房间中") {
		t.Fatalf("expected not_in_room state to render")
	}

	// 2b. connected with only local endpoint (0 remote peers)
	app.SetPartySnapshot(&PartySnapshot{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       true,
		ConnectionState: "connected",
		Region:          "japaneast",
		RelayRTTMs:      35,
		LocalEntityID:   "LOCAL001",
		Peers: []PartyPeer{
			{
				Local:           true,
				EntityID:        "LOCAL001",
				Name:            "",
				UniqueID:        1,
				RTTMs:           -1,
				ConnectionState: "connecting",
				IsRelay:         false,
				ConnectionType:  "unknown",
			},
		},
	})
	tester.Frame()
	for _, expected := range []string{
		"本机玩家 (本机)",
		"本机",
		"本地端点",
		"1人",
		"等待其他联机成员接入…",
	} {
		if !tester.HasText(expected) {
			t.Fatalf("expected local-only overlay text %q", expected)
		}
	}
	if tester.HasText("-1 ms") || tester.HasText("未知") {
		t.Fatalf("local-only overlay must not render -1 ms or 未知")
	}

	// 3. connected with local + relay & direct peers
	app.SetPartySnapshot(&PartySnapshot{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       true,
		ConnectionState: "connected",
		Region:          "japaneast",
		RelayRTTMs:      42,
		LocalEntityID:   "LOCAL001",
		Peers: []PartyPeer{
			{
				Local:           true,
				Slot:            1,
				EntityID:        "LOCAL001",
				Name:            "苦瓜",
				InGameName:      "苦瓜",
				Platform:        "Steam",
				UniqueID:        1,
				RTTMs:           -1,
				ConnectionState: "connecting",
				IsRelay:         false,
				ConnectionType:  "unknown",
			},
			{
				Leader:          true,
				Slot:            0,
				EntityID:        "5678EF01",
				Name:            "Vane",
				InGameName:      "Vane",
				PlatformName:    "vane_steam",
				Platform:        "Steam",
				UniqueID:        2,
				RTTMs:           68,
				ConnectionState: "connected",
				IsRelay:         true,
				ConnectionType:  "relay",
			},
			{
				Slot:            2,
				EntityID:        "ABCD1234",
				Name:            "",
				UniqueID:        3,
				RTTMs:           24,
				ConnectionState: "connected",
				IsRelay:         false,
				ConnectionType:  "direct",
			},
			{
				Slot:            3,
				EntityID:        "0123456789ABCDEF",
				Name:            "",
				Platform:        "PS5",
				UniqueID:        4,
				RTTMs:           55,
				ConnectionState: "connected",
				IsRelay:         false,
				ConnectionType:  "direct",
			},
		},
	})
	tester.Frame()

	for _, expected := range []string{
		"已连接",
		"区域:",
		"日本东部",
		"中继:",
		"42 ms",
		"人数:",
		"4人",
		"苦瓜 [Steam] (本机)",
		"本地端点",
		"Vane [房主] [Steam]",
		"68 ms",
		"Azure 中继",
		"ABCD1234 #3",
		"24 ms",
		"直连 P2P",
		"01234567… [PS5] #4",
		"55 ms",
		"85%",
	} {
		if !tester.HasText(expected) {
			t.Fatalf("expected connected overlay text %q", expected)
		}
	}
	if tester.HasText("连接状态:") {
		t.Fatalf("summary bar must not repeat 连接状态:")
	}
	if tester.HasText("等待其他联机成员接入…") {
		t.Fatalf("did not expect waiting hint when remote peers are present")
	}

	// Verify 4 rows fit cleanly in 1-line summary + remote-first/local-last order at font_size 17 in 544x285.
	app.SetFontSize(17)
	hiTester := ui.NewTester(app.OverlayView, 544, 285)
	hiTester.Frame()

	rRegion, okR := hiTester.Find("区域:")
	rRelay, okL := hiTester.Find("中继:")
	rCount, okC := hiTester.Find("人数:")
	if !okR || !okL || !okC {
		t.Fatalf("expected 1-line summary labels at font 17 (ok=%v,%v,%v)", okR, okL, okC)
	}
	if math.Abs(float64(rRegion.Y-rRelay.Y)) > 4 || math.Abs(float64(rRegion.Y-rCount.Y)) > 4 {
		t.Fatalf("expected summary bar to stay on 1 line at font 17, got Ys: region=%.1f relay=%.1f count=%.1f",
			rRegion.Y, rRelay.Y, rCount.Y)
	}

	rowLabels := []string{
		"Vane [房主] [Steam]",
		"ABCD1234 #3",
		"01234567… [PS5] #4",
		"苦瓜 [Steam] (本机)",
	}
	var prevY float32 = -1
	for _, label := range rowLabels {
		rect, ok := hiTester.Find(label)
		if !ok {
			t.Fatalf("expected 4-row font 17 overlay to render %q", label)
		}
		if rect.Y <= prevY {
			t.Fatalf("expected %q below previous row (Y=%.1f <= %.1f)", label, rect.Y, prevY)
		}
		if rect.Y+rect.H > 285 {
			t.Fatalf("expected %q to fit inside 285px height without clipping, got bottom=%.1f", label, rect.Y+rect.H)
		}
		prevY = rect.Y
	}

	// Verify font_size 13, 17, 20 all fit 4 rows cleanly inside minOverlayHeightForFourRows.
	for _, fs := range []float64{13, 17, 20} {
		app.SetFontSize(fs)
		h := minOverlayHeightForFourRows(fs)
		ft := ui.NewTester(app.OverlayView, 544, h)
		ft.Frame()
		if rect, ok := ft.Find("苦瓜 [Steam] (本机)"); !ok || rect.Y+rect.H > float32(h) {
			t.Fatalf("expected 4th row to fit inside %dpx at font %.0f, ok=%v rect=%+v", h, fs, ok, rect)
		}
	}
	app.SetFontSize(13)

	// Quick opacity - / + buttons adjust background opacity ("底") by default
	if !tester.HasText("底") {
		t.Fatalf("expected default overlay quick opacity mode toggle 底")
	}
	if err := tester.Click("-"); err != nil {
		t.Fatalf("click - bg opacity button failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("75%") || math.Abs(app.Settings().OverlayBgOpacity-0.75) > 0.001 || math.Abs(app.Settings().OverlayTextOpacity-1.0) > 0.001 {
		t.Fatalf("expected bg opacity 75%% and text 100%% after -, got settings=%+v", app.Settings())
	}

	if err := tester.Click("+"); err != nil {
		t.Fatalf("click + bg opacity button failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("85%") {
		t.Fatalf("expected bg opacity readout 85%% after +, got settings=%+v", app.Settings())
	}

	// Clicking 底 switches quick controls to text opacity ("字") without changing bg opacity
	if err := tester.Click("底"); err != nil {
		t.Fatalf("click 底 toggle failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("字") || !tester.HasText("100%") {
		t.Fatalf("expected text opacity mode 字 / 100%% after toggle")
	}
	if err := tester.Click("-"); err != nil {
		t.Fatalf("click - text opacity button failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("90%") || math.Abs(app.Settings().OverlayTextOpacity-0.90) > 0.001 || math.Abs(app.Settings().OverlayBgOpacity-0.85) > 0.001 {
		t.Fatalf("expected text opacity 90%% with bg unchanged at 85%%, got settings=%+v", app.Settings())
	}

	// Close button sets OverlayEnabled = false
	if err := tester.Click("×"); err != nil {
		t.Fatalf("click × close button failed: %v", err)
	}
	if app.Settings().OverlayEnabled {
		t.Fatalf("expected OverlayEnabled=false after clicking ×")
	}
}

func TestQuestMatchJoinValidationAndErrorFormatting(t *testing.T) {
	bridge := &mockBridge{
		ready:        true,
		joined:       make(chan string, 2),
		joinedTarget: make(chan JoinTarget, 2),
		joinTimeout:  make(chan time.Duration, 2),
	}
	app := NewAppState(AppOptions{
		Bridge:       bridge,
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()

	// Missing connection_string on quest match must not invoke bridge.JoinLobby.
	badQuest := sampleLobbies()[2]
	badQuest.ConnectionString = ""
	badTester := ui.NewTester(func(c *ui.Context) {
		app.joinLobby(c, badQuest)
	}, 400, 200)
	badTester.Frame()
	if !badTester.HasText("该任务房间缺少加入凭据 (lobby_id / connection_string)") {
		t.Fatalf("expected missing credentials toast for quest match without connection_string")
	}
	select {
	case unexpected := <-bridge.joinedTarget:
		t.Fatalf("expected missing connection_string quest join to be rejected locally, got %+v", unexpected)
	case <-time.After(80 * time.Millisecond):
	}

	// Missing lobby_id on quest match must also be rejected locally.
	badQuest2 := sampleLobbies()[2]
	badQuest2.LobbyID = ""
	badTester2 := ui.NewTester(func(c *ui.Context) {
		app.joinLobby(c, badQuest2)
	}, 400, 200)
	badTester2.Frame()
	if !badTester2.HasText("该任务房间缺少加入凭据 (lobby_id / connection_string)") {
		t.Fatalf("expected missing credentials toast for quest match without lobby_id")
	}
	select {
	case unexpected := <-bridge.joinedTarget:
		t.Fatalf("expected missing lobby_id quest join to be rejected locally, got %+v", unexpected)
	case <-time.After(80 * time.Millisecond):
	}

	// Nil bridge on quest match must show clear plugin-missing toast.
	noBridgeApp := NewAppState(AppOptions{
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer noBridgeApp.Shutdown()
	noBridgeTester := ui.NewTester(func(c *ui.Context) {
		noBridgeApp.joinLobby(c, sampleLobbies()[2])
	}, 400, 200)
	noBridgeTester.Frame()
	if !noBridgeTester.HasText("未检测到游戏内插件，无法一键加入任务匹配房间") {
		t.Fatalf("expected nil-bridge toast for quest-match join")
	}

	// Valid quest-match join shows start toast with quest name and dispatches target.
	startTester := ui.NewTester(func(c *ui.Context) {
		app.joinLobby(c, sampleLobbies()[2])
	}, 400, 200)
	startTester.Frame()
	if !startTester.HasText("正在请求游戏内加入任务房间 隐藏的任务匹配…") {
		t.Fatalf("expected quest-match join start toast")
	}
	select {
	case target := <-bridge.joinedTarget:
		if !target.IsQuestMatch || target.LobbyID != "lobby-quest-hidden" {
			t.Fatalf("unexpected dispatched quest target: %+v", target)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for valid quest-match join dispatch")
	}

	questTarget := JoinTarget{IsQuestMatch: true, QuestID: 4240148}
	cases := []struct {
		code string
		want string
	}{
		{"not_in_town", "请先进入城镇"},
		{"already_in_online_session", "已在联机大厅或联机房间中"},
		{"matchmaking_busy", "正在匹配或进房中"},
		{"quest_match_active", "已有任务匹配正在进行"},
		{"dialog_or_party_busy", "关闭游戏内对话/联机弹窗"},
		{"hooks_unavailable", "任务匹配钩子未就绪"},
		{"missing_target", "缺少加入凭据"},
		{"invalid_quest_id", "有效的任务 ID"},
		{"quest_requirements_not_met", "不满足该任务的承接条件"},
		{"hud_unavailable", "任务准备 HUD 未就绪"},
		{"hud_not_ready", "任务准备界面暂未就绪"},
		{"hud_wait_aborted", "等待任务准备界面时被中断"},
		{"hud_confirm_blocked", "对话/弹窗或输入锁定阻挡"},
		{"accept_quest_failed", "自动承接任务失败"},
		{"fsm_enter_failed", "无法进入任务匹配流程"},
		{"quest_join_timeout", "超时"},
	}
	for _, tc := range cases {
		msg := formatBridgeJoinError(&gamejoin.BridgeError{StatusCode: http.StatusConflict, Code: tc.code}, questTarget)
		if !strings.Contains(msg, tc.want) {
			t.Fatalf("code=%q formatted=%q, want substring %q", tc.code, msg, tc.want)
		}
	}

	abortedMsg := formatBridgeJoinError(&gamejoin.BridgeError{
		StatusCode: http.StatusConflict,
		Code:       "quest_join_aborted",
		FSMResult:  2,
		LobbyErr:   7,
	}, questTarget)
	if !strings.Contains(abortedMsg, "fsm=2") || !strings.Contains(abortedMsg, "err=7") {
		t.Fatalf("expected aborted message to include fsm/err details, got %q", abortedMsg)
	}

	freeErr := formatBridgeJoinError(errors.New("boom"), JoinTarget{IsQuestMatch: false, SessionID: "ABC"})
	if !strings.Contains(freeErr, "已复制会话 ID 备用") {
		t.Fatalf("expected free-lobby fallback message, got %q", freeErr)
	}

	// Verify post-join completion toasts and side effects for quest-match rooms.
	focused := false
	openedURL := ""
	resApp := NewAppState(AppOptions{
		FocusGame:    func() bool { focused = true; return true },
		OpenURL:      func(u string) error { openedURL = u; return nil },
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer resApp.Shutdown()

	resApp.applyJoinResult(questTarget, "9999888877776666", "隐藏的任务匹配", nil)
	if !resApp.bridgeReady || !focused || resApp.pendingToast != "已加入任务匹配房间 (隐藏的任务匹配)" {
		t.Fatalf("unexpected quest success state: ready=%v focused=%v toast=%q",
			resApp.bridgeReady, focused, resApp.pendingToast)
	}

	resApp.applyJoinResult(questTarget, "9999888877776666", "隐藏的任务匹配", gamejoin.ErrBridgeUnavailable)
	if resApp.bridgeReady || openedURL != "" || resApp.pendingToast != "未检测到游戏内插件，无法一键加入任务匹配房间" {
		t.Fatalf("unexpected quest unavailable state: ready=%v openedURL=%q toast=%q",
			resApp.bridgeReady, openedURL, resApp.pendingToast)
	}

	resApp.applyJoinResult(questTarget, "9999888877776666", "隐藏的任务匹配", &gamejoin.BridgeError{
		StatusCode: http.StatusConflict,
		Code:       "not_in_town",
	})
	if !strings.Contains(resApp.pendingToast, "请先进入城镇") {
		t.Fatalf("unexpected quest BridgeError toast: %q", resApp.pendingToast)
	}
}

func TestFormatPeerLabelAndPlatform(t *testing.T) {
	cases := []struct {
		name string
		peer PartyPeer
		want string
	}{
		{
			name: "local_in_game_name_leader_with_platform",
			peer: PartyPeer{Local: true, Leader: true, InGameName: "苦瓜", PlatformName: "kugua_steam", Platform: "Steam", UniqueID: 1},
			want: "苦瓜 [房主] [Steam] (本机)",
		},
		{
			name: "local_named_with_platform",
			peer: PartyPeer{Local: true, Name: "苦瓜", Platform: "Steam", UniqueID: 1},
			want: "苦瓜 [Steam] (本机)",
		},
		{
			name: "local_unnamed",
			peer: PartyPeer{Local: true, EntityID: "LOCAL1234567890", UniqueID: 1},
			want: "本机玩家 (本机)",
		},
		{
			name: "remote_in_game_name_overrides_platform_name",
			peer: PartyPeer{InGameName: "团长", Name: "legacy", PlatformName: "gran_ns2", Platform: "5", Leader: true, UniqueID: 2},
			want: "团长 [房主] [Switch 2]",
		},
		{
			name: "remote_platform_name_fallback",
			peer: PartyPeer{PlatformName: "win_user", Platform: "0", UniqueID: 3},
			want: "win_user [Windows]",
		},
		{
			name: "remote_named_with_platform",
			peer: PartyPeer{Name: "苦瓜", Platform: "Steam", UniqueID: 2},
			want: "苦瓜 [Steam]",
		},
		{
			name: "remote_numeric_platform",
			peer: PartyPeer{Name: "Djeeta", Platform: "3", UniqueID: 4},
			want: "Djeeta [PS5]",
		},
		{
			name: "remote_playstation4_platform",
			peer: PartyPeer{Name: "Rackam", Platform: "PlayStation4", UniqueID: 7},
			want: "Rackam [PS4]",
		},
		{
			name: "remote_playstation5_platform",
			peer: PartyPeer{Name: "Io", Platform: "PlayStation5", UniqueID: 8},
			want: "Io [PS5]",
		},
		{
			name: "remote_switch2_aliases",
			peer: PartyPeer{Name: "Eugen", Platform: "Switch2", UniqueID: 9},
			want: "Eugen [Switch 2]",
		},
		{
			name: "remote_ns2_alias",
			peer: PartyPeer{Name: "Rosetta", Platform: "ns2", UniqueID: 10},
			want: "Rosetta [Switch 2]",
		},
		{
			name: "remote_long_entity_id",
			peer: PartyPeer{EntityID: "0123456789ABCDEF", UniqueID: 5},
			want: "01234567… #5",
		},
		{
			name: "remote_empty_fallback",
			peer: PartyPeer{UniqueID: 6},
			want: "玩家 #6",
		},
		{
			name: "remote_connecting_zero_unique_id",
			peer: PartyPeer{Name: "Narmaya", Platform: "PlayStation5", UniqueID: 0},
			want: "Narmaya [PS5]",
		},
		{
			name: "remote_connecting_raw_entity_zero_uid",
			peer: PartyPeer{EntityID: "0123456789ABCDEF", UniqueID: 0},
			want: "01234567…",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatPeerLabel(tc.peer); got != tc.want {
				t.Fatalf("formatPeerLabel(%+v) = %q, want %q", tc.peer, got, tc.want)
			}
		})
	}
}

func TestOrderOverlayPeersRegionShortAndAutoExpandHeight(t *testing.T) {
	in := []PartyPeer{
		{Local: true, Slot: 0, EntityID: "LOCAL", Name: "Me", UniqueID: 1},
		{Slot: -1, EntityID: "PEND_A", Name: "PendingA", UniqueID: 0, ConnectionState: "connecting"},
		{Slot: 3, EntityID: "SLOT_3", Name: "Slot3", UniqueID: 5, RTTMs: 70},
		{Slot: -1, EntityID: "REM_4", Name: "Remote4", UniqueID: 4, RTTMs: 55},
		{Slot: 1, EntityID: "SLOT_1", Name: "Slot1", UniqueID: 6, RTTMs: 28},
		{Slot: -1, EntityID: "REM_2", Name: "Remote2", UniqueID: 2, RTTMs: 32},
		{Slot: -1, EntityID: "PEND_B", Name: "PendingB", UniqueID: 0, ConnectionState: "connecting"},
	}
	got, remoteCount := orderOverlayPeers(in)
	if remoteCount != 6 {
		t.Fatalf("remoteCount = %d, want 6", remoteCount)
	}
	wantOrder := []string{"Slot1", "Slot3", "Remote2", "Remote4", "PendingA", "PendingB", "Me"}
	if len(got) != len(wantOrder) {
		t.Fatalf("len(ordered) = %d, want %d", len(got), len(wantOrder))
	}
	for i, wantName := range wantOrder {
		if got[i].Name != wantName {
			t.Fatalf("ordered[%d].Name = %q, want %q (full=%+v)", i, got[i].Name, wantName, got)
		}
	}
	if !got[len(got)-1].Local {
		t.Fatalf("expected local peer at last index, got %+v", got[len(got)-1])
	}

	// Verify Switch 2 & Windows platform filter behavior in AppState.
	filterApp := NewAppState(AppOptions{
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer filterApp.Shutdown()
	filterApp.SetLobbies([]playfab.Lobby{
		{LobbyID: "l-ns2", SessionID: "S1", QuestName: "NS2房", LeaderPlatform: 5, PlatformLabel: "Switch 2", MaxPlayers: 4, CurrentPlayers: 1},
		{LobbyID: "l-win", SessionID: "S2", QuestName: "Win房", LeaderPlatform: 0, PlatformLabel: "Windows", MaxPlayers: 4, CurrentPlayers: 1},
	}, 2)
	if len(filterApp.viewLobbies) != 2 {
		t.Fatalf("expected Switch 2 + Windows lobbies visible by default, got %d", len(filterApp.viewLobbies))
	}
	fTester := ui.NewTester(filterApp.View, 1260, 760)
	if !fTester.HasText("Switch 2") {
		t.Fatalf("expected Switch 2 filter checkbox and badge in UI")
	}
	if err := fTester.Click("Switch 2"); err != nil {
		t.Fatalf("click Switch 2 filter checkbox failed: %v", err)
	}
	fTester.Frame()
	if len(filterApp.viewLobbies) != 1 || filterApp.viewLobbies[0].LobbyID != "l-win" {
		t.Fatalf("expected Switch 2 lobby filtered out when platSwitch unchecked, got %+v", filterApp.viewLobbies)
	}

	regionCases := map[string]string{
		"japanwest":     "日本西部",
		"japaneast":     "日本东部",
		"southeastasia": "新加坡/东南亚",
		"":              "—",
		"customregion":  "customregion",
	}
	for raw, want := range regionCases {
		if got := formatAzureRegionShort(raw); got != want {
			t.Fatalf("formatAzureRegionShort(%q) = %q, want %q", raw, got, want)
		}
	}

	// Verify overlay HWND height auto-fits state (compact when unready/not-in-room, full 4 rows when populated) and width control clamps cleanly.
	shortOverlay := &mockOverlayWindow{width: 544, height: 260}
	app := NewAppState(AppOptions{
		Settings: config.Settings{
			FontSize:       17,
			OverlayOpacity: 0.85,
			OverlayWidth:   544,
			OverlayHeight:  260,
		},
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()
	app.overlayFactory = func() overlayWindowHandle { return shortOverlay }

	// Opening in plugin_unready state shrinks HWND tightly below 4-row height (no empty transparent bottom area).
	app.SetOverlayEnabled(true)
	_, hUnready := shortOverlay.Size()
	if hUnready >= minOverlayHeightForFourRows(17) {
		t.Fatalf("expected plugin_unready overlay height < %d for font 17, got %d", minOverlayHeightForFourRows(17), hUnready)
	}

	// Entering a 4-player room expands height to fit all 4 rows at font 17 and scales up on font 20.
	app.SetPartySnapshot(&PartySnapshot{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       true,
		ConnectionState: "connected",
		Peers: []PartyPeer{
			{Slot: 0, EntityID: "P0", InGameName: "A", RTTMs: 30, ConnectionState: "connected"},
			{Slot: 1, EntityID: "P1", InGameName: "B", RTTMs: 40, ConnectionState: "connected"},
			{Slot: 2, EntityID: "P2", InGameName: "C", RTTMs: 50, ConnectionState: "connected"},
			{Local: true, Slot: 3, EntityID: "L", InGameName: "Me", RTTMs: -1, ConnectionState: "connected"},
		},
	})
	_, h17 := shortOverlay.Size()
	if h17 < minOverlayHeightForFourRows(17) {
		t.Fatalf("expected 4-peer overlay height >= %d for font 17, got %d", minOverlayHeightForFourRows(17), h17)
	}

	app.SetFontSize(20)
	_, h20 := shortOverlay.Size()
	if h20 < minOverlayHeightForFourRows(20) {
		t.Fatalf("expected 4-peer overlay height >= %d for font 20, got %d", minOverlayHeightForFourRows(20), h20)
	}

	// Leaving room back to not_in_room shrinks HWND back to compact placeholder height.
	app.SetFontSize(13)
	app.SetPartySnapshot(&PartySnapshot{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       false,
		ConnectionState: "not_in_room",
	})
	_, hNotInRoom := shortOverlay.Size()
	if hNotInRoom >= minOverlayHeightForFourRows(13) {
		t.Fatalf("expected not_in_room overlay height < %d for font 13, got %d", minOverlayHeightForFourRows(13), hNotInRoom)
	}

	// Width control updates and clamps overlay width cleanly.
	app.SetOverlayWidth(520)
	w520, _ := shortOverlay.Size()
	if w520 != 520 || app.Settings().OverlayWidth != 520 {
		t.Fatalf("expected overlay width 520, got win=%d settings=%d", w520, app.Settings().OverlayWidth)
	}
	app.SetOverlayWidth(180)
	wMin, _ := shortOverlay.Size()
	if wMin != config.MinOverlayWidth || app.Settings().OverlayWidth != config.MinOverlayWidth {
		t.Fatalf("expected clamped min overlay width %d, got win=%d settings=%d", config.MinOverlayWidth, wMin, app.Settings().OverlayWidth)
	}
}

func TestResponsiveTableAndWindowShrinkNoOcclusion(t *testing.T) {
	var copied string
	bridge := &mockBridge{
		ready:        true,
		joined:       make(chan string, 4),
		joinedTarget: make(chan JoinTarget, 4),
		joinTimeout:  make(chan time.Duration, 4),
	}
	app := NewAppState(AppOptions{
		Bridge:       bridge,
		CopyFn:       func(s string) { copied = s },
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()

	lobbies := make([]playfab.Lobby, 0, 25)
	for i := 0; i < 25; i++ {
		lobbies = append(lobbies, playfab.Lobby{
			LobbyID:          fmt.Sprintf("lobby-resp-%02d", i),
			SessionID:        fmt.Sprintf("SESS%012d", i),
			ConnectionString: fmt.Sprintf("conn-resp-%02d", i),
			QuestID:          401000 + i,
			QuestHex:         fmt.Sprintf("%06X", 401000+i),
			QuestName:        fmt.Sprintf("终末的幻象与长任务名测试房间 #%02d", i),
			DifficultyLabel:  "PROUD",
			Power:            22000 + i*100,
			CurrentPlayers:   2,
			MaxPlayers:       4,
			LeaderPlatform:   1,
			PlatformLabel:    "Steam",
			LeaderName:       fmt.Sprintf("VeryLongPlayerName_%02d", i),
			RegionLabel:      "日本",
		})
	}
	app.SetLobbies(lobbies, len(lobbies))

	tester := ui.NewTester(app.View, 1260, 760)
	type vpCase struct {
		name     string
		w, h     int
		fontSize float64
	}
	cases := []vpCase{
		{name: "wide_1260x760", w: 1260, h: 760, fontSize: 13},
		{name: "medium_960x540", w: 960, h: 540, fontSize: 13},
		{name: "compact_760x420", w: 760, h: 420, fontSize: 13},
		{name: "large_font_980x560", w: 980, h: 560, fontSize: 17},
	}

	for _, tc := range cases {
		app.SetFontSize(tc.fontSize)
		tester.SetSize(tc.w, tc.h)
		tester.Frame()

		for _, label := range []string{"加入", "复制", "刷新 (F5)", "设置", "上一页", "下一页"} {
			rect, ok := tester.Find(label)
			if !ok {
				t.Fatalf("%s: expected %q to render", tc.name, label)
			}
			if rect.X < 0 || rect.X+rect.W > float32(tc.w)+1 || rect.Y < 0 || rect.Y+rect.H > float32(tc.h)+1 {
				t.Fatalf("%s: %q clipped outside %dx%d viewport: rect=%+v", tc.name, label, tc.w, tc.h, rect)
			}
		}
	}

	// Verify interactive click on 加入 and 复制 still works in compact 760x420 window.
	app.SetFontSize(13)
	tester.SetSize(760, 420)
	tester.Frame()
	if err := tester.Click("复制"); err != nil {
		t.Fatalf("click 复制 in 760x420 failed: %v", err)
	}
	if copied != "SESS000000000000" {
		t.Fatalf("copied = %q, want SESS000000000000", copied)
	}
	if err := tester.Click("加入"); err != nil {
		t.Fatalf("click 加入 in 760x420 failed: %v", err)
	}
	select {
	case target := <-bridge.joinedTarget:
		if target.SessionID != "SESS000000000000" {
			t.Fatalf("joined unexpected session %+v", target)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for bridge.JoinLobby in 760x420")
	}
}

func TestOverlaySeparateTextAndBgOpacityPixels(t *testing.T) {
	app := NewAppState(AppOptions{
		Settings: config.Settings{
			FontSize:           13,
			OverlayEnabled:     true,
			OverlayTextOpacity: 1.0,
			OverlayBgOpacity:   0.0,
			OverlayWidth:       440,
			OverlayHeight:      220,
		},
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()

	app.SetPartySnapshot(&PartySnapshot{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       true,
		ConnectionState: "connected",
		Region:          "japaneast",
		RelayRTTMs:      38,
		Peers: []PartyPeer{
			{Slot: 0, EntityID: "P1", InGameName: "Vane", Platform: "Steam", RTTMs: 40, ConnectionState: "connected", ConnectionType: "direct"},
			{Local: true, Slot: 1, EntityID: "LOCAL", InGameName: "苦瓜", Platform: "Steam", RTTMs: -1, ConnectionState: "connected"},
		},
	})

	tester := ui.NewTester(app.OverlayView, 440, 220)
	tester.Frame()

	titleRect, ok := tester.Find("GBFR 网络监控")
	if !ok {
		t.Fatalf("expected overlay title")
	}
	summaryRect, ok := tester.Find("人数:")
	if !ok {
		t.Fatalf("expected overlay summary")
	}
	bgSampleX := 390
	bgSampleY := int(summaryRect.Y + summaryRect.H/2)

	// 1. bg=0%, text=100%: background pixel is alpha 0 while title text has opaque glyph pixels (>180).
	imgZeroBg := tester.Image()
	if gotA := imgZeroBg.RGBAAt(bgSampleX, bgSampleY).A; gotA != 0 {
		t.Fatalf("bg=0%% expected transparent background pixel at (%d,%d), got A=%d", bgSampleX, bgSampleY, gotA)
	}
	var maxTitleAlphaFull uint8
	for y := int(titleRect.Y); y < int(titleRect.Y+titleRect.H); y++ {
		for x := int(titleRect.X); x < int(titleRect.X+titleRect.W); x++ {
			if a := imgZeroBg.RGBAAt(x, y).A; a > maxTitleAlphaFull {
				maxTitleAlphaFull = a
			}
		}
	}
	if maxTitleAlphaFull <= 180 {
		t.Fatalf("bg=0%% text=100%% expected crisp title glyph alpha > 180, got %d", maxTitleAlphaFull)
	}

	// 2. bg=0%, text=35%: background stays alpha 0 while text alpha drops independently.
	app.SetOverlayTextOpacity(0.35)
	tester.Frame()
	imgDimText := tester.Image()
	if gotA := imgDimText.RGBAAt(bgSampleX, bgSampleY).A; gotA != 0 {
		t.Fatalf("bg=0%% text=35%% expected background pixel A=0, got %d", gotA)
	}
	var maxTitleAlphaDim uint8
	for y := int(titleRect.Y); y < int(titleRect.Y+titleRect.H); y++ {
		for x := int(titleRect.X); x < int(titleRect.X+titleRect.W); x++ {
			if a := imgDimText.RGBAAt(x, y).A; a > maxTitleAlphaDim {
				maxTitleAlphaDim = a
			}
		}
	}
	if maxTitleAlphaDim == 0 || maxTitleAlphaDim >= maxTitleAlphaFull-60 {
		t.Fatalf("bg=0%% text=35%% expected significantly reduced text alpha vs full=%d, got %d", maxTitleAlphaFull, maxTitleAlphaDim)
	}

	// 3. bg=90%, text=35%: background alpha rises > 200 independently of text opacity.
	app.SetOverlayBgOpacity(0.90)
	tester.Frame()
	imgHighBg := tester.Image()
	if gotA := imgHighBg.RGBAAt(bgSampleX, bgSampleY).A; gotA <= 200 {
		t.Fatalf("bg=90%% text=35%% expected opaque background pixel A > 200 at (%d,%d), got %d", bgSampleX, bgSampleY, gotA)
	}
}

func TestOverlayFourPeersNoExtraBottomMargin(t *testing.T) {
	app := NewAppState(AppOptions{
		Settings: config.Settings{
			FontSize:           13,
			OverlayEnabled:     true,
			OverlayTextOpacity: 1.0,
			OverlayBgOpacity:   0.85,
			OverlayWidth:       440,
			OverlayHeight:      300,
		},
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()

	app.SetPartySnapshot(&PartySnapshot{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       true,
		ConnectionState: "connected",
		Region:          "japaneast",
		RelayRTTMs:      42,
		LocalEntityID:   "LOCAL001",
		Peers: []PartyPeer{
			{Leader: true, Slot: 0, EntityID: "P0", InGameName: "Vane", Platform: "Steam", UniqueID: 2, RTTMs: 68, ConnectionState: "connected", IsRelay: true, ConnectionType: "relay"},
			{Slot: 1, EntityID: "P1", InGameName: "Lancelot", Platform: "PS5", UniqueID: 3, RTTMs: 24, ConnectionState: "connected", ConnectionType: "direct"},
			{Slot: 2, EntityID: "P2", InGameName: "Percival", Platform: "Switch 2", UniqueID: 4, RTTMs: 55, ConnectionState: "connected", ConnectionType: "direct"},
			{Local: true, Slot: 3, EntityID: "LOCAL001", InGameName: "苦瓜", Platform: "Steam", UniqueID: 1, RTTMs: -1, ConnectionState: "connected"},
		},
	})

	// Render inside a tall 440x300 viewport (legacy saved height) and verify the card hugs row 4 with zero extra margin.
	tester := ui.NewTester(app.OverlayView, 440, 300)
	tester.Frame()

	row4, ok := tester.Find("苦瓜 [Steam] (本机)")
	if !ok {
		t.Fatalf("expected 4th peer row to render")
	}
	if row4.Y+row4.H > float32(minOverlayHeightForFourRows(13)) {
		t.Fatalf("expected 4th row bottom %.1f <= minOverlayHeightForFourRows(13) %d", row4.Y+row4.H, minOverlayHeightForFourRows(13))
	}

	img := tester.Image()
	scanStartY := int(math.Ceil(float64(row4.Y+row4.H))) + 14
	for y := scanStartY; y <= 295; y++ {
		if a := img.RGBAAt(220, y).A; a != 0 {
			t.Fatalf("found non-transparent extra bottom margin below 4th peer row (row4 bottom=%.1f) at y=%d: A=%d", row4.Y+row4.H, y, a)
		}
	}

	// Verify actual painted card bottom matches minOverlayHeightForFourRows tightly (<= 10px slack) across font sizes.
	for _, fs := range []float64{13, 17, 20} {
		app.SetFontSize(fs)
		h := minOverlayHeightForFourRows(fs)
		ft := ui.NewTester(app.OverlayView, 544, 340)
		ft.Frame()
		r4, ok := ft.Find("苦瓜 [Steam] (本机)")
		if !ok {
			t.Fatalf("font %.0f: expected 4th row", fs)
		}
		fImg := ft.Image()
		paintedBottom := 0
		for y := 339; y >= 0; y-- {
			if fImg.RGBAAt(272, y).A > 0 {
				paintedBottom = y + 1
				break
			}
		}
		if paintedBottom > h {
			t.Fatalf("font %.0f: painted card bottom %d exceeds minOverlayHeightForFourRows %d (row4 bottom=%.1f)", fs, paintedBottom, h, r4.Y+r4.H)
		}
		if h-paintedBottom > 12 {
			t.Fatalf("font %.0f: minOverlayHeightForFourRows %d leaves too much slack above painted bottom %d", fs, h, paintedBottom)
		}
	}

	// Verify plugin_unready state snaps attached overlay HWND height to exact painted card bottom (no giant empty outer frame).
	mockWin := &mockOverlayWindow{width: 440, height: 260}
	app.SetFontSize(13)
	app.overlayWin = mockWin
	app.SetPartySnapshot(&PartySnapshot{
		OK:              true,
		PartyHooked:     false,
		InNetwork:       false,
		ConnectionState: "plugin_unready",
		RelayRTTMs:      -1,
	})
	unreadyTester := ui.NewTester(app.OverlayView, 440, 260)
	unreadyTester.Frame()
	unreadyTester.Frame() // second frame reads committed panel.Bounds().H and snaps HWND height
	unreadyImg := unreadyTester.Image()
	unreadyPaintedBottom := 0
	for y := 259; y >= 0; y-- {
		if unreadyImg.RGBAAt(220, y).A > 0 {
			unreadyPaintedBottom = y + 1
			break
		}
	}
	_, snappedH := mockWin.Size()
	if math.Abs(float64(snappedH-unreadyPaintedBottom)) > 2 {
		t.Fatalf("plugin_unready HWND height %d did not snap tightly to painted card bottom %d", snappedH, unreadyPaintedBottom)
	}
}

type mockLobbyFetcher struct {
	mu                sync.Mutex
	titleID           string
	cooldown          time.Duration
	rateLimitCooldown time.Duration
	calls             []playfab.QueryOptions
	handler           func(opts playfab.QueryOptions, callIdx int) (*playfab.SearchResult, error)
}

func (m *mockLobbyFetcher) FetchLobbies(_ context.Context, opts playfab.QueryOptions) (*playfab.SearchResult, error) {
	m.mu.Lock()
	m.calls = append(m.calls, opts)
	idx := len(m.calls)
	fn := m.handler
	m.mu.Unlock()
	if fn != nil {
		return fn(opts, idx)
	}
	return &playfab.SearchResult{FetchedAt: time.Now()}, nil
}

func (m *mockLobbyFetcher) CooldownRemaining() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cooldown
}

func (m *mockLobbyFetcher) RateLimitCooldownRemaining() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rateLimitCooldown
}

func (m *mockLobbyFetcher) TitleID() string {
	if m.titleID == "" {
		return "142F31"
	}
	return m.titleID
}

func (m *mockLobbyFetcher) snapshotCalls() []playfab.QueryOptions {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]playfab.QueryOptions, len(m.calls))
	copy(cp, m.calls)
	return cp
}

func makeSyntheticLobbies(start, count int) []playfab.Lobby {
	out := make([]playfab.Lobby, 0, count)
	for i := 0; i < count; i++ {
		n := start + i
		out = append(out, playfab.Lobby{
			LobbyID:          fmt.Sprintf("L-%03d", n),
			SessionID:        fmt.Sprintf("SESSION%09d", n),
			ConnectionString: fmt.Sprintf("conn-%03d", n),
			CurrentPlayers:   (n % 3) + 1,
			MaxPlayers:       4,
			MembershipLock:   "Unlocked",
			IsQuestMatch:     n%2 == 0,
			QuestID:          4223776,
			QuestHex:         "407320",
			QuestName:        fmt.Sprintf("任务房 #%03d", n),
			DifficultyLabel:  "PROUD",
			Power:            40000 - n*10,
			Region:           3,
			RegionLabel:      "亚洲",
			LeaderName:       fmt.Sprintf("Host%03d", n),
			LeaderPlatform:   1,
			PlatformLabel:    "Steam",
		})
	}
	return out
}

func TestPaginationLocalAndOnDemandServerLoad(t *testing.T) {
	var uiMu sync.Mutex
	mainDone := make(chan struct{}, 8)
	runSync := func(fn func()) {
		uiMu.Lock()
		fn()
		uiMu.Unlock()
		select {
		case mainDone <- struct{}{}:
		default:
		}
	}
	waitMain := func() {
		t.Helper()
		select {
		case <-mainDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for async main-thread callback")
		}
	}

	fetcher := &mockLobbyFetcher{
		handler: func(opts playfab.QueryOptions, callIdx int) (*playfab.SearchResult, error) {
			if callIdx == 1 {
				batch := makeSyntheticLobbies(1, 50)
				return &playfab.SearchResult{
					Lobbies:      batch,
					RawCount:     50,
					TotalMatched: 110,
					FetchedAt:    time.Now(),
				}, nil
			}
			// Batch 2 returns 10 overlapping rooms + 30 brand-new rooms
			batch := append(makeSyntheticLobbies(1, 10), makeSyntheticLobbies(51, 30)...)
			return &playfab.SearchResult{
				Lobbies:      batch,
				RawCount:     len(batch),
				TotalMatched: 110,
				FetchedAt:    time.Now(),
			}, nil
		},
	}

	var copied string
	bridge := &mockBridge{
		ready:        true,
		joined:       make(chan string, 4),
		joinedTarget: make(chan JoinTarget, 4),
		joinTimeout:  make(chan time.Duration, 4),
	}
	app := NewAppState(AppOptions{
		Fetcher:      fetcher,
		Bridge:       bridge,
		CopyFn:       func(s string) { copied = s },
		SaveSettings: func(config.Settings) error { return nil },
		RunOnMain:    runSync,
	})
	defer app.Shutdown()

	uiMu.Lock()
	app.Refresh()
	uiMu.Unlock()
	// Refresh spawns CheckBridge + FetchLobbies (2 main callbacks)
	waitMain()
	waitMain()

	uiMu.Lock()
	if len(fetcher.snapshotCalls()) != 1 {
		t.Fatalf("expected 1 initial FetchLobbies call, got %d", len(fetcher.snapshotCalls()))
	}
	if len(app.viewLobbies) != 50 || len(app.pageLobbies()) != 20 || app.TotalPages() != 3 || !app.CanLoadMoreFromServer() {
		t.Fatalf("unexpected page 1 state: view=%d page=%d totalPages=%d canMore=%v",
			len(app.viewLobbies), len(app.pageLobbies()), app.TotalPages(), app.CanLoadMoreFromServer())
	}
	tester := ui.NewTester(app.View, 1260, 760)
	if !tester.HasText("第 1 / 3+ 页") {
		t.Fatalf("expected page 1 indicator '第 1 / 3+ 页'")
	}

	// Flip to Page 2 locally (0 network calls)
	if err := tester.Click("下一页"); err != nil {
		t.Fatalf("click 下一页 (1->2) failed: %v", err)
	}
	tester.Frame()
	if app.currentPage != 2 || len(fetcher.snapshotCalls()) != 1 {
		t.Fatalf("expected local flip to page 2 with 1 total call, got page=%d calls=%d", app.currentPage, len(fetcher.snapshotCalls()))
	}
	if !tester.HasText("任务房 #021") || tester.HasText("任务房 #001") {
		t.Fatalf("expected Page 2 to show room #021 and hide #001")
	}

	// Copy and Join on Page 2 must act on Page 2's row (L-021), NOT Page 1's row (L-001).
	if err := tester.Click("复制"); err != nil {
		t.Fatalf("click 复制 on Page 2 failed: %v", err)
	}
	if copied != "SESSION000000021" {
		t.Fatalf("Page 2 copy = %q, want SESSION000000021", copied)
	}
	if err := tester.Click("加入"); err != nil {
		t.Fatalf("click 加入 on Page 2 failed: %v", err)
	}
	uiMu.Unlock()
	select {
	case target := <-bridge.joinedTarget:
		if target.LobbyID != "L-021" {
			t.Fatalf("Page 2 joined LobbyID = %q, want L-021", target.LobbyID)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for Page 2 join target")
	}
	waitMain() // applyJoinResult callback

	// Flip to Page 3 locally (still 1 FetchLobbies call total)
	uiMu.Lock()
	if err := tester.Click("下一页"); err != nil {
		t.Fatalf("click 下一页 (2->3) failed: %v", err)
	}
	tester.Frame()
	if app.currentPage != 3 || len(app.pageLobbies()) != 10 || len(fetcher.snapshotCalls()) != 1 {
		t.Fatalf("expected local flip to page 3 (10 rows, 1 call), got page=%d rows=%d calls=%d",
			app.currentPage, len(app.pageLobbies()), len(fetcher.snapshotCalls()))
	}

	// Clicking 下一页 on last loaded page triggers 1 on-demand server batch with a distinct query.
	if err := tester.Click("下一页"); err != nil {
		t.Fatalf("click 下一页 (3->load more) failed: %v", err)
	}
	uiMu.Unlock()
	waitMain()

	uiMu.Lock()
	calls := fetcher.snapshotCalls()
	if len(calls) != 2 {
		t.Fatalf("expected exactly 2 FetchLobbies calls after loading next batch, got %d", len(calls))
	}
	if batchKey(calls[0]) == batchKey(calls[1]) {
		t.Fatalf("expected batch 2 to use a distinct query from batch 1, both were %q", batchKey(calls[0]))
	}
	if len(app.allLobbies) != 80 || app.currentPage != 4 || app.pageLobbies()[0].LobbyID != "L-061" {
		t.Fatalf("expected 80 deduplicated lobbies and auto-advance to Page 4 starting at L-061, got total=%d page=%d first=%v",
			len(app.allLobbies), app.currentPage, app.pageLobbies()[0].LobbyID)
	}
	if app.viewLobbies[0].LobbyID != "L-001" {
		t.Fatalf("expected Page 1 order preserved after appending batch 2, got first=%q", app.viewLobbies[0].LobbyID)
	}

	// PrevPage moves back locally with 0 calls
	tester.Frame()
	if err := tester.Click("上一页"); err != nil {
		t.Fatalf("click 上一页 failed: %v", err)
	}
	if app.currentPage != 3 || len(fetcher.snapshotCalls()) != 2 {
		t.Fatalf("expected PrevPage -> 3 with 0 extra calls, got page=%d calls=%d", app.currentPage, len(fetcher.snapshotCalls()))
	}
	uiMu.Unlock()

	// Verify when RawCount < 50 (all rooms already loaded), CanLoadMoreFromServer is false and 0 extra calls occur.
	smallFetcher := &mockLobbyFetcher{
		handler: func(opts playfab.QueryOptions, _ int) (*playfab.SearchResult, error) {
			return &playfab.SearchResult{
				Lobbies:      makeSyntheticLobbies(1, 41),
				RawCount:     41,
				TotalMatched: 41,
				FetchedAt:    time.Now(),
			}, nil
		},
	}
	smallApp := NewAppState(AppOptions{
		Fetcher:      smallFetcher,
		SaveSettings: func(config.Settings) error { return nil },
		RunOnMain:    runSync,
	})
	defer smallApp.Shutdown()
	uiMu.Lock()
	smallApp.Refresh()
	uiMu.Unlock()
	waitMain()
	uiMu.Lock()
	if smallApp.CanLoadMoreFromServer() || smallApp.TotalPages() != 3 {
		t.Fatalf("expected 41-room result exhausted with 3 pages, got canMore=%v pages=%d", smallApp.CanLoadMoreFromServer(), smallApp.TotalPages())
	}
	smallApp.NextPage()
	smallApp.NextPage()
	smallApp.NextPage() // already on last page, must not call fetcher
	if smallApp.currentPage != 3 || len(smallFetcher.snapshotCalls()) != 1 {
		t.Fatalf("expected stay at page 3 with 1 call, got page=%d calls=%d", smallApp.currentPage, len(smallFetcher.snapshotCalls()))
	}
	uiMu.Unlock()
}

func TestTrueServerSearchAndFilterCoalescing(t *testing.T) {
	// Unit-check ResolveSearchSpec classification
	if sp := ResolveSearchSpec("18r6sgxlalf0w02c"); !sp.ServerMatch || sp.SessionID != "18R6SGXLALF0W02C" {
		t.Fatalf("ResolveSearchSpec(session) = %+v", sp)
	}
	if sp := ResolveSearchSpec("71f9619d-c4fe-4240-9a38-6e2a44418344.r-20260323"); !sp.ServerMatch || sp.LobbyID == "" {
		t.Fatalf("ResolveSearchSpec(lobbyID) = %+v", sp)
	}
	if sp := ResolveSearchSpec("终焉幻影"); !sp.ServerMatch || sp.QuestID != 0x407320 {
		t.Fatalf("ResolveSearchSpec(终焉幻影) = %+v", sp)
	}
	if sp := ResolveSearchSpec("#40B309"); !sp.ServerMatch || sp.QuestID != 0x40B309 {
		t.Fatalf("ResolveSearchSpec(#40B309) = %+v", sp)
	}
	if sp := ResolveSearchSpec("PROUD"); !sp.ServerMatch || sp.QuestIDMin != 0x407000 || sp.QuestIDMax != 0x407FFF {
		t.Fatalf("ResolveSearchSpec(PROUD) = %+v", sp)
	}
	if sp := ResolveSearchSpec("ER · R11"); !sp.ServerMatch || sp.QuestIDMin != 0x40B000 || sp.QuestIDMax != 0x40BFFF || sp.Summary != "难度 INFINITY" {
		t.Fatalf("ResolveSearchSpec(ER · R11) = %+v", sp)
	}
	if sp := ResolveSearchSpec("INFINITY"); !sp.ServerMatch || sp.QuestIDMin != 0x40B000 || sp.QuestIDMax != 0x40BFFF || sp.Summary != "难度 INFINITY" {
		t.Fatalf("ResolveSearchSpec(INFINITY) = %+v", sp)
	}
	if sp := ResolveSearchSpec("CHAOS++"); !sp.ServerMatch || sp.QuestIDMin != 0x40A000 || sp.QuestIDMax != 0x40AFFF || sp.Summary != "难度 CHAOS++" {
		t.Fatalf("ResolveSearchSpec(CHAOS++) = %+v", sp)
	}
	if sp := ResolveSearchSpec("C++"); !sp.ServerMatch || sp.QuestIDMin != 0x40A000 || sp.QuestIDMax != 0x40AFFF || sp.Summary != "难度 CHAOS++" {
		t.Fatalf("ResolveSearchSpec(C++) = %+v", sp)
	}
	if sp := ResolveSearchSpec("C+"); !sp.ServerMatch || sp.QuestIDMin != 0x409000 || sp.QuestIDMax != 0x409FFF || sp.Summary != "难度 CHAOS+" {
		t.Fatalf("ResolveSearchSpec(C+) = %+v", sp)
	}
	if sp := ResolveSearchSpec("C"); !sp.ServerMatch || sp.QuestIDMin != 0x408000 || sp.QuestIDMax != 0x408FFF || sp.Summary != "难度 CHAOS" {
		t.Fatalf("ResolveSearchSpec(C) = %+v", sp)
	}
	if sp := ResolveSearchSpec("效率速刷"); !sp.ServerMatch || sp.PlayStyle != 3 {
		t.Fatalf("ResolveSearchSpec(效率速刷) = %+v", sp)
	}
	if sp := ResolveSearchSpec("苦瓜"); !sp.Active || sp.ServerMatch {
		t.Fatalf("ResolveSearchSpec(host nickname) should fall back to local filter, got %+v", sp)
	}

	var uiMu sync.Mutex
	mainDone := make(chan struct{}, 16)
	runSync := func(fn func()) {
		uiMu.Lock()
		fn()
		uiMu.Unlock()
		select {
		case mainDone <- struct{}{}:
		default:
		}
	}
	waitMain := func() {
		t.Helper()
		select {
		case <-mainDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for main-thread callback")
		}
	}

	fetcher := &mockLobbyFetcher{
		handler: func(opts playfab.QueryOptions, _ int) (*playfab.SearchResult, error) {
			if opts.SessionID != "" {
				return &playfab.SearchResult{
					Lobbies: []playfab.Lobby{{
						LobbyID:        "exact-locked-pw",
						SessionID:      opts.SessionID,
						IsLocked:       true,
						HasPassword:    true,
						CurrentPlayers: 4,
						MaxPlayers:     4,
						QuestName:      "好友私密房",
						LeaderName:     "Friend",
						LeaderPlatform: 1,
						PlatformLabel:  "Steam",
						RegionLabel:    "日本",
					}},
					RawCount:     1,
					TotalMatched: 1,
					FetchedAt:    time.Now(),
				}, nil
			}
			return &playfab.SearchResult{
				Lobbies:      makeSyntheticLobbies(1, 5),
				RawCount:     5,
				TotalMatched: 5,
				FetchedAt:    time.Now(),
			}, nil
		},
	}

	app := NewAppState(AppOptions{
		Fetcher:      fetcher,
		SaveSettings: func(config.Settings) error { return nil },
		RunOnMain:    runSync,
	})
	defer app.Shutdown()

	// 1. Typing must make 0 HTTP calls
	uiMu.Lock()
	app.searchQuery = "终焉"
	app.onSearchQueryEdited()
	app.searchQuery = "终焉幻影"
	app.onSearchQueryEdited()
	if len(fetcher.snapshotCalls()) != 0 {
		t.Fatalf("typing must not trigger PlayFab calls, got %d", len(fetcher.snapshotCalls()))
	}

	// 2. Explicit TriggerServerSearch sends 1 call with QuestID = 0x407320
	app.TriggerServerSearch()
	uiMu.Unlock()
	waitMain()

	uiMu.Lock()
	calls := fetcher.snapshotCalls()
	if len(calls) != 1 || calls[0].QuestID != 0x407320 {
		t.Fatalf("expected 1 call with QuestID=0x407320, got %+v", calls)
	}

	// 3. Exact 16-char SessionID search bypasses lock/password/full filters and displays the room
	app.searchQuery = "18r6sgxlalf0w02c"
	app.TriggerServerSearch()
	uiMu.Unlock()
	waitMain()

	uiMu.Lock()
	calls = fetcher.snapshotCalls()
	if len(calls) != 2 || calls[1].SessionID != "18R6SGXLALF0W02C" {
		t.Fatalf("expected SessionID server query, got %+v", calls)
	}
	if len(app.viewLobbies) != 1 || app.viewLobbies[0].LobbyID != "exact-locked-pw" {
		t.Fatalf("exact SessionID match must remain visible even when locked/passworded, got %+v", app.viewLobbies)
	}

	// 4. Unknown ER hex (#40B309) and PROUD difficulty tier queries
	app.searchQuery = "#40B309"
	app.TriggerServerSearch()
	uiMu.Unlock()
	waitMain()
	uiMu.Lock()
	if got := fetcher.snapshotCalls(); len(got) != 3 || got[2].QuestID != 0x40B309 {
		t.Fatalf("expected #40B309 -> QuestID=0x40B309, got %+v", got)
	}

	app.searchQuery = "PROUD"
	app.TriggerServerSearch()
	uiMu.Unlock()
	waitMain()
	uiMu.Lock()
	if got := fetcher.snapshotCalls(); len(got) != 4 || got[3].QuestIDMin != 0x407000 || got[3].QuestIDMax != 0x407FFF {
		t.Fatalf("expected PROUD -> 0x407000..0x407FFF, got %+v", got)
	}

	// 5. Rapidly toggling multiple server filters coalesces into exactly 1 debounced call
	app.ClearServerSearch()
	app.roomMode = 1
	app.onServerFilterChanged()
	app.regionFilter = "日本"
	app.onServerFilterChanged()
	app.hideFull = false
	app.onServerFilterChanged()
	callsBeforeDebounce := len(fetcher.snapshotCalls())
	uiMu.Unlock()

	if callsBeforeDebounce != 4 {
		t.Fatalf("filter toggles must debounce instead of firing immediately, calls=%d", callsBeforeDebounce)
	}
	// Wait for debounce timer to trigger Refresh + Refresh completion callback
	deadline := time.Now().Add(2 * time.Second)
	for {
		uiMu.Lock()
		n := len(fetcher.snapshotCalls())
		stillLoading := app.loading
		uiMu.Unlock()
		if n >= 5 && !stillLoading {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for coalesced debounce fetch (calls=%d loading=%v)", n, stillLoading)
		}
		time.Sleep(20 * time.Millisecond)
	}

	uiMu.Lock()
	calls = fetcher.snapshotCalls()
	if len(calls) != 5 {
		t.Fatalf("expected 4 rapid filter changes to coalesce into 1 server call (total 5), got %d", len(calls))
	}
	last := calls[4]
	if last.RoomMode != 1 || last.RegionFilter != "日本" || last.HideFull {
		t.Fatalf("expected coalesced query with RoomMode=1 Region=日本 HideFull=false, got %+v", last)
	}

	// 6. Active cooldown prevents any filter-sync call from firing prematurely
	fetcher.mu.Lock()
	fetcher.cooldown = 10 * time.Second
	fetcher.mu.Unlock()
	app.roomMode = 2
	app.onServerFilterChanged()
	uiMu.Unlock()

	time.Sleep(600 * time.Millisecond)
	if len(fetcher.snapshotCalls()) != 5 {
		t.Fatalf("expected 0 requests during active cooldown, got %d", len(fetcher.snapshotCalls()))
	}
}

func TestDifficultyFilterLocalPrecisionAndColors(t *testing.T) {
	lbChaos := playfab.Lobby{LobbyID: "c0", IsQuestMatch: true, QuestID: 0x408301, QuestHex: "408301", QuestName: "极星双辉", DifficultyLabel: "CHAOS", LeaderName: "Gran", LeaderPlatform: 1, RegionLabel: "日本", CurrentPlayers: 1, MaxPlayers: 4}
	lbChaosP := playfab.Lobby{LobbyID: "c1", IsQuestMatch: true, QuestID: 0x409317, QuestHex: "409317", QuestName: "蕴藏的可能性<生机>", DifficultyLabel: "CHAOS+", LeaderName: "Djeeta", LeaderPlatform: 1, RegionLabel: "日本", CurrentPlayers: 1, MaxPlayers: 4}
	lbChaosPP := playfab.Lobby{LobbyID: "c2", IsQuestMatch: true, QuestID: 0x40A309, QuestHex: "40A309", QuestName: "紫银黄昏", DifficultyLabel: "CHAOS++", LeaderName: "Narmaya", LeaderPlatform: 1, RegionLabel: "日本", CurrentPlayers: 1, MaxPlayers: 4}
	lbInf := playfab.Lobby{LobbyID: "inf", IsQuestMatch: true, QuestID: 0x40B314, QuestHex: "40B314", QuestName: "混沌临界", DifficultyLabel: "INFINITY", LeaderName: "Lancelot", LeaderPlatform: 1, RegionLabel: "日本", CurrentPlayers: 1, MaxPlayers: 4}
	lbHard := playfab.Lobby{LobbyID: "hd", IsQuestMatch: true, QuestID: 0x403301, QuestHex: "403301", QuestName: "硬核试炼", DifficultyLabel: "HARD", LeaderName: "Vane", LeaderPlatform: 1, RegionLabel: "日本", CurrentPlayers: 1, MaxPlayers: 4}
	lbVHard := playfab.Lobby{LobbyID: "vh", IsQuestMatch: true, QuestID: 0x404309, QuestHex: "404309", QuestName: "极难试炼", DifficultyLabel: "VERY HARD", LeaderName: "Percival", LeaderPlatform: 1, RegionLabel: "日本", CurrentPlayers: 1, MaxPlayers: 4}
	lbProud := playfab.Lobby{LobbyID: "pr", IsQuestMatch: true, QuestID: 0x407320, QuestHex: "407320", QuestName: "终焉幻影", DifficultyLabel: "PROUD", LeaderName: "Zeta", LeaderPlatform: 1, RegionLabel: "日本", CurrentPlayers: 1, MaxPlayers: 4}

	// Precision matching: CHAOS+ / C+ must not match CHAOS++; HARD must not match VERY HARD.
	if !matchesQuery(lbChaosP, "chaos+") || matchesQuery(lbChaosPP, "chaos+") || matchesQuery(lbChaos, "chaos+") {
		t.Fatalf("chaos+ should match only CHAOS+")
	}
	if !matchesQuery(lbChaosP, "c+") || matchesQuery(lbChaosPP, "c+") {
		t.Fatalf("c+ should match only CHAOS+")
	}
	if !matchesQuery(lbChaosPP, "c++") || matchesQuery(lbChaosP, "c++") {
		t.Fatalf("c++ should match only CHAOS++")
	}
	if !matchesQuery(lbInf, "inf") || matchesQuery(lbChaosPP, "inf") {
		t.Fatalf("inf should match only INFINITY")
	}
	if !matchesQuery(lbHard, "hard") || matchesQuery(lbVHard, "hard") {
		t.Fatalf("hard should match HARD and not VERY HARD")
	}

	var uiMu sync.Mutex
	mainDone := make(chan struct{}, 8)
	fetcher := &mockLobbyFetcher{
		handler: func(opts playfab.QueryOptions, _ int) (*playfab.SearchResult, error) {
			if opts.QuestID == 0x407320 {
				return &playfab.SearchResult{Lobbies: []playfab.Lobby{lbProud}, RawCount: 1, TotalMatched: 1, FetchedAt: time.Now()}, nil
			}
			return &playfab.SearchResult{Lobbies: []playfab.Lobby{lbChaos, lbChaosP, lbChaosPP, lbInf}, RawCount: 4, TotalMatched: 4, FetchedAt: time.Now()}, nil
		},
	}
	app := NewAppState(AppOptions{
		Fetcher:      fetcher,
		SaveSettings: func(config.Settings) error { return nil },
		RunOnMain: func(fn func()) {
			uiMu.Lock()
			fn()
			uiMu.Unlock()
			select {
			case mainDone <- struct{}{}:
			default:
			}
		},
	})
	defer app.Shutdown()

	uiMu.Lock()
	app.difficultyFilter = "CHAOS++"
	app.Refresh()
	uiMu.Unlock()
	<-mainDone

	uiMu.Lock()
	calls := fetcher.snapshotCalls()
	if len(calls) != 1 || calls[0].DifficultyFilter != "CHAOS++" {
		t.Fatalf("expected Refresh with DifficultyFilter=CHAOS++, got %+v", calls)
	}
	if len(app.viewLobbies) != 1 || app.viewLobbies[0].LobbyID != "c2" {
		t.Fatalf("expected only CHAOS++ lobby in view, got %+v", app.viewLobbies)
	}
	// Explicit quest search overrides difficulty dropdown locally and on server.
	app.SearchByQuest(gamedata.QuestInfo{ID: 0x407320, Hex: "407320", Name: "终焉幻影"})
	uiMu.Unlock()
	<-mainDone

	uiMu.Lock()
	if len(app.viewLobbies) != 1 || app.viewLobbies[0].LobbyID != "pr" {
		t.Fatalf("expected explicit quest search to override difficulty filter, got %+v", app.viewLobbies)
	}
	uiMu.Unlock()

	// Distinct colors per official tier.
	tiers := []string{"INFINITY", "CHAOS++", "PROUD", "MANIAC", "EXTREME", "VERY HARD", "HARD", "NORMAL", "EASY"}
	seenFg := make(map[ui.Color]string, len(tiers))
	for _, tier := range tiers {
		_, fg := rankColors(tier)
		if prev, dup := seenFg[fg]; dup {
			t.Fatalf("rankColors(%q) collides with %q (%v)", tier, prev, fg)
		}
		seenFg[fg] = tier
	}
}

func TestPasswordProtectedLobbyVerificationAndAntiBruteforce(t *testing.T) {
	now := time.Date(2026, 12, 9, 23, 30, 0, 0, time.UTC)
	bridge := &mockBridge{
		ready:        true,
		joined:       make(chan string, 4),
		joinedTarget: make(chan JoinTarget, 4),
	}
	var copied string
	app := NewAppState(AppOptions{
		Bridge:       bridge,
		CopyFn:       func(s string) { copied = s },
		SaveSettings: func(config.Settings) error { return nil },
		Now:          func() time.Time { return now },
	})
	defer app.Shutdown()

	pwFree := playfab.Lobby{
		LobbyID:          "pw-free-1",
		SessionID:        "SECRET1234567890",
		ConnectionString: "conn-pw-free-1",
		CurrentPlayers:   2,
		MaxPlayers:       4,
		MembershipLock:   "Unlocked",
		QuestName:        "私密自由大厅",
		DifficultyLabel:  "PROUD",
		RegionLabel:      "日本",
		LeaderName:       "StreamHost",
		LeaderPlatform:   1,
		PlatformLabel:    "Steam",
	}
	pwFree.SetPassword("2468")

	pwQuest := playfab.Lobby{
		LobbyID:          "pw-quest-1",
		SessionID:        "QUESTPW987654321",
		ConnectionString: "conn-pw-quest-1",
		CurrentPlayers:   1,
		MaxPlayers:       4,
		MembershipLock:   "Unlocked",
		IsQuestMatch:     true,
		QuestID:          4223776,
		QuestHex:         "407320",
		QuestName:        "私密任务房间",
		DifficultyLabel:  "PROUD",
		RegionLabel:      "日本",
		LeaderName:       "QuestHost",
		LeaderPlatform:   1,
		PlatformLabel:    "Steam",
	}
	pwQuest.SetPassword("2468")

	app.SetLobbies([]playfab.Lobby{pwFree}, 1)
	tester := ui.NewTester(app.View, 1260, 760)
	tester.Frame()

	// Uncheck "仅无密码" to reveal the password-protected lobby.
	if err := tester.Click("仅无密码"); err != nil {
		t.Fatalf("click 仅无密码 failed: %v", err)
	}
	tester.Frame()

	if tester.HasText(pwFree.SessionID) {
		t.Fatalf("unverified passworded room must not display raw SessionID in table")
	}
	if !tester.HasText("需验证密码") || !tester.HasText("需密码") {
		t.Fatalf("expected 需密码 / 需验证密码 indicators for passworded room")
	}

	// Footer must also mask raw SessionID when row is selected.
	app.selectedIdx = 0
	tester.Frame()
	if tester.HasText(pwFree.SessionID) {
		t.Fatalf("unverified passworded room must not display raw SessionID in footer")
	}

	// Partial SessionID local search must not act as an extraction oracle; full ID and leader name still work.
	if matchesQuery(pwFree, strings.ToLower(pwFree.SessionID[:6])) {
		t.Fatalf("partial SessionID must not match password-protected lobby")
	}
	if !matchesQuery(pwFree, strings.ToLower(pwFree.SessionID)) {
		t.Fatalf("exact SessionID must still match password-protected lobby")
	}
	if !matchesQuery(pwFree, "streamhost") {
		t.Fatalf("leader name must still match password-protected lobby")
	}

	// Clicking 复制 must not copy SessionID; it must open the password modal in copy mode.
	if err := tester.Click("复制"); err != nil {
		t.Fatalf("click 复制 failed: %v", err)
	}
	tester.Frame()
	if copied != "" {
		t.Fatalf("clipboard must remain empty before verification, got %q", copied)
	}
	if !tester.HasText("房间密码验证") || !tester.HasText("验证并复制") {
		t.Fatalf("expected password modal in copy mode")
	}
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("click 取消 failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("房间密码验证") {
		t.Fatalf("expected password modal to close after 取消")
	}

	// Clicking 加入 must not join or copy; it must open the password modal in join mode.
	if err := tester.Click("加入"); err != nil {
		t.Fatalf("click 加入 failed: %v", err)
	}
	tester.Frame()
	if copied != "" {
		t.Fatalf("clipboard must remain empty when join is gated by password, got %q", copied)
	}
	select {
	case unexpected := <-bridge.joinedTarget:
		t.Fatalf("expected no bridge join before password verification, got %+v", unexpected)
	default:
	}
	if !tester.HasText("房间密码验证") || !tester.HasText("验证并加入") {
		t.Fatalf("expected password modal in join mode")
	}

	// Submitting empty password shows prompt without consuming anti-bruteforce quota.
	if err := tester.Click("验证并加入"); err != nil {
		t.Fatalf("click 验证并加入 failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("请输入房间密码") || app.pwFailCount != 0 {
		t.Fatalf("expected empty password prompt with failCount=0, got failCount=%d", app.pwFailCount)
	}

	enterPassword := func(pw string) {
		if !tester.Focused("房间密码") {
			if info, ok := tester.Access("房间密码"); ok {
				tester.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
				tester.Frame()
			}
		}
		tester.Key(ui.Cmd, ui.KeyA)
		tester.Key(0, ui.KeyBackspace)
		tester.Type(pw)
		tester.Frame()
	}

	// 4 wrong attempts -> immediate feedback; 5th wrong attempt -> 5s lockout.
	for i := 1; i <= 4; i++ {
		enterPassword(fmt.Sprintf("000%d", i))
		if err := tester.Click("验证并加入"); err != nil {
			t.Fatalf("wrong attempt %d click failed: %v", i, err)
		}
		tester.Frame()
		if !tester.HasText("密码错误，请确认后重新输入") {
			t.Fatalf("expected wrong-password message on attempt %d", i)
		}
		if app.pwFailCount != i {
			t.Fatalf("pwFailCount = %d, want %d", app.pwFailCount, i)
		}
	}

	enterPassword("9999")
	if err := tester.Click("验证并加入"); err != nil {
		t.Fatalf("5th wrong attempt click failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("密码错误次数过多，请等待 5 秒后再试") {
		t.Fatalf("expected 5s lockout message after 5th failure")
	}

	// Even with the right password set while locked out, submit must be blocked.
	app.pwInput = "2468"
	app.submitPasswordModal(nil)
	if !app.pwModalOpen {
		t.Fatalf("modal must remain open during anti-bruteforce lockout")
	}
	select {
	case unexpected := <-bridge.joinedTarget:
		t.Fatalf("must not join during lockout, got %+v", unexpected)
	default:
	}

	// Advance clock past lockout, type right password, and verify join + reveal.
	now = now.Add(6 * time.Second)
	tester.Frame()
	enterPassword("2468")
	if err := tester.Click("验证并加入"); err != nil {
		t.Fatalf("valid password click failed: %v", err)
	}
	tester.Frame()

	if app.pwModalOpen || tester.HasText("房间密码验证") {
		t.Fatalf("expected password modal to close after valid password")
	}
	select {
	case target := <-bridge.joinedTarget:
		if target.SessionID != pwFree.SessionID || target.IsQuestMatch {
			t.Fatalf("unexpected join target: %+v", target)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for join after password verification")
	}
	if !tester.HasText("已验密码") || !tester.HasText(pwFree.SessionID) {
		t.Fatalf("expected 已验密码 status and revealed SessionID after verification")
	}

	// Verified lobby can now copy SessionID without re-prompting.
	copied = ""
	if err := tester.Click("复制"); err != nil {
		t.Fatalf("click 复制 after verify failed: %v", err)
	}
	tester.Frame()
	if copied != pwFree.SessionID {
		t.Fatalf("copied = %q, want %q", copied, pwFree.SessionID)
	}

	// Password-protected quest-match lobby is also gated until verified.
	app.SetLobbies([]playfab.Lobby{pwQuest}, 1)
	tester.Frame()
	if err := tester.Click("加入"); err != nil {
		t.Fatalf("click quest 加入 failed: %v", err)
	}
	tester.Frame()
	if !app.pwModalOpen {
		t.Fatalf("expected password modal for quest-match room")
	}
	enterPassword("2468")
	if err := tester.Click("验证并加入"); err != nil {
		t.Fatalf("quest verify click failed: %v", err)
	}
	tester.Frame()
	select {
	case target := <-bridge.joinedTarget:
		if !target.IsQuestMatch || target.LobbyID != pwQuest.LobbyID {
			t.Fatalf("unexpected quest join target: %+v", target)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for quest-match join after password verification")
	}

	// If host changes room password on refresh, prior verification must be invalidated.
	pwChanged := pwQuest
	pwChanged.SetPassword("9999")
	app.SetLobbies([]playfab.Lobby{pwChanged}, 1)
	tester.Frame()
	if app.isLobbyPasswordVerified(pwChanged) {
		t.Fatalf("expected verification to invalidate when room password changes")
	}
	if tester.HasText(pwChanged.SessionID) {
		t.Fatalf("SessionID must be hidden again after room password changes")
	}
	if err := tester.Click("加入"); err != nil {
		t.Fatalf("click 加入 after password change failed: %v", err)
	}
	tester.Frame()
	if !app.pwModalOpen {
		t.Fatalf("expected password modal again after host changed password")
	}
}

func TestLaptopSmallScreenAdaptiveLayoutAndModals(t *testing.T) {
	// Verify 3-tier column breakpoints across desktop, laptop, and split-screen viewports.
	tierCases := []struct {
		name     string
		availW   float32
		scale    float32
		wantTier int
		wantCols int
	}{
		{name: "desktop_1280_13px", availW: 1280, scale: 1.0, wantTier: 1, wantCols: 9},
		{name: "laptop_1280_17px", availW: 1280, scale: 17.0 / 13.0, wantTier: 2, wantCols: 7},
		{name: "laptop_960_13px", availW: 960, scale: 1.0, wantTier: 2, wantCols: 7},
		{name: "split_580_13px", availW: 580, scale: 1.0, wantTier: 3, wantCols: 5},
		{name: "narrow_900_20px", availW: 900, scale: 20.0 / 13.0, wantTier: 3, wantCols: 5},
	}
	for _, tc := range tierCases {
		cols, tier := computeTableColumns(tc.availW, tc.scale)
		if tier != tc.wantTier || len(cols) != tc.wantCols {
			t.Fatalf("%s: got tier=%d cols=%d, want tier=%d cols=%d", tc.name, tier, len(cols), tc.wantTier, tc.wantCols)
		}
	}

	var copied string
	bridge := &mockBridge{
		ready:        true,
		joined:       make(chan string, 4),
		joinedTarget: make(chan JoinTarget, 4),
		joinTimeout:  make(chan time.Duration, 4),
	}
	app := NewAppState(AppOptions{
		Bridge:       bridge,
		CopyFn:       func(s string) { copied = s },
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()
	app.SetBridgeReady(true)

	lobbies := make([]playfab.Lobby, 0, 20)
	for i := 0; i < 20; i++ {
		lobbies = append(lobbies, playfab.Lobby{
			LobbyID:          fmt.Sprintf("lobby-laptop-%02d", i),
			SessionID:        fmt.Sprintf("LAPTOP%010d", i),
			ConnectionString: fmt.Sprintf("conn-laptop-%02d", i),
			QuestID:          402000 + i,
			QuestHex:         fmt.Sprintf("%06X", 402000+i),
			QuestName:        fmt.Sprintf("巴哈姆特的咆哮与超长笔记本测试任务 #%02d", i),
			DifficultyLabel:  "PROUD",
			Power:            23500 + i*50,
			CurrentPlayers:   2,
			MaxPlayers:       4,
			LeaderPlatform:   1,
			PlatformLabel:    "Steam",
			LeaderName:       fmt.Sprintf("LaptopHostName_%02d", i),
			RegionLabel:      "日本",
			IsQuestMatch:     i%2 == 0,
		})
	}
	app.SetLobbies(lobbies, len(lobbies))

	assertInside := func(tester *ui.Tester, label string, w, h int, ctx string) ui.Rect {
		t.Helper()
		rect, ok := tester.Find(label)
		if !ok {
			t.Fatalf("%s: expected %q to render", ctx, label)
		}
		if rect.X < 0 || rect.X+rect.W > float32(w)+1 || rect.Y < 0 || rect.Y+rect.H > float32(h)+1 {
			t.Fatalf("%s: %q clipped outside %dx%d viewport: rect=%+v", ctx, label, w, h, rect)
		}
		return rect
	}

	tester := ui.NewTester(app.View, 1280, 660)

	// 1. 1080p@150% laptop viewport (1280x660) at FontSize 13, 15, and 17.
	for _, fs := range []float64{13, 15, 17} {
		ctx := fmt.Sprintf("laptop_1280x660_fs%.0f", fs)
		app.SetFontSize(fs)
		tester.SetSize(1280, 660)
		tester.Frame()

		if tester.HasText("GRANBLUE FANTASY: Relink") {
			t.Fatalf("%s: expected eyebrow text to be hidden in compact laptop chrome", ctx)
		}
		titleRect := assertInside(tester, "联机大厅搜索器", 1280, 660, ctx)
		refreshRect := assertInside(tester, "刷新 (F5)", 1280, 660, ctx)
		if fs == 13 && math.Abs(float64(titleRect.Y-refreshRect.Y)) > 16 {
			t.Fatalf("%s: expected single-row compact header, titleY=%.1f refreshY=%.1f", ctx, titleRect.Y, refreshRect.Y)
		}

		joinRect := assertInside(tester, "加入", 1280, 660, ctx)
		assertInside(tester, "复制", 1280, 660, ctx)
		prevRect := assertInside(tester, "上一页", 1280, 660, ctx)
		assertInside(tester, "下一页", 1280, 660, ctx)

		// Table area should occupy at least 50% of the 660px laptop height.
		if tableH := prevRect.Y - (joinRect.Y - app.tableState.RowHeight); tableH < float32(660)*0.50 {
			t.Fatalf("%s: expected table area >= 50%% of 660px, got %.1fpx (firstJoinY=%.1f, footerY=%.1f)", ctx, tableH, joinRect.Y, prevRect.Y)
		}
	}

	// 2. Half-screen split laptop (580x380 @ 13px) and narrow large-font (900x500 @ 20px).
	splitCases := []struct {
		name string
		w, h int
		fs   float64
	}{
		{name: "split_580x380_fs13", w: 580, h: 380, fs: 13},
		{name: "narrow_900x500_fs20", w: 900, h: 500, fs: 20},
	}
	for _, sc := range splitCases {
		app.SetFontSize(sc.fs)
		tester.SetSize(sc.w, sc.h)
		tester.Frame()

		for _, label := range []string{"刷新 (F5)", "设置", "收起筛选", "PROUD", "2/4", "加入", "复制", "上一页", "下一页"} {
			assertInside(tester, label, sc.w, sc.h, sc.name)
		}
	}

	// Verify interactive click + collapsible filter bar in 580x380.
	app.SetFontSize(13)
	tester.SetSize(580, 380)
	tester.Frame()

	joinBefore := assertInside(tester, "加入", 580, 380, "split_before_collapse")
	if !tester.HasText("仅无密码") {
		t.Fatalf("expected filter bar visible before collapsing")
	}
	if err := tester.Click("收起筛选"); err != nil {
		t.Fatalf("click 收起筛选 failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("仅无密码") {
		t.Fatalf("expected filter bar hidden after clicking 收起筛选")
	}
	if !tester.HasText("展开筛选") {
		t.Fatalf("expected 展开筛选 toggle button after collapsing")
	}
	joinAfter := assertInside(tester, "加入", 580, 380, "split_after_collapse")
	if joinAfter.Y >= joinBefore.Y {
		t.Fatalf("expected table to move up after collapsing filters: before=%.1f after=%.1f", joinBefore.Y, joinAfter.Y)
	}

	// Clicking 复制 and 加入 still works cleanly in 580x380.
	if err := tester.Click("复制"); err != nil {
		t.Fatalf("click 复制 in 580x380 failed: %v", err)
	}
	if copied != "LAPTOP0000000000" {
		t.Fatalf("copied = %q, want LAPTOP0000000000", copied)
	}
	if err := tester.Click("加入"); err != nil {
		t.Fatalf("click 加入 in 580x380 failed: %v", err)
	}
	select {
	case target := <-bridge.joinedTarget:
		if target.SessionID != "LAPTOP0000000000" {
			t.Fatalf("joined unexpected session in 580x380: %+v", target)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for join in 580x380")
	}

	// Expand filters back.
	if err := tester.Click("展开筛选"); err != nil {
		t.Fatalf("click 展开筛选 failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("仅无密码") {
		t.Fatalf("expected filter bar restored after clicking 展开筛选")
	}

	// 3. Settings modal and password modal stay clipped/scrollable inside 580x380 @ FontSize 20.
	tester.Advance(5 * time.Second)
	app.SetFontSize(20)
	tester.SetSize(580, 380)
	tester.Frame()

	if err := tester.Click("设置"); err != nil {
		t.Fatalf("click 设置 in 580x380@20px failed: %v", err)
	}
	tester.Frame()
	assertInside(tester, "界面与悬浮窗设置", 580, 380, "settings_modal_580x380_fs20")
	assertInside(tester, "关闭", 580, 380, "settings_modal_580x380_fs20")
	if err := tester.Click("关闭"); err != nil {
		t.Fatalf("click 关闭 in 580x380@20px failed: %v", err)
	}
	tester.Frame()
	if app.settingsOpen || tester.HasText("界面与悬浮窗设置") {
		t.Fatalf("expected settings modal to close cleanly")
	}

	pwLobby := lobbies[0]
	pwLobby.HasPassword = true
	pwLobby.SetPassword("1234")
	app.onlyNoPassword = false
	app.filtersCollapsed = false
	app.SetLobbies([]playfab.Lobby{pwLobby}, 1)
	tester.SetSize(900, 500)
	tester.Frame()
	if err := tester.Click("加入"); err != nil {
		t.Fatalf("click 加入 on password lobby in 900x500@20px failed: %v", err)
	}
	tester.SetSize(580, 380)
	tester.Frame()
	assertInside(tester, "房间密码验证", 580, 380, "password_modal_580x380_fs20")
	assertInside(tester, "验证并加入", 580, 380, "password_modal_580x380_fs20")
	assertInside(tester, "取消", 580, 380, "password_modal_580x380_fs20")
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("click 取消 in password modal failed: %v", err)
	}
	tester.Frame()
	if app.pwModalOpen {
		t.Fatalf("expected password modal to close cleanly")
	}
	app.onlyNoPassword = true
	app.SetLobbies(lobbies, len(lobbies))

	// 4. Live resize clears stale manual column widths so actions stay visible without clipping.
	app.SetFontSize(13)
	tester.SetSize(1260, 760)
	tester.Frame()
	app.tableState.Columns.Widths = map[string]float32{"leader": 320}
	tester.SetSize(620, 420)
	tester.Frame()
	if app.tableState.Columns.Widths != nil {
		t.Fatalf("expected manual column widths to reset on window resize, got %+v", app.tableState.Columns.Widths)
	}
	assertInside(tester, "加入", 620, 420, "resize_after_manual_col_width")
	assertInside(tester, "复制", 620, 420, "resize_after_manual_col_width")
}

func TestHeaderLogoBitmap(t *testing.T) {
	bmp := headerLogoBitmap()
	if bmp == nil {
		t.Fatalf("expected embedded headerLogoBitmap() to decode non-nil")
	}
	w, h := ui.ImageSize(bmp)
	if w != 64 || h != 64 {
		t.Fatalf("expected header logo bitmap size 64x64, got %.0fx%.0f", w, h)
	}

	app := NewAppState(AppOptions{})
	tester := ui.NewTester(app.View, 1280, 720)
	tester.Frame()
	if !tester.HasText("GRANBLUE FANTASY: Relink") {
		t.Fatalf("expected roomy desktop header eyebrow text at 1280x720")
	}
	if !tester.HasText("联机大厅搜索器") {
		t.Fatalf("expected roomy desktop header title text at 1280x720")
	}
}

func TestOverlayAutoHeightFromShortViewportAndWrap(t *testing.T) {
	mockWin := &mockOverlayWindow{width: 440, height: 90}
	app := NewAppState(AppOptions{
		Settings: config.Settings{
			FontSize:           13,
			OverlayEnabled:     true,
			OverlayTextOpacity: 1.0,
			OverlayBgOpacity:   0.85,
			OverlayWidth:       440,
			OverlayHeight:      90,
		},
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()
	app.overlayWin = mockWin

	// 1. Start intentionally cramped at 440x90 and enter a 4-player room:
	//    card must NOT be collapsed by the 90px viewport and must expand mockWin to fit all 4 rows.
	fourPeers := &PartySnapshot{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       true,
		ConnectionState: "connected",
		Region:          "japaneast",
		RelayRTTMs:      36,
		Peers: []PartyPeer{
			{Slot: 0, EntityID: "P1", InGameName: "Gran", Platform: "Steam", RTTMs: 28, ConnectionState: "connected", ConnectionType: "direct"},
			{Slot: 1, EntityID: "P2", InGameName: "Djeeta", Platform: "PS5", RTTMs: 44, ConnectionState: "connected", ConnectionType: "relay", IsRelay: true},
			{Slot: 2, EntityID: "P3", InGameName: "Narmaya", Platform: "Steam", RTTMs: 52, ConnectionState: "connected", ConnectionType: "direct"},
			{Local: true, Slot: 3, EntityID: "LOCAL", InGameName: "苦瓜", Platform: "Steam", RTTMs: -1, ConnectionState: "connected"},
		},
	}
	app.SetPartySnapshot(fourPeers)

	tester := ui.NewTester(app.OverlayView, 440, 90)
	tester.Frame()
	tester.Frame()

	_, h4 := mockWin.Size()
	if h4 < 180 {
		t.Fatalf("expected cramped 90px overlay to expand to 4-row natural height >= 180, got %d", h4)
	}
	tester.SetSize(440, h4)
	tester.Frame()
	row4, ok := tester.Find("苦瓜 [Steam] (本机)")
	if !ok {
		t.Fatalf("expected 4th peer row visible after auto-expand to %dpx", h4)
	}
	if row4.Y+row4.H > float32(h4) {
		t.Fatalf("4th peer row bottom %.1f clipped past expanded height %d", row4.Y+row4.H, h4)
	}
	img4 := tester.Image()
	paintedBottom4 := 0
	for y := h4 - 1; y >= 0; y-- {
		if img4.RGBAAt(220, y).A > 0 {
			paintedBottom4 = y + 1
			break
		}
	}
	if math.Abs(float64(h4-paintedBottom4)) > 2 {
		t.Fatalf("4-row auto-height %d does not hug painted card bottom %d", h4, paintedBottom4)
	}

	// 2. Drop from 4 peers to 2 peers: height must shrink tightly.
	twoPeers := &PartySnapshot{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       true,
		ConnectionState: "connected",
		Region:          "japaneast",
		RelayRTTMs:      36,
		Peers: []PartyPeer{
			{Slot: 0, EntityID: "P1", InGameName: "Gran", Platform: "Steam", RTTMs: 28, ConnectionState: "connected", ConnectionType: "direct"},
			{Local: true, Slot: 1, EntityID: "LOCAL", InGameName: "苦瓜", Platform: "Steam", RTTMs: -1, ConnectionState: "connected"},
		},
	}
	app.SetPartySnapshot(twoPeers)
	tester.Frame()
	tester.Frame()
	_, h2 := mockWin.Size()
	if h2 >= h4-30 {
		t.Fatalf("expected 2-peer overlay height (%d) to shrink well below 4-peer height (%d)", h2, h4)
	}

	// 3. Narrow width to 320px in plugin_unready (wrapped tip text) starting from cramped 90px:
	//    height must expand to fit wrapped lines without clipping.
	unready := &PartySnapshot{
		OK:              true,
		PartyHooked:     false,
		InNetwork:       false,
		ConnectionState: "plugin_unready",
		RelayRTTMs:      -1,
	}
	app.SetPartySnapshot(unready)
	app.SetOverlayWidth(320)
	mockWin.SetSize(320, 90)
	tester.SetSize(320, 90)
	tester.Frame()
	tester.Frame()
	wNarrow, hNarrow := mockWin.Size()
	if wNarrow != 320 {
		t.Fatalf("expected narrow width 320, got %d", wNarrow)
	}
	tester.SetSize(320, hNarrow)
	tester.Frame()
	tipRect, ok := tester.Find("启动游戏后将自动部署并接入内置直连插件（无需手动放置 DLL）")
	if !ok {
		t.Fatalf("expected plugin_unready prompt text at 320px")
	}
	if tipRect.Y+tipRect.H > float32(hNarrow) {
		t.Fatalf("wrapped prompt bottom %.1f clipped past auto-fitted narrow height %d", tipRect.Y+tipRect.H, hNarrow)
	}

	// 4. Repeated 1s polling SetPartySnapshot calls must NOT bounce height back to rough formula.
	for i := 0; i < 4; i++ {
		app.SetPartySnapshot(unready)
		_, hAfterPoll := mockWin.Size()
		if hAfterPoll != hNarrow {
			t.Fatalf("poll #%d bounced overlay height from %d to %d", i+1, hNarrow, hAfterPoll)
		}
	}
}

func TestOverlayMultiEdgeAndCornerDragResize(t *testing.T) {
	mockWin := &mockOverlayWindow{width: 440, height: 140}
	app := NewAppState(AppOptions{
		Settings: config.Settings{
			FontSize:           13,
			OverlayEnabled:     true,
			OverlayTextOpacity: 1.0,
			OverlayBgOpacity:   0.85,
			OverlayWidth:       440,
			OverlayHeight:      140,
		},
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()
	app.overlayWin = mockWin
	app.SetPartySnapshot(&PartySnapshot{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       false,
		ConnectionState: "not_in_room",
		RelayRTTMs:      -1,
	})

	tester := ui.NewTester(app.OverlayView, 440, 140)
	tester.Frame()
	tester.Frame()
	_, naturalH := mockWin.Size()
	tester.SetSize(440, naturalH)
	tester.Frame()

	// 1. Verify resize cursors across all 5 edge/corner zones.
	cursorChecks := []struct {
		name string
		x, y float32
		want ui.Cursor
	}{
		{"east", 437, 60, ui.CursorResizeEW},
		{"west", 3, 60, ui.CursorResizeEW},
		{"south", 220, float32(naturalH) - 3, ui.CursorResizeNS},
		{"southEast", 435, float32(naturalH) - 4, ui.CursorResizeNWSE},
		{"southWest", 4, float32(naturalH) - 4, ui.CursorResizeNESW},
	}
	for _, cc := range cursorChecks {
		tester.Move(cc.x, cc.y)
		if got := tester.Cursor(); got != cc.want {
			t.Fatalf("%s handle at (%.1f, %.1f): cursor = %v, want %v", cc.name, cc.x, cc.y, got, cc.want)
		}
	}

	// 2. High-polling sub-DIP drag (150 steps x 0.4 DIP = +60 DIP) on right edge must accumulate cleanly without rounding to 0.
	tester.Move(437, 60)
	tester.Press(437, 60)
	for i := 1; i <= 150; i++ {
		tester.Move(437+float32(i)*0.4, 60)
	}
	tester.Release(497, 60)
	wAfterEast, _ := mockWin.Size()
	if wAfterEast != 500 || app.Settings().OverlayWidth != 500 {
		t.Fatalf("expected sub-DIP east drag to widen overlay to 500, got win=%d settings=%d", wAfterEast, app.Settings().OverlayWidth)
	}
	if app.overlayManualHeight != 0 {
		t.Fatalf("horizontal east drag should keep auto-height active (manualHeight=0), got %d", app.overlayManualHeight)
	}

	// 3. Diagonal bottom-right corner drag adjusts BOTH width & height, shows "自适应", and clicking it resets height.
	tester.SetSize(500, naturalH)
	tester.Frame()
	seX, seY := float32(495), float32(naturalH)-4
	tester.Move(seX, seY)
	tester.Press(seX, seY)
	tester.Move(seX+40, seY+55)
	tester.Release(seX+40, seY+55)

	wSE, hSE := mockWin.Size()
	if wSE != 540 || hSE != naturalH+55 {
		t.Fatalf("expected SE corner drag (+40,+55) -> (540,%d), got (%d,%d)", naturalH+55, wSE, hSE)
	}
	if app.overlayManualHeight != naturalH+55 {
		t.Fatalf("expected overlayManualHeight=%d, got %d", naturalH+55, app.overlayManualHeight)
	}

	tester.SetSize(wSE, hSE)
	tester.Frame()
	if !tester.HasText("自适应") {
		t.Fatalf("expected '自适应' auto-height reset button in header after manual height drag")
	}
	if err := tester.Click("自适应"); err != nil {
		t.Fatalf("click '自适应' failed: %v", err)
	}
	tester.Frame()
	if app.overlayManualHeight != 0 {
		t.Fatalf("expected clicking '自适应' to clear overlayManualHeight, got %d", app.overlayManualHeight)
	}
	_, hReset := mockWin.Size()
	if math.Abs(float64(hReset-naturalH)) > 2 {
		t.Fatalf("expected height after '自适应' reset near %d, got %d", naturalH, hReset)
	}

	// 4. Left-edge drag expands width when dragging left (negative dx).
	tester.SetSize(540, naturalH)
	tester.Frame()
	tester.Move(3, 60)
	tester.Press(3, 60)
	tester.Move(-37, 60)
	tester.Release(-37, 60)
	wWest, _ := mockWin.Size()
	if wWest != 580 {
		t.Fatalf("expected west drag (-40) to widen overlay from 540 to 580, got %d", wWest)
	}
}

func TestCompareVersionsAndGitHubReleaseChecker(t *testing.T) {
	cmpCases := []struct {
		a, b string
		want int
	}{
		{"v1.0.0", "1.0.0", 0},
		{"V1.0", "v1.0.0", 0},
		{"v1.0.1", "v1.0.0", 1},
		{"v1.10.0", "v1.2.0", 1},
		{"v1.2.0", "v1.10.0", -1},
		{"v1.0.0", "v1.0.0-rc.1", 1},
		{"v1.0.0-beta.2", "v1.0.0-beta.10", -1},
		{"v1.1.0-beta.1", "v1.0.0", 1},
	}
	for _, tc := range cmpCases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}

	// 1. 200 OK JSON release response
	var apiMode string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/latest":
			if r.Header.Get("User-Agent") == "" {
				t.Errorf("expected non-empty User-Agent header")
			}
			switch apiMode {
			case "ok":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"tag_name":"v1.2.0","name":"UI 增强版","html_url":"https://github.com/BitterG/GBFR-LobbyBrowser/releases/tag/v1.2.0"}`))
			case "404":
				w.WriteHeader(http.StatusNotFound)
			case "403":
				w.WriteHeader(http.StatusForbidden)
			}
		case "/web/latest":
			http.Redirect(w, r, srv.URL+"/BitterG/GBFR-LobbyBrowser/releases/tag/v1.1.5", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	checker := newGitHubUpdateCheckerWithURLs(
		srv.URL+"/api/latest",
		srv.URL+"/web/latest",
		DefaultReleasesURL,
		"GBFR-LobbyBrowser/v1.0.0",
		srv.Client(),
	)

	apiMode = "ok"
	info, err := checker(context.Background())
	if err != nil {
		t.Fatalf("ok mode returned error: %v", err)
	}
	if info.TagName != "v1.2.0" || info.Name != "UI 增强版" || info.NoReleases {
		t.Fatalf("unexpected 200 release info: %+v", info)
	}

	// 2. 404 Not Found -> NoReleases cleanly handled
	apiMode = "404"
	info404, err := checker(context.Background())
	if err != nil {
		t.Fatalf("404 mode returned error: %v", err)
	}
	if !info404.NoReleases {
		t.Fatalf("expected NoReleases=true on 404, got %+v", info404)
	}

	// 3. 403 API rate limit -> falls back to web /releases/latest 302 Location tag extraction
	apiMode = "403"
	info403, err := checker(context.Background())
	if err != nil {
		t.Fatalf("403 fallback returned error: %v", err)
	}
	if info403.TagName != "v1.1.5" || !strings.HasSuffix(info403.HTMLURL, "/releases/tag/v1.1.5") {
		t.Fatalf("unexpected 403 web redirect fallback info: %+v", info403)
	}
}

func TestSettingsVersionAndUpdateCheckFlow(t *testing.T) {
	var (
		mu         sync.Mutex
		nextInfo   *ReleaseInfo
		nextErr    error
		openedURL  string
		mainQueue  = make(chan func(), 8)
	)
	app := NewAppState(AppOptions{
		Version: "v1.0.0",
		OpenURL: func(u string) error {
			openedURL = u
			return nil
		},
		SaveSettings: func(config.Settings) error { return nil },
		RunOnMain: func(fn func()) {
			mainQueue <- fn
		},
		CheckUpdate: func(_ context.Context) (*ReleaseInfo, error) {
			mu.Lock()
			defer mu.Unlock()
			return nextInfo, nextErr
		},
	})
	defer app.Shutdown()

	if app.Version() != "v1.0.0" {
		t.Fatalf("Version() = %q, want v1.0.0", app.Version())
	}

	tester := ui.NewTester(app.View, 1260, 860)
	if err := tester.Click("设置"); err != nil {
		t.Fatalf("open settings failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("v1.0.0") || !tester.HasText("检测更新") {
		t.Fatalf("expected version v1.0.0 and 检测更新 button in settings modal")
	}

	waitCheck := func(label string) {
		select {
		case fn := <-mainQueue:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: timed out waiting for update check callback", label)
		}
		tester.Frame()
	}

	// 1. Newer release v1.2.0 available -> shows update message + 前往下载 button opening release URL.
	mu.Lock()
	nextInfo = &ReleaseInfo{
		TagName: "v1.2.0",
		HTMLURL: "https://github.com/BitterG/GBFR-LobbyBrowser/releases/tag/v1.2.0",
	}
	nextErr = nil
	mu.Unlock()
	if err := tester.Click("检测更新"); err != nil {
		t.Fatalf("click 检测更新 (new version) failed: %v", err)
	}
	waitCheck("new_version")
	if !tester.HasText("发现新版本 v1.2.0（当前 v1.0.0）") {
		t.Fatalf("expected newer version banner in settings, texts=%v", tester.Texts())
	}
	if err := tester.Click("前往下载"); err != nil {
		t.Fatalf("click 前往下载 failed: %v", err)
	}
	if openedURL != "https://github.com/BitterG/GBFR-LobbyBrowser/releases/tag/v1.2.0" {
		t.Fatalf("openedURL = %q, want v1.2.0 release URL", openedURL)
	}

	// 2. Same version v1.0.0 -> up-to-date message, no 前往下载 button.
	mu.Lock()
	nextInfo = &ReleaseInfo{TagName: "v1.0.0", HTMLURL: DefaultReleasesURL}
	nextErr = nil
	mu.Unlock()
	if err := tester.Click("检测更新"); err != nil {
		t.Fatalf("click 检测更新 (up-to-date) failed: %v", err)
	}
	waitCheck("up_to_date")
	if !tester.HasText("当前已是最新版本（v1.0.0）") {
		t.Fatalf("expected up-to-date text, texts=%v", tester.Texts())
	}
	if tester.HasText("前往下载") {
		t.Fatalf("did not expect 前往下载 when already up to date")
	}

	// 3. No releases published yet -> clean up-to-date notice.
	mu.Lock()
	nextInfo = &ReleaseInfo{NoReleases: true, HTMLURL: DefaultReleasesURL}
	nextErr = nil
	mu.Unlock()
	if err := tester.Click("检测更新"); err != nil {
		t.Fatalf("click 检测更新 (no releases) failed: %v", err)
	}
	waitCheck("no_releases")
	if !tester.HasText("当前已是最新版本（v1.0.0，暂无已发布的 Release）") {
		t.Fatalf("expected no-releases notice, texts=%v", tester.Texts())
	}

	// 4. Network error -> shows error text + 打开 Releases fallback button.
	mu.Lock()
	nextInfo = nil
	nextErr = errors.New("network timeout")
	mu.Unlock()
	if err := tester.Click("检测更新"); err != nil {
		t.Fatalf("click 检测更新 (error) failed: %v", err)
	}
	waitCheck("error")
	if !tester.HasText("检测失败：network timeout") {
		t.Fatalf("expected error text, texts=%v", tester.Texts())
	}
	openedURL = ""
	if err := tester.Click("打开 Releases"); err != nil {
		t.Fatalf("click 打开 Releases failed: %v", err)
	}
	if openedURL != DefaultReleasesURL {
		t.Fatalf("openedURL = %q, want %q", openedURL, DefaultReleasesURL)
	}
}

func TestAutoFillSupportBadgeAndFilter(t *testing.T) {
	var uiMu sync.Mutex
	mainDone := make(chan struct{}, 8)
	runSync := func(fn func()) {
		uiMu.Lock()
		fn()
		uiMu.Unlock()
		select {
		case mainDone <- struct{}{}:
		default:
		}
	}

	lobbies := []playfab.Lobby{
		{
			LobbyID:         "free-support-flag",
			SessionID:       "CCXVRX3NVCAPJ3Y8",
			CurrentPlayers:  1,
			MaxPlayers:      4,
			MembershipLock:  "Unlocked",
			IsQuestMatch:    false,
			AutoFillSupport: true,
			QuestName:       "不限目的 · 不限风格",
			DifficultyLabel: "INFINITY",
			Power:           56895,
			LeaderName:      "不开",
			LeaderPlatform:  1,
			PlatformLabel:   "Steam",
			RegionLabel:     "全区/不限",
		},
		{
			LobbyID:          "quest-support-open",
			SessionID:        "DDET7FBL47JAMCJR",
			ConnectionString: "conn-quest-support",
			CurrentPlayers:   2,
			MaxPlayers:       4,
			MembershipLock:   "Unlocked",
			IsQuestMatch:     true,
			MatchState:       2,
			AutoFillSupport:  true,
			QuestID:          4223767,
			QuestHex:         "407317",
			QuestName:        "支援匹配房",
			DifficultyLabel:  "PROUD",
			Power:            25000,
			LeaderName:       "SupportHost",
			LeaderPlatform:   1,
			PlatformLabel:    "Steam",
			RegionLabel:      "全区/不限",
		},
		{
			LobbyID:          "quest-pure-open",
			SessionID:        "29426KK2LU1FF70C",
			ConnectionString: "conn-quest-pure",
			CurrentPlayers:   1,
			MaxPlayers:       4,
			MembershipLock:   "Unlocked",
			IsQuestMatch:     true,
			MatchState:       2,
			AutoFillSupport:  false,
			QuestID:          4240148,
			QuestHex:         "40B314",
			QuestName:        "纯玩家匹配房",
			DifficultyLabel:  "INFINITY",
			Power:            45000,
			LeaderName:       "PureHost",
			LeaderPlatform:   1,
			PlatformLabel:    "Steam",
			RegionLabel:      "全区/不限",
		},
		{
			LobbyID:          "quest-departed-state7",
			SessionID:        "CQ8VB3TQHR67FFEU",
			ConnectionString: "conn-quest-departed",
			CurrentPlayers:   1,
			MaxPlayers:       4,
			MembershipLock:   "Unlocked",
			IsQuestMatch:     true,
			MatchState:       7,
			InProgress:       true,
			AutoFillSupport:  false,
			QuestID:          4240150,
			QuestHex:         "40B316",
			QuestName:        "超时已出发房",
			DifficultyLabel:  "INFINITY",
			Power:            46000,
			LeaderName:       "DepartedHost",
			LeaderPlatform:   1,
			PlatformLabel:    "Steam",
			RegionLabel:      "全区/不限",
		},
	}

	fetcher := &mockLobbyFetcher{
		handler: func(opts playfab.QueryOptions, _ int) (*playfab.SearchResult, error) {
			return &playfab.SearchResult{
				Lobbies:      lobbies,
				RawCount:     len(lobbies),
				TotalMatched: len(lobbies),
				FetchedAt:    time.Now(),
			}, nil
		},
	}

	app := NewAppState(AppOptions{
		Fetcher:      fetcher,
		SaveSettings: func(config.Settings) error { return nil },
		RunOnMain:    runSync,
	})
	defer app.Shutdown()

	app.SetLobbies(lobbies, len(lobbies))

	// Default ("仅可加入(未锁)" + "不限支援"): shows free lobby + both recruiting quest matches, hides state=7 departed room.
	if len(app.viewLobbies) != 3 {
		t.Fatalf("default viewLobbies = %d, want 3 (%+v)", len(app.viewLobbies), app.viewLobbies)
	}

	tester := ui.NewTester(app.View, 1260, 760)
	if !tester.HasText("不开") || !tester.HasText("SupportHost") || !tester.HasText("PureHost") {
		t.Fatalf("expected open free + recruiting quest lobbies visible, texts=%v", tester.Texts())
	}
	if tester.HasText("DepartedHost") {
		t.Fatalf("did not expect state=7 departed quest match under onlyUnlocked")
	}
	if !tester.HasText("可加入") || !tester.HasText("可进·支援") {
		t.Fatalf("expected both 可加入 and 可进·支援 status pills, texts=%v", tester.Texts())
	}
	if tester.HasText("锁定/进行中") {
		t.Fatalf("did not expect 锁定/进行中 for open free or recruiting auto-support lobbies")
	}

	// Verify open free lobby with AutoFillSupport=true renders "可加入" (NOT "可进·支援") on its own.
	app.roomMode = 2
	app.ApplyFilters()
	tester.Frame()
	if len(app.viewLobbies) != 1 || app.viewLobbies[0].LobbyID != "free-support-flag" {
		t.Fatalf("free mode viewLobbies = %+v, want free-support-flag", app.viewLobbies)
	}
	if !tester.HasText("可加入") || tester.HasText("可进·支援") || tester.HasText("锁定/进行中") {
		t.Fatalf("expected open free lobby with AutoFillSupport=true to show 可加入 only, texts=%v", tester.Texts())
	}

	// Switch back to all rooms and test "不含支援": keeps free lobby + pure quest match, hides auto-support quest match.
	app.roomMode = 0
	app.supportFilter = "不含支援"
	app.ApplyFilters()
	tester.Frame()
	if len(app.viewLobbies) != 2 {
		t.Fatalf("不含支援 viewLobbies = %d, want 2 (%+v)", len(app.viewLobbies), app.viewLobbies)
	}
	if !tester.HasText("不开") || !tester.HasText("PureHost") || tester.HasText("SupportHost") {
		t.Fatalf("不含支援 should keep free lobby and pure quest match only, texts=%v", tester.Texts())
	}

	// Test "仅含支援": shows only auto-support quest match, renders "支援" in narrow Tier 3, and sends SupportFilterOnly to server.
	app.supportFilter = "仅含支援"
	app.ApplyFilters()
	if len(app.viewLobbies) != 1 || app.viewLobbies[0].LobbyID != "quest-support-open" {
		t.Fatalf("仅含支援 viewLobbies = %+v, want only quest-support-open", app.viewLobbies)
	}
	tester.SetSize(580, 380)
	tester.Frame()
	if !tester.HasText("支援") {
		t.Fatalf("expected Tier 3 compact 支援 badge for auto-support quest match, texts=%v", tester.Texts())
	}

	uiMu.Lock()
	app.Refresh()
	uiMu.Unlock()
	select {
	case <-mainDone:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Refresh")
	}
	calls := fetcher.snapshotCalls()
	if len(calls) != 1 || calls[0].SupportFilter != playfab.SupportFilterOnly {
		t.Fatalf("expected server Refresh with SupportFilterOnly, got %+v", calls)
	}

	// Turning off onlyUnlocked reveals the state=7 departed quest match as "锁定/进行中".
	uiMu.Lock()
	app.supportFilter = "不限支援"
	app.onlyUnlocked = false
	app.ApplyFilters()
	uiMu.Unlock()
	tester.SetSize(1260, 760)
	tester.Frame()
	if !tester.HasText("DepartedHost") || !tester.HasText("锁定/进行中") {
		t.Fatalf("expected state=7 departed quest match with 锁定/进行中 badge when onlyUnlocked=false, texts=%v", tester.Texts())
	}
}

func TestStartupUpdateCheckPopupNonBlocking(t *testing.T) {
	var (
		mu        sync.Mutex
		nextInfo  *ReleaseInfo
		nextErr   error
		openedURL string
		copied    string
		mainQueue = make(chan func(), 8)
	)
	bridge := &mockBridge{
		ready:        true,
		joined:       make(chan string, 4),
		joinedTarget: make(chan JoinTarget, 4),
		joinTimeout:  make(chan time.Duration, 4),
	}
	app := NewAppState(AppOptions{
		Version:      "v1.0.0",
		Bridge:       bridge,
		CopyFn:       func(s string) { copied = s },
		OpenURL:      func(u string) error { openedURL = u; return nil },
		SaveSettings: func(config.Settings) error { return nil },
		RunOnMain: func(fn func()) {
			mainQueue <- fn
		},
		CheckUpdate: func(_ context.Context) (*ReleaseInfo, error) {
			mu.Lock()
			defer mu.Unlock()
			return nextInfo, nextErr
		},
	})
	defer app.Shutdown()

	app.SetBridgeReady(true)
	app.SetLobbies(sampleLobbies(), 2)
	tester := ui.NewTester(app.View, 1260, 760)

	waitMain := func(label string) {
		t.Helper()
		select {
		case fn := <-mainQueue:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: timed out waiting for startup update callback", label)
		}
		tester.Frame()
	}

	// 1. Network error on startup stays completely silent (no popup, no error text).
	mu.Lock()
	nextInfo = nil
	nextErr = errors.New("offline")
	mu.Unlock()
	app.CheckForUpdatesOnStartup()
	waitMain("startup_error")
	if app.updatePromptOpen || app.updateErr != "" || tester.HasText("发现新版本") || tester.HasText("检测失败") {
		t.Fatalf("expected silent startup error, prompt=%v err=%q texts=%v", app.updatePromptOpen, app.updateErr, tester.Texts())
	}

	// 2. Up-to-date release shows no popup.
	mu.Lock()
	nextInfo = &ReleaseInfo{TagName: "v1.0.0", HTMLURL: DefaultReleasesURL}
	nextErr = nil
	mu.Unlock()
	app.CheckForUpdatesOnStartup()
	waitMain("startup_uptodate")
	if app.updatePromptOpen || tester.HasText("发现新版本") {
		t.Fatalf("did not expect popup when already up-to-date")
	}

	// 3. Newer release opens compact non-modal popup while leaving normal UI actions fully usable.
	mu.Lock()
	nextInfo = &ReleaseInfo{
		TagName: "v1.1.0",
		Name:    "支持自动支援筛选",
		HTMLURL: "https://github.com/BitterG/GBFR-LobbyBrowser/releases/tag/v1.1.0",
	}
	nextErr = nil
	mu.Unlock()
	app.CheckForUpdatesOnStartup()
	waitMain("startup_newer_v110")

	for _, want := range []string{"发现新版本", "v1.1.0", "支持自动支援筛选", "稍后", "立即更新"} {
		if !tester.HasText(want) {
			t.Fatalf("expected startup update popup text %q, texts=%v", want, tester.Texts())
		}
	}

	// Normal table interactions (复制 & 加入) must work without closing the popup first.
	if err := tester.Click("复制"); err != nil {
		t.Fatalf("click 复制 while update popup open failed: %v", err)
	}
	if copied != "AAAABBBBCCCCDDDD" {
		t.Fatalf("copied = %q, want AAAABBBBCCCCDDDD", copied)
	}
	if err := tester.Click("加入"); err != nil {
		t.Fatalf("click 加入 while update popup open failed: %v", err)
	}
	select {
	case target := <-bridge.joinedTarget:
		if target.SessionID != "AAAABBBBCCCCDDDD" {
			t.Fatalf("joined unexpected session %+v", target)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for bridge.JoinLobby while update popup open")
	}
	// Drain join callback posted by joinLobby goroutine so mainQueue stays clean.
	waitMain("join_result")

	// Opening Settings temporarily hides corner popup; closing Settings restores it.
	if err := tester.Click("设置"); err != nil {
		t.Fatalf("click 设置 failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("立即更新") {
		t.Fatalf("expected corner popup hidden while Settings modal is open")
	}
	if err := tester.Click("关闭"); err != nil {
		t.Fatalf("click 关闭 failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("立即更新") {
		t.Fatalf("expected corner popup restored after closing Settings modal")
	}

	// 4. Clicking "稍后" dismisses popup without opening browser.
	if err := tester.Click("稍后"); err != nil {
		t.Fatalf("click 稍后 failed: %v", err)
	}
	tester.Frame()
	if app.updatePromptOpen || tester.HasText("发现新版本") || openedURL != "" {
		t.Fatalf("expected 稍后 to dismiss popup without opening URL, prompt=%v url=%q", app.updatePromptOpen, openedURL)
	}

	// 5. Clicking "立即更新" opens release URL and dismisses popup.
	mu.Lock()
	nextInfo = &ReleaseInfo{
		TagName: "v1.2.0",
		HTMLURL: "https://github.com/BitterG/GBFR-LobbyBrowser/releases/tag/v1.2.0",
	}
	mu.Unlock()
	app.CheckForUpdatesOnStartup()
	waitMain("startup_newer_v120")
	if err := tester.Click("立即更新"); err != nil {
		t.Fatalf("click 立即更新 failed: %v", err)
	}
	tester.Frame()
	if openedURL != "https://github.com/BitterG/GBFR-LobbyBrowser/releases/tag/v1.2.0" {
		t.Fatalf("openedURL = %q, want v1.2.0 URL", openedURL)
	}
	if app.updatePromptOpen || tester.HasText("发现新版本") {
		t.Fatalf("expected 立即更新 to dismiss popup")
	}
}
