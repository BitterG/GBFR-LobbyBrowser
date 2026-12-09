package playfab

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

func TestDecryptConfigBlob(t *testing.T) {
	aead, err := chacha20poly1305.New([]byte(configAEADKey))
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, chacha20poly1305.NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	pt := []byte(`{"PlayfabTitleId":"142F31","GameapiUrl":"https://gameapi-relink-er.granbluefantasy.jp"}`)
	sealed := aead.Seal(nonce, nonce, pt, nil)
	b64 := []byte(base64.StdEncoding.EncodeToString(sealed))

	id, err := DecryptConfigBlob(b64)
	if err != nil {
		t.Fatalf("DecryptConfigBlob failed: %v", err)
	}
	if id != "142F31" {
		t.Fatalf("got TitleID %q, want 142F31", id)
	}
}

func TestParseRawLobby(t *testing.T) {
	raw := rawLobby{
		LobbyID:        "0e488a49-c8c0-41b2-aa7c-0566360466af.r-20260323",
		MaxPlayers:     4,
		CurrentPlayers: 2,
		MembershipLock: "Unlocked",
		SearchData: map[string]string{
			"number_key1":  "1",
			"number_key9":  "1",
			"number_key12": "4223776",
			"number_key13": "100",
			"number_key15": "34500",
			"number_key22": "0",
			"string_key2":  "C7J1P676GJEQAMKL",
			"string_key3":  "5555555555",
			"string_key5":  `{"leader_name":"Gran","leader_platform":3,"leader_platform_account_id":"123","leader_platform_user_name":"gran_psn","lobby_password":"5555555555"}`,
			"string_key6":  `{"quest_rank":7,"strength":34500,"region":1}`,
		},
	}

	lb := ParseRawLobby(raw)
	if lb.SessionID != "C7J1P676GJEQAMKL" {
		t.Fatalf("SessionID = %q", lb.SessionID)
	}
	if lb.HasPassword || lb.IsLocked || lb.InProgress {
		t.Fatalf("expected open public lobby, got pw=%v locked=%v inProg=%v", lb.HasPassword, lb.IsLocked, lb.InProgress)
	}
	if !lb.IsQuestMatch || lb.QuestHex != "407320" {
		t.Fatalf("unexpected quest match %v %q", lb.IsQuestMatch, lb.QuestHex)
	}
	if lb.PlatformLabel != "PS5" || lb.RegionLabel != "日本" {
		t.Fatalf("unexpected platform/region: %q / %q", lb.PlatformLabel, lb.RegionLabel)
	}
	if _, err := json.Marshal(lb); err != nil {
		t.Fatal(err)
	}

	// Verify explicit 0 -> Windows, 5 -> Switch 2, and omitted/null -> -1 (未知).
	platCases := []struct {
		name      string
		s5        string
		wantID    int
		wantLabel string
	}{
		{
			name:      "missing_platform",
			s5:        `{"leader_name":"NoPlat"}`,
			wantID:    -1,
			wantLabel: "未知",
		},
		{
			name:      "null_platform",
			s5:        `{"leader_name":"NullPlat","leader_platform":null}`,
			wantID:    -1,
			wantLabel: "未知",
		},
		{
			name:      "windows_zero",
			s5:        `{"leader_name":"WinHost","leader_platform":0}`,
			wantID:    0,
			wantLabel: "Windows",
		},
		{
			name:      "switch2_five",
			s5:        `{"leader_name":"NS2Host","leader_platform":5}`,
			wantID:    5,
			wantLabel: "Switch 2",
		},
	}
	for _, tc := range platCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseRawLobby(rawLobby{
				LobbyID:    "test-" + tc.name,
				SearchData: map[string]string{"string_key5": tc.s5},
			})
			if got.LeaderPlatform != tc.wantID || got.PlatformLabel != tc.wantLabel {
				t.Fatalf("got (%d, %q), want (%d, %q)", got.LeaderPlatform, got.PlatformLabel, tc.wantID, tc.wantLabel)
			}
		})
	}
}

type fakeTicketProvider struct{}

func (fakeTicketProvider) GetAuthSessionTicket() (string, error) { return "DEADBEEF", nil }

