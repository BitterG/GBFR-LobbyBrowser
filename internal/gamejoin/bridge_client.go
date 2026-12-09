package gamejoin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// DefaultBridgeURL is the loopback address exposed by gbfr_join_bridge.dll inside the game.
const DefaultBridgeURL = "http://127.0.0.1:28810"

// ErrBridgeUnavailable indicates the in-process companion plugin is not loaded or reachable.
var ErrBridgeUnavailable = errors.New("未检测到游戏内直连插件 (127.0.0.1:28810)")

// HealthStatus describes the status reported by GET /health on the in-process plugin.
type HealthStatus struct {
	OK           bool   `json:"ok"`
	Ready        bool   `json:"ready"`
	CbID         int    `json:"cb_id"`
	HasHook      bool   `json:"has_hook"`
	HasQuestHook bool   `json:"has_quest_hook,omitempty"`
	HasQMHooks   bool   `json:"has_qm_hooks,omitempty"`
	QMPin        bool   `json:"qm_pin,omitempty"`
	Build        string `json:"build,omitempty"`
}

// UnmarshalJSON accepts "qm_pin" as either a boolean or an object {"active": bool, ...}.
func (h *HealthStatus) UnmarshalJSON(data []byte) error {
	type rawHealthStatus struct {
		OK           bool            `json:"ok"`
		Ready        bool            `json:"ready"`
		CbID         int             `json:"cb_id"`
		HasHook      bool            `json:"has_hook"`
		HasQuestHook bool            `json:"has_quest_hook,omitempty"`
		HasQMHooks   bool            `json:"has_qm_hooks,omitempty"`
		QMPin        json.RawMessage `json:"qm_pin,omitempty"`
		Build        string          `json:"build,omitempty"`
	}
	var raw rawHealthStatus
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	qmPin, err := decodeQMPinFlag(raw.QMPin)
	if err != nil {
		return err
	}
	*h = HealthStatus{
		OK:           raw.OK,
		Ready:        raw.Ready,
		CbID:         raw.CbID,
		HasHook:      raw.HasHook,
		HasQuestHook: raw.HasQuestHook,
		HasQMHooks:   raw.HasQMHooks,
		QMPin:        qmPin,
		Build:        raw.Build,
	}
	return nil
}

func decodeQMPinFlag(raw json.RawMessage) (bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false, nil
	}
	if trimmed[0] == '{' {
		var obj struct {
			Active bool `json:"active"`
		}
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return false, err
		}
		return obj.Active, nil
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err != nil {
		return false, err
	}
	return b, nil
}

// PartyPeer describes an endpoint in the active PlayFab Party network.
type PartyPeer struct {
	Local           bool   `json:"local,omitempty"`
	Leader          bool   `json:"leader,omitempty"`
	Slot            int    `json:"slot"`
	EntityID        string `json:"entity_id"`
	Name            string `json:"name"`
	InGameName      string `json:"in_game_name,omitempty"`
	PlatformName    string `json:"platform_name,omitempty"`
	Platform        string `json:"platform,omitempty"`
	UniqueID        uint16 `json:"unique_id"`
	RTTMs           int    `json:"rtt_ms"`
	ConnectionState string `json:"connection_state"`
	IsRelay         bool   `json:"is_relay"`
	ConnectionType  string `json:"connection_type"`
}

// UnmarshalJSON defaults Slot to -1 when omitted or null (older plugin builds).
func (p *PartyPeer) UnmarshalJSON(data []byte) error {
	type rawPartyPeer struct {
		Local           bool   `json:"local,omitempty"`
		Leader          bool   `json:"leader,omitempty"`
		Slot            *int   `json:"slot"`
		EntityID        string `json:"entity_id"`
		Name            string `json:"name"`
		InGameName      string `json:"in_game_name,omitempty"`
		PlatformName    string `json:"platform_name,omitempty"`
		Platform        string `json:"platform,omitempty"`
		UniqueID        uint16 `json:"unique_id"`
		RTTMs           int    `json:"rtt_ms"`
		ConnectionState string `json:"connection_state"`
		IsRelay         bool   `json:"is_relay"`
		ConnectionType  string `json:"connection_type"`
	}
	var raw rawPartyPeer
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	slot := -1
	if raw.Slot != nil {
		slot = *raw.Slot
	}
	*p = PartyPeer{
		Local:           raw.Local,
		Leader:          raw.Leader,
		Slot:            slot,
		EntityID:        raw.EntityID,
		Name:            raw.Name,
		InGameName:      raw.InGameName,
		PlatformName:    raw.PlatformName,
		Platform:        raw.Platform,
		UniqueID:        raw.UniqueID,
		RTTMs:           raw.RTTMs,
		ConnectionState: raw.ConnectionState,
		IsRelay:         raw.IsRelay,
		ConnectionType:  raw.ConnectionType,
	}
	return nil
}

