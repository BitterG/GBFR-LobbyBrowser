package uiapp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/config"
	"gbfr-lobby-browser/internal/gamedata"
	"gbfr-lobby-browser/internal/gamejoin"
	"gbfr-lobby-browser/internal/playfab"
)

// LobbyFetcher retrieves live GBFR lobbies and exposes the active PlayFab Title ID.
type LobbyFetcher interface {
	FetchLobbies(ctx context.Context, opts playfab.QueryOptions) (*playfab.SearchResult, error)
	CooldownRemaining() time.Duration
	TitleID() string
}

// JoinTarget describes a lobby to join via the in-process companion plugin.
type JoinTarget struct {
	SessionID        string
	ConnectionString string
	LobbyID          string
	IsQuestMatch     bool
	QuestID          int
}

// JoinBridge dispatches an in-game join request to the running GBFR companion plugin.
type JoinBridge interface {
	CheckHealth(ctx context.Context) (*gamejoin.HealthStatus, error)
	JoinSession(ctx context.Context, sessionID string) error
}

// LobbyJoiner is optionally implemented by bridges supporting full lobby metadata.
type LobbyJoiner interface {
	JoinLobby(ctx context.Context, target JoinTarget) error
}

// PartyPeer describes an endpoint in the active PlayFab Party network.
type PartyPeer struct {
	Local           bool
	Leader          bool
	Slot            int
	EntityID        string
	Name            string
	InGameName      string
	PlatformName    string
	Platform        string
	UniqueID        uint16
	RTTMs           int
	ConnectionState string
	IsRelay         bool
	ConnectionType  string
}

// PartySnapshot describes the local game's PlayFab Party network status.
type PartySnapshot struct {
	OK              bool
	PartyHooked     bool
	InNetwork       bool
	ConnectionState string
	Region          string
	RelayRTTMs      int
	LocalEntityID   string
	Peers           []PartyPeer
}

// PartyMonitor queries live PlayFab Party telemetry from the companion plugin.
type PartyMonitor interface {
	GetPartyStatus(ctx context.Context) (*PartySnapshot, error)
}

type overlayWindowHandle interface {
	Show()
	Hide()
	Close()
	Invalidate()
	SetOpacity(float64)
	Size() (int, int)
	SetSize(int, int)
}

// AppOptions configures AppState dependencies and platform hooks.
type AppOptions struct {
	Fetcher      LobbyFetcher
	Bridge       JoinBridge
	Party        PartyMonitor
	FocusGame    func() bool
	SteamID      uint64
	CopyFn       func(string)
	OpenURL      func(string) error
	Settings     config.Settings
	SaveSettings func(config.Settings) error
	RunOnMain    func(func())
	Now          func() time.Time
	Version      string
	CheckUpdate  UpdateChecker
}

// DefaultPageSize is the number of lobby rows shown per UI page.
const DefaultPageSize = 20

const filterSyncDebounce = 450 * time.Millisecond

var difficultyOptions = []string{
	"全部难度",
	"INFINITY",
	"CHAOS++",
	"CHAOS+",
	"CHAOS",
	"PROUD",
	"MANIAC",
	"EXTREME",
	"VERY HARD",
	"HARD",
	"NORMAL",
	"EASY",
}

var regionOptions = []string{
	"全部地区",
	"全区/不限",
	"日本",
	"亚洲",
	"北美",
	"欧洲",
	"其他",
}

var serverSortOptions = []string{
	"最新房间",
	"人数最多",
	"空位最多",
	"战力最高",
	"战力最低",
}

var supportFilterOptions = []string{
	"不限支援",
	"不含支援",
	"仅含支援",
}

type batchBounds struct {
	minPlayers int
	maxPlayers int
	minPower   int
	maxPower   int
}

type rateLimitReporter interface {
	RateLimitCooldownRemaining() time.Duration
}

// AppState holds the UI state and coordinates background PlayFab and bridge queries.
type AppState struct {
	win          *mygo.Window
	fetcher      LobbyFetcher
	bridge       JoinBridge
	party        PartyMonitor
	focusGame    func() bool
	steamID      uint64
	copyFn       func(string)
	openURL      func(string) error
	theme        *ui.Theme
	settings     config.Settings
	saveSettings func(config.Settings) error
	runOnMain    func(func())
	nowFn        func() time.Time

	settingsOpen      bool
	supportFilterOpen bool

	supportTraitSearch string
	ghostLoaded        bool
	ghostStatus        gamejoin.GhostStatus
	ghostErr           string
	ghostMsg           string

	appVersion          string
	checkUpdate         UpdateChecker
	bgUpdateChecking    atomic.Bool
	updateManualPending atomic.Bool
	updateChecking      bool
	updateHasNew        bool
	updateLatestTag     string
	updateReleaseName   string
	updateURL           string
	updateStatus        string
	updateErr           string
	updatePromptOpen    bool

	verifiedPasswords map[string][32]byte // LobbyID -> PasswordToken

	pwModalOpen   bool
	pwModalLobby  playfab.Lobby
	pwModalAction passwordModalAction
	pwInput       string
	pwShowPlain   bool
	pwErrText     string
	pwFailCount   int
	pwLockUntil   time.Time

	overlayWin       overlayWindowHandle
	overlayFactory   func() overlayWindowHandle
	partySnapshot    *PartySnapshot
	partyErr         string
	overlayPollMu        sync.Mutex
	stopOverlayPoll      chan struct{}
	overlayPollingOn     bool
	overlayTextMode      bool
	overlayResizePending atomic.Bool
	overlayGeoMu         sync.Mutex
	overlayPendingGeo    overlayGeometryReq
	overlayInvalidateDue atomic.Bool
	overlayManualHeight  int
	lastOverlayNaturalH  int
	lastOverlaySig       overlayLayoutSig
	overlayDrag          overlayDragState

	loading       bool
	errText       string
	totalMatched  int
	lastUpdated   time.Time
	titleID       string
	cooldownUntil time.Time
	bridgeReady      bool
	bridgeChecked    bool
	bgBridgeChecking atomic.Bool
	pendingToast     string

	allLobbies  []playfab.Lobby
	viewLobbies []playfab.Lobby

	// Pagination & multi-batch server paging
	pageSize        int
	currentPage     int
	serverExhausted bool
	usedBatchKeys   map[string]bool
	lastBatchStats  batchBounds

	// Filters & true server search
	searchQuery     string
	appliedSearch   ServerSearchSpec
	roomMode        int // 0=全部, 1=任务匹配, 2=自由大厅
	platSteam       bool
	platPS5         bool
	platPS4          bool
	platSwitch       bool
	difficultyFilter string
	regionFilter     string
	serverSortLabel  string
	supportFilter    string
	onlyUnlocked    bool
	onlyNoPassword  bool
	hideFull        bool
	autoRefresh     bool

	// Debounced cooldown-aware server filter sync
	syncPending bool
	syncDueAt   time.Time
	syncSeq     uint64
	syncTimer   *time.Timer

	tableState       ui.ListState
	selectedIdx      int
	sortOrder        ui.SortOrder
	lastAppliedSort  ui.SortOrder
	filtersCollapsed bool
	lastTableWinW    float32

	stopAuto chan struct{}
	closed   atomic.Bool
}