func TestBuildFilter(t *testing.T) {
	got := BuildFilter(QueryOptions{
		RoomMode:       0,
		OnlyUnlocked:   true,
		OnlyNoPassword: true,
		HideFull:       true,
	})
	want := "lobby/membershipLock eq 'Unlocked' and lobby/memberCountRemaining gt 0 and string_key3 eq '5555555555'"
	if got != want {
		t.Fatalf("BuildFilter(mode=0) = %q, want %q", got, want)
	}

	gotQuest := BuildFilter(QueryOptions{
		RoomMode:       1,
		OnlyUnlocked:   true,
		OnlyNoPassword: true,
		HideFull:       true,
	})
	wantQuest := "lobby/membershipLock eq 'Unlocked' and lobby/memberCountRemaining gt 0 and string_key3 eq '5555555555' and number_key9 eq 1 and number_key22 eq 0"
	if gotQuest != wantQuest {
		t.Fatalf("BuildFilter(mode=1) = %q, want %q", gotQuest, wantQuest)
	}

	gotFree := BuildFilter(QueryOptions{RoomMode: 2})
	if gotFree != "number_key9 eq 0" {
		t.Fatalf("BuildFilter(mode=2) = %q, want number_key9 eq 0", gotFree)
	}
}

func TestFetchLobbiesSingleCallAndRateLimit(t *testing.T) {
	var findCalls atomic.Int32
	var return429 atomic.Bool
	var capturedFilter, capturedOrder string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Client/LoginWithSteam":
			_, _ = w.Write([]byte(`{"data":{"EntityToken":{"EntityToken":"tok123","TokenExpiration":"2099-01-01T00:00:00Z"}}}`))
		case "/Lobby/FindLobbies":
			findCalls.Add(1)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if f, ok := body["Filter"].(string); ok {
				capturedFilter = f
			}
			if o, ok := body["OrderBy"].(string); ok {
				capturedOrder = o
			}
			if return429.Load() {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"code":429,"retryAfterSeconds":42,"errorMessage":"throttled"}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"Lobbies":[{"LobbyId":"L1","MaxPlayers":4,"CurrentPlayers":2,"MembershipLock":"Unlocked","SearchData":{"string_key2":"ABCD1234EFGH5678","string_key3":"5555555555","number_key9":"1","number_key12":"4223776"}}],"Pagination":{"TotalMatchedLobbyCount":1}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient("142F31", fakeTicketProvider{})
	c.baseURLOverride = srv.URL

	res, err := c.FetchLobbies(context.Background(), QueryOptions{OnlyUnlocked: true, OnlyNoPassword: true, HideFull: true})
	if err != nil {
		t.Fatalf("FetchLobbies failed: %v", err)
	}
	if findCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 FindLobbies call, got %d", findCalls.Load())
	}
	if capturedOrder != "lobby/memberCount desc" {
		t.Fatalf("OrderBy = %q", capturedOrder)
	}
	if capturedFilter == "" || len(res.Lobbies) != 1 || res.Lobbies[0].SessionID != "ABCD1234EFGH5678" {
		t.Fatalf("unexpected filter/result: %q / %+v", capturedFilter, res)
	}

	// Simulate clearing pacing guard and receiving HTTP 429
	c.mu.Lock()
	c.lastFindAt = time.Time{}
	c.mu.Unlock()
	return429.Store(true)

	_, err = c.FetchLobbies(context.Background(), QueryOptions{})
	var rl *RateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("expected *RateLimitError, got %v", err)
	}
	if rl.RetryAfter != 42*time.Second {
		t.Fatalf("RetryAfter = %v, want 42s", rl.RetryAfter)
	}
	if c.CooldownRemaining() <= 35*time.Second {
		t.Fatalf("expected CooldownRemaining > 35s, got %v", c.CooldownRemaining())
	}

	// Subsequent call must be blocked locally without hitting HTTP server
	callsBefore := findCalls.Load()
	_, err = c.FetchLobbies(context.Background(), QueryOptions{})
	if !errors.As(err, &rl) {
		t.Fatalf("expected local *RateLimitError during cooldown, got %v", err)
	}
	if findCalls.Load() != callsBefore {
		t.Fatalf("expected zero HTTP calls during cooldown, got %d -> %d", callsBefore, findCalls.Load())
	}
}
