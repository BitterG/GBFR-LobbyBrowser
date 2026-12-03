package uiapp

import (
	"context"
	"math"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/config"
	"gbfr-lobby-browser/internal/gamejoin"
	"gbfr-lobby-browser/internal/playfab"
)

type mockBridge struct {
	mu           sync.Mutex
	ready        bool
	joined       chan string
	joinedTarget chan JoinTarget
}

func (m *mockBridge) CheckHealth(_ context.Context) (*gamejoin.HealthStatus, error) {
	return &gamejoin.HealthStatus{OK: true, Ready: m.ready, CbID: 0x151, HasHook: true}, nil
}

func (m *mockBridge) JoinSession(_ context.Context, sessionID string) error {
	m.mu.Lock()
	ch := m.joined
	m.mu.Unlock()
	if ch != nil {
		ch <- sessionID
	}
	return nil
}

func (m *mockBridge) JoinLobby(_ context.Context, target JoinTarget) error {
	m.mu.Lock()
	ch := m.joined
	tch := m.joinedTarget
	m.mu.Unlock()
	if ch != nil {
		ch <- target.SessionID
	}
	if tch != nil {
		tch <- target
	}
	return nil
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
			DifficultyLabel: "ER · R11",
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
		joined:       make(chan string, 1),
		joinedTarget: make(chan JoinTarget, 1),
	}
	app := NewAppState(AppOptions{
		Bridge:       bridge,
		CopyFn:       func(s string) { copied = s },
		SaveSettings: func(config.Settings) error { return nil },
	})
	defer app.Shutdown()

	app.SetBridgeReady(true)
	app.SetLobbies(sampleLobbies(), 293)

	if len(app.viewLobbies) != 1 || app.viewLobbies[0].SessionID != "AAAABBBBCCCCDDDD" {
		t.Fatalf("expected only unlocked free lobby by default, got %+v", app.viewLobbies)
	}

	tester := ui.NewTester(app.View, 1260, 760)
	if !tester.HasText("联机大厅搜索器") {
		t.Fatalf("expected header title to render")
	}
	if tester.HasText("任务匹配") || tester.HasText("隐藏的任务匹配") {
		t.Fatalf("expected quest-match category and lobbies to be hidden")
	}
	if !tester.HasText("仅自由大厅") {
		t.Fatalf("expected free-lobby-only pill in filter bar")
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

	// Verify quest-match join guard blocks joining even if invoked directly
	copied = ""
	ui.NewTester(func(c *ui.Context) {
		app.joinLobby(c, sampleLobbies()[2])
	}, 400, 200).Frame()
	if copied != "" {
		t.Fatalf("expected quest-match join guard to block copy/join, got copied=%q", copied)
	}
	select {
	case unexpected := <-bridge.joinedTarget:
		t.Fatalf("expected quest-match lobby join to be blocked, got %+v", unexpected)
	case <-time.After(80 * time.Millisecond):
	}

	// Toggle off "仅可加入(未锁)" to reveal locked PS5 free lobby (quest-match remains hidden)
	if err := tester.Click("仅可加入(未锁)"); err != nil {
		t.Fatalf("click filter checkbox failed: %v", err)
	}
	tester.Frame()
	if len(app.viewLobbies) != 2 {
		t.Fatalf("expected 2 free lobbies after unlocking filter, got %d", len(app.viewLobbies))
	}
	if !tester.HasText("Djeeta") {
		t.Fatalf("expected PS5 host Djeeta to appear")
	}
	if tester.HasText("Katalina") || tester.HasText("隐藏的任务匹配") {
		t.Fatalf("expected quest-match lobby to stay hidden even when unlocked filter is disabled")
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
		"悬浮窗透明度",
		"悬浮窗置顶显示，拖动顶部栏可移动，拖拽边缘/四角可调大小",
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

	// Enable overlay -> window shown with opacity 0.85, polling starts
	app.SetOverlayEnabled(true)

	mockOverlay.mu.Lock()
	vis := mockOverlay.visible
	op := mockOverlay.opacity
	mockOverlay.mu.Unlock()
	if !vis || math.Abs(op-0.85) > 0.001 {
		t.Fatalf("overlay after enable: visible=%v opacity=%v", vis, op)
	}

	deadline := time.Now().Add(1 * time.Second)
	for party.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if party.calls.Load() == 0 {
		t.Fatalf("expected PartyMonitor.GetPartyStatus to be polled when overlay enabled")
	}

	// Adjust opacity live and check clamping
	app.SetOverlayOpacity(0.55)
	mockOverlay.mu.Lock()
	op = mockOverlay.opacity
	mockOverlay.mu.Unlock()
	if math.Abs(op-0.55) > 0.001 {
		t.Fatalf("overlay opacity = %v, want 0.55", op)
	}

	app.SetOverlayOpacity(0.10)
	if app.Settings().OverlayOpacity != 0.25 {
		t.Fatalf("expected opacity clamped to 0.25, got %v", app.Settings().OverlayOpacity)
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

	// 3. connected with relay & direct peers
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
				EntityID:        "5678EF01",
				Name:            "Vane",
				UniqueID:        2,
				RTTMs:           68,
				ConnectionState: "connected",
				IsRelay:         true,
				ConnectionType:  "relay",
			},
			{
				EntityID:        "ABCD1234",
				Name:            "",
				UniqueID:        3,
				RTTMs:           24,
				ConnectionState: "connected",
				IsRelay:         false,
				ConnectionType:  "direct",
			},
		},
	})
	tester.Frame()

	for _, expected := range []string{
		"已连接",
		"日本东部 (japaneast)",
		"42 ms",
		"Vane #2",
		"68 ms",
		"Azure 中继",
		"ABCD1234 #3",
		"24 ms",
		"直连 P2P",
		"85%",
	} {
		if !tester.HasText(expected) {
			t.Fatalf("expected connected overlay text %q", expected)
		}
	}

	// Quick opacity - / + buttons
	if err := tester.Click("-"); err != nil {
		t.Fatalf("click - opacity button failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("75%") {
		t.Fatalf("expected opacity readout 75%% after -, got settings=%+v", app.Settings())
	}

	if err := tester.Click("+"); err != nil {
		t.Fatalf("click + opacity button failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("85%") {
		t.Fatalf("expected opacity readout 85%% after +, got settings=%+v", app.Settings())
	}

	// Close button sets OverlayEnabled = false
	if err := tester.Click("×"); err != nil {
		t.Fatalf("click × close button failed: %v", err)
	}
	if app.Settings().OverlayEnabled {
		t.Fatalf("expected OverlayEnabled=false after clicking ×")
	}
}