// NewAppState initializes the application UI state with sensible defaults.
func NewAppState(opts AppOptions) *AppState {
	titleID := playfab.DefaultTitleID
	if opts.Fetcher != nil && opts.Fetcher.TitleID() != "" {
		titleID = opts.Fetcher.TitleID()
	}
	copyFn := opts.CopyFn
	if copyFn == nil {
		copyFn = func(s string) { mygo.Clipboard.WriteText(s) }
	}
	settings := opts.Settings.Normalized()
	saveFn := opts.SaveSettings
	if saveFn == nil {
		saveFn = config.Save
	}
	runOnMain := opts.RunOnMain
	if runOnMain == nil {
		runOnMain = mygo.RunOnMain
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	appVer := NormalizeVersionDisplay(opts.Version)
	checkUpdate := opts.CheckUpdate
	if checkUpdate == nil {
		checkUpdate = NewGitHubUpdateChecker(DefaultGitHubOwner, DefaultGitHubRepo, appVer)
	}
	a := &AppState{
		fetcher:         opts.Fetcher,
		bridge:          opts.Bridge,
		party:           opts.Party,
		focusGame:       opts.FocusGame,
		steamID:         opts.SteamID,
		copyFn:          copyFn,
		openURL:         opts.OpenURL,
		theme:           GBFRThemeWithFontSize(settings.FontSize),
		settings:        settings,
		saveSettings:    saveFn,
		runOnMain:       runOnMain,
		nowFn:           nowFn,
		appVersion:      appVer,
		checkUpdate:     checkUpdate,
		updateURL:       DefaultReleasesURL,
		titleID:         titleID,
		pageSize:        DefaultPageSize,
		currentPage:     1,
		roomMode:        0, // 默认显示全部房间（含任务匹配）
		platSteam:       true,
		platPS5:         true,
		platPS4:          true,
		platSwitch:       true,
		difficultyFilter: "全部难度",
		regionFilter:     "全部地区",
		serverSortLabel:  "最新房间",
		supportFilter:    "不限支援",
		onlyUnlocked:    true,
		onlyNoPassword:  true,
		hideFull:        true,
		selectedIdx:     -1,
		sortOrder:       ui.SortOrder{},
		stopAuto:        make(chan struct{}),
	}
	a.overlayFactory = a.createDefaultOverlayWindow
	a.tableState.Key = func(row int) any {
		page := a.pageLobbies()
		if row >= 0 && row < len(page) {
			return page[row].LobbyID
		}
		return row
	}
	a.tableState.Label = func(row int) string {
		page := a.pageLobbies()
		if row >= 0 && row < len(page) {
			return page[row].QuestName
		}
		return ""
	}
	a.tableState.Selected = &a.selectedIdx
	a.tableState.Sort = &a.sortOrder
	a.tableState.RowHeight = RowHeightForFontSize(settings.FontSize)
	return a
}

// SetWindow attaches the host mygo Window for thread-safe invalidation.
func (a *AppState) SetWindow(w *mygo.Window) {
	a.win = w
}

// Settings returns a copy of the current normalized settings.
func (a *AppState) Settings() config.Settings {
	return a.settings
}

// Version returns the normalized application version string (e.g. "v1.0.0").
func (a *AppState) Version() string {
	return a.appVersion
}

func (a *AppState) persistSettings() {
	if a.saveSettings != nil {
		_ = a.saveSettings(a.settings)
	}
}

func (a *AppState) invalidate() {
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *AppState) invalidateOverlay() {
	if a.overlayWin != nil {
		a.overlayWin.Invalidate()
	}
}

func (a *AppState) invalidateAll() {
	a.invalidate()
	a.invalidateOverlay()
}

// SetFontSize updates theme font size, scales table RowHeight proportionally, persists settings, and invalidates windows.
func (a *AppState) SetFontSize(sz float64) {
	clamped := config.ClampFontSize(sz)
	a.settings.FontSize = clamped
	if a.theme != nil {
		a.theme.FontSize = float32(clamped)
	}
	a.tableState.RowHeight = RowHeightForFontSize(clamped)
	if a.overlayWin != nil {
		a.onOverlayContentChanged()
	}
	a.persistSettings()
	a.invalidateAll()
}

func (a *AppState) fontSize(delta float64) float32 {
	base := config.DefaultFontSize
	if a.theme != nil && a.theme.FontSize > 0 {
		base = float64(a.theme.FontSize)
	}
	return float32(math.Max(9, base+delta))
}

func (a *AppState) fontScale() float32 {
	base := config.DefaultFontSize
	if a.theme != nil && a.theme.FontSize > 0 {
		base = float64(a.theme.FontSize)
	}
	s := float32(base / config.DefaultFontSize)
	if s < 0.9 {
		return 0.9
	}
	return s
}

// SetLobbies replaces the current lobby snapshot (for tests or initial data) and applies filters.
func (a *AppState) SetLobbies(lobbies []playfab.Lobby, totalMatched int) {
	a.allLobbies = append([]playfab.Lobby(nil), lobbies...)
	a.pruneVerifiedPasswords()
	a.totalMatched = totalMatched
	a.lastUpdated = time.Now()
	a.currentPage = 1
	a.lastBatchStats = computeBatchBounds(lobbies)
	a.usedBatchKeys = map[string]bool{batchKey(a.baseQueryOptions()): true}
	a.serverExhausted = len(lobbies) < 50 || len(lobbies) >= totalMatched || a.appliedSearch.IsExactID()
	a.ApplyFilters()
}

// TotalPages returns the number of locally available UI pages (at least 1).
func (a *AppState) TotalPages() int {
	if a.pageSize <= 0 {
		a.pageSize = DefaultPageSize
	}
	if len(a.viewLobbies) == 0 {
		return 1
	}
	return (len(a.viewLobbies) + a.pageSize - 1) / a.pageSize
}

func (a *AppState) pageLobbies() []playfab.Lobby {
	if len(a.viewLobbies) == 0 {
		return nil
	}
	ps := a.pageSize
	if ps <= 0 {
		ps = DefaultPageSize
	}
	page := a.currentPage
	if page < 1 {
		page = 1
	}
	start := (page - 1) * ps
	if start >= len(a.viewLobbies) {
		return nil
	}
	end := start + ps
	if end > len(a.viewLobbies) {
		end = len(a.viewLobbies)
	}
	return a.viewLobbies[start:end]
}

func (a *AppState) selectedLobby() (playfab.Lobby, bool) {
	page := a.pageLobbies()
	if a.selectedIdx < 0 || a.selectedIdx >= len(page) {
		return playfab.Lobby{}, false
	}
	return page[a.selectedIdx], true
}

// CanLoadMoreFromServer reports whether PlayFab has more matched lobbies beyond the loaded pool.
func (a *AppState) CanLoadMoreFromServer() bool {
	return a.fetcher != nil && !a.serverExhausted && a.totalMatched > len(a.allLobbies)
}

// PrevPage moves back one UI page without making any network requests.
func (a *AppState) PrevPage() {
	if a.currentPage <= 1 {
		return
	}
	a.currentPage--
	a.selectedIdx = -1
	a.tableState.ScrollTo(0, ui.Start)
	a.invalidate()
}

// NextPage advances locally when more loaded pages exist, or fetches 1 server batch on demand.
func (a *AppState) NextPage() {
	if a.currentPage < a.TotalPages() {
		a.currentPage++
		a.selectedIdx = -1
		a.tableState.ScrollTo(0, ui.Start)
		a.invalidate()
		return
	}
	if a.CanLoadMoreFromServer() {
		a.fetchNextServerBatch()
	}
}

func (a *AppState) serverSortMode() playfab.ServerSort {
	switch a.serverSortLabel {
	case "人数最多":
		return playfab.SortPlayersDesc
	case "空位最多":
		return playfab.SortPlayersAsc
	case "战力最高":
		return playfab.SortPowerDesc
	case "战力最低":
		return playfab.SortPowerAsc
	default:
		return playfab.SortNewest
	}
}

func (a *AppState) supportFilterMode() int {
	switch a.supportFilter {
	case "不含支援":
		return playfab.SupportFilterExclude
	case "仅含支援":
		return playfab.SupportFilterOnly
	default:
		return playfab.SupportFilterAny
	}
}

func (a *AppState) baseQueryOptions() playfab.QueryOptions {
	opts := playfab.QueryOptions{
		RoomMode:         a.roomMode,
		OnlyUnlocked:     a.onlyUnlocked,
		OnlyNoPassword:   a.onlyNoPassword,
		HideFull:         a.hideFull,
		SupportFilter:    a.supportFilterMode(),
		RegionFilter:     a.regionFilter,
		DifficultyFilter: a.difficultyFilter,
		SortMode:         a.serverSortMode(),
	}
	a.appliedSearch.ApplyToQuery(&opts)
	return opts
}

func batchKey(opts playfab.QueryOptions) string {
	return playfab.BuildFilter(opts) + "|" + playfab.BuildOrderBy(opts.SortMode)
}

func computeBatchBounds(lobbies []playfab.Lobby) batchBounds {
	var b batchBounds
	for _, lb := range lobbies {
		if lb.CurrentPlayers > 0 {
			if b.minPlayers == 0 || lb.CurrentPlayers < b.minPlayers {
				b.minPlayers = lb.CurrentPlayers
			}
			if lb.CurrentPlayers > b.maxPlayers {
				b.maxPlayers = lb.CurrentPlayers
			}
		}
		if lb.Power > 0 {
			if b.minPower == 0 || lb.Power < b.minPower {
				b.minPower = lb.Power
			}
			if lb.Power > b.maxPower {
				b.maxPower = lb.Power
			}
		}
	}
	return b
}

func (a *AppState) nextBatchCandidates(base playfab.QueryOptions) []playfab.QueryOptions {
	if a.appliedSearch.IsExactID() {
		return nil
	}
	var cands []playfab.QueryOptions
	// 1. Keyset cursor continuation along active ServerSort
	switch base.SortMode {
	case playfab.SortPlayersDesc:
		if a.lastBatchStats.minPlayers > 1 {
			c := base
			c.MaxPlayers = a.lastBatchStats.minPlayers - 1
			cands = append(cands, c)
		}
	case playfab.SortPlayersAsc:
		if a.lastBatchStats.maxPlayers > 0 && a.lastBatchStats.maxPlayers < 4 {
			c := base
			c.MinPlayers = a.lastBatchStats.maxPlayers + 1
			cands = append(cands, c)
		}
	case playfab.SortPowerDesc:
		if a.lastBatchStats.minPower > 1 {
			c := base
			c.MaxPower = a.lastBatchStats.minPower - 1
			cands = append(cands, c)
		}
	case playfab.SortPowerAsc:
		if a.lastBatchStats.maxPower > 0 {
			c := base
			c.MinPower = a.lastBatchStats.maxPower + 1
			cands = append(cands, c)
		}
	}

	// 2. Orthogonal server OrderBy projections
	for _, sm := range []playfab.ServerSort{
		playfab.SortNewest,
		playfab.SortPlayersDesc,
		playfab.SortPlayersAsc,
		playfab.SortPowerDesc,
		playfab.SortPowerAsc,
	} {
		c := base
		c.SortMode = sm
		cands = append(cands, c)
	}

	// 3. Minority room-type split when querying all rooms without quest/difficulty/purpose/style filter
	_, _, _, hasDiffFilter := gamedata.DifficultyRankFromFilter(base.DifficultyFilter)
	if base.RoomMode == 0 && !hasDiffFilter && base.QuestID == 0 && base.QuestIDMin == 0 && base.QuestIDMax == 0 && base.Purpose == 0 && base.PlayStyle == 0 && base.SupportFilter != playfab.SupportFilterOnly {
		questCnt, freeCnt := 0, 0
		for _, lb := range a.allLobbies {
			if lb.IsQuestMatch {
				questCnt++
			} else {
				freeCnt++
			}
		}
		firstMode, secondMode := 1, 2
		if freeCnt < questCnt {
			firstMode, secondMode = 2, 1
		}
		c1 := base
		c1.RoomMode = firstMode
		c2 := base
		c2.RoomMode = secondMode
		cands = append(cands, c1, c2)
	}
	return cands
}

func (a *AppState) pickNextBatchOptions(base playfab.QueryOptions) (playfab.QueryOptions, string, bool) {
	for _, cand := range a.nextBatchCandidates(base) {
		k := batchKey(cand)
		if !a.usedBatchKeys[k] {
			return cand, k, true
		}
	}
	return playfab.QueryOptions{}, "", false
}

// SetBridgeReady updates the cached bridge readiness state (primarily for tests).
func (a *AppState) SetBridgeReady(ready bool) {
	a.bridgeChecked = true
	a.bridgeReady = ready
}

// SetCooldown sets a rate-limit cooldown deadline (primarily for tests).
func (a *AppState) SetCooldown(d time.Duration) {
	if d <= 0 {
		a.cooldownUntil = time.Time{}
		return
	}
	a.cooldownUntil = time.Now().Add(d)
}

func (a *AppState) cooldownSeconds() int {
	rem := time.Until(a.cooldownUntil)
	if a.fetcher != nil {
		if fRem := a.fetcher.CooldownRemaining(); fRem > rem {
			rem = fRem
		}
	}
	if rem <= 0 {
		return 0
	}
	return int((rem + time.Second - 1) / time.Second)
}

func (a *AppState) rateLimitBannerSeconds() int {
	rem := time.Until(a.cooldownUntil)
	if rep, ok := a.fetcher.(rateLimitReporter); ok {
		if fRem := rep.RateLimitCooldownRemaining(); fRem > rem {
			rem = fRem
		}
	}
	if rem <= 0 {
		return 0
	}
	return int((rem + time.Second - 1) / time.Second)
}

// StartAutoRefreshLoop runs a background 1s countdown / 30s auto-refresh loop.
func (a *AppState) StartAutoRefreshLoop() {
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		ticks := 0
		bridgeTicks := 0
		wasCooling := false
		for {
			select {
			case <-a.stopAuto:
				return
			case <-ticker.C:
				if a.closed.Load() {
					return
				}
				ticks++
				bridgeTicks++
				runRefresh := ticks >= 30
				if runRefresh {
					ticks = 0
				}
				bt := bridgeTicks
				a.runOnMain(func() {
					cd := a.cooldownSeconds()
					if cd > 0 || wasCooling {
						wasCooling = cd > 0
						a.invalidate()
					}
					if (!a.bridgeReady && bt%3 == 0) || (a.bridgeReady && bt%10 == 0) {
						a.checkBridgeIfIdle()
					}
					if a.syncPending && !a.loading && cd == 0 && !time.Now().Before(a.syncDueAt) {
						a.syncPending = false
						a.Refresh()
						return
					}
					if runRefresh && a.autoRefresh && !a.loading && cd == 0 && a.currentPage == 1 {
						a.Refresh()
					}
				})
			}
		}
	}()
}

