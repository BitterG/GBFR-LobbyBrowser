package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/config"
	"gbfr-lobby-browser/internal/gamejoin"
	"gbfr-lobby-browser/internal/playfab"
	"gbfr-lobby-browser/internal/steam"
	"gbfr-lobby-browser/internal/uiapp"
)

// AppVersion is the current software release version (overridable via -ldflags "-X main.AppVersion=...").
var AppVersion = uiapp.DefaultAppVersion

func main() {
	origUsage := flag.Usage
	flag.Usage = func() {
		attachParentConsole()
		origUsage()
	}

	probe := flag.Bool("probe", false, "headless probe: fetch live GBFR lobbies and print summary to stdout")
	bridgeCheck := flag.Bool("bridge-check", false, "check whether the in-process gbfr_join_bridge.dll endpoint is reachable")
	flag.Parse()

	if *bridgeCheck || *probe {
		attachParentConsole()
	} else {
		silenceInvalidStdStreams()
	}

	if *bridgeCheck {
		if err := runBridgeCheck(); err != nil {
			fmt.Fprintf(os.Stderr, "bridge check failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	steamClient := steam.NewClient()
	defer steamClient.Shutdown()

	if *probe {
		if err := runProbe(steamClient); err != nil {
			fmt.Fprintf(os.Stderr, "probe error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	settings, err := config.Load()
	if err != nil {
		log.Printf("settings load warning (using defaults): %v", err)
	}

	mygo.App.SetName("GBFR Lobby Browser")
	mygo.Theme.SetSource(mygo.ThemeDark)

	pfClient := playfab.NewClient(playfab.DefaultTitleID, steamClient)
	bridgeClient := gamejoin.NewClient("")
	bridgeClient.EnableAutoBootstrap(embeddedXInputDLL, embeddedBridgeBuild)
	go bridgeClient.PredeployBridgeDLL()
	adapter := &bridgeAdapter{client: bridgeClient}
	appState := uiapp.NewAppState(uiapp.AppOptions{
		Fetcher:   pfClient,
		Bridge:    adapter,
		Party:     adapter,
		FocusGame: gamejoin.FocusGameWindow,
		OpenURL:   steam.OpenURL,
		Settings:  settings,
		Version:   AppVersion,
	})

	mygo.App.WhenReady(func() {
		work := mygo.Screen.PrimaryDisplay().WorkArea
		initW, initH := 1160, 680
		if work.Width > 0 && work.Height > 0 {
			initW = int(float64(work.Width) * 0.88)
			if initW < 760 {
				initW = 760
			}
			if initW > 1260 {
				initW = 1260
			}
			if initW > work.Width-24 {
				initW = work.Width - 24
				if initW < 560 {
					initW = 560
				}
			}

			initH = int(float64(work.Height) * 0.86)
			if initH < 460 {
				initH = 460
			}
			if initH > 740 {
				initH = 740
			}
			if initH > work.Height-24 {
				initH = work.Height - 24
				if initH < 360 {
					initH = 360
				}
			}
		}

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "GBFR 大厅搜索器 — Granblue Fantasy: Relink",
			Width:           initW,
			Height:          initH,
			MinWidth:        560,
			MinHeight:       360,
			BackgroundColor: "#0D1726",
			StateKey:        "gbfr-lobby-browser-main-v2",
			Content:         ui.View(appState.View),
		})
		if work.Width > 0 && work.Height > 0 {
			if cw, ch := win.Size(); cw > work.Width || ch > work.Height {
				nw, nh := cw, ch
				if nw > work.Width-16 {
					nw = work.Width - 16
				}
				if nh > work.Height-16 {
					nh = work.Height - 16
				}
				if nw < 560 {
					nw = 560
				}
				if nh < 360 {
					nh = 360
				}
				win.SetSize(nw, nh)
			}
		}
		applyWindowIcon(win)
		appState.SetWindow(win)
		appState.SyncOverlayOnStartup()
		win.OnClosed(func() {
			appState.Shutdown()
		})

		// Check bridge right away, silently check for newer releases, and resolve live Title ID before initial lobby fetch.
		appState.CheckBridge()
		appState.CheckForUpdatesOnStartup()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			liveID := playfab.FetchProductionTitleID(ctx)
			cancel()
			mygo.RunOnMain(func() {
				pfClient.SetTitleID(liveID)
				appState.Refresh()
				appState.StartAutoRefreshLoop()
			})
		}()
	})

	if err := mygo.App.Run(); err != nil {
		log.Printf("app run error: %v", err)
		os.Exit(1)
	}
}

// bridgeAdapter adapts *gamejoin.Client to uiapp.JoinBridge, uiapp.LobbyJoiner, uiapp.PartyMonitor, and uiapp.GhostBridge.
type bridgeAdapter struct {
	client *gamejoin.Client
}

var _ uiapp.GhostBridge = (*bridgeAdapter)(nil)

func (b *bridgeAdapter) GetGhostStatus(ctx context.Context) (gamejoin.GhostStatus, error) {
	return b.client.GetGhostStatus(ctx)
}

func (b *bridgeAdapter) UpdateGhostConfig(ctx context.Context, cfg gamejoin.GhostConfig) (gamejoin.GhostStatus, error) {
	return b.client.UpdateGhostConfig(ctx, cfg)
}

func (b *bridgeAdapter) CheckHealth(ctx context.Context) (*gamejoin.HealthStatus, error) {
	return b.client.CheckHealth(ctx)
}

func (b *bridgeAdapter) JoinSession(ctx context.Context, sessionID string) error {
	return b.client.JoinSession(ctx, sessionID)
}

func (b *bridgeAdapter) JoinLobby(ctx context.Context, target uiapp.JoinTarget) error {
	return b.client.JoinLobby(ctx, gamejoin.JoinRequest{
		SessionID:        target.SessionID,
		ConnectionString: target.ConnectionString,
		LobbyID:          target.LobbyID,
		IsQuestMatch:     target.IsQuestMatch,
		QuestID:          target.QuestID,
	})
}

func (b *bridgeAdapter) GetPartyStatus(ctx context.Context) (*uiapp.PartySnapshot, error) {
	st, err := b.client.GetPartyStatus(ctx)
	if err != nil {
		return nil, err
	}
	peers := make([]uiapp.PartyPeer, 0, len(st.Peers))
	for _, p := range st.Peers {
		peers = append(peers, uiapp.PartyPeer{
			Local:           p.Local,
			Leader:          p.Leader,
			Slot:            p.Slot,
			EntityID:        p.EntityID,
			Name:            p.Name,
			InGameName:      p.InGameName,
			PlatformName:    p.PlatformName,
			Platform:        p.Platform,
			UniqueID:        p.UniqueID,
			RTTMs:           p.RTTMs,
			ConnectionState: p.ConnectionState,
			IsRelay:         p.IsRelay,
			ConnectionType:  p.ConnectionType,
		})
	}
	return &uiapp.PartySnapshot{
		OK:              st.OK,
		PartyHooked:     st.PartyHooked,
		InNetwork:       st.InNetwork,
		ConnectionState: st.ConnectionState,
		Region:          st.Region,
		RelayRTTMs:      st.RelayRTTMs,
		LocalEntityID:   st.LocalEntityID,
		Peers:           peers,
	}, nil
}

func runBridgeCheck() error {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	client := gamejoin.NewClient("")
	client.EnableAutoBootstrap(embeddedXInputDLL, embeddedBridgeBuild)
	st, err := client.CheckHealth(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("Bridge reachable at %s: ok=%v ready=%v has_hook=%v has_quest_hook=%v has_qm_hooks=%v qm_pin=%v build=%s cb_id=0x%X\n",
		client.BaseURL(), st.OK, st.Ready, st.HasHook, st.HasQuestHook, st.HasQMHooks, st.QMPin, st.Build, st.CbID)
	return nil
}

func runProbe(steamClient *steam.Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	if err := steamClient.Init(); err != nil {
		return fmt.Errorf("Steam init failed: %w", err)
	}
	fmt.Printf("Steam initialized: SteamID=%d DLL=%s\n", steamClient.SteamID(), steamClient.DLLPath())

	titleID := playfab.FetchProductionTitleID(ctx)
	fmt.Printf("Production PlayfabTitleId=%s\n", titleID)

	pf := playfab.NewClient(titleID, steamClient)
	res, err := pf.FetchLobbies(ctx, playfab.QueryOptions{
		OnlyUnlocked:   true,
		OnlyNoPassword: true,
		HideFull:       true,
	})
	if err != nil {
		return fmt.Errorf("FetchLobbies failed: %w", err)
	}

	fmt.Printf("TotalMatched=%d Deduplicated=%d\n", res.TotalMatched, len(res.Lobbies))
	limit := len(res.Lobbies)
	if limit > 15 {
		limit = 15
	}
	for i := 0; i < limit; i++ {
		lb := res.Lobbies[i]
		mode := "自由"
		if lb.IsQuestMatch {
			mode = "任务"
		}
		lock := "开放"
		if lb.IsLocked || lb.InProgress {
			lock = "锁定"
		} else if lb.HasPassword {
			lock = "密码"
		} else if lb.IsQuestMatch && lb.AutoFillSupport {
			lock = "支援"
		}
		fmt.Printf("[%02d] [%s][%s] %-22s | %-9s | %d/%d | %-5s | %-14s | ID=%s\n",
			i+1, mode, lock, lb.QuestName, lb.DifficultyLabel,
			lb.CurrentPlayers, lb.MaxPlayers, lb.PlatformLabel, lb.LeaderName, lb.SessionID)
		if lb.IsQuestMatch {
			keys := make([]string, 0, len(lb.SearchData))
			for k := range lb.SearchData {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Printf("      %-14s = %s\n", k, lb.SearchData[k])
			}
		}
	}
	return nil
}
