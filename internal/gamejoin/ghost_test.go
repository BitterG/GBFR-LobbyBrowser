package gamejoin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGhostClientRoundTrip(t *testing.T) {
	var gotCfg GhostConfig
	var gotCustom struct {
		Builds []string `json:"builds"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/ghost":
			_ = json.NewEncoder(w).Encode(GhostStatus{OK: true, Hooked: true, ServerExclHooked: true})
		case "/ghost/config":
			_ = json.NewDecoder(r.Body).Decode(&gotCfg)
			_ = json.NewEncoder(w).Encode(GhostStatus{
				OK:              true,
				Hooked:          true,
				Enabled:         gotCfg.Enabled,
				ExcludeCharas:   gotCfg.ExcludeCharas,
				ExcludeTraits:   gotCfg.ExcludeTraits,
				MinMasteryLevel:   gotCfg.MinMasteryLevel,
				MinPower:          gotCfg.MinPower,
				QuestRankOverride: gotCfg.QuestRankOverride,
			})
		case "/ghost/custom":
			_ = json.NewDecoder(r.Body).Decode(&gotCustom)
			_ = json.NewEncoder(w).Encode(GhostStatus{OK: true, CustomCount: len(gotCustom.Builds)})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	ctx := context.Background()

	st, err := c.GetGhostStatus(ctx)
	if err != nil || !st.Hooked || !st.ServerExclHooked {
		t.Fatalf("GetGhostStatus failed: st=%+v err=%v", st, err)
	}

	st, err = c.UpdateGhostConfig(ctx, GhostConfig{
		Enabled:         true,
		ExcludeCharas:   []string{"0x2A26B1B2"},
		ExcludeTraits:   []string{"0xA8A3163B"},
		MinMasteryLevel:   50,
		MinPower:          45000,
		QuestRankOverride: 9,
	})
	if err != nil || !st.Enabled || len(gotCfg.ExcludeCharas) != 1 || len(gotCfg.ExcludeTraits) != 1 ||
		gotCfg.MinMasteryLevel != 50 || gotCfg.MinPower != 45000 || gotCfg.QuestRankOverride != 9 {
		t.Fatalf("UpdateGhostConfig failed: st=%+v cfg=%+v err=%v", st, gotCfg, err)
	}

	if _, err := c.SetCustomGhostBuilds(ctx, [][]byte{make([]byte, 16)}); err == nil {
		t.Fatal("expected error for wrong custom build size")
	}
	st, err = c.SetCustomGhostBuilds(ctx, [][]byte{make([]byte, GhostEntrySize)})
	if err != nil || st.CustomCount != 1 || len(gotCustom.Builds) != 1 {
		t.Fatalf("SetCustomGhostBuilds failed: st=%+v err=%v", st, err)
	}
}