// Shutdown stops background loops and closes the overlay window if open.
func (a *AppState) Shutdown() {
	if a.closed.CompareAndSwap(false, true) {
		if a.syncTimer != nil {
			a.syncTimer.Stop()
			a.syncTimer = nil
		}
		close(a.stopAuto)
		a.stopOverlayPolling()
		if a.overlayWin != nil {
			a.overlayWin.Close()
			a.overlayWin = nil
		}
	}
}

// CheckBridge probes the local companion plugin health asynchronously.
func (a *AppState) CheckBridge() {
	if a.bridge == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := a.bridge.CheckHealth(ctx)
		if a.closed.Load() {
			return
		}
		ready := err == nil && st != nil && st.OK && st.Ready && st.HasHook
		a.runOnMain(func() {
			wasReady := a.bridgeReady
			a.bridgeChecked = true
			a.bridgeReady = ready
			if ready && !wasReady {
				a.syncGhostConfigAsync(false)
			}
			a.invalidate()
		})
	}()
}

// checkBridgeIfIdle performs a non-overlapping periodic bridge check from StartAutoRefreshLoop.
func (a *AppState) checkBridgeIfIdle() {
	if a.bridge == nil || !a.bgBridgeChecking.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer a.bgBridgeChecking.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := a.bridge.CheckHealth(ctx)
		if a.closed.Load() {
			return
		}
		ready := err == nil && st != nil && st.OK && st.Ready && st.HasHook
		a.runOnMain(func() {
			wasReady := a.bridgeReady
			changed := !a.bridgeChecked || a.bridgeReady != ready
			a.bridgeChecked = true
			a.bridgeReady = ready
			if ready && !wasReady {
				a.syncGhostConfigAsync(false)
			}
			if changed {
				a.invalidate()
			}
		})
	}()
}

func (a *AppState) scheduleServerSync(delay time.Duration) {
	if a.fetcher == nil || a.closed.Load() {
		return
	}
	wait := delay
	if wait < 0 {
		wait = 0
	}
	if rem := time.Until(a.cooldownUntil); rem > wait {
		wait = rem
	}
	if fRem := a.fetcher.CooldownRemaining(); fRem > wait {
		wait = fRem
	}
	a.syncSeq++
	seq := a.syncSeq
	a.syncPending = true
	a.syncDueAt = time.Now().Add(wait)
	if a.syncTimer != nil {
		a.syncTimer.Stop()
	}
	a.syncTimer = time.AfterFunc(wait, func() {
		if a.closed.Load() {
			return
		}
		a.runOnMain(func() {
			if a.closed.Load() || !a.syncPending || a.syncSeq != seq {
				return
			}
			if a.loading {
				a.scheduleServerSync(250 * time.Millisecond)
				return
			}
			if cd := a.cooldownSeconds(); cd > 0 {
				a.scheduleServerSync(time.Duration(cd) * time.Second)
				return
			}
			a.syncPending = false
			a.Refresh()
		})
	})
	a.invalidate()
}

func (a *AppState) onServerFilterChanged() {
	a.currentPage = 1
	a.selectedIdx = -1
	a.ApplyFilters()
	if a.fetcher != nil {
		a.scheduleServerSync(filterSyncDebounce)
	}
}

func (a *AppState) onSearchQueryEdited() {
	a.currentPage = 1
	a.selectedIdx = -1
	a.ApplyFilters()
	if strings.TrimSpace(a.searchQuery) == "" && a.appliedSearch.Active {
		a.appliedSearch = ServerSearchSpec{}
		a.ApplyFilters()
		if a.fetcher != nil {
			a.scheduleServerSync(filterSyncDebounce)
		}
	}
}

// TriggerServerSearch resolves searchQuery into a PlayFab server query (1 call) or falls back to local filter.
func (a *AppState) TriggerServerSearch() {
	spec := ResolveSearchSpec(a.searchQuery)
	a.appliedSearch = spec
	a.currentPage = 1
	a.selectedIdx = -1
	a.syncPending = false
	a.ApplyFilters()

	if a.fetcher == nil {
		a.invalidate()
		return
	}
	if spec.Active && !spec.ServerMatch {
		a.pendingToast = "房主昵称不支持服务端直搜，正在刷新最新房间并在本地筛选（可翻页加载更多）"
	}
	if a.loading || a.cooldownSeconds() > 0 {
		if spec.ServerMatch {
			a.pendingToast = fmt.Sprintf("已记录全服搜索「%s」，冷却结束后自动查询", spec.Summary)
		}
		a.scheduleServerSync(0)
		return
	}
	a.Refresh()
}

// SearchByQuest pins a specific quest candidate for exact PlayFab server search (number_key12 eq ID).
func (a *AppState) SearchByQuest(q gamedata.QuestInfo) {
	a.searchQuery = q.Name
	a.appliedSearch = ServerSearchSpec{
		RawQuery:    q.Name,
		Active:      true,
		ServerMatch: true,
		Summary:     fmt.Sprintf("%s (#%s)", q.Name, q.Hex),
		QuestID:     q.ID,
	}
	a.currentPage = 1
	a.selectedIdx = -1
	a.syncPending = false
	a.ApplyFilters()
	if a.fetcher == nil {
		a.invalidate()
		return
	}
	if a.loading || a.cooldownSeconds() > 0 {
		a.pendingToast = fmt.Sprintf("已选择任务「%s」，冷却结束后自动全服查询", q.Name)
		a.scheduleServerSync(0)
		return
	}
	a.Refresh()
}

// ClearServerSearch resets search input and server search filters, then schedules a sync.
func (a *AppState) ClearServerSearch() {
	a.searchQuery = ""
	a.appliedSearch = ServerSearchSpec{}
	a.onServerFilterChanged()
}

// Refresh starts an asynchronous PlayFab lobby fetch and probes bridge health. Must be called on main thread.
func (a *AppState) Refresh() {
	a.CheckBridge()
	if a.loading || a.fetcher == nil {
		return
	}
	if cd := a.cooldownSeconds(); cd > 0 {
		a.pendingToast = fmt.Sprintf("PlayFab 限流冷却中，请等待 %d 秒后再刷新", cd)
		a.invalidate()
		return
	}

	opts := a.baseQueryOptions()
	a.syncPending = false
	a.syncSeq++
	if a.syncTimer != nil {
		a.syncTimer.Stop()
		a.syncTimer = nil
	}
	a.loading = true
	a.errText = ""
	a.usedBatchKeys = map[string]bool{batchKey(opts): true}
	a.serverExhausted = false
	a.invalidate()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		res, err := a.fetcher.FetchLobbies(ctx, opts)
		if a.closed.Load() {
			return
		}
		a.runOnMain(func() {
			a.loading = false
			a.titleID = a.fetcher.TitleID()
			if err != nil {
				var rl *playfab.RateLimitError
				if errors.As(err, &rl) {
					a.cooldownUntil = time.Now().Add(rl.RetryAfter)
					a.errText = ""
					a.pendingToast = fmt.Sprintf("PlayFab 频率限制冷却中，请等待 %d 秒后再刷新", a.cooldownSeconds())
					a.invalidate()
					return
				}
				a.errText = err.Error()
				a.invalidate()
				return
			}
			a.errText = ""
			a.cooldownUntil = time.Time{}
			a.allLobbies = res.Lobbies
			a.pruneVerifiedPasswords()
			a.totalMatched = res.TotalMatched
			a.lastUpdated = res.FetchedAt
			a.lastBatchStats = computeBatchBounds(res.Lobbies)
			rawCount := res.RawCount
			if rawCount == 0 {
				rawCount = len(res.Lobbies)
			}
			a.serverExhausted = rawCount < 50 || len(a.allLobbies) >= res.TotalMatched || a.appliedSearch.IsExactID()
			a.currentPage = 1
			a.selectedIdx = -1
			a.ApplyFilters()
			a.tableState.ScrollTo(0, ui.Start)
			a.invalidate()
		})
	}()
}

