package playfab

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"gbfr-lobby-browser/internal/gamedata"
)

var passwordHMACKey [32]byte

func init() {
	if _, err := rand.Read(passwordHMACKey[:]); err != nil {
		panic("playfab: crypto/rand unavailable: " + err.Error())
	}
}

func computePasswordMAC(lobbyID, pw string) [32]byte {
	mac := hmac.New(sha256.New, passwordHMACKey[:])
	mac.Write([]byte(lobbyID))
	mac.Write([]byte{0})
	mac.Write([]byte(pw))
	var out [32]byte
	copy(out[:], mac.Sum(nil))
	return out
}

// TicketProvider provides a Steam AuthSessionTicket in uppercase hex.
type TicketProvider interface {
	GetAuthSessionTicket() (string, error)
}

// Lobby represents a parsed Granblue Fantasy: Relink PlayFab lobby.
type Lobby struct {
	LobbyID          string
	SessionID        string
	ConnectionString string
	SearchData       map[string]string
	CurrentPlayers   int
	MaxPlayers       int
	MembershipLock   string
	IsLocked         bool
	HasPassword      bool
	IsQuestMatch     bool
	Crossplay        bool
	InProgress       bool
	MatchState       int
	AutoFillSupport  bool

	QuestID         int
	QuestHex        string
	QuestName       string
	QuestRank       int
	DifficultyLabel string
	Level           int
	Power           int
	Region          int
	RegionLabel     string

	LeaderName      string
	LeaderPlatform  int
	PlatformLabel   string
	LeaderAccountID string
	LeaderUserName  string

	PlayStyle      int
	PlayStyleLabel string
	Purpose        int
	PurposeLabel   string
	Grade          int
	JoinLimitGrade int
	CharaID        int64

	passwordMAC    [32]byte
	hasPasswordMAC bool
}

// SetPassword configures the lobby's password verification MAC without retaining plaintext.
func (l *Lobby) SetPassword(pw string) {
	if pw == "" || pw == "5555555555" {
		l.HasPassword = false
		l.hasPasswordMAC = false
		l.passwordMAC = [32]byte{}
		return
	}
	l.HasPassword = true
	l.hasPasswordMAC = true
	l.passwordMAC = computePasswordMAC(l.LobbyID, pw)
}

// VerifyPassword reports whether input matches the lobby's password.
// Password-protected lobbies without a valid MAC fail closed.
func (l Lobby) VerifyPassword(input string) bool {
	if !l.HasPassword {
		return true
	}
	if !l.hasPasswordMAC || input == "" || input == "5555555555" {
		return false
	}
	got := computePasswordMAC(l.LobbyID, input)
	if hmac.Equal(l.passwordMAC[:], got[:]) {
		return true
	}
	if trimmed := strings.TrimSpace(input); trimmed != "" && trimmed != input && trimmed != "5555555555" {
		gotTrim := computePasswordMAC(l.LobbyID, trimmed)
		if hmac.Equal(l.passwordMAC[:], gotTrim[:]) {
			return true
		}
	}
	return false
}

// PasswordToken returns an opaque per-process token bound to the lobby's current password.
func (l Lobby) PasswordToken() ([32]byte, bool) {
	return l.passwordMAC, l.HasPassword && l.hasPasswordMAC
}

// SearchResult holds a deduplicated batch of live lobbies and server total count.
type SearchResult struct {
	Lobbies      []Lobby
	RawCount     int
	TotalMatched int
	FetchedAt    time.Time
}

// ServerSort selects the PlayFab FindLobbies OrderBy clause.
type ServerSort int

const (
	SortNewest      ServerSort = iota // "" (PlayFab default: creation time descending)
	SortPlayersDesc                   // "lobby/memberCount desc"
	SortPlayersAsc                    // "lobby/memberCount asc"
	SortPowerDesc                     // "number_key15 desc"
	SortPowerAsc                      // "number_key15 asc"
)