// PartyStatus describes the PlayFab Party telemetry snapshot reported by GET /party.
type PartyStatus struct {
	OK              bool        `json:"ok"`
	PartyHooked     bool        `json:"party_hooked"`
	InNetwork       bool        `json:"in_network"`
	ConnectionState string      `json:"connection_state"`
	Region          string      `json:"region"`
	RelayRTTMs      int         `json:"relay_rtt_ms"`
	LocalEntityID   string      `json:"local_entity_id"`
	Peers           []PartyPeer `json:"peers"`
}

// JoinRequest describes the payload accepted by POST /join on the in-process plugin.
type JoinRequest struct {
	SessionID        string `json:"session_id"`
	ConnectionString string `json:"connection_string,omitempty"`
	LobbyID          string `json:"lobby_id,omitempty"`
	IsQuestMatch     bool   `json:"is_quest_match,omitempty"`
	QuestID          int    `json:"quest_id,omitempty"`
}

// Client talks to the in-process gbfr_join_bridge.dll loopback HTTP endpoint.
type Client struct {
	baseURL       string
	httpClient    *http.Client
	memSnapshotFn func() memoryNameSnapshot
	identities    *peerIdentityCache

	autoBootstrap bool
	embeddedDLL   []byte
	embeddedBuild string
	bootstrapFn   func() bool
	bootMu        sync.Mutex
	attemptedPID  uint32
}

// NewClient creates a bridge client targeting baseURL (or GBFR_BRIDGE_URL / DefaultBridgeURL).
func NewClient(baseURL string) *Client {
	u := strings.TrimSpace(baseURL)
	if u == "" {
		u = strings.TrimSpace(os.Getenv("GBFR_BRIDGE_URL"))
	}
	if u == "" {
		u = DefaultBridgeURL
	}
	u = strings.TrimRight(u, "/")
	dialer := &net.Dialer{Timeout: 400 * time.Millisecond}
	return &Client{
		baseURL: u,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				DialContext:       dialer.DialContext,
				DisableKeepAlives: true,
			},
		},
		memSnapshotFn: readGameMemoryNames,
		identities:    newPeerIdentityCache(),
	}
}

// EnableAutoBootstrap equips the client with an embedded companion DLL so it automatically
// deploys xinput9_1_0.dll into the game folder and dynamically attaches to an already-running
// game process when 127.0.0.1:28810 is unreachable.
func (c *Client) EnableAutoBootstrap(dllBytes []byte, buildVer string) {
	c.bootMu.Lock()
	c.autoBootstrap = true
	c.embeddedDLL = dllBytes
	c.embeddedBuild = buildVer
	c.bootstrapFn = c.defaultEnsureLiveBridge
	c.bootMu.Unlock()
}

func (c *Client) runBootstrap() bool {
	if !c.autoBootstrap || c.bootstrapFn == nil {
		return false
	}
	return c.bootstrapFn()
}

// BaseURL returns the configured bridge base URL.
func (c *Client) BaseURL() string {
	return c.baseURL
}

func (c *Client) doGetJSON(ctx context.Context, path, httpErrPrefix, decodeErrPrefix string, maxBytes int64, dst any) error {
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBridgeUnavailable, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s (HTTP %d): %s", httpErrPrefix, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("%s: %w", decodeErrPrefix, err)
	}
	return nil
}