func (a *AppState) fetchNextServerBatch() {
	if a.loading || a.fetcher == nil || !a.CanLoadMoreFromServer() {
		return
	}
	if cd := a.cooldownSeconds(); cd > 0 {
		a.pendingToast = fmt.Sprintf("PlayFab 请求间隔保护中，请等待 %d 秒后再加载下一页", cd)
		a.invalidate()
		return
	}

	base := a.baseQueryOptions()
	if a.usedBatchKeys == nil {
		a.usedBatchKeys = map[string]bool{batchKey(base): true}
	}
	cand, key, ok := a.pickNextBatchOptions(base)
	if !ok {
		a.serverExhausted = true
		a.pendingToast = "已加载当前筛选下可获取的全部房间"
		a.invalidate()
		return
	}

	prevPage := a.currentPage
	baseFilter := playfab.BuildFilter(base)
	a.usedBatchKeys[key] = true
	a.loading = true
	a.errText = ""
	a.invalidate()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		res, err := a.fetcher.FetchLobbies(ctx, cand)
		if a.closed.Load() {
			return
		}
		a.runOnMain(func() {
			a.loading = false
			a.titleID = a.fetcher.TitleID()
			if err != nil {
				delete(a.usedBatchKeys, key)
				var rl *playfab.RateLimitError
				if errors.As(err, &rl) {
					a.cooldownUntil = time.Now().Add(rl.RetryAfter)
					a.errText = ""
					a.pendingToast = fmt.Sprintf("PlayFab 频率限制冷却中，请等待 %d 秒后再翻页加载", a.cooldownSeconds())
					a.invalidate()
					return
				}
				a.errText = err.Error()
				a.invalidate()
				return
			}

			a.errText = ""
			a.cooldownUntil = time.Time{}
			a.lastUpdated = res.FetchedAt
			a.lastBatchStats = computeBatchBounds(res.Lobbies)

			seen := make(map[string]struct{}, len(a.allLobbies))
			for _, lb := range a.allLobbies {
				seen[lb.LobbyID] = struct{}{}
			}
			added := 0
			for _, lb := range res.Lobbies {
				if lb.LobbyID == "" {
					continue
				}
				if _, exists := seen[lb.LobbyID]; exists {
					continue
				}
				seen[lb.LobbyID] = struct{}{}
				a.allLobbies = append(a.allLobbies, lb)
				added++
			}
			if playfab.BuildFilter(cand) == baseFilter && res.TotalMatched > 0 {
				a.totalMatched = res.TotalMatched
			}

			_, _, moreSlices := a.pickNextBatchOptions(a.baseQueryOptions())
			if len(a.allLobbies) >= a.totalMatched || !moreSlices {
				a.serverExhausted = true
			}

			a.ApplyFilters()
			if a.TotalPages() > prevPage {
				a.currentPage = prevPage + 1
				a.selectedIdx = -1
				a.tableState.ScrollTo(0, ui.Start)
			} else if added == 0 {
				a.pendingToast = "本批未发现更多新房间，可尝试输入任务名或会话ID进行全服精确搜索"
			}
			a.invalidate()
		})
	}()
}

// ApplyFilters filters allLobbies into viewLobbies, applies sorting, and clamps pagination.
func (a *AppState) ApplyFilters() {
	var selectedID string
	if lb, ok := a.selectedLobby(); ok {
		selectedID = lb.LobbyID
	}

	if a.sortOrder != a.lastAppliedSort {
		a.currentPage = 1
		a.lastAppliedSort = a.sortOrder
	}

	q := strings.ToLower(strings.TrimSpace(a.searchQuery))
	exactIDActive := a.appliedSearch.Active && a.appliedSearch.IsExactID() &&
		strings.EqualFold(strings.TrimSpace(a.searchQuery), strings.TrimSpace(a.appliedSearch.RawQuery))
	serverSearchActive := a.appliedSearch.Active && a.appliedSearch.ServerMatch &&
		strings.EqualFold(strings.TrimSpace(a.searchQuery), strings.TrimSpace(a.appliedSearch.RawQuery))

	out := make([]playfab.Lobby, 0, len(a.allLobbies))
	for _, lb := range a.allLobbies {
		if exactIDActive && a.appliedSearch.MatchesLobby(lb) {
			out = append(out, lb)
			continue
		}
		if a.roomMode == 1 && !lb.IsQuestMatch {
			continue
		}
		if a.roomMode == 2 && lb.IsQuestMatch {
			continue
		}
		if a.onlyUnlocked && (lb.IsLocked || lb.InProgress) {
			continue
		}
		if a.onlyNoPassword && lb.HasPassword {
			continue
		}
		if a.hideFull && lb.MaxPlayers > 0 && lb.CurrentPlayers >= lb.MaxPlayers {
			continue
		}
		switch a.supportFilterMode() {
		case playfab.SupportFilterExclude:
			if lb.IsQuestMatch && lb.AutoFillSupport {
				continue
			}
		case playfab.SupportFilterOnly:
			if !lb.IsQuestMatch || !lb.AutoFillSupport {
				continue
			}
		}
		if !a.platformAllowed(lb.LeaderPlatform) {
			continue
		}
		if !a.regionAllowed(lb.RegionLabel) {
			continue
		}
		questSearchOverridesDiff := serverSearchActive && (a.appliedSearch.QuestID > 0 || a.appliedSearch.QuestIDMin > 0 || a.appliedSearch.QuestIDMax > 0)
		if !questSearchOverridesDiff && !a.difficultyAllowed(lb) {
			continue
		}
		if q != "" {
			if serverSearchActive {
				if !a.appliedSearch.MatchesLobby(lb) {
					continue
				}
			} else if !matchesQuery(lb, q) {
				continue
			}
		}
		out = append(out, lb)
	}

	a.sortLobbies(out)
	a.viewLobbies = out

	totalPages := a.TotalPages()
	if a.currentPage < 1 {
		a.currentPage = 1
	} else if a.currentPage > totalPages {
		a.currentPage = totalPages
	}

	a.selectedIdx = -1
	if selectedID != "" {
		page := a.pageLobbies()
		for i, lb := range page {
			if lb.LobbyID == selectedID {
				a.selectedIdx = i
				break
			}
		}
	}
}

func (a *AppState) platformAllowed(p int) bool {
	switch p {
	case 0, 1:
		return a.platSteam
	case 3:
		return a.platPS5
	case 2:
		return a.platPS4
	case 5:
		return a.platSwitch
	default:
		return a.platSteam || a.platPS5 || a.platPS4 || a.platSwitch
	}
}

func (a *AppState) regionAllowed(label string) bool {
	switch a.regionFilter {
	case "", "全部地区":
		return true
	case "其他":
		return label != "全区/不限" && label != "日本" && label != "亚洲" && label != "北美" && label != "欧洲"
	default:
		return label == a.regionFilter
	}
}

func (a *AppState) difficultyAllowed(lb playfab.Lobby) bool {
	trimmed := strings.TrimSpace(a.difficultyFilter)
	if trimmed == "" || trimmed == "全部难度" {
		return true
	}
	rank, _, _, ok := gamedata.DifficultyRankFromFilter(trimmed)
	if !ok {
		return strings.EqualFold(lb.DifficultyLabel, trimmed)
	}
	if lbRank := gamedata.DifficultyRank(lb.QuestID, lb.QuestRank); lbRank > 0 {
		return lbRank == rank
	}
	return strings.EqualFold(lb.DifficultyLabel, gamedata.DifficultyName(rank))
}