// BuildOrderBy maps ServerSort to a PlayFab FindLobbies OrderBy clause.
func BuildOrderBy(s ServerSort) string {
	switch s {
	case SortPlayersDesc:
		return "lobby/memberCount desc"
	case SortPlayersAsc:
		return "lobby/memberCount asc"
	case SortPowerDesc:
		return "number_key15 desc"
	case SortPowerAsc:
		return "number_key15 asc"
	default:
		return ""
	}
}

// SupportFilter selects how quest-match auto-fill support (number_key22 / fill_support_character) is filtered.
const (
	SupportFilterAny     = 0 // 不限支援角色自动加入
	SupportFilterExclude = 1 // 排除开启支援角色自动加入的任务匹配
	SupportFilterOnly    = 2 // 仅显示开启支援角色自动加入的任务匹配
)

// QueryOptions controls server-side OData filtering and ordering for FindLobbies
// so each API call fetches the most relevant rooms without triggering HTTP 429.
type QueryOptions struct {
	RoomMode         int        // 0=all, 1=quest match (number_key9 eq 1), 2=free lobby (number_key9 eq 0)
	OnlyUnlocked     bool       // lobby/membershipLock eq 'Unlocked' (plus number_key10 le 2 for quest match)
	OnlyNoPassword   bool       // string_key3 eq '5555555555'
	HideFull         bool       // lobby/memberCountRemaining gt 0
	SupportFilter    int        // 0=any, 1=exclude auto-fill support quest match, 2=only auto-fill support quest match
	RegionFilter     string     // "", "全部地区", "全区/不限", "日本", "亚洲", "北美", "欧洲", "其他"
	DifficultyFilter string     // "", "全部难度", "INFINITY", "CHAOS++", "CHAOS+", "CHAOS", "PROUD", ...
	SortMode         ServerSort // PlayFab OrderBy clause (default SortNewest = "")

	// True server-side search constraints (optional; zero values = unset)
	SessionID  string // exact 16-char session code -> string_key2 eq '<UPPER>'
	LobbyID    string // exact PlayFab LobbyId -> string_key1 eq '<ID>'
	QuestID    int    // exact quest ID -> number_key12 eq <id>
	QuestIDMin int    // range min -> number_key12 ge <min>
	QuestIDMax int    // range max -> number_key12 le <max>
	Purpose    int    // free-lobby purpose -> number_key3 eq <p>
	PlayStyle  int    // free-lobby play_style -> number_key4 eq <s>

	// On-demand server pagination slice bounds (optional; 0 = unset)
	MinPlayers int // lobby/memberCount ge <n>
	MaxPlayers int // lobby/memberCount le <n>
	MinPower   int // number_key15 ge <p>
	MaxPower   int // number_key15 le <p>
}

func sanitizeSessionID(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c)
		case c >= 'a' && c <= 'z':
			b.WriteByte(c - 'a' + 'A')
		}
	}
	return b.String()
}