func (c *Client) checkHealthOnce(ctx context.Context) (*HealthStatus, error) {
	var st HealthStatus
	if err := c.doGetJSON(ctx, "/health?lite=1", "插件健康检查异常", "解析插件健康状态失败", 512*1024, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// CheckHealth probes GET /health?lite=1 on the companion plugin.
func (c *Client) CheckHealth(ctx context.Context) (*HealthStatus, error) {
	st, err := c.checkHealthOnce(ctx)
	if err != nil && c.autoBootstrap && errors.Is(err, ErrBridgeUnavailable) {
		if c.runBootstrap() {
			return c.checkHealthOnce(ctx)
		}
	}
	return st, err
}

func (c *Client) getPartyStatusOnce(ctx context.Context) (*PartyStatus, error) {
	var st PartyStatus
	if err := c.doGetJSON(ctx, "/party", "插件网络监控接口异常", "解析插件网络监控状态失败", 64*1024, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// GetPartyStatus queries GET /party for PlayFab Party network and peer telemetry.
func (c *Client) GetPartyStatus(ctx context.Context) (*PartyStatus, error) {
	st, err := c.getPartyStatusOnce(ctx)
	if err != nil && c.autoBootstrap && errors.Is(err, ErrBridgeUnavailable) {
		if c.runBootstrap() {
			st, err = c.getPartyStatusOnce(ctx)
		}
	}
	if err != nil {
		return nil, err
	}
	if st.Peers == nil {
		st.Peers = []PartyPeer{}
	}
	if st.InNetwork && len(st.Peers) > 0 {
		if needsMemoryNameEnrichment(st.Peers) && c.memSnapshotFn != nil {
			memSnap := c.memSnapshotFn()
			st.Peers = enrichPeersFromMemory(st.Peers, st.LocalEntityID, memSnap)
		}
		if c.identities != nil {
			st.Peers = c.identities.applyAndRemember(st.Peers, time.Now())
		}
	}
	return st, nil
}

// BridgeError represents a structured error response returned by POST /join.
type BridgeError struct {
	StatusCode int
	Code       string
	FSMResult  int
	LobbyErr   int
	Raw        string
}

func (e *BridgeError) Error() string {
	msg := e.Code
	if msg == "" {
		msg = e.Raw
	}
	if e.FSMResult != 0 || e.LobbyErr != 0 {
		return fmt.Sprintf("HTTP %d: %s (fsm_result=%d, lobby_err=%d)", e.StatusCode, msg, e.FSMResult, e.LobbyErr)
	}
	return fmt.Sprintf("HTTP %d: %s", e.StatusCode, msg)
}

type joinResponse struct {
	OK        bool   `json:"ok"`
	SessionID string `json:"session_id"`
	LobbyID   string `json:"lobby_id"`
	QuestID   uint32 `json:"quest_id"`
	FSMResult int    `json:"fsm_result"`
	LobbyErr  int    `json:"lobby_err"`
	Error     string `json:"error"`
}

// JoinSession asks the in-process plugin to invoke GBFR's lobby join callback on the game's main thread.
func (c *Client) JoinSession(ctx context.Context, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return errors.New("会话 ID 为空")
	}
	return c.JoinLobby(ctx, JoinRequest{SessionID: sid})
}

// JoinLobby asks the in-process plugin to join a lobby using the provided JoinRequest metadata.
func (c *Client) JoinLobby(ctx context.Context, reqBody JoinRequest) error {
	reqBody.SessionID = strings.TrimSpace(reqBody.SessionID)
	reqBody.ConnectionString = strings.TrimSpace(reqBody.ConnectionString)
	reqBody.LobbyID = strings.TrimSpace(reqBody.LobbyID)
	if reqBody.IsQuestMatch {
		if reqBody.LobbyID == "" || reqBody.ConnectionString == "" {
			return &BridgeError{
				StatusCode: http.StatusBadRequest,
				Code:       "missing_target",
				Raw:        "missing lobby_id or connection_string",
			}
		}
	} else if reqBody.SessionID == "" && reqBody.ConnectionString == "" && reqBody.LobbyID == "" {
		return errors.New("会话 ID 为空")
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	err = c.joinLobbyOnce(ctx, payload, reqBody.IsQuestMatch)
	if err != nil && c.autoBootstrap && errors.Is(err, ErrBridgeUnavailable) {
		if c.runBootstrap() {
			return c.joinLobbyOnce(ctx, payload, reqBody.IsQuestMatch)
		}
	}
	return err
}

func (c *Client) joinLobbyOnce(ctx context.Context, payload []byte, isQuestMatch bool) error {
	timeout := 3 * time.Second
	if isQuestMatch {
		timeout = 25 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.baseURL+"/join", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if reqCtx.Err() == context.DeadlineExceeded {
			return &BridgeError{
				StatusCode: http.StatusGatewayTimeout,
				Code:       "quest_join_timeout",
				Raw:        err.Error(),
			}
		}
		if reqCtx.Err() == context.Canceled || errors.Is(err, context.Canceled) {
			return err
		}
		return fmt.Errorf("%w: %v", ErrBridgeUnavailable, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if err != nil {
		return err
	}

	var jr joinResponse
	_ = json.Unmarshal(raw, &jr)

	if resp.StatusCode != http.StatusOK || !jr.OK {
		return &BridgeError{
			StatusCode: resp.StatusCode,
			Code:       jr.Error,
			FSMResult:  jr.FSMResult,
			LobbyErr:   jr.LobbyErr,
			Raw:        strings.TrimSpace(string(raw)),
		}
	}
	return nil
}
