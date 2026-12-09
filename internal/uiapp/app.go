package uiapp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/config"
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

	settingsOpen bool

	overlayWin       overlayWindowHandle
	overlayFactory   func() overlayWindowHandle
	partySnapshot    *PartySnapshot
	partyErr         string
	overlayPollMu    sync.Mutex
	stopOverlayPoll  chan struct{}
	overlayPollingOn bool

	loading       bool
	errText       string
	totalMatched  int
	lastUpdated   time.Time
	titleID       string
	cooldownUntil time.Time
	bridgeReady   bool
	bridgeChecked bool
	pendingToast  string

	allLobbies  []playfab.Lobby
	viewLobbies []playfab.Lobby

	// Filters
	searchQuery    string
	roomMode       int // 0=全部, 1=任务匹配, 2=自由大厅
	platSteam      bool
	platPS5        bool
	platPS4        bool
	platSwitch     bool
	regionFilter   string
	onlyUnlocked   bool
	onlyNoPassword bool
	hideFull       bool
	autoRefresh    bool

	tableState  ui.ListState
	selectedIdx int
	sortOrder   ui.SortOrder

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
	a := &AppState{
		fetcher:        opts.Fetcher,
		bridge:         opts.Bridge,
		party:          opts.Party,
		focusGame:      opts.FocusGame,
		steamID:        opts.SteamID,
		copyFn:         copyFn,
		openURL:        opts.OpenURL,
		theme:          GBFRThemeWithFontSize(settings.FontSize),
		settings:       settings,
		saveSettings:   saveFn,
		titleID:        titleID,
		roomMode:       0, // 默认显示全部房间（含任务匹配）
		platSteam:      true,
		platPS5:        true,
		platPS4:        true,
		platSwitch:     true,
		regionFilter:   "全部地区",
		onlyUnlocked:   true,
		onlyNoPassword: true,
		hideFull:       true,
		selectedIdx:    -1,
		sortOrder:      ui.SortOrder{Column: "players", Descending: true},
		stopAuto:       make(chan struct{}),
	}
	a.overlayFactory = a.createDefaultOverlayWindow
	a.tableState.Key = func(row int) any {
		if row >= 0 && row < len(a.viewLobbies) {
			return a.viewLobbies[row].LobbyID
		}
		return row
	}
	a.tableState.Label = func(row int) string {
		if row >= 0 && row < len(a.viewLobbies) {
			return a.viewLobbies[row].QuestName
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
		a.ensureOverlayMinHeight()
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
	a.totalMatched = totalMatched
	a.lastUpdated = time.Now()
	a.ApplyFilters()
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

// StartAutoRefreshLoop runs a background 1s countdown / 30s auto-refresh loop.
func (a *AppState) StartAutoRefreshLoop() {
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		ticks := 0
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
				runRefresh := ticks >= 30
				if runRefresh {
					ticks = 0
				}
				mygo.RunOnMain(func() {
					cd := a.cooldownSeconds()
					if cd > 0 || wasCooling {
						wasCooling = cd > 0
						a.invalidate()
					}
					if runRefresh && a.autoRefresh && !a.loading && cd == 0 {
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
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		st, err := a.bridge.CheckHealth(ctx)
		if a.closed.Load() {
			return
		}
		ready := err == nil && st != nil && st.OK && st.Ready && st.HasHook
		mygo.RunOnMain(func() {
			a.bridgeChecked = true
			a.bridgeReady = ready
			a.invalidate()
		})
	}()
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

	opts := playfab.QueryOptions{
		RoomMode:       a.roomMode,
		OnlyUnlocked:   a.onlyUnlocked,
		OnlyNoPassword: a.onlyNoPassword,
		HideFull:       a.hideFull,
	}

	a.loading = true
	a.errText = ""
	a.invalidate()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		res, err := a.fetcher.FetchLobbies(ctx, opts)
		if a.closed.Load() {
			return
		}
		mygo.RunOnMain(func() {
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
			a.totalMatched = res.TotalMatched
			a.lastUpdated = res.FetchedAt
			a.ApplyFilters()
			a.invalidate()
		})
	}()
}

// ApplyFilters filters allLobbies into viewLobbies and applies current sorting.
func (a *AppState) ApplyFilters() {
	var selectedID string
	if a.selectedIdx >= 0 && a.selectedIdx < len(a.viewLobbies) {
		selectedID = a.viewLobbies[a.selectedIdx].LobbyID
	}

	q := strings.ToLower(strings.TrimSpace(a.searchQuery))
	out := make([]playfab.Lobby, 0, len(a.allLobbies))

	for _, lb := range a.allLobbies {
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
		if !a.platformAllowed(lb.LeaderPlatform) {
			continue
		}
		if !a.regionAllowed(lb.RegionLabel) {
			continue
		}
		if q != "" && !matchesQuery(lb, q) {
			continue
		}
		out = append(out, lb)
	}

	a.sortLobbies(out)
	a.viewLobbies = out

	a.selectedIdx = -1
	if selectedID != "" {
		for i, lb := range out {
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

func matchesQuery(lb playfab.Lobby, q string) bool {
	fields := []string{
		lb.QuestName,
		lb.QuestHex,
		lb.DifficultyLabel,
		lb.LeaderName,
		lb.LeaderUserName,
		lb.SessionID,
		lb.PlatformLabel,
		lb.RegionLabel,
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

func (a *AppState) sortLobbies(list []playfab.Lobby) {
	col := a.sortOrder.Column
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
			} else {
				cmp = intCmp(x.Level, y.Level)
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
			cmp = intCmp(x.CurrentPlayers, y.CurrentPlayers)
		}
		if cmp == 0 {
			cmp = strings.Compare(x.SessionID, y.SessionID)
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
}

func statusRank(lb playfab.Lobby) int {
	if lb.IsLocked || lb.InProgress {
		return 2
	}
	if lb.HasPassword {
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

	if c.Shortcut(0, ui.KeyF5) {
		a.Refresh()
	}
	if c.Shortcut(ui.Cmd, ui.KeyC) && a.selectedIdx >= 0 && a.selectedIdx < len(a.viewLobbies) {
		a.copySession(c, a.viewLobbies[a.selectedIdx])
	}

	ui.Column(c).Fill().Background(ColWindowBg).Children(func() {
		a.renderHeader(c)
		ui.Box(c).Height(1).Background(ColGoldDim)
		a.renderFilters(c)
		ui.Box(c).Height(1).Background(ColBorder)

		if cd := a.cooldownSeconds(); cd > 0 {
			a.renderCooldownBanner(c, cd)
		} else if a.errText != "" {
			a.renderErrorBanner(c)
		}

		a.renderTable(c)

		ui.Box(c).Height(1).Background(ColGoldDim)
		a.renderFooter(c)
	})

	a.renderSettingsModal(c)
}

func (a *AppState) renderHeader(c *ui.Context) {
	ui.Row(c).Background(ColHeaderBg).Padding(12, 18).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, "GRANBLUE FANTASY: Relink").FontSize(a.fontSize(-2)).Bold().TextColor(ColGold)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "联机大厅搜索器").FontSize(a.fontSize(5)).Bold().TextColor(ColIvory)
				a.renderStatusPill(c)
				a.renderBridgePill(c)
			})
		})

		ui.Spacer(c)

		if ui.SearchField(c, &a.searchQuery).Placeholder("搜索任务 / 房主 / 会话ID…").Label("搜索房间").Width(200).Changed() {
			a.ApplyFilters()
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

		if ui.Button(c, "设置").Clicked() {
			a.settingsOpen = true
		}
	})
}

func (a *AppState) renderStatusPill(c *ui.Context) {
	var text string
	bg := ColPanelBg
	fg := ColSilver
	if a.loading {
		text = fmt.Sprintf("正在连接 PlayFab %s…", a.titleID)
		fg = ColGoldSoft
	} else if a.errText != "" {
		text = "连接失败"
		bg = ColErrBg
		fg = ColErrText
	} else if !a.lastUpdated.IsZero() {
		text = fmt.Sprintf("PlayFab %s · 全服 %d 房 · 显示 %d 房 · %s",
			a.titleID, a.totalMatched, len(a.viewLobbies), a.lastUpdated.Format("15:04:05"))
		bg = ColOpenBg
		fg = ColOpenText
	} else {
		text = fmt.Sprintf("PlayFab %s · 准备就绪", a.titleID)
	}
	pillScaled(c, text, bg, fg, a.fontSize(-2))
}

func (a *AppState) renderBridgePill(c *ui.Context) {
	if a.bridgeReady {
		pillScaled(c, "进程内直连已就绪", ColOpenBg, ColOpenText, a.fontSize(-2))
		return
	}
	pillScaled(c, "未加载进程内插件", ColPanelBg, ColSilver, a.fontSize(-2))
}

func (a *AppState) renderFilters(c *ui.Context) {
	ui.Row(c).Background(ColPanelBg).Padding(8, 18).Gap(14).Wrap().AlignItems(ui.Center).Children(func() {
		if ui.Segmented(c, &a.roomMode, "全部房间", "任务匹配", "自由大厅").Label("房间类型").Changed() {
			a.ApplyFilters()
		}

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "平台:").FontSize(a.fontSize(-1)).TextColor(ColSilver)
			if ui.Checkbox(c, &a.platSteam, "Steam").Changed() {
				a.ApplyFilters()
			}
			if ui.Checkbox(c, &a.platPS5, "PS5").Changed() {
				a.ApplyFilters()
			}
			if ui.Checkbox(c, &a.platPS4, "PS4").Changed() {
				a.ApplyFilters()
			}
			if ui.Checkbox(c, &a.platSwitch, "Switch 2").Changed() {
				a.ApplyFilters()
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "地区:").FontSize(a.fontSize(-1)).TextColor(ColSilver)
			if ui.Select(c, &a.regionFilter, regionOptions).Label("地区筛选").Width(116 * a.fontScale()).Changed() {
				a.ApplyFilters()
			}
		})

		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			if ui.Checkbox(c, &a.onlyUnlocked, "仅可加入(未锁)").Changed() {
				a.ApplyFilters()
			}
			if ui.Checkbox(c, &a.onlyNoPassword, "仅无密码").Changed() {
				a.ApplyFilters()
			}
			if ui.Checkbox(c, &a.hideFull, "隐藏满员").Changed() {
				a.ApplyFilters()
			}
		})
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

