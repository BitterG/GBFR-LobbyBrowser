package gamejoin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// GhostEntrySize is the exact byte size of GBFR's internal support character build struct.
const GhostEntrySize = 0x508

// GhostConfig is pushed to POST /ghost/config on the in-process bridge plugin.
type GhostConfig struct {
	Enabled         bool     `json:"enabled"`
	ExcludeCharas   []string `json:"exclude_charas"`
	ExcludeTraits   []string `json:"exclude_traits"`
	ExcludeSigils   []string `json:"exclude_sigils"`
	MinMasteryLevel   int      `json:"min_mastery_level"`
	MinPower          uint32   `json:"min_power"`
	QuestRankOverride uint32   `json:"quest_rank_override"`
}

// GhostSigilSlot mirrors one of the 13 sigil slots reported by GET /ghost.
type GhostSigilSlot struct {
	Slot           int    `json:"slot"`
	Sigil          string `json:"sigil"`
	PrimaryTrait   string `json:"primary_trait"`
	SecondaryTrait string `json:"secondary_trait"`
	Level          int    `json:"level"`
}

// GhostCandidate reports one fetched support character candidate and filter decision.
type GhostCandidate struct {
	CharaID      string           `json:"chara_id"`
	Power        uint32           `json:"power"`
	MasterExp    uint32           `json:"master_exp"`
	MasteryLevel int              `json:"mastery_level"`
	PlayerName   string           `json:"player_name"`
	Kept         bool             `json:"kept"`
	Reason       string           `json:"reason"`
	Sigils       []GhostSigilSlot `json:"sigils"`
}

// GhostStats summarizes cumulative support character filter counters.
type GhostStats struct {
	TotalSeen     uint64 `json:"total_seen"`
	TotalKept     uint64 `json:"total_kept"`
	TotalFiltered uint64 `json:"total_filtered"`
}

// GhostStatus describes the response of GET /ghost and POST /ghost/config.
type GhostStatus struct {
	OK               bool             `json:"ok"`
	Build            string           `json:"build"`
	Hooked           bool             `json:"hooked"`
	ServerExclHooked  bool             `json:"server_excl_hooked"`
	QuestRankHooked   bool             `json:"quest_rank_hooked"`
	SigilMgrReady     bool             `json:"sigil_mgr_ready"`
	Enabled           bool             `json:"enabled"`
	ExcludeCharas     []string         `json:"exclude_charas"`
	ExcludeTraits     []string         `json:"exclude_traits"`
	ExcludeSigils     []string         `json:"exclude_sigils"`
	MinMasteryLevel   int              `json:"min_mastery_level"`
	MinPower          uint32           `json:"min_power"`
	QuestRankOverride uint32           `json:"quest_rank_override"`
	LastOrigQuestRank int64            `json:"last_orig_quest_rank"`
	LastSentQuestRank int64            `json:"last_sent_quest_rank"`
	CustomCount       int              `json:"custom_count"`
	Stats            GhostStats       `json:"stats"`
	LastCandidates   []GhostCandidate `json:"last_candidates"`
}

// GetGhostStatus queries GET /ghost on the in-process bridge plugin.
func (c *Client) GetGhostStatus(ctx context.Context) (GhostStatus, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/ghost", nil)
	if err != nil {
		return GhostStatus{}, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return GhostStatus{}, ErrBridgeUnavailable
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return GhostStatus{}, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return GhostStatus{}, errors.New("当前游戏内插件版本过旧，请更新并重启游戏")
	}
	if resp.StatusCode != http.StatusOK {
		return GhostStatus{}, fmt.Errorf("插件返回异常状态 HTTP %d", resp.StatusCode)
	}
	var st GhostStatus
	if err := json.Unmarshal(body, &st); err != nil {
		return GhostStatus{}, err
	}
	return st, nil
}

// UpdateGhostConfig pushes the support character filter configuration to POST /ghost/config.
func (c *Client) UpdateGhostConfig(ctx context.Context, cfg GhostConfig) (GhostStatus, error) {
	if cfg.ExcludeCharas == nil {
		cfg.ExcludeCharas = []string{}
	}
	if cfg.ExcludeTraits == nil {
		cfg.ExcludeTraits = []string{}
	}
	if cfg.ExcludeSigils == nil {
		cfg.ExcludeSigils = []string{}
	}
	payload, err := json.Marshal(cfg)
	if err != nil {
		return GhostStatus{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/ghost/config", bytes.NewReader(payload))
	if err != nil {
		return GhostStatus{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return GhostStatus{}, ErrBridgeUnavailable
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return GhostStatus{}, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return GhostStatus{}, errors.New("当前游戏内插件版本过旧，请更新并重启游戏")
	}
	if resp.StatusCode != http.StatusOK {
		return GhostStatus{}, fmt.Errorf("插件返回异常状态 HTTP %d", resp.StatusCode)
	}
	var st GhostStatus
	if err := json.Unmarshal(body, &st); err != nil {
		return GhostStatus{}, err
	}
	return st, nil
}

// SetCustomGhostBuilds uploads up to 3 raw 0x508-byte custom support builds to POST /ghost/custom.
// Passing an empty slice clears custom builds and restores normal remote matchmaking/filtering.
func (c *Client) SetCustomGhostBuilds(ctx context.Context, builds [][]byte) (GhostStatus, error) {
	if len(builds) > 3 {
		return GhostStatus{}, errors.New("自定义支援角色最多支持 3 名")
	}
	encoded := make([]string, 0, len(builds))
	for i, raw := range builds {
		if len(raw) != GhostEntrySize {
			return GhostStatus{}, fmt.Errorf("第 %d 个自定义角色数据长度无效（应为 %d 字节）", i+1, GhostEntrySize)
		}
		encoded = append(encoded, base64.StdEncoding.EncodeToString(raw))
	}
	payload, err := json.Marshal(struct {
		Builds []string `json:"builds"`
	}{Builds: encoded})
	if err != nil {
		return GhostStatus{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/ghost/custom", bytes.NewReader(payload))
	if err != nil {
		return GhostStatus{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return GhostStatus{}, ErrBridgeUnavailable
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return GhostStatus{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return GhostStatus{}, fmt.Errorf("插件返回异常状态 HTTP %d", resp.StatusCode)
	}
	var st GhostStatus
	if err := json.Unmarshal(body, &st); err != nil {
		return GhostStatus{}, err
	}
	return st, nil
}
