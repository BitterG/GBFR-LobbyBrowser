package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/playfab"
	"gbfr-lobby-browser/internal/steam"
	"gbfr-lobby-browser/internal/uiapp"
)

func main() {
	probe := flag.Bool("probe", false, "headless probe: fetch live GBFR lobbies and print summary to stdout")
	flag.Parse()

	steamClient := steam.NewClient()
	defer steamClient.Shutdown()

	if *probe {
		if err := runProbe(steamClient); err != nil {
			fmt.Fprintf(os.Stderr, "probe error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	mygo.App.SetName("GBFR Lobby Browser")
	mygo.Theme.SetSource(mygo.ThemeDark)

	pfClient := playfab.NewClient(playfab.DefaultTitleID, steamClient)
	appState := uiapp.NewAppState(uiapp.AppOptions{
		Fetcher: pfClient,
		OpenURL: steam.OpenURL,
	})

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "GBFR 大厅搜索器 — Granblue Fantasy: Relink",
			Width:           1220,
			Height:          760,
			MinWidth:        940,
			MinHeight:       560,
			BackgroundColor: "#0D1726",
			StateKey:        "gbfr-lobby-browser-main",
			Content:         ui.View(appState.View),
		})
		appState.SetWindow(win)
		win.OnClosed(func() {
			appState.Shutdown()
		})

		// Resolve live Title ID in background (falls back to DefaultTitleID 142F31) then fetch lobbies.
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
		log.Fatal(err)
	}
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
	res, err := pf.FetchLobbies(ctx)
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
		}
		fmt.Printf("[%02d] [%s][%s] %-22s | %-9s | %d/%d | %-5s | %-14s | ID=%s\n",
			i+1, mode, lock, lb.QuestName, lb.DifficultyLabel,
			lb.CurrentPlayers, lb.MaxPlayers, lb.PlatformLabel, lb.LeaderName, lb.SessionID)
	}
	return nil
}
