package gamejoin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBridgeClientHealthJoinAndParty(t *testing.T) {
	ready := true
	var lastReq JoinRequest
	partyResp := PartyStatus{
		OK:              true,
		PartyHooked:     true,
		InNetwork:       true,
		ConnectionState: "connected",
		Region:          "japaneast",
		RelayRTTMs:      42,
		LocalEntityID:   "1234ABCD",
		Peers: []PartyPeer{
			{
				Local:           true,
				Slot:            0,
				EntityID:        "1234ABCD",
				Name:            "苦瓜",
				InGameName:      "苦瓜",
				PlatformName:    "kugua_steam",
				Platform:        "Steam",
				UniqueID:        1,
				RTTMs:           -1,
				ConnectionState: "connecting",
				IsRelay:         false,
				ConnectionType:  "unknown",
			},
			{
				Leader:          true,
				Slot:            1,
				EntityID:        "5678EF01",
				Name:            "PlayerName",
				InGameName:      "PlayerName",
				PlatformName:    "player_steam",
				Platform:        "Steam",
				UniqueID:        2,
				RTTMs:           68,
				ConnectionState: "connected",
				IsRelay:         true,
				ConnectionType:  "relay",
			},
			{
				Slot:            2,
				EntityID:        "9ABC0123",
				Name:            "",
				UniqueID:        3,
				RTTMs:           19,
				ConnectionState: "connected",
				IsRelay:         false,
				ConnectionType:  "direct",
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/health":
			if r.URL.RawQuery != "lite=1" {
				t.Errorf("expected GET /health?lite=1, got query %q", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(HealthStatus{
				OK:           true,
				Ready:        ready,
				CbID:         0x151,
				HasHook:      true,
				HasQuestHook: true,
				HasQMHooks:   true,
				QMPin:        false,
				Build:        "2026-12-09.1",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/party":
			_ = json.NewEncoder(w).Encode(partyResp)
		case r.Method == http.MethodPost && r.URL.Path == "/join":
			var req JoinRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if !ready {
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(joinResponse{OK: false, Error: "game callback not ready"})
				return
			}
			lastReq = req
			_ = json.NewEncoder(w).Encode(joinResponse{OK: true, SessionID: req.SessionID})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	c.memSnapshotFn = nil // isolate unit test from any live running GBFR process
	ctx := context.Background()

	st, err := c.CheckHealth(ctx)
	if err != nil {
		t.Fatalf("CheckHealth failed: %v", err)
	}
	if !st.OK || !st.Ready || !st.HasHook || !st.HasQuestHook || !st.HasQMHooks || st.QMPin || st.Build != "2026-12-09.1" || st.CbID != 0x151 {
		t.Fatalf("unexpected health status: %+v", st)
	}

	ps, err := c.GetPartyStatus(ctx)
	if err != nil {
		t.Fatalf("GetPartyStatus failed: %v", err)
	}
	if !ps.OK || !ps.PartyHooked || !ps.InNetwork || ps.ConnectionState != "connected" ||
		ps.Region != "japaneast" || ps.RelayRTTMs != 42 || ps.LocalEntityID != "1234ABCD" ||
		len(ps.Peers) != 3 {
		t.Fatalf("unexpected party status: %+v", ps)
	}
	if !ps.Peers[0].Local || ps.Peers[0].Slot != 0 || ps.Peers[0].InGameName != "苦瓜" || ps.Peers[0].PlatformName != "kugua_steam" || ps.Peers[0].Platform != "Steam" || ps.Peers[0].RTTMs != -1 {
		t.Fatalf("unexpected local peer[0]: %+v", ps.Peers[0])
	}
	if ps.Peers[1].Local || !ps.Peers[1].Leader || ps.Peers[1].Slot != 1 || ps.Peers[1].UniqueID != 2 || ps.Peers[1].Platform != "Steam" || !ps.Peers[1].IsRelay || ps.Peers[1].ConnectionType != "relay" || ps.Peers[1].RTTMs != 68 {
		t.Fatalf("unexpected peer[1]: %+v", ps.Peers[1])
	}
	if ps.Peers[2].Local || ps.Peers[2].IsRelay || ps.Peers[2].ConnectionType != "direct" || ps.Peers[2].RTTMs != 19 {
		t.Fatalf("unexpected peer[2]: %+v", ps.Peers[2])
	}

	if err := c.JoinSession(ctx, "6F6LT8E1LU4M5X47"); err != nil {
		t.Fatalf("JoinSession failed: %v", err)
	}
	if lastReq.SessionID != "6F6LT8E1LU4M5X47" || lastReq.IsQuestMatch {
		t.Fatalf("unexpected lastReq after JoinSession: %+v", lastReq)
	}

	if err := c.JoinLobby(ctx, JoinRequest{
		SessionID:        "QUEST12345678901",
		ConnectionString: "conn://abc",
		LobbyID:          "lobby-uuid",
		IsQuestMatch:     true,
		QuestID:          4240148,
	}); err != nil {
		t.Fatalf("JoinLobby failed: %v", err)
	}
	if lastReq.SessionID != "QUEST12345678901" || lastReq.ConnectionString != "conn://abc" ||
		lastReq.LobbyID != "lobby-uuid" || !lastReq.IsQuestMatch || lastReq.QuestID != 4240148 {
		t.Fatalf("unexpected lastReq after JoinLobby: %+v", lastReq)
	}

	if err := c.JoinLobby(ctx, JoinRequest{}); err == nil {
		t.Fatalf("expected error on empty JoinRequest")
	}
	var missingErr *BridgeError
	if err := c.JoinLobby(ctx, JoinRequest{IsQuestMatch: true, SessionID: "ONLYSID"}); !errors.As(err, &missingErr) || missingErr.Code != "missing_target" {
		t.Fatalf("expected missing_target BridgeError when quest match lacks lobby_id/connection_string, got %v", err)
	}

	ready = false
	err = c.JoinSession(ctx, "6F6LT8E1LU4M5X47")
	var be *BridgeError
	if !errors.As(err, &be) || be.StatusCode != http.StatusServiceUnavailable || be.Code != "game callback not ready" {
		t.Fatalf("expected 503 BridgeError when game callback not ready, got %v", err)
	}

	srv.Close()
	if err := c.JoinSession(ctx, "6F6LT8E1LU4M5X47"); !errors.Is(err, ErrBridgeUnavailable) {
		t.Fatalf("expected ErrBridgeUnavailable on closed server, got %v", err)
	}
	if _, err := c.GetPartyStatus(ctx); !errors.Is(err, ErrBridgeUnavailable) {
		t.Fatalf("expected ErrBridgeUnavailable from GetPartyStatus on closed server, got %v", err)
	}
}

func TestBridgeClientQuestMatchErrorCodes(t *testing.T) {
	var statusCode int
	var respBody joinResponse

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(respBody)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	c.memSnapshotFn = nil // isolate unit test from any live running GBFR process
	ctx := context.Background()
	req := JoinRequest{
		LobbyID:          "lobby-uuid",
		ConnectionString: "conn://abc",
		IsQuestMatch:     true,
		QuestID:          4240148,
	}

	cases := []struct {
		name     string
		status   int
		body     joinResponse
		wantCode string
	}{
		{
			name:     "not_in_town",
			status:   http.StatusConflict,
			body:     joinResponse{OK: false, Error: "not_in_town"},
			wantCode: "not_in_town",
		},
		{
			name:     "hooks_unavailable",
			status:   http.StatusServiceUnavailable,
			body:     joinResponse{OK: false, Error: "hooks_unavailable"},
			wantCode: "hooks_unavailable",
		},
		{
			name:     "quest_join_aborted",
			status:   http.StatusConflict,
			body:     joinResponse{OK: false, Error: "quest_join_aborted", FSMResult: 2, LobbyErr: 7},
			wantCode: "quest_join_aborted",
		},
		{
			name:     "quest_join_timeout",
			status:   http.StatusGatewayTimeout,
			body:     joinResponse{OK: false, Error: "quest_join_timeout"},
			wantCode: "quest_join_timeout",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			statusCode = tc.status
			respBody = tc.body
			err := c.JoinLobby(ctx, req)
			var be *BridgeError
			if !errors.As(err, &be) {
				t.Fatalf("expected *BridgeError, got %v", err)
			}
			if be.StatusCode != tc.status || be.Code != tc.wantCode ||
				be.FSMResult != tc.body.FSMResult || be.LobbyErr != tc.body.LobbyErr {
				t.Fatalf("unexpected BridgeError: %+v", be)
			}
		})
	}
}

func TestBridgeClientHealthLargePayloadAndQMPinFormats(t *testing.T) {
	// Simulate a >50 KB GET /health payload matching the C++ plugin's full
	// diagnostic response (including object qm_pin, lobby_probe, room_trace).
	bigPad := strings.Repeat(`{"t_ms":123456,"scene":3,"state":2,"msg":"probe_entry"},`, 1100)
	bigPad = strings.TrimSuffix(bigPad, ",")

	var payload string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/health" {
			if r.URL.RawQuery != "lite=1" {
				t.Errorf("expected GET /health?lite=1, got query %q", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(payload))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	c.memSnapshotFn = nil // isolate unit test from any live running GBFR process
	ctx := context.Background()

	payload = fmt.Sprintf(
		`{"ok":true,"ready":true,"cb_id":337,"has_hook":true,"has_quest_hook":true,"has_qm_hooks":true,"build":"2026-12-09.1","qm_pin":{"active":true,"joined_lobby":true,"scene":3},"lobby_probe":[%s]}`,
		bigPad,
	)
	if len(payload) <= 50*1024 {
		t.Fatalf("test fixture must exceed 50 KB, got %d bytes", len(payload))
	}

	st, err := c.CheckHealth(ctx)
	if err != nil {
		t.Fatalf("CheckHealth failed on >50 KB payload with object qm_pin: %v", err)
	}
	if !st.OK || !st.Ready || !st.HasHook || !st.HasQuestHook || !st.HasQMHooks || !st.QMPin || st.Build != "2026-12-09.1" || st.CbID != 0x151 {
		t.Fatalf("unexpected HealthStatus: %+v", st)
	}

	cases := []struct {
		name      string
		raw       string
		wantQMPin bool
		wantErr   bool
	}{
		{
			name:      "object_inactive",
			raw:       `{"ok":true,"ready":true,"cb_id":337,"has_hook":true,"qm_pin":{"active":false,"joined_lobby":true}}`,
			wantQMPin: false,
		},
		{
			name:      "bool_true",
			raw:       `{"ok":true,"ready":true,"cb_id":337,"has_hook":true,"qm_pin":true}`,
			wantQMPin: true,
		},
		{
			name:      "bool_false",
			raw:       `{"ok":true,"ready":true,"cb_id":337,"has_hook":true,"qm_pin":false}`,
			wantQMPin: false,
		},
		{
			name:      "omitted",
			raw:       `{"ok":true,"ready":true,"cb_id":337,"has_hook":true}`,
			wantQMPin: false,
		},
		{
			name:      "null",
			raw:       `{"ok":true,"ready":true,"cb_id":337,"has_hook":true,"qm_pin":null}`,
			wantQMPin: false,
		},
		{
			name:    "invalid_type",
			raw:     `{"ok":true,"ready":true,"cb_id":337,"has_hook":true,"qm_pin":"not-a-bool"}`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload = tc.raw
			got, err := c.CheckHealth(ctx)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %s, got %+v", tc.name, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("CheckHealth(%s) failed: %v", tc.name, err)
			}
			if got.QMPin != tc.wantQMPin {
				t.Fatalf("QMPin = %v, want %v", got.QMPin, tc.wantQMPin)
			}
		})
	}
}

func TestBridgeClientAutoBootstrapRecovery(t *testing.T) {
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := deadSrv.URL
	deadSrv.Close()

	liveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/health":
			_ = json.NewEncoder(w).Encode(HealthStatus{OK: true, Ready: true, HasHook: true, CbID: 0x151})
		case r.Method == http.MethodGet && r.URL.Path == "/party":
			_ = json.NewEncoder(w).Encode(PartyStatus{OK: true, PartyHooked: true, ConnectionState: "not_in_room"})
		case r.Method == http.MethodPost && r.URL.Path == "/join":
			_ = json.NewEncoder(w).Encode(joinResponse{OK: true, SessionID: "BOOT123456789012"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer liveSrv.Close()

	ctx := context.Background()

	// 1. CheckHealth recovers via bootstrapFn.
	bootCalls := 0
	c := NewClient(deadURL)
	c.memSnapshotFn = nil
	c.autoBootstrap = true
	c.bootstrapFn = func() bool {
		bootCalls++
		c.baseURL = liveSrv.URL
		return true
	}
	st, err := c.CheckHealth(ctx)
	if err != nil || !st.OK || !st.Ready || !st.HasHook || bootCalls != 1 {
		t.Fatalf("CheckHealth auto-bootstrap failed: st=%+v err=%v bootCalls=%d", st, err, bootCalls)
	}

	// 2. GetPartyStatus recovers via bootstrapFn.
	c.baseURL = deadURL
	ps, err := c.GetPartyStatus(ctx)
	if err != nil || !ps.OK || !ps.PartyHooked || bootCalls != 2 {
		t.Fatalf("GetPartyStatus auto-bootstrap failed: ps=%+v err=%v bootCalls=%d", ps, err, bootCalls)
	}

	// 3. JoinLobby recovers via bootstrapFn.
	c.baseURL = deadURL
	if err := c.JoinSession(ctx, "BOOT123456789012"); err != nil || bootCalls != 3 {
		t.Fatalf("JoinSession auto-bootstrap failed: err=%v bootCalls=%d", err, bootCalls)
	}
}