func sanitizeLobbyID(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '-' || c == '.' || c == '_' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// BuildFilter builds a PlayFab FindLobbies OData filter string from opts.
func BuildFilter(opts QueryOptions) string {
	if sid := sanitizeSessionID(opts.SessionID); sid != "" {
		return fmt.Sprintf("string_key2 eq '%s'", sid)
	}
	if lid := sanitizeLobbyID(opts.LobbyID); lid != "" {
		return fmt.Sprintf("string_key1 eq '%s'", lid)
	}

	var parts []string
	effectiveRoomMode := opts.RoomMode
	if opts.SupportFilter == SupportFilterOnly && effectiveRoomMode == 0 {
		effectiveRoomMode = 1
	}
	if opts.OnlyUnlocked {
		parts = append(parts, "lobby/membershipLock eq 'Unlocked'")
		if effectiveRoomMode == 1 {
			parts = append(parts, "number_key10 le 2")
		}
	}
	if opts.HideFull {
		parts = append(parts, "lobby/memberCountRemaining gt 0")
	}
	if opts.OnlyNoPassword {
		parts = append(parts, "string_key3 eq '5555555555'")
	}
	switch effectiveRoomMode {
	case 1:
		parts = append(parts, "number_key9 eq 1")
	case 2:
		parts = append(parts, "number_key9 eq 0")
	}
	if effectiveRoomMode == 1 {
		switch opts.SupportFilter {
		case SupportFilterExclude:
			parts = append(parts, "number_key22 eq 0")
		case SupportFilterOnly:
			parts = append(parts, "number_key22 eq 1")
		}
	}
	if code, isOther, ok := gamedata.RegionCodeFromLabel(opts.RegionFilter); ok {
		regKey := "number_key5"
		if effectiveRoomMode == 1 {
			regKey = "number_key19"
		}
		if isOther {
			parts = append(parts, fmt.Sprintf("%s gt %d", regKey, code))
		} else {
			parts = append(parts, fmt.Sprintf("%s eq %d", regKey, code))
		}
	}
	if opts.QuestID > 0 {
		parts = append(parts, fmt.Sprintf("number_key12 eq %d", opts.QuestID))
	} else if opts.QuestIDMin > 0 || opts.QuestIDMax > 0 {
		if opts.QuestIDMin > 0 {
			parts = append(parts, fmt.Sprintf("number_key12 ge %d", opts.QuestIDMin))
		}
		if opts.QuestIDMax > 0 {
			parts = append(parts, fmt.Sprintf("number_key12 le %d", opts.QuestIDMax))
		}
	} else if rank, minID, maxID, ok := gamedata.DifficultyRankFromFilter(opts.DifficultyFilter); ok {
		if effectiveRoomMode == 2 {
			parts = append(parts, fmt.Sprintf("number_key2 eq %d", rank))
		} else {
			parts = append(parts, fmt.Sprintf("number_key12 ge %d", minID), fmt.Sprintf("number_key12 le %d", maxID))
		}
	}
	if opts.Purpose > 0 {
		parts = append(parts, fmt.Sprintf("number_key3 eq %d", opts.Purpose))
	}
	if opts.PlayStyle > 0 {
		parts = append(parts, fmt.Sprintf("number_key4 eq %d", opts.PlayStyle))
	}
	if opts.MinPlayers > 0 {
		parts = append(parts, fmt.Sprintf("lobby/memberCount ge %d", opts.MinPlayers))
	}
	if opts.MaxPlayers > 0 {
		parts = append(parts, fmt.Sprintf("lobby/memberCount le %d", opts.MaxPlayers))
	}
	if opts.MinPower > 0 {
		parts = append(parts, fmt.Sprintf("number_key15 ge %d", opts.MinPower))
	}
	if opts.MaxPower > 0 {
		parts = append(parts, fmt.Sprintf("number_key15 le %d", opts.MaxPower))
	}
	return strings.Join(parts, " and ")
}

// RateLimitError reports PlayFab HTTP 429 throttling or local request pacing cooldown.
type RateLimitError struct {
	RetryAfter time.Duration
	Message    string
}

func (e *RateLimitError) Error() string {
	sec := int((e.RetryAfter + time.Second - 1) / time.Second)
	if sec < 1 {
		sec = 1
	}
	if e.Message != "" {
		return fmt.Sprintf("%s（请等待 %d 秒）", e.Message, sec)
	}
	return fmt.Sprintf("PlayFab 请求过于频繁，请等待 %d 秒", sec)
}

const minFindInterval = 3 * time.Second

// Client authenticates with PlayFab via Steam ticket and queries live GBFR lobbies.
type Client struct {
	mu              sync.Mutex
	titleID         string
	baseURLOverride string
	httpClient      *http.Client
	tickets         TicketProvider
	entityToken     string
	tokenExp        time.Time
	cooldownUntil   time.Time
	lastFindAt      time.Time
}

// NewClient creates a PlayFab client targeting the given Title ID (or DefaultTitleID if empty).
func NewClient(titleID string, tickets TicketProvider) *Client {
	if strings.TrimSpace(titleID) == "" {
		titleID = DefaultTitleID
	}
	return &Client{
		titleID: strings.ToUpper(strings.TrimSpace(titleID)),
		tickets: tickets,
		httpClient: &http.Client{
			Timeout: 12 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
			},
		},
	}
}