func matchesQuery(lb playfab.Lobby, q string) bool {
	questIDStr := ""
	if lb.QuestID > 0 {
		questIDStr = strconv.Itoa(lb.QuestID)
	}
	questHexPrefixed := ""
	if lb.QuestHex != "" {
		questHexPrefixed = "#" + lb.QuestHex
	}

	rank, lo, hi, _, isDiff := gamedata.ParseDifficultyQuery(q)
	if isDiff {
		if rank > 0 {
			if lbRank := gamedata.DifficultyRank(lb.QuestID, lb.QuestRank); lbRank > 0 {
				if lbRank == rank {
					return true
				}
			} else if strings.EqualFold(lb.DifficultyLabel, gamedata.DifficultyName(rank)) {
				return true
			}
		} else {
			if (lb.QuestID >= lo && lb.QuestID <= hi) || gamedata.DifficultyRank(lb.QuestID, lb.QuestRank) >= 8 {
				return true
			}
		}
	}

	fields := []string{
		lb.QuestName,
		lb.QuestHex,
		questHexPrefixed,
		questIDStr,
		lb.LeaderName,
		lb.LeaderUserName,
		lb.PlatformLabel,
		lb.RegionLabel,
		lb.PurposeLabel,
		lb.PlayStyleLabel,
	}
	if !lb.HasPassword {
		fields = append(fields, lb.SessionID, lb.LobbyID)
	} else if (lb.SessionID != "" && strings.EqualFold(lb.SessionID, q)) ||
		(lb.LobbyID != "" && strings.EqualFold(lb.LobbyID, q)) {
		return true
	}
	if !isDiff {
		fields = append(fields, lb.DifficultyLabel)
	}
	if lb.IsQuestMatch && lb.AutoFillSupport {
		fields = append(fields, "支援角色自动加入")
	}
	for _, f := range fields {
		if f != "" && strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

func (a *AppState) sortLobbies(list []playfab.Lobby) {
	col := a.sortOrder.Column
	if col == "" {
		return
	}
	desc := a.sortOrder.Descending
	sort.SliceStable(list, func(i, j int) bool {
		x, y := list[i], list[j]
		var cmp int
		switch col {
		case "type":
			cmp = boolCmp(x.IsQuestMatch, y.IsQuestMatch)
		case "quest":
			cmp = strings.Compare(x.QuestName, y.QuestName)
		case "power":
			if x.Power != y.Power {
				cmp = intCmp(x.Power, y.Power)
			} else if x.Level != y.Level {
				cmp = intCmp(x.Level, y.Level)
			} else {
				cmp = intCmp(gamedata.DifficultyRank(x.QuestID, x.QuestRank), gamedata.DifficultyRank(y.QuestID, y.QuestRank))
			}
		case "players":
			cmp = intCmp(x.CurrentPlayers, y.CurrentPlayers)
		case "status":
			cmp = intCmp(statusRank(x), statusRank(y))
		case "platform":
			cmp = strings.Compare(x.PlatformLabel, y.PlatformLabel)
		case "leader":
			cmp = strings.Compare(x.LeaderName, y.LeaderName)
		default:
			return false
		}
		if cmp == 0 {
			return false
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
}

func statusRank(lb playfab.Lobby) int {
	if lb.IsLocked || lb.InProgress {
		return 3
	}
	if lb.HasPassword {
		return 2
	}
	if lb.IsQuestMatch && lb.AutoFillSupport {
		return 1
	}
	return 0
}

func intCmp(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func boolCmp(a, b bool) int {
	if a == b {
		return 0
	}
	if a {
		return 1
	}
	return -1
}

// View renders the entire native GBFR Lobby Browser UI on each frame.
func (a *AppState) View(c *ui.Context) {
	c.SetTheme(a.theme)

	if a.pendingToast != "" {
		c.Toast(a.pendingToast)
		a.pendingToast = ""
	}

	if !a.pwModalOpen && !a.settingsOpen && !a.supportFilterOpen && c.Shortcut(0, ui.KeyF5) {
		a.Refresh()
	}
	if !a.pwModalOpen && !a.settingsOpen && !a.supportFilterOpen && c.Shortcut(ui.Cmd, ui.KeyC) {
		if lb, ok := a.selectedLobby(); ok {
			a.copySession(c, lb)
		}
	}

	ui.Column(c).Fill().Background(ColWindowBg).Children(func() {
		a.renderHeader(c)
		ui.Box(c).Height(1).Background(ColGoldDim)
		a.renderFilters(c)
		a.renderSearchAssistBar(c)
		ui.Box(c).Height(1).Background(ColBorder)

		if cd := a.rateLimitBannerSeconds(); cd > 0 {
			a.renderCooldownBanner(c, cd)
		} else if a.errText != "" {
			a.renderErrorBanner(c)
		}

		a.renderTable(c)

		ui.Box(c).Height(1).Background(ColGoldDim)
		a.renderFooter(c)
	})

	a.renderUpdatePrompt(c)
	a.renderSettingsModal(c)
	a.renderSupportFilterModal(c)
	a.renderPasswordModal(c)
}

func isCompactChrome(winW, winH float32) bool {
	return (winH > 0 && winH < 680) || (winW > 0 && winW < 1120)
}

func (a *AppState) hasCustomFilters() bool {
	return a.roomMode != 0 ||
		!a.platSteam || !a.platPS5 || !a.platPS4 || !a.platSwitch ||
		(a.difficultyFilter != "" && a.difficultyFilter != "全部难度") ||
		(a.regionFilter != "" && a.regionFilter != "全部地区") ||
		(a.serverSortLabel != "" && a.serverSortLabel != "最新房间") ||
		(a.supportFilter != "" && a.supportFilter != "不限支援") ||
		!a.onlyUnlocked || !a.onlyNoPassword || !a.hideFull
}

func (a *AppState) renderHeader(c *ui.Context) {
	winW, winH := c.Size()
	compact := isCompactChrome(winW, winH)
	shortPills := winW > 0 && winW < 1120

	padY, padX, gap := float32(12), float32(18), float32(10)
	if compact {
		padY, padX, gap = 6, 12, 8
	}

	ui.Row(c).Background(ColHeaderBg).Padding(padY, padX).Gap(gap).Wrap().AlignItems(ui.Center).Children(func() {
		if !compact {
			if bmp := headerLogoBitmap(); bmp != nil {
				logoSz := float32(36) * a.fontScale()
				ui.Image(c, bmp).Width(logoSz).Height(logoSz).Shrink(0)
			}
		}
		ui.Column(c).Gap(2).MinWidth(0).Children(func() {
			if !compact {
				ui.Text(c, "GRANBLUE FANTASY: Relink").FontSize(a.fontSize(-2)).Bold().TextColor(ColGold)
			}
			titleSize := a.fontSize(5)
			if compact {
				titleSize = a.fontSize(2)
			}
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "联机大厅搜索器").FontSize(titleSize).Bold().TextColor(ColIvory).SingleLine()
				a.renderStatusPill(c, shortPills)
				a.renderBridgePill(c, shortPills)
			})
		})

		ui.Spacer(c)

		searchW := float32(228) * a.fontScale()
		searchMinW := float32(130) * a.fontScale()
		if winW > 0 && winW < 760 {
			searchW = 148 * a.fontScale()
			searchMinW = 104 * a.fontScale()
		} else if compact {
			searchW = 184 * a.fontScale()
		}

		ui.Row(c).Gap(gap).Wrap().AlignItems(ui.Center).MinWidth(0).Children(func() {
			sf := ui.SearchField(c, &a.searchQuery).
				Placeholder("搜任务 / 难度(C++/INF) / #HEX / 会话ID…").
				Label("搜索房间").
				Width(searchW).
				MinWidth(searchMinW).
				Shrink(1)
			if sf.Changed() {
				a.onSearchQueryEdited()
			}
			if sf.Submitted() {
				a.TriggerServerSearch()
			}

			if ui.Button(c, "全服搜").Disabled(a.loading || strings.TrimSpace(a.searchQuery) == "").Clicked() {
				a.TriggerServerSearch()
			}

			filterToggleLabel := "收起筛选"
			if a.filtersCollapsed {
				if a.hasCustomFilters() {
					filterToggleLabel = "展开筛选·已选"
				} else {
					filterToggleLabel = "展开筛选"
				}
			}
			if ui.Button(c, filterToggleLabel).Clicked() {
				a.filtersCollapsed = !a.filtersCollapsed
			}

			ui.Checkbox(c, &a.autoRefresh, "自动刷新 30s")

			if a.loading {
				ui.Spinner(c).Label("正在刷新")
			}

			cd := a.cooldownSeconds()
			btnLabel := "刷新 (F5)"
			if a.loading {
				btnLabel = "查询中…"
			} else if cd > 0 {
				btnLabel = fmt.Sprintf("冷却 %ds", cd)
			}
			if ui.PrimaryButton(c, btnLabel).Disabled(a.loading || cd > 0).Clicked() {
				a.Refresh()
			}

			if ui.Button(c, a.supportFilterButtonLabel()).Clicked() {
				c.CloseToast("")
				a.supportFilterOpen = true
				a.ghostMsg = ""
				a.refreshGhostStatusAsync()
			}

			if ui.Button(c, "设置").Clicked() {
				c.CloseToast("")
				a.settingsOpen = true
			}
		})
	})
}

func (a *AppState) renderStatusPill(c *ui.Context, short bool) {
	var text string
	bg := ColPanelBg
	fg := ColSilver
	if a.loading {
		if short {
			text = "连接中…"
		} else {
			text = fmt.Sprintf("正在连接 PlayFab %s…", a.titleID)
		}
		fg = ColGoldSoft
	} else if a.errText != "" {
		text = "连接失败"
		bg = ColErrBg
		fg = ColErrText
	} else if !a.lastUpdated.IsZero() {
		if short {
			if a.appliedSearch.Active && a.appliedSearch.ServerMatch {
				text = fmt.Sprintf("搜到 %d · 显示 %d", a.totalMatched, len(a.viewLobbies))
			} else {
				text = fmt.Sprintf("全服 %d · 显示 %d", a.totalMatched, len(a.viewLobbies))
			}
		} else {
			switch {
			case a.appliedSearch.Active && a.appliedSearch.ServerMatch:
				text = fmt.Sprintf("PlayFab %s · 全服搜匹配 %d 房 · 显示 %d 房 · %s",
					a.titleID, a.totalMatched, len(a.viewLobbies), a.lastUpdated.Format("15:04:05"))
			case a.totalMatched > len(a.allLobbies):
				text = fmt.Sprintf("PlayFab %s · 全服 %d 房 · 已载入 %d / 显示 %d · %s",
					a.titleID, a.totalMatched, len(a.allLobbies), len(a.viewLobbies), a.lastUpdated.Format("15:04:05"))
			default:
				text = fmt.Sprintf("PlayFab %s · 全服 %d 房 · 显示 %d 房 · %s",
					a.titleID, a.totalMatched, len(a.viewLobbies), a.lastUpdated.Format("15:04:05"))
			}
		}
		bg = ColOpenBg
		fg = ColOpenText
	} else {
		if short {
			text = "就绪"
		} else {
			text = fmt.Sprintf("PlayFab %s · 准备就绪", a.titleID)
		}
	}
	pillScaled(c, text, bg, fg, a.fontSize(-2))
}

func (a *AppState) renderBridgePill(c *ui.Context, short bool) {
	if a.bridgeReady {
		label := "进程内直连已就绪"
		if short {
			label = "直连就绪"
		}
		pillScaled(c, label, ColOpenBg, ColOpenText, a.fontSize(-2))
		return
	}
	label := "等待游戏启动（自动接入）"
	if short {
		label = "等待游戏"
	}
	pillScaled(c, label, ColPanelBg, ColSilver, a.fontSize(-2))
}

func (a *AppState) renderFilters(c *ui.Context) {
	if a.filtersCollapsed {
		return
	}
	winW, winH := c.Size()
	compact := isCompactChrome(winW, winH)
	padY, padX, gap := float32(8), float32(18), float32(14)
	selectW, sortW, supportW := float32(116), float32(104), float32(96)
	if compact {
		padY, padX, gap = 5, 12, 8
		selectW, sortW, supportW = 100, 94, 86
	}
	ui.Row(c).Background(ColPanelBg).Padding(padY, padX).Gap(gap).Wrap().AlignItems(ui.Center).Children(func() {
		if ui.Segmented(c, &a.roomMode, "全部房间", "任务匹配", "自由大厅").Label("房间类型").Changed() {
			a.onServerFilterChanged()
		}

		ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "平台:").FontSize(a.fontSize(-1)).TextColor(ColSilver)
			if ui.Checkbox(c, &a.platSteam, "Steam").Changed() {
				a.currentPage = 1
				a.ApplyFilters()
			}
			if ui.Checkbox(c, &a.platPS5, "PS5").Changed() {
				a.currentPage = 1
				a.ApplyFilters()
			}
			if ui.Checkbox(c, &a.platPS4, "PS4").Changed() {
				a.currentPage = 1
				a.ApplyFilters()
			}
			if ui.Checkbox(c, &a.platSwitch, "Switch 2").Changed() {
				a.currentPage = 1
				a.ApplyFilters()
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "难度:").FontSize(a.fontSize(-1)).TextColor(ColSilver)
			if ui.Select(c, &a.difficultyFilter, difficultyOptions).Label("难度筛选").Width(selectW * a.fontScale()).Changed() {
				a.onServerFilterChanged()
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "地区:").FontSize(a.fontSize(-1)).TextColor(ColSilver)
			if ui.Select(c, &a.regionFilter, regionOptions).Label("地区筛选").Width(selectW * a.fontScale()).Changed() {
				a.onServerFilterChanged()
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "排序:").FontSize(a.fontSize(-1)).TextColor(ColSilver)
			if ui.Select(c, &a.serverSortLabel, serverSortOptions).Label("服务端排序").Width(sortW * a.fontScale()).Changed() {
				a.sortOrder = ui.SortOrder{}
				a.lastAppliedSort = ui.SortOrder{}
				a.onServerFilterChanged()
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "支援:").FontSize(a.fontSize(-1)).TextColor(ColSilver)
			if ui.Select(c, &a.supportFilter, supportFilterOptions).Label("支援筛选").Width(supportW * a.fontScale()).Changed() {
				a.onServerFilterChanged()
			}
		})

		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			if ui.Checkbox(c, &a.onlyUnlocked, "仅可加入(未锁)").Changed() {
				a.onServerFilterChanged()
			}
			if ui.Checkbox(c, &a.onlyNoPassword, "仅无密码").Changed() {
				a.onServerFilterChanged()
			}
			if ui.Checkbox(c, &a.hideFull, "隐藏满员").Changed() {
				a.onServerFilterChanged()
			}
		})
	})
}

