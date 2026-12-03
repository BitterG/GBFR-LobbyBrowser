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

// CheckHealth probes GET /health on the companion plugin.
func (c *Client) CheckHealth(ctx context.Context) (*HealthStatus, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.baseURL+"/health", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBridgeUnavailable, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("插件健康检查异常 (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var st HealthStatus
	if err := json.Unmarshal(body, &st); err != nil {
		return nil, fmt.Errorf("解析插件健康状态失败: %w", err)
	}
	return &st, nil
}

type joinRequest struct {
	SessionID string `json:"session_id"`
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

	payload, err := json.Marshal(joinRequest{SessionID: sid})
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