// TitleID returns the active PlayFab Title ID.
func (c *Client) TitleID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.titleID
}

// SetTitleID updates the active PlayFab Title ID and clears any cached token if changed.
func (c *Client) SetTitleID(id string) {
	id = strings.ToUpper(strings.TrimSpace(id))
	if id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.titleID != id {
		c.titleID = id
		c.entityToken = ""
		c.tokenExp = time.Time{}
	}
}

// CooldownRemaining returns the remaining wait duration if PlayFab throttling or local pacing is active.
func (c *Client) CooldownRemaining() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	var rem time.Duration
	if d := c.cooldownUntil.Sub(now); d > rem {
		rem = d
	}
	if !c.lastFindAt.IsZero() {
		if d := c.lastFindAt.Add(minFindInterval).Sub(now); d > rem {
			rem = d
		}
	}
	return rem
}

// RateLimitCooldownRemaining returns only the server HTTP 429 cooldown duration,
// excluding the routine local 3-second request pacing guard.
func (c *Client) RateLimitCooldownRemaining() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := time.Until(c.cooldownUntil); d > 0 {
		return d
	}
	return 0
}

func (c *Client) baseURL() string {
	c.mu.Lock()
	ovr := c.baseURLOverride
	id := strings.ToLower(c.titleID)
	c.mu.Unlock()
	if ovr != "" {
		return strings.TrimRight(ovr, "/")
	}
	return fmt.Sprintf("https://%s.playfabapi.com", id)
}

type httpStatusError struct {
	Code int
	Body string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("PlayFab HTTP %d: %s", e.Code, e.Body)
}

func parseRateLimit(resp *http.Response, raw []byte) *RateLimitError {
	var body struct {
		RetryAfterSeconds int    `json:"retryAfterSeconds"`
		ErrorMessage      string `json:"errorMessage"`
	}
	_ = json.Unmarshal(raw, &body)
	sec := body.RetryAfterSeconds
	if sec <= 0 && resp != nil {
		if h := strings.TrimSpace(resp.Header.Get("Retry-After")); h != "" {
			if n, err := strconv.Atoi(h); err == nil {
				sec = n
			}
		}
	}
	if sec < 5 {
		sec = 5
	}
	msg := "PlayFab API 频率限制"
	if body.ErrorMessage != "" {
		msg = "PlayFab API 频率限制: " + body.ErrorMessage
	}
	return &RateLimitError{
		RetryAfter: time.Duration(sec) * time.Second,
		Message:    msg,
	}
}

func (c *Client) postJSON(ctx context.Context, path string, body any, token string) ([]byte, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	url := c.baseURL() + path

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
		reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			cancel()
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connection", "close")
		if token != "" {
			req.Header.Set("X-EntityToken", token)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		_ = resp.Body.Close()
		cancel()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			// Never retry HTTP 429 automatically; record cooldown and fail fast.
			return nil, parseRateLimit(resp, raw)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			// Do not retry 4xx client errors.
			if resp.StatusCode >= 400 && resp.StatusCode < 500 {
				return nil, &httpStatusError{Code: resp.StatusCode, Body: string(raw)}
			}
			lastErr = &httpStatusError{Code: resp.StatusCode, Body: string(raw)}
			continue
		}
		return raw, nil
	}
	return nil, lastErr
}

type loginResp struct {
	Data struct {
		EntityToken struct {
			EntityToken     string `json:"EntityToken"`
			TokenExpiration string `json:"TokenExpiration"`
		} `json:"EntityToken"`
	} `json:"data"`
}