func (a *AppState) renderSearchAssistBar(c *ui.Context) {
	var suggestions []gamedata.QuestInfo
	if strings.TrimSpace(a.searchQuery) != "" {
		for _, cand := range gamedata.MatchQuests(a.searchQuery, 4) {
			if a.appliedSearch.Active && a.appliedSearch.QuestID == cand.ID {
				continue
			}
			suggestions = append(suggestions, cand)
		}
	}
	if !a.appliedSearch.Active && len(suggestions) == 0 && !a.syncPending {
		return
	}
	ui.Box(c).Height(1).Background(ColBorder)
	ui.Row(c).Background(ColHeaderBg).Padding(6, 18).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		if a.appliedSearch.Active {
			label := "全服搜索: " + a.appliedSearch.Summary
			bg, fg := ColOpenBg, ColOpenText
			if !a.appliedSearch.ServerMatch {
				label = a.appliedSearch.Summary
				bg, fg = ColPanelBg, ColSilver
			}
			pillScaled(c, label, bg, fg, a.fontSize(-2))
			if ui.Button(c, "清除搜索").Clicked() {
				a.ClearServerSearch()
			}
		}
		if len(suggestions) > 0 {
			ui.Text(c, "任务直搜:").FontSize(a.fontSize(-2)).TextColor(ColSilver)
			for _, cand := range suggestions {
				cand := cand
				btnLabel := fmt.Sprintf("%s #%s", cand.Name, cand.Hex)
				if ui.Button(c.Key("qchip-"+cand.Hex), btnLabel).Disabled(a.loading).Clicked() {
					a.SearchByQuest(cand)
				}
			}
		}
		if a.syncPending {
			ui.Spacer(c)
			cd := a.cooldownSeconds()
			if cd > 0 {
				ui.Textf(c, "筛选已变更，%ds 后自动同步服务器…", cd).FontSize(a.fontSize(-2)).TextColor(ColGoldSoft)
			} else {
				ui.Text(c, "筛选已变更，正在同步服务器…").FontSize(a.fontSize(-2)).TextColor(ColGoldSoft)
			}
		}
	})
}

func (a *AppState) renderCooldownBanner(c *ui.Context, sec int) {
	ui.Row(c).Background(ColPassBg).Border(1, ColGoldDim).Padding(8, 16).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Textf(c, "PlayFab 频率限制冷却中，请等待 %d 秒后再刷新（已保留当前列表，可继续直接加入；单次刷新已优化为 1 次请求）", sec).
			FontSize(a.fontSize(-1)).TextColor(ColPassText).Grow(1)
	})
}

func (a *AppState) renderErrorBanner(c *ui.Context) {
	ui.Row(c).Background(ColErrBg).Border(1, ColErrBorder).Padding(8, 16).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "查询失败: "+a.errText).FontSize(a.fontSize(-1)).TextColor(ColErrText).Grow(1)
		if ui.Button(c, "重试").Clicked() {
			a.Refresh()
		}
	})
}

// computeTableColumns returns responsive columns and layout tier (1=wide 9-col,
// 2=laptop 7-col, 3=compact split-screen 5-col) scaled to window width and font scale.
func computeTableColumns(availW, scale float32) ([]ui.TableColumn, int) {
	if scale <= 0 {
		scale = 1
	}
	if availW <= 0 {
		availW = 1260 * scale
	}
	effectiveW := availW / scale
	clampT := func(v, lo, hi float32) float32 {
		if v <= lo {
			return 0
		}
		if v >= hi {
			return 1
		}
		return (v - lo) / (hi - lo)
	}
	lerp := func(minW, maxW, t float32) float32 {
		return (minW + (maxW-minW)*t) * scale
	}
	capAdd := func(val, limit float32) float32 {
		if val > limit {
			return limit
		}
		return val
	}

	// Tier 1: Wide / Desktop (>= 1020 effective DIPs) — all 9 columns with proportional extra width sharing.
	if effectiveW >= 1020 {
		extra := availW - 1020*scale
		if extra < 0 {
			extra = 0
		}
		return []ui.TableColumn{
			{Title: "类型", ID: "type", Width: 78*scale + capAdd(extra*0.03, 12*scale), Sortable: true},
			{Title: "任务 / 房态", ID: "quest", MinWidth: 176 * scale, Sortable: true},
			{Title: "难度 / 战力", ID: "power", Width: 146*scale + capAdd(extra*0.12, 44*scale), Sortable: true},
			{Title: "人数", ID: "players", Width: 58*scale + capAdd(extra*0.02, 10*scale), Align: ui.Center, Sortable: true},
			{Title: "状态", ID: "status", Width: 90*scale + capAdd(extra*0.03, 12*scale), Sortable: true},
			{Title: "平台", ID: "platform", Width: 80*scale + capAdd(extra*0.03, 12*scale), Sortable: true},
			{Title: "房主", ID: "leader", Width: 126*scale + capAdd(extra*0.20, 90*scale), Sortable: true},
			{Title: "会话 ID", ID: "session", Width: 126*scale + capAdd(extra*0.18, 80*scale)},
			{Title: "操作", ID: "action", Width: 140*scale + capAdd(extra*0.05, 16*scale), Fixed: true, Align: ui.Center},
		}, 1
	}

	// Tier 2: Laptop / Medium (720..1019 effective DIPs) — 7 spacious columns (merges platform into leader; session copied via action/footer).
	if effectiveW >= 720 {
		t := clampT(effectiveW, 720, 1020)
		return []ui.TableColumn{
			{Title: "类型", ID: "type", Width: lerp(66, 78, t), Sortable: true},
			{Title: "任务 / 房态", ID: "quest", MinWidth: lerp(130, 200, t), Sortable: true},
			{Title: "难度 / 战力", ID: "power", Width: lerp(112, 144, t), Sortable: true},
			{Title: "人数", ID: "players", Width: lerp(48, 58, t), Align: ui.Center, Sortable: true},
			{Title: "状态", ID: "status", Width: lerp(74, 90, t), Sortable: true},
			{Title: "房主 / 平台", ID: "leader", Width: lerp(136, 192, t), Sortable: true},
			{Title: "操作", ID: "action", Width: lerp(132, 144, t), Fixed: true, Align: ui.Center},
		}, 2
	}

	// Tier 3: Compact split-screen / narrow (< 720 effective DIPs) — 5 high-density columns.
	t := clampT(effectiveW, 540, 720)
	return []ui.TableColumn{
		{Title: "任务 / 房态", ID: "quest", MinWidth: lerp(118, 150, t), Sortable: true},
		{Title: "难度 / 战力", ID: "power", Width: lerp(96, 118, t), Sortable: true},
		{Title: "人数 / 状态", ID: "players", Width: lerp(88, 108, t), Align: ui.Center, Sortable: true},
		{Title: "房主", ID: "leader", Width: lerp(92, 132, t), Sortable: true},
		{Title: "操作", ID: "action", Width: lerp(114, 130, t), Fixed: true, Align: ui.Center},
	}, 3
}