func (a *AppState) renderTable(c *ui.Context) {
	if len(a.viewLobbies) == 0 {
		ui.Column(c).Grow(1).Center().Gap(10).Children(func() {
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

	scale := a.fontScale()
	cols := []ui.TableColumn{
		{Title: "类型", ID: "type", Width: 84 * scale, Sortable: true},
		{Title: "任务 / 房态", ID: "quest", MinWidth: 210 * scale, Sortable: true},
		{Title: "难度 / 战力", ID: "power", Width: 146 * scale, Sortable: true},
		{Title: "人数", ID: "players", Width: 64 * scale, Align: ui.Center, Sortable: true},
		{Title: "状态", ID: "status", Width: 96 * scale, Sortable: true},
		{Title: "平台", ID: "platform", Width: 88 * scale, Sortable: true},
		{Title: "房主", ID: "leader", Width: 148 * scale, Sortable: true},
		{Title: "会话 ID", ID: "session", Width: 160 * scale},
		{Title: "操作", ID: "action", Width: 152 * scale, Fixed: true, Align: ui.Center},
	}

	tbl := ui.Table(c, &a.tableState, cols, len(a.viewLobbies), func(row, col int) {
		lb := a.viewLobbies[row]
		switch col {
		case 0:
			if lb.IsQuestMatch {
				pillScaled(c, "任务匹配", ColTypeQuestBg, ColTypeQuestText, a.fontSize(-2))
			} else {
				pillScaled(c, "自由大厅", ColTypeFreeBg, ColTypeFreeText, a.fontSize(-2))
			}
		case 1:
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, lb.QuestName).SingleLine().TextColor(ColIvory).Grow(1)
				if lb.QuestHex != "" {
					ui.Text(c, "#"+lb.QuestHex).FontSize(a.fontSize(-2)).TextColor(ColSilver).SingleLine()
				}
			})
		case 2:
			rBg, rFg := rankColors(lb.DifficultyLabel)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				pillScaled(c, lb.DifficultyLabel, rBg, rFg, a.fontSize(-2))
				if lb.Power > 0 {
					ui.Textf(c, "%d", lb.Power).FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine()
				} else if lb.Level > 0 {
					ui.Textf(c, "Lv.%d", lb.Level).FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine()
				}
			})
		case 3:
			pCol := ColIvory
			if lb.MaxPlayers > 0 && lb.CurrentPlayers >= lb.MaxPlayers {
				pCol = ColLockText
			} else if lb.CurrentPlayers < lb.MaxPlayers {
				pCol = ColOpenText
			}
			ui.Textf(c, "%d/%d", lb.CurrentPlayers, lb.MaxPlayers).Bold().TextColor(pCol).SingleLine()
		case 4:
			switch {
			case lb.IsLocked || lb.InProgress:
				pillScaled(c, "锁定/进行中", ColLockBg, ColLockText, a.fontSize(-2))
			case lb.HasPassword:
				pillScaled(c, "需密码", ColPassBg, ColPassText, a.fontSize(-2))
			default:
				pillScaled(c, "可加入", ColOpenBg, ColOpenText, a.fontSize(-2))
			}
		case 5:
			pBg, pFg := platformColors(lb.LeaderPlatform)
			pillScaled(c, lb.PlatformLabel, pBg, pFg, a.fontSize(-2))
		case 6:
			ui.Text(c, lb.LeaderName).SingleLine().TextColor(ColIvory)
		case 7:
			ui.Text(c, lb.SessionID).SingleLine().FontSize(a.fontSize(-1)).TextColor(ColGoldSoft)
		case 8:
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if ui.PrimaryButton(c.Key("join-"+lb.LobbyID), "加入").Clicked() {
					a.joinLobby(c, lb)
				}
				if ui.Button(c.Key("copy-"+lb.LobbyID), "复制").Clicked() {
					a.copySession(c, lb)
				}
			})
		}
	}).Grow(1)

	if tbl.Changed() {
		a.ApplyFilters()
	}
	if tbl.Submitted() && a.selectedIdx >= 0 && a.selectedIdx < len(a.viewLobbies) {
		a.joinLobby(c, a.viewLobbies[a.selectedIdx])
	}
}