// Login authenticates with PlayFab via Steam ticket and caches the X-EntityToken.
func (c *Client) Login(ctx context.Context, force bool) (string, error) {
	c.mu.Lock()
	if !force && c.entityToken != "" && time.Now().Add(60*time.Second).Before(c.tokenExp) {
		tok := c.entityToken
		c.mu.Unlock()
		return tok, nil
	}
	titleID := c.titleID
	c.mu.Unlock()

	if c.tickets == nil {
		return "", fmt.Errorf("未配置 Steam 票据提供器")
	}
	ticket, err := c.tickets.GetAuthSessionTicket()
	if err != nil {
		return "", err
	}

	raw, err := c.postJSON(ctx, "/Client/LoginWithSteam", map[string]any{
		"TitleId":       titleID,
		"SteamTicket":   ticket,
		"CreateAccount": false,
	}, "")
	if err != nil {
		return "", fmt.Errorf("PlayFab LoginWithSteam 失败: %w", err)
	}

	var parsed loginResp
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("解析 LoginWithSteam 响应失败: %w", err)
	}
	tok := parsed.Data.EntityToken.EntityToken
	if tok == "" {
		return "", fmt.Errorf("PlayFab 返回空 EntityToken")
	}
	exp := time.Now().Add(50 * time.Minute)
	if t, err := time.Parse(time.RFC3339, parsed.Data.EntityToken.TokenExpiration); err == nil {
		exp = t
	}

	c.mu.Lock()
	c.entityToken = tok
	c.tokenExp = exp
	c.mu.Unlock()
	return tok, nil
}

type rawLobby struct {
	LobbyID          string            `json:"LobbyId"`
	MaxPlayers       int               `json:"MaxPlayers"`
	CurrentPlayers   int               `json:"CurrentPlayers"`
	ConnectionString string            `json:"ConnectionString"`
	MembershipLock   string            `json:"MembershipLock"`
	SearchData       map[string]string `json:"SearchData"`
}

type findLobbiesResp struct {
	Data struct {
		Lobbies    []rawLobby `json:"Lobbies"`
		Pagination struct {
			ContinuationToken      string `json:"ContinuationToken"`
			TotalMatchedLobbyCount int    `json:"TotalMatchedLobbyCount"`
		} `json:"Pagination"`
	} `json:"data"`
}

type leaderJSON struct {
	LeaderName            string `json:"leader_name"`
	LeaderPlatform        *int   `json:"leader_platform"`
	LeaderPlatformAccount string `json:"leader_platform_account_id"`
	LeaderPlatformUser    string `json:"leader_platform_user_name"`
	LobbyPassword         string `json:"lobby_password"`
}

type metaJSON struct {
	QuestRank      int   `json:"quest_rank"`
	Strength       int   `json:"strength"`
	CharaID        int64 `json:"chara_id"`
	Grade          int   `json:"grade"`
	PlayStyle      int   `json:"play_style"`
	Purpose        int   `json:"purpose"`
	Region         int   `json:"region"`
	JoinLimitGrade int   `json:"join_limit_grade"`
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}

