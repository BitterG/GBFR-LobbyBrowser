package uiapp

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/gamejoin"
	"gbfr-lobby-browser/internal/playfab"
)

type mockBridge struct {
	mu     sync.Mutex
	ready  bool
	joined chan string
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

func sampleLobbies() []playfab.Lobby {
	return []playfab.Lobby{
		{
			LobbyID:         "lobby-open-steam",
			SessionID:       "AAAABBBBCCCCDDDD",
			CurrentPlayers:  2,
			MaxPlayers:      4,
			MembershipLock:  "Unlocked",
			IsQuestMatch:    true,
			QuestID:         4223776,
			QuestHex:        "407320",
			QuestName:       "终末的幻象",
			DifficultyLabel: "PROUD",
			Level:           100,
			Power:           34500,
			Region:          1,
			RegionLabel:     "日本",
			LeaderName:      "Gran",
			LeaderPlatform:  1,
			PlatformLabel:   "Steam",
		},
		{
			LobbyID:         "lobby-locked-ps5",
			SessionID:       "1111222233334444",
			CurrentPlayers:  3,
			MaxPlayers:      4,
			MembershipLock:  "Locked",
			IsLocked:        true,
			InProgress:      true,
			IsQuestMatch:    true,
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
	}
}

func TestAppViewFiltersJoinAndCopy(t *testing.T) {
	var copied string
	bridge := &mockBridge{
		ready:  true,
		joined: make(chan string, 1),
	}
	app := NewAppState(AppOptions{
		Bridge: bridge,
		CopyFn: func(s string) { copied = s },
	})
	app.SetBridgeReady(true)
	app.SetLobbies(sampleLobbies(), 293)

	if len(app.viewLobbies) != 1 || app.viewLobbies[0].SessionID != "AAAABBBBCCCCDDDD" {
		t.Fatalf("expected only unlocked lobby by default, got %+v", app.viewLobbies)
	}

	tester := ui.NewTester(app.View, 1260, 760)
	if !tester.HasText("联机大厅搜索器") {
		t.Fatalf("expected header title to render")
	}
	if !tester.HasText("进程内直连已就绪") {
		t.Fatalf("expected ready bridge badge in header")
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
	case sid := <-bridge.joined:
		if sid != "AAAABBBBCCCCDDDD" {
			t.Fatalf("bridge joined = %q, want AAAABBBBCCCCDDDD", sid)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for bridge.JoinSession")
	}

	// Toggle off "仅可加入(未锁)" to reveal locked PS5 lobby
	if err := tester.Click("仅可加入(未锁)"); err != nil {
		t.Fatalf("click filter checkbox failed: %v", err)
	}
	tester.Frame()
	if len(app.viewLobbies) != 2 {
		t.Fatalf("expected 2 lobbies after unlocking filter, got %d", len(app.viewLobbies))
	}
	if !tester.HasText("Djeeta") {
		t.Fatalf("expected PS5 host Djeeta to appear")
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