func (a *AppState) renderTable(c *ui.Context) {
	if len(a.viewLobbies) == 0 {
		ui.Column(c).Grow(1).MinHeight(0).Center().Padding(12, 16).Gap(10).Children(func() {
			if a.loading {
				ui.Spinner(c).Label("正在拉取全服房间")
				ui.Text(c, "正在从 PlayFab 获取实时大厅列表…").FontSize(a.fontSize(1)).TextColor(ColSilver)
			} else if len(a.allLobbies) == 0 {
				ui.Text(c, "暂无房间数据").FontSize(a.fontSize(2)).Bold().TextColor(ColIvory)
				ui.Text(c, "请确认 Steam 客户端已启动并登录，然后点击右上角「刷新 (F5)」").FontSize(a.fontSize(-1)).TextColor(ColSilver)
			} else {
				ui.Text(c, "没有符合当前筛选条件的房间").FontSize(a.fontSize(2)).Bold().TextColor(ColIvory)
				ui.Text(c, "可尝试取消「仅可加入(未锁)」或放宽地区 / 关键词筛选").FontSize(a.fontSize(-1)).TextColor(ColSilver)
			}
		})
		return
	}

	winW, winH := c.Size()
	scale := a.fontScale()
	if winW > 0 && math.Abs(float64(winW-a.lastTableWinW)) > 2 {
		a.lastTableWinW = winW
		a.tableState.Columns.Widths = nil
	}
	baseRowH := RowHeightForFontSize(a.settings.FontSize)
	if winH > 0 && winH < 620 {
		a.tableState.RowHeight = float32(math.Max(28, math.Round(float64(baseRowH)*0.88)))
	} else {
		a.tableState.RowHeight = baseRowH
	}

	cols, tier := computeTableColumns(winW, scale)

	page := a.pageLobbies()
	tbl := ui.Table(c, &a.tableState, cols, len(page), func(row, col int) {
		lb := page[row]
		colID := cols[col].ID
		switch colID {
		case "type":
			if lb.IsQuestMatch {
				pillScaled(c, "任务匹配", ColTypeQuestBg, ColTypeQuestText, a.fontSize(-2))
			} else {
				pillScaled(c, "自由大厅", ColTypeFreeBg, ColTypeFreeText, a.fontSize(-2))
			}
		case "quest":
			ui.Row(c).Gap(5).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
				if tier == 3 {
					if lb.IsQuestMatch {
						pillScaled(c, "任务", ColTypeQuestBg, ColTypeQuestText, a.fontSize(-3))
					} else {
						pillScaled(c, "大厅", ColTypeFreeBg, ColTypeFreeText, a.fontSize(-3))
					}
				}
				ui.Text(c, lb.QuestName).SingleLine().Ellipsis("…").TextColor(ColIvory).Grow(1).MinWidth(0)
				if lb.QuestHex != "" && tier < 3 {
					ui.Text(c, "#"+lb.QuestHex).FontSize(a.fontSize(-2)).TextColor(ColSilver).SingleLine().Shrink(0)
				}
			})
		case "power":
			rBg, rFg := rankColors(lb.DifficultyLabel)
			ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
				pillScaled(c, lb.DifficultyLabel, rBg, rFg, a.fontSize(-2))
				if lb.Power > 0 {
					ui.Textf(c, "%d", lb.Power).FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine().Ellipsis("…").MinWidth(0)
				} else if lb.Level > 0 {
					ui.Textf(c, "Lv.%d", lb.Level).FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine().Ellipsis("…").MinWidth(0)
				}
			})
		case "players":
			pCol := ColIvory
			if lb.MaxPlayers > 0 && lb.CurrentPlayers >= lb.MaxPlayers {
				pCol = ColLockText
			} else if lb.CurrentPlayers < lb.MaxPlayers {
				pCol = ColOpenText
			}
			if tier == 3 {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Textf(c, "%d/%d", lb.CurrentPlayers, lb.MaxPlayers).Bold().FontSize(a.fontSize(-1)).TextColor(pCol).SingleLine()
					switch {
					case lb.IsLocked || lb.InProgress:
						pillScaled(c, "锁", ColLockBg, ColLockText, a.fontSize(-3))
					case lb.HasPassword && a.isLobbyPasswordVerified(lb):
						pillScaled(c, "已验", ColOpenBg, ColOpenText, a.fontSize(-3))
					case lb.HasPassword:
						pillScaled(c, "密码", ColPassBg, ColPassText, a.fontSize(-3))
					case lb.IsQuestMatch && lb.AutoFillSupport:
						pillScaled(c, "支援", ColSupportBg, ColSupportText, a.fontSize(-3))
					default:
						pillScaled(c, "可进", ColOpenBg, ColOpenText, a.fontSize(-3))
					}
				})
			} else {
				ui.Textf(c, "%d/%d", lb.CurrentPlayers, lb.MaxPlayers).Bold().TextColor(pCol).SingleLine()
			}
		case "status":
			switch {
			case lb.IsLocked || lb.InProgress:
				pillScaled(c, "锁定/进行中", ColLockBg, ColLockText, a.fontSize(-2))
			case lb.HasPassword && a.isLobbyPasswordVerified(lb):
				pillScaled(c, "已验密码", ColOpenBg, ColOpenText, a.fontSize(-2))
			case lb.HasPassword:
				pillScaled(c, "需密码", ColPassBg, ColPassText, a.fontSize(-2))
			case lb.IsQuestMatch && lb.AutoFillSupport:
				pillScaled(c, "可进·支援", ColSupportBg, ColSupportText, a.fontSize(-2))
			default:
				pillScaled(c, "可加入", ColOpenBg, ColOpenText, a.fontSize(-2))
			}
		case "platform":
			pBg, pFg := platformColors(lb.LeaderPlatform)
			pillScaled(c, lb.PlatformLabel, pBg, pFg, a.fontSize(-2))
		case "leader":
			if tier >= 2 {
				pBg, pFg := platformColors(lb.LeaderPlatform)
				ui.Row(c).Gap(5).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
					pillScaled(c, lb.PlatformLabel, pBg, pFg, a.fontSize(-3))
					ui.Text(c, lb.LeaderName).SingleLine().Ellipsis("…").TextColor(ColIvory).Grow(1).MinWidth(0)
				})
			} else {
				ui.Text(c, lb.LeaderName).SingleLine().Ellipsis("…").TextColor(ColIvory).MinWidth(0)
			}
		case "session":
			if lb.HasPassword && !a.isLobbyPasswordVerified(lb) {
				ui.Text(c, "需验证密码").SingleLine().Ellipsis("…").FontSize(a.fontSize(-1)).TextColor(ColSilver).MinWidth(0)
			} else {
				ui.Text(c, lb.SessionID).SingleLine().Ellipsis("…").FontSize(a.fontSize(-1)).TextColor(ColGoldSoft).MinWidth(0)
			}
		case "action":
			btnGap := float32(6)
			if tier == 3 {
				btnGap = 4
			}
			ui.Row(c).Gap(btnGap).AlignItems(ui.Center).Children(func() {
				joinBtn := ui.PrimaryButton(c.Key("join-"+lb.LobbyID), "加入")
				copyBtn := ui.Button(c.Key("copy-"+lb.LobbyID), "复制")
				if tier == 3 {
					joinBtn = joinBtn.Padding(3, 8)
					copyBtn = copyBtn.Padding(3, 8)
				}
				if joinBtn.Clicked() {
					a.joinLobby(c, lb)
				}
				if copyBtn.Clicked() {
					a.copySession(c, lb)
				}
			})
		}
	}).Grow(1).MinHeight(0).MinWidth(0).KeepScrollbars(true)

	if tbl.Changed() {
		a.ApplyFilters()
	}
	if tbl.Submitted() {
		if lb, ok := a.selectedLobby(); ok {
			a.joinLobby(c, lb)
		}
	}
}

func (a *AppState) renderFooter(c *ui.Context) {
	winW, winH := c.Size()
	compact := isCompactChrome(winW, winH)
	shortWin := winH > 0 && winH < 580
	padY, padX, gap := float32(10), float32(18), float32(10)
	if compact {
		padY, padX, gap = 6, 12, 8
	}
	ui.Row(c).Background(ColHeaderBg).Padding(padY, padX).Gap(gap).Wrap().AlignItems(ui.Center).Children(func() {
		if lb, ok := a.selectedLobby(); ok {
			sidDisplay := lb.SessionID
			if lb.HasPassword && !a.isLobbyPasswordVerified(lb) {
				sidDisplay = "需验证密码"
			}
			ui.Column(c).Gap(2).Grow(1).MinWidth(140 * a.fontScale()).Clip().Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Text(c, lb.QuestName).Bold().FontSize(a.fontSize(0)).TextColor(ColGoldSoft).SingleLine().Ellipsis("…").MinWidth(0)
					if lb.QuestHex != "" && !shortWin {
						ui.Text(c, "#"+lb.QuestHex).FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine().Shrink(0)
					}
					ui.Textf(c, "· 会话ID: %s", sidDisplay).FontSize(a.fontSize(-1)).TextColor(ColIvory).SingleLine().Ellipsis("…").MinWidth(0)
				})
				if !shortWin {
					supportSuffix := ""
					if lb.IsQuestMatch && lb.AutoFillSupport {
						supportSuffix = " · 支援角色自动加入"
					}
					ui.Textf(c, "房主: %s (%s) · 地区: %s · 人数: %d/%d · 等级/战力: Lv.%d / %d%s",
						lb.LeaderName, lb.PlatformLabel, lb.RegionLabel,
						lb.CurrentPlayers, lb.MaxPlayers, lb.Level, lb.Power, supportSuffix).
						FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine().Ellipsis("…").MinWidth(0)
				}
			})

			if ui.PrimaryButton(c, "直接加入房间").Clicked() {
				a.joinLobby(c, lb)
			}
			if ui.Button(c, "复制会话 ID").Clicked() {
				a.copySession(c, lb)
			}
		} else if compact {
			ui.Text(c, "提示：内置插件会自动接入游戏，启动游戏后点击「加入」或双击房间即可直连进房").
				FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine().Ellipsis("…").Grow(1).MinWidth(120)
		} else {
			ui.Text(c, "提示：内置直连插件会自动部署并接入游戏进程（无需手动放置 DLL），点击「加入」或双击房间即可一键进房").
				FontSize(a.fontSize(-1)).TextColor(ColSilver).Grow(1).MinWidth(180 * a.fontScale())
		}

		totalPages := a.TotalPages()
		canMore := a.CanLoadMoreFromServer()
		pageText := fmt.Sprintf("第 %d / %d 页", a.currentPage, totalPages)
		if canMore {
			pageText = fmt.Sprintf("第 %d / %d+ 页", a.currentPage, totalPages)
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, pageText).FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine()
			if ui.Button(c, "上一页").Disabled(a.currentPage <= 1).Clicked() {
				a.PrevPage()
			}
			nextDisabled := a.currentPage >= totalPages && (!canMore || a.loading || a.cooldownSeconds() > 0)
			if ui.Button(c, "下一页").Disabled(nextDisabled).Clicked() {
				a.NextPage()
			}
		})
	})
}

