package gamejoin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// DefaultBridgeURL is the loopback address exposed by gbfr_join_bridge.dll inside the game.
const DefaultBridgeURL = "http://127.0.0.1:28810"

// ErrBridgeUnavailable indicates the in-process companion plugin is not loaded or reachable.
var ErrBridgeUnavailable = errors.New("未检测到游戏内直连插件 (127.0.0.1:28810)")

// HealthStatus describes the status reported by GET /health on the in-process plugin.
type HealthStatus struct {
	OK      bool `json:"ok"`
	Ready   bool `json:"ready"`
	CbID    int  `json:"cb_id"`
	HasHook bool `json:"has_hook"`
}

// PartyPeer describes a remote endpoint in the active PlayFab Party network.
type PartyPeer struct {
	EntityID        string `json:"entity_id"`
	Name            string `json:"name"`
	UniqueID        uint16 `json:"unique_id"`
	RTTMs           int    `json:"rtt_ms"`
	ConnectionState string `json:"connection_state"`
	IsRelay         bool   `json:"is_relay"`
	ConnectionType  string `json:"connection_type"`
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
}

// Client talks to the in-process gbfr_join_bridge.dll loopback HTTP endpoint.
type Client struct {
	baseURL    string
	httpClient *http.Client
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
	return &Client{
		baseURL: u,
		httpClient: &http.Client{
			Timeout: 2 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
			},
		},
	}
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

// CheckHealth probes GET /health on the companion plugin.
func (c *Client) CheckHealth(ctx context.Context) (*HealthStatus, error) {
	var st HealthStatus
	if err := c.doGetJSON(ctx, "/health", "插件健康检查异常", "解析插件健康状态失败", 16*1024, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// GetPartyStatus queries GET /party for PlayFab Party network and peer telemetry.
func (c *Client) GetPartyStatus(ctx context.Context) (*PartyStatus, error) {
	var st PartyStatus
	if err := c.doGetJSON(ctx, "/party", "插件网络监控接口异常", "解析插件网络监控状态失败", 64*1024, &st); err != nil {
		return nil, err
	}
	if st.Peers == nil {
		st.Peers = []PartyPeer{}
	}
	return &st, nil
}

type joinResponse struct {
	OK        bool   `json:"ok"`
	SessionID string `json:"session_id"`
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
	if reqBody.SessionID == "" && reqBody.ConnectionString == "" && reqBody.LobbyID == "" {
		return errors.New("会话 ID 为空")
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.baseURL+"/join", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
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
		msg := jr.Error
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	return nil
}