// ParseRawLobby converts a raw PlayFab Lobby JSON record into a rich Lobby struct.
func ParseRawLobby(raw rawLobby) Lobby {
	sd := raw.SearchData
	var leader leaderJSON
	if s5 := sd["string_key5"]; s5 != "" {
		_ = json.Unmarshal([]byte(s5), &leader)
	}
	var meta metaJSON
	if s6 := sd["string_key6"]; s6 != "" {
		_ = json.Unmarshal([]byte(s6), &meta)
	}

	pw := sd["string_key3"]
	if pw == "" {
		pw = leader.LobbyPassword
	}
	hasPw := pw != "" && pw != "5555555555"

	questID := atoiDefault(sd["number_key12"], 0)
	questRank := meta.QuestRank
	if questRank == 0 {
		questRank = atoiDefault(sd["number_key2"], 0)
	}
	power := atoiDefault(sd["number_key15"], 0)
	if power == 0 {
		power = meta.Strength
	}
	region := meta.Region
	if region == 0 {
		region = atoiDefault(sd["number_key5"], 0)
	}
	if region == 0 {
		region = atoiDefault(sd["number_key19"], 0)
	}

	isQuestMatch := atoiDefault(sd["number_key9"], 0) == 1
	matchState := atoiDefault(sd["number_key10"], 0)
	autoFillSupport := atoiDefault(sd["number_key22"], 0) == 1
	isLocked := strings.EqualFold(raw.MembershipLock, "Locked")
	inProgress := isLocked || (isQuestMatch && matchState >= 3)

	var questName string
	var diffLabel string
	if isQuestMatch {
		questName = gamedata.QuestName(questID)
		diffLabel = gamedata.DifficultyFromQuestID(questID, questRank)
	} else {
		questName = gamedata.PurposeName(meta.Purpose) + " · " + gamedata.PlayStyleName(meta.PlayStyle)
		if questRank > 0 {
			diffLabel = gamedata.DifficultyFromQuestID(0, questRank)
		} else {
			diffLabel = "自由大厅"
		}
	}

	leaderName := leader.LeaderName
	if leaderName == "" {
		leaderName = leader.LeaderPlatformUser
	}
	if leaderName == "" {
		leaderName = "未知玩家"
	}

	leaderPlatform := -1
	if leader.LeaderPlatform != nil {
		leaderPlatform = *leader.LeaderPlatform
	}

	cleanSD := sd
	if hasPw && sd != nil {
		cleanSD = make(map[string]string, len(sd))
		for k, v := range sd {
			cleanSD[k] = v
		}
		if _, ok := cleanSD["string_key3"]; ok {
			cleanSD["string_key3"] = "[REDACTED]"
		}
		if s5 := cleanSD["string_key5"]; s5 != "" {
			var m map[string]any
			if err := json.Unmarshal([]byte(s5), &m); err != nil || m == nil {
				cleanSD["string_key5"] = "[REDACTED]"
			} else if _, exists := m["lobby_password"]; exists {
				m["lobby_password"] = "[REDACTED]"
				if b, err := json.Marshal(m); err == nil {
					cleanSD["string_key5"] = string(b)
				} else {
					cleanSD["string_key5"] = "[REDACTED]"
				}
			}
		}
	}

	lb := Lobby{
		LobbyID:          raw.LobbyID,
		SessionID:        sd["string_key2"],
		ConnectionString: raw.ConnectionString,
		SearchData:       cleanSD,
		CurrentPlayers:   raw.CurrentPlayers,
		MaxPlayers:       raw.MaxPlayers,
		MembershipLock:   raw.MembershipLock,
		IsLocked:         isLocked,
		HasPassword:      hasPw,
		IsQuestMatch:     isQuestMatch,
		Crossplay:        atoiDefault(sd["number_key1"], 0) == 1,
		InProgress:       inProgress,
		MatchState:       matchState,
		AutoFillSupport:  autoFillSupport,
		QuestID:          questID,
		QuestHex:         gamedata.QuestHex(questID),
		QuestName:        questName,
		QuestRank:        questRank,
		DifficultyLabel:  diffLabel,
		Level:            atoiDefault(sd["number_key13"], 0),
		Power:            power,
		Region:           region,
		RegionLabel:      gamedata.RegionName(region),
		LeaderName:       leaderName,
		LeaderPlatform:   leaderPlatform,
		PlatformLabel:    gamedata.PlatformName(leaderPlatform),
		LeaderAccountID:  leader.LeaderPlatformAccount,
		LeaderUserName:   leader.LeaderPlatformUser,
		PlayStyle:        meta.PlayStyle,
		PlayStyleLabel:   gamedata.PlayStyleName(meta.PlayStyle),
		Purpose:          meta.Purpose,
		PurposeLabel:     gamedata.PurposeName(meta.Purpose),
		Grade:            meta.Grade,
		JoinLimitGrade:   meta.JoinLimitGrade,
		CharaID:          meta.CharaID,
	}
	if hasPw {
		lb.SetPassword(pw)
	}
	return lb
}