func (a *AppState) renderFooter(c *ui.Context) {
	ui.Row(c).Background(ColHeaderBg).Padding(10, 18).Gap(12).AlignItems(ui.Center).Children(func() {
		if a.selectedIdx >= 0 && a.selectedIdx < len(a.viewLobbies) {
			lb := a.viewLobbies[a.selectedIdx]
			ui.Column(c).Gap(2).Grow(1).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, lb.QuestName).Bold().FontSize(a.fontSize(1)).TextColor(ColGoldSoft).SingleLine()
					if lb.QuestHex != "" {
						ui.Text(c, "#"+lb.QuestHex).FontSize(a.fontSize(-1)).TextColor(ColSilver)
					}
					ui.Textf(c, "· 会话ID: %s", lb.SessionID).FontSize(a.fontSize(-1)).TextColor(ColIvory).SingleLine()
				})
				ui.Textf(c, "房主: %s (%s) · 地区: %s · 人数: %d/%d · 等级/战力: Lv.%d / %d",
					lb.LeaderName, lb.PlatformLabel, lb.RegionLabel,
					lb.CurrentPlayers, lb.MaxPlayers, lb.Level, lb.Power).
					FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine()
			})

			if ui.PrimaryButton(c, "直接加入房间").Clicked() {
				a.joinLobby(c, lb)
			}
			if ui.Button(c, "复制会话 ID").Clicked() {
				a.copySession(c, lb)
			}
		} else {
			ui.Text(c, "提示：在游戏内加载 plugin\\xinput9_1_0.dll 后，点击「加入」或双击房间即可直接在游戏进程内进入自由大厅或任务匹配房间").
				FontSize(a.fontSize(-1)).TextColor(ColSilver).Grow(1)
		}
	})
}

func (a *AppState) copySession(c *ui.Context, lb playfab.Lobby) {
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
		timeout := 3 * time.Second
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
		mygo.RunOnMain(func() {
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
	case label == "PROUD" || strings.HasPrefix(label, "ER"):
		return ColRankProudBg, ColRankProudText
	case label == "MANIAC":
		return ColRankManiacBg, ColRankManiacTxt
	case label == "EXTREME" || label == "VERY HARD":
		return ColRankHighBg, ColRankHighText
	default:
		return ColRankNormBg, ColRankNormText
	}
}
