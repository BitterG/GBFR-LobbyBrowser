package gamejoin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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
				EntityID:        "5678EF01",
				Name:            "PlayerName",
				UniqueID:        2,
				RTTMs:           68,
				ConnectionState: "connected",
				IsRelay:         true,
				ConnectionType:  "relay",
			},
			{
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
			_ = json.NewEncoder(w).Encode(HealthStatus{
				OK:      true,
				Ready:   ready,
				CbID:    0x151,
				HasHook: true,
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
	ctx := context.Background()

	st, err := c.CheckHealth(ctx)
	if err != nil {
		t.Fatalf("CheckHealth failed: %v", err)
	}
	if !st.OK || !st.Ready || !st.HasHook || st.CbID != 0x151 {
		t.Fatalf("unexpected health status: %+v", st)
	}

	ps, err := c.GetPartyStatus(ctx)
	if err != nil {
		t.Fatalf("GetPartyStatus failed: %v", err)
	}
	if !ps.OK || !ps.PartyHooked || !ps.InNetwork || ps.ConnectionState != "connected" ||
		ps.Region != "japaneast" || ps.RelayRTTMs != 42 || ps.LocalEntityID != "1234ABCD" ||
		len(ps.Peers) != 2 {
		t.Fatalf("unexpected party status: %+v", ps)
	}
	if ps.Peers[0].UniqueID != 2 || !ps.Peers[0].IsRelay || ps.Peers[0].ConnectionType != "relay" || ps.Peers[0].RTTMs != 68 {
		t.Fatalf("unexpected peer[0]: %+v", ps.Peers[0])
	}
	if ps.Peers[1].IsRelay || ps.Peers[1].ConnectionType != "direct" || ps.Peers[1].RTTMs != 19 {
		t.Fatalf("unexpected peer[1]: %+v", ps.Peers[1])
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
	}); err != nil {
		t.Fatalf("JoinLobby failed: %v", err)
	}
	if lastReq.SessionID != "QUEST12345678901" || lastReq.ConnectionString != "conn://abc" ||
		lastReq.LobbyID != "lobby-uuid" || !lastReq.IsQuestMatch {
		t.Fatalf("unexpected lastReq after JoinLobby: %+v", lastReq)
	}

	if err := c.JoinLobby(ctx, JoinRequest{}); err == nil {
		t.Fatalf("expected error on empty JoinRequest")
	}

	ready = false
	if err := c.JoinSession(ctx, "6F6LT8E1LU4M5X47"); err == nil {
		t.Fatalf("expected 503 error when game callback not ready")
	}

	srv.Close()
	if err := c.JoinSession(ctx, "6F6LT8E1LU4M5X47"); !errors.Is(err, ErrBridgeUnavailable) {
		t.Fatalf("expected ErrBridgeUnavailable on closed server, got %v", err)
	}
	if _, err := c.GetPartyStatus(ctx); !errors.Is(err, ErrBridgeUnavailable) {
		t.Fatalf("expected ErrBridgeUnavailable from GetPartyStatus on closed server, got %v", err)
	}
}
