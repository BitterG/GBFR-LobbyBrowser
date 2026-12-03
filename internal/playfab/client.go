package playfab

import (
	"bytes"
	"context"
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

// TicketProvider provides a Steam AuthSessionTicket in uppercase hex.
type TicketProvider interface {
	GetAuthSessionTicket() (string, error)
}

// Lobby represents a parsed Granblue Fantasy: Relink PlayFab lobby.
type Lobby struct {
	LobbyID          string
	SessionID        string
	ConnectionString string
	CurrentPlayers   int
	MaxPlayers       int
	MembershipLock   string
	IsLocked         bool
	HasPassword      bool
	Password         string
	IsQuestMatch     bool
	Crossplay        bool
	InProgress       bool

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
}

// SearchResult holds a deduplicated batch of live lobbies and server total count.
type SearchResult struct {
	Lobbies      []Lobby
	TotalMatched int
	FetchedAt    time.Time
}

// Client authenticates with PlayFab via Steam ticket and queries live GBFR lobbies.
type Client struct {
	mu          sync.Mutex
	titleID     string
	httpClient  *http.Client
	tickets     TicketProvider
	entityToken string
	tokenExp    time.Time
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

func (c *Client) baseURL() string {
	c.mu.Lock()
	id := strings.ToLower(c.titleID)
	c.mu.Unlock()
	return fmt.Sprintf("https://%s.playfabapi.com", id)
}

type httpStatusError struct {
	Code int
	Body string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("PlayFab HTTP %d: %s", e.Code, e.Body)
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
	LeaderPlatform        int    `json:"leader_platform"`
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
	isLocked := strings.EqualFold(raw.MembershipLock, "Locked")
	inProgress := isLocked || atoiDefault(sd["number_key22"], 0) == 1

	var questName string
	var diffLabel string
	if isQuestMatch {
		questName = gamedata.QuestName(questID)
		diffLabel = gamedata.DifficultyFromQuestID(questID, questRank)
	} else {
		questName = gamedata.PurposeName(meta.Purpose) + " · " + gamedata.PlayStyleName(meta.PlayStyle)
		diffLabel = "自由大厅"
	}

	leaderName := leader.LeaderName
	if leaderName == "" {
		leaderName = leader.LeaderPlatformUser
	}
	if leaderName == "" {
		leaderName = "未知玩家"
	}

	return Lobby{
		LobbyID:          raw.LobbyID,
		SessionID:        sd["string_key2"],
		ConnectionString: raw.ConnectionString,
		CurrentPlayers:   raw.CurrentPlayers,
		MaxPlayers:       raw.MaxPlayers,
		MembershipLock:   raw.MembershipLock,
		IsLocked:         isLocked,
		HasPassword:      hasPw,
		Password:         pw,
		IsQuestMatch:     isQuestMatch,
		Crossplay:        atoiDefault(sd["number_key1"], 0) == 1,
		InProgress:       inProgress,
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
		LeaderPlatform:   leader.LeaderPlatform,
		PlatformLabel:    gamedata.PlatformName(leader.LeaderPlatform),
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
}

func (c *Client) findOne(ctx context.Context, token, filter, contToken string) (*findLobbiesResp, error) {
	pag := map[string]any{"PageSizeRequested": 50}
	if contToken != "" {
		pag["ContinuationToken"] = contToken
	}
	body := map[string]any{"Pagination": pag}
	if filter != "" {
		body["Filter"] = filter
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

// FetchLobbies runs targeted PlayFab FindLobbies queries and merges unique lobbies.
func (c *Client) FetchLobbies(ctx context.Context) (*SearchResult, error) {
	token, err := c.Login(ctx, false)
	if err != nil {
		return nil, err
	}

	filters := []string{
		"",
		"number_key9 eq 0",
		"number_key9 eq 1 and string_key3 eq '5555555555' and number_key22 eq 0",
		"number_key9 eq 1 and string_key3 eq '5555555555' and number_key22 eq 1",
	}

	type queryOutcome struct {
		idx  int
		resp *findLobbiesResp
		err  error
	}

	ch := make(chan queryOutcome, len(filters))
	var wg sync.WaitGroup
	for i, f := range filters {
		wg.Add(1)
		go func(idx int, flt string) {
			defer wg.Done()
			resp, qerr := c.findOne(ctx, token, flt, "")
			ch <- queryOutcome{idx: idx, resp: resp, err: qerr}
		}(i, f)
	}
	wg.Wait()
	close(ch)

	outcomes := make([]queryOutcome, len(filters))
	var firstErr error
	successCount := 0
	for o := range ch {
		outcomes[o.idx] = o
		if o.err != nil {
			if firstErr == nil {
				firstErr = o.err
			}
		} else {
			successCount++
		}
	}
	if successCount == 0 && firstErr != nil {
		return nil, firstErr
	}

	seen := make(map[string]struct{}, 200)
	lobbies := make([]Lobby, 0, 200)
	totalMatched := 0

	addBatch := func(r *findLobbiesResp) {
		if r == nil {
			return
		}
		if r.Data.Pagination.TotalMatchedLobbyCount > totalMatched {
			totalMatched = r.Data.Pagination.TotalMatchedLobbyCount
		}
		for _, rl := range r.Data.Lobbies {
			if rl.LobbyID == "" {
				continue
			}
			if _, ok := seen[rl.LobbyID]; ok {
				continue
			}
			seen[rl.LobbyID] = struct{}{}
			lobbies = append(lobbies, ParseRawLobby(rl))
		}
	}

	for i, o := range outcomes {
		if o.err != nil || o.resp == nil {
			continue
		}
		addBatch(o.resp)
		// Follow continuation token up to 2 extra pages if PlayFab provides one.
		ct := o.resp.Data.Pagination.ContinuationToken
		for page := 0; page < 2 && ct != ""; page++ {
			nextResp, nerr := c.findOne(ctx, token, filters[i], ct)
			if nerr != nil || nextResp == nil {
				break
			}
			addBatch(nextResp)
			ct = nextResp.Data.Pagination.ContinuationToken
		}
	}

	return &SearchResult{
		Lobbies:      lobbies,
		TotalMatched: totalMatched,
		FetchedAt:    time.Now(),
	}, nil
}