func (c *Client) findOne(ctx context.Context, token, filter, orderBy string) (*findLobbiesResp, error) {
	body := map[string]any{
		"Pagination": map[string]any{"PageSizeRequested": 50},
	}
	if filter != "" {
		body["Filter"] = filter
	}
	if orderBy != "" {
		body["OrderBy"] = orderBy
	}

	raw, err := c.postJSON(ctx, "/Lobby/FindLobbies", body, token)
	if err != nil {
		if se, ok := err.(*httpStatusError); ok && (se.Code == 401 || se.Code == 403) {
			newTok, lerr := c.Login(ctx, true)
			if lerr != nil {
				return nil, lerr
			}
			raw, err = c.postJSON(ctx, "/Lobby/FindLobbies", body, newTok)
		}
	}
	if err != nil {
		return nil, err
	}

	var parsed findLobbiesResp
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析 FindLobbies 响应失败: %w", err)
	}
	return &parsed, nil
}

// FetchLobbies executes a single server-filtered PlayFab FindLobbies query
// while respecting PlayFab 429 cooldowns and a 3-second local pacing guard.
func (c *Client) FetchLobbies(ctx context.Context, opts QueryOptions) (*SearchResult, error) {
	c.mu.Lock()
	now := time.Now()
	if rem := c.cooldownUntil.Sub(now); rem > 0 {
		c.mu.Unlock()
		return nil, &RateLimitError{RetryAfter: rem, Message: "PlayFab 限流冷却中"}
	}
	if !c.lastFindAt.IsZero() {
		if rem := c.lastFindAt.Add(minFindInterval).Sub(now); rem > 0 {
			c.mu.Unlock()
			return nil, &RateLimitError{RetryAfter: rem, Message: "刷新过快，请稍候"}
		}
	}
	c.lastFindAt = now
	c.mu.Unlock()

	token, err := c.Login(ctx, false)
	if err != nil {
		if rl, ok := err.(*RateLimitError); ok {
			c.mu.Lock()
			c.cooldownUntil = time.Now().Add(rl.RetryAfter)
			c.mu.Unlock()
		}
		return nil, err
	}

	filter := BuildFilter(opts)
	orderBy := BuildOrderBy(opts.SortMode)
	resp, err := c.findOne(ctx, token, filter, orderBy)
	if err != nil {
		if rl, ok := err.(*RateLimitError); ok {
			c.mu.Lock()
			c.cooldownUntil = time.Now().Add(rl.RetryAfter)
			c.mu.Unlock()
			return nil, err
		}
		// Fallback once without OData filter/order only if PlayFab rejects the query syntax (HTTP 400).
		if se, ok := err.(*httpStatusError); ok && se.Code == http.StatusBadRequest && (filter != "" || orderBy != "") {
			resp, err = c.findOne(ctx, token, "", "")
			if rl, ok := err.(*RateLimitError); ok {
				c.mu.Lock()
				c.cooldownUntil = time.Now().Add(rl.RetryAfter)
				c.mu.Unlock()
			}
		}
		if err != nil {
			return nil, err
		}
	}

	seen := make(map[string]struct{}, len(resp.Data.Lobbies))
	lobbies := make([]Lobby, 0, len(resp.Data.Lobbies))
	for _, rl := range resp.Data.Lobbies {
		if rl.LobbyID == "" {
			continue
		}
		if _, ok := seen[rl.LobbyID]; ok {
			continue
		}
		seen[rl.LobbyID] = struct{}{}
		lobbies = append(lobbies, ParseRawLobby(rl))
	}

	return &SearchResult{
		Lobbies:      lobbies,
		RawCount:     len(resp.Data.Lobbies),
		TotalMatched: resp.Data.Pagination.TotalMatchedLobbyCount,
		FetchedAt:    time.Now(),
	}, nil
}