func (a *AppState) copySession(c *ui.Context, lb playfab.Lobby) {
	if lb.HasPassword && !a.isLobbyPasswordVerified(lb) {
		if c != nil {
			c.CloseToast("")
		}
		a.openPasswordModal(lb, passwordActionCopy)
		return
	}
	if lb.SessionID == "" {
		c.Toast("该房间没有可用的会话 ID")
		return
	}
	if a.copyFn != nil {
		a.copyFn(lb.SessionID)
	}
	c.Toast("已复制会话 ID: " + lb.SessionID + "（在游戏内任务柜台粘贴加入）")
}

func (a *AppState) joinLobby(c *ui.Context, lb playfab.Lobby) {
	if lb.HasPassword && !a.isLobbyPasswordVerified(lb) {
		if c != nil {
			c.CloseToast("")
		}
		a.openPasswordModal(lb, passwordActionJoin)
		return
	}
	if lb.IsQuestMatch {
		if strings.TrimSpace(lb.LobbyID) == "" || strings.TrimSpace(lb.ConnectionString) == "" {
			c.Toast("该任务房间缺少加入凭据 (lobby_id / connection_string)")
			return
		}
		if a.bridge == nil {
			c.Toast("未检测到游戏内插件，无法一键加入任务匹配房间")
			return
		}
	} else {
		if lb.SessionID == "" && lb.ConnectionString == "" && lb.LobbyID == "" {
			c.Toast("该房间没有可用的会话 ID")
			return
		}
		if lb.SessionID != "" && a.copyFn != nil {
			a.copyFn(lb.SessionID)
		}
		if a.bridge == nil {
			c.Toast("已复制会话 ID: " + lb.SessionID)
			return
		}
	}

	target := JoinTarget{
		SessionID:        lb.SessionID,
		ConnectionString: lb.ConnectionString,
		LobbyID:          lb.LobbyID,
		IsQuestMatch:     lb.IsQuestMatch,
		QuestID:          lb.QuestID,
	}
	displayID := target.SessionID
	if displayID == "" {
		displayID = target.LobbyID
	}
	questLabel := strings.TrimSpace(lb.QuestName)
	if questLabel == "" {
		questLabel = displayID
	}
	if target.IsQuestMatch {
		c.Toast("正在请求游戏内加入任务房间 " + questLabel + "…")
	} else {
		c.Toast("正在请求游戏内加入 " + displayID + "…")
	}

	go func() {
		timeout := 4500 * time.Millisecond
		if target.IsQuestMatch {
			timeout = 25 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var err error
		if lj, ok := a.bridge.(LobbyJoiner); ok {
			err = lj.JoinLobby(ctx, target)
		} else if target.IsQuestMatch {
			err = &gamejoin.BridgeError{Code: "hooks_unavailable"}
		} else {
			err = a.bridge.JoinSession(ctx, target.SessionID)
		}
		if a.closed.Load() {
			return
		}
		a.runOnMain(func() {
			a.applyJoinResult(target, displayID, questLabel, err)
		})
	}()
}

func (a *AppState) applyJoinResult(target JoinTarget, displayID, questLabel string, err error) {
	a.bridgeChecked = true
	if err == nil {
		a.bridgeReady = true
		if a.focusGame != nil {
			a.focusGame()
		}
		if target.IsQuestMatch {
			a.pendingToast = "已加入任务匹配房间 (" + questLabel + ")"
		} else {
			a.pendingToast = "已发送进程内加入请求 (" + displayID + ")"
		}
		a.invalidate()
		return
	}
	if errors.Is(err, gamejoin.ErrBridgeUnavailable) {
		a.bridgeReady = false
		if target.IsQuestMatch {
			a.pendingToast = "未检测到游戏内插件，无法一键加入任务匹配房间"
			a.invalidate()
			return
		}
		if a.focusGame != nil && a.focusGame() {
			a.pendingToast = "未检测到游戏内插件，已复制会话 ID (" + displayID + ") 并切回游戏"
		} else if a.openURL != nil && target.SessionID != "" {
			uri := "steam://run/881020//+connect_lobby%20" + target.SessionID
			_ = a.openURL(uri)
			a.pendingToast = "游戏未运行，已复制会话 ID (" + displayID + ") 并尝试通过 Steam 启动"
		} else {
			a.pendingToast = "未检测到游戏内插件，已复制会话 ID: " + displayID
		}
		a.invalidate()
		return
	}
	a.pendingToast = formatBridgeJoinError(err, target)
	a.invalidate()
}

func formatBridgeJoinError(err error, target JoinTarget) string {
	var be *gamejoin.BridgeError
	if errors.As(err, &be) {
		switch be.Code {
		case "not_in_town":
			return "请先进入城镇后再加入任务房间"
		case "already_in_online_session":
			return "当前已在联机大厅或联机房间中，请先退出后再加入"
		case "matchmaking_busy":
			return "游戏正在匹配或进房中，请稍候再试"
		case "quest_match_active":
			return "当前已有任务匹配正在进行，请先取消后再试"
		case "dialog_or_party_busy":
			return "请先关闭游戏内对话/联机弹窗或等待队伍状态稳定"
		case "hooks_unavailable":
			return "游戏内任务匹配钩子未就绪，请等待加载完成或更新插件"
		case "missing_target":
			return "该任务房间缺少加入凭据 (lobby_id / connection_string)"
		case "invalid_quest_id":
			return "该任务房间缺少有效的任务 ID"
		case "quest_requirements_not_met":
			return "当前不满足该任务的承接条件（如未解锁或战力不足）"
		case "hud_unavailable":
			return "游戏内任务准备 HUD 未就绪，请先回到城镇自由行动状态再试"
		case "hud_not_ready":
			return "游戏内任务准备界面暂未就绪，请等待界面加载完成后再试"
		case "hud_wait_aborted":
			return "等待任务准备界面时被中断，请确认处于城镇且未打开其他菜单"
		case "hud_confirm_blocked":
			return "当前被对话/弹窗或输入锁定阻挡，请关闭游戏内菜单后再试"
		case "accept_quest_failed":
			return "游戏内自动承接任务失败，请确认处于城镇自由行动状态后重试"
		case "fsm_enter_failed":
			return "无法进入任务匹配流程，请确认处于城镇自由行动状态"
		case "quest_join_timeout":
			return "加入任务房间超时，请检查网络或确认房间仍有效"
		case "quest_join_aborted":
			if be.FSMResult != 0 || be.LobbyErr != 0 {
				return fmt.Sprintf("加入任务房间失败，房间可能已满、已锁或已出发 (fsm=%d, err=%d)", be.FSMResult, be.LobbyErr)
			}
			return "加入任务房间失败，房间可能已满、已锁或已出发"
		case "invalid session_id":
			return "会话 ID 格式无效"
		case "game callback not ready", "main thread dispatch timed out or callback unready":
			return "游戏主线程回调未就绪，请等待游戏加载完成后重试"
		}
	}
	if target.IsQuestMatch {
		return "加入任务房间失败: " + err.Error()
	}
	return "进程内加入失败（已复制会话 ID 备用）: " + err.Error()
}

func pill(c *ui.Context, text string, bg, fg ui.Color) {
	pillScaled(c, text, bg, fg, 11)
}

func pillScaled(c *ui.Context, text string, bg, fg ui.Color, fontSize float32) {
	padV := float32(math.Max(2, math.Round(float64(fontSize)*0.18)))
	padH := float32(math.Max(6, math.Round(float64(fontSize)*0.62)))
	radius := float32(math.Max(7, math.Round(float64(fontSize)*0.78)))
	ui.Box(c).Background(bg).Padding(padV, padH).Radius(radius).Children(func() {
		ui.Text(c, text).FontSize(fontSize).Bold().TextColor(fg).SingleLine()
	})
}

func platformColors(p int) (ui.Color, ui.Color) {
	switch p {
	case 0:
		return ColSteamBg, ColSilver
	case 1:
		return ColSteamBg, ColSteamText
	case 3:
		return ColPS5Bg, ColPS5Text
	case 2:
		return ColPS4Bg, ColPS4Text
	case 5:
		return ColSwitchBg, ColSwitchText
	default:
		return ColTypeQuestBg, ColTypeQuestText
	}
}

func rankColors(label string) (ui.Color, ui.Color) {
	switch {
	case label == "INFINITY":
		return ColRankInfinityBg, ColRankInfinityText
	case strings.HasPrefix(label, "CHAOS") || strings.HasPrefix(label, "ER"):
		return ColRankChaosBg, ColRankChaosText
	case label == "PROUD":
		return ColRankProudBg, ColRankProudText
	case label == "MANIAC":
		return ColRankManiacBg, ColRankManiacTxt
	case label == "EXTREME":
		return ColRankExtremeBg, ColRankExtremeText
	case label == "VERY HARD":
		return ColRankVeryHardBg, ColRankVeryHardText
	case label == "HARD":
		return ColRankHardBg, ColRankHardText
	case label == "NORMAL":
		return ColRankNormalBg, ColRankNormalText
	case label == "EASY":
		return ColRankEasyBg, ColRankEasyText
	default:
		return ColRankNormBg, ColRankNormText
	}
}
