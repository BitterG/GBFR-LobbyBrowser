package gamejoin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBridgeClientHealthAndJoin(t *testing.T) {
	ready := true
	var lastSession string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/health":
			_ = json.NewEncoder(w).Encode(HealthStatus{
				OK:      true,
				Ready:   ready,
				CbID:    0x151,
				HasHook: true,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/join":
			var req joinRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if !ready {
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(joinResponse{OK: false, Error: "game callback not ready"})
				return
			}
			lastSession = req.SessionID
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

	if err := c.JoinSession(ctx, "6F6LT8E1LU4M5X47"); err != nil {
		t.Fatalf("JoinSession failed: %v", err)
	}
	if lastSession != "6F6LT8E1LU4M5X47" {
		t.Fatalf("lastSession = %q, want 6F6LT8E1LU4M5X47", lastSession)
	}

	ready = false
	if err := c.JoinSession(ctx, "6F6LT8E1LU4M5X47"); err == nil {
		t.Fatalf("expected 503 error when game callback not ready")
	}

	srv.Close()
	if err := c.JoinSession(ctx, "6F6LT8E1LU4M5X47"); !errors.Is(err, ErrBridgeUnavailable) {
		t.Fatalf("expected ErrBridgeUnavailable on closed server, got %v", err)
	}
}
