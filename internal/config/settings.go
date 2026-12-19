package config

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	AppDirName       = "GBFR-LobbyBrowser"
	SettingsFileName = "settings.json"

	DefaultFontSize           = 13.0
	MinFontSize               = 10.0
	MaxFontSize               = 22.0
	DefaultOverlayOpacity     = 0.85
	MinOverlayOpacity         = 0.25
	MaxOverlayOpacity         = 1.0
	DefaultOverlayTextOpacity = 1.0
	MinOverlayTextOpacity     = 0.25
	MaxOverlayTextOpacity     = 1.0
	DefaultOverlayBgOpacity   = 0.85
	MinOverlayBgOpacity       = 0.0
	MaxOverlayBgOpacity       = 1.0
	DefaultOverlayWidth       = 440
	MinOverlayWidth           = 320
	MaxOverlayWidth           = 960
	DefaultOverlayHeight      = 198
	MinOverlayHeight          = 160
	MaxSupportMasteryLevel    = 55
	MaxSupportPower           = 200000
	MaxSupportQuestRank       = 15
)

// Settings stores user-configurable UI and overlay preferences.
type Settings struct {
	FontSize           float64 `json:"font_size"`
	OverlayEnabled     bool    `json:"overlay_enabled"`
	OverlayOpacity     float64 `json:"overlay_opacity"`
	OverlayTextOpacity float64 `json:"overlay_text_opacity"`
	OverlayBgOpacity   float64 `json:"overlay_bg_opacity"`
	OverlayWidth       int     `json:"overlay_width"`
	OverlayHeight      int     `json:"overlay_height"`

	SupportFilterEnabled       bool     `json:"support_filter_enabled"`
	SupportExcludeCharas       []string `json:"support_exclude_charas,omitempty"`
	SupportExcludeTraits       []string `json:"support_exclude_traits,omitempty"`
	SupportExcludeSigils   []string `json:"support_exclude_sigils,omitempty"`
	SupportMinMasteryLevel    int      `json:"support_min_mastery_level,omitempty"`
	SupportMinPower           int      `json:"support_min_power,omitempty"`
	SupportQuestRankOverride  int      `json:"support_quest_rank_override,omitempty"`
}

// DefaultSettings returns the out-of-the-box configuration.
func DefaultSettings() Settings {
	return Settings{
		FontSize:           DefaultFontSize,
		OverlayEnabled:     false,
		OverlayOpacity:     DefaultOverlayOpacity,
		OverlayTextOpacity: DefaultOverlayTextOpacity,
		OverlayBgOpacity:   DefaultOverlayBgOpacity,
		OverlayWidth:       DefaultOverlayWidth,
		OverlayHeight:      DefaultOverlayHeight,
	}
}

// ClampFontSize clamps a UI font size into [MinFontSize, MaxFontSize].
func ClampFontSize(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return DefaultFontSize
	}
	if v < MinFontSize {
		return MinFontSize
	}
	if v > MaxFontSize {
		return MaxFontSize
	}
	return math.Round(v*10) / 10
}

// ClampOverlayOpacity clamps an overlay opacity into [MinOverlayOpacity, MaxOverlayOpacity].
func ClampOverlayOpacity(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return DefaultOverlayOpacity
	}
	if v < MinOverlayOpacity {
		return MinOverlayOpacity
	}
	if v > MaxOverlayOpacity {
		return MaxOverlayOpacity
	}
	return math.Round(v*100) / 100
}

// ClampOverlayTextOpacity clamps overlay text opacity into [MinOverlayTextOpacity, MaxOverlayTextOpacity].
func ClampOverlayTextOpacity(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return DefaultOverlayTextOpacity
	}
	if v < MinOverlayTextOpacity {
		return MinOverlayTextOpacity
	}
	if v > MaxOverlayTextOpacity {
		return MaxOverlayTextOpacity
	}
	return math.Round(v*100) / 100
}

// ClampOverlayBgOpacity clamps overlay background opacity into [MinOverlayBgOpacity, MaxOverlayBgOpacity].
func ClampOverlayBgOpacity(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return DefaultOverlayBgOpacity
	}
	if v < MinOverlayBgOpacity {
		return MinOverlayBgOpacity
	}
	if v > MaxOverlayBgOpacity {
		return MaxOverlayBgOpacity
	}
	return math.Round(v*100) / 100
}

// ClampOverlayWidth clamps overlay width into [MinOverlayWidth, MaxOverlayWidth].
func ClampOverlayWidth(v int) int {
	if v == 0 {
		return DefaultOverlayWidth
	}
	if v < MinOverlayWidth {
		return MinOverlayWidth
	}
	if v > MaxOverlayWidth {
		return MaxOverlayWidth
	}
	return v
}

// Normalized returns a copy of s with defaults filled for zero fields and bounds clamped.
func (s Settings) Normalized() Settings {
	if s.FontSize == 0 {
		s.FontSize = DefaultFontSize
	} else {
		s.FontSize = ClampFontSize(s.FontSize)
	}

	legacySplit := s.OverlayTextOpacity == 0 && s.OverlayBgOpacity == 0
	if legacySplit {
		s.OverlayTextOpacity = DefaultOverlayTextOpacity
		if s.OverlayOpacity != 0 && !math.IsNaN(s.OverlayOpacity) && !math.IsInf(s.OverlayOpacity, 0) {
			s.OverlayOpacity = ClampOverlayOpacity(s.OverlayOpacity)
			s.OverlayBgOpacity = ClampOverlayBgOpacity(s.OverlayOpacity)
		} else {
			s.OverlayOpacity = DefaultOverlayOpacity
			s.OverlayBgOpacity = DefaultOverlayBgOpacity
		}
	} else {
		if s.OverlayTextOpacity == 0 {
			s.OverlayTextOpacity = DefaultOverlayTextOpacity
		} else {
			s.OverlayTextOpacity = ClampOverlayTextOpacity(s.OverlayTextOpacity)
		}
		s.OverlayBgOpacity = ClampOverlayBgOpacity(s.OverlayBgOpacity)
		if s.OverlayOpacity == 0 {
			s.OverlayOpacity = ClampOverlayOpacity(s.OverlayBgOpacity)
		} else {
			s.OverlayOpacity = ClampOverlayOpacity(s.OverlayOpacity)
		}
	}

	s.OverlayWidth = ClampOverlayWidth(s.OverlayWidth)

	if s.OverlayHeight == 0 {
		s.OverlayHeight = DefaultOverlayHeight
	} else if s.OverlayHeight < MinOverlayHeight {
		s.OverlayHeight = MinOverlayHeight
	}
	s.SupportExcludeCharas = normalizeHashList(s.SupportExcludeCharas)
	s.SupportExcludeTraits = normalizeHashList(s.SupportExcludeTraits)
	s.SupportExcludeSigils = normalizeHashList(s.SupportExcludeSigils)
	if s.SupportMinMasteryLevel < 0 {
		s.SupportMinMasteryLevel = 0
	} else if s.SupportMinMasteryLevel > MaxSupportMasteryLevel {
		s.SupportMinMasteryLevel = MaxSupportMasteryLevel
	}
	if s.SupportMinPower < 0 {
		s.SupportMinPower = 0
	} else if s.SupportMinPower > MaxSupportPower {
		s.SupportMinPower = MaxSupportPower
	}
	if s.SupportQuestRankOverride < 0 {
		s.SupportQuestRankOverride = 0
	} else if s.SupportQuestRankOverride > MaxSupportQuestRank {
		s.SupportQuestRankOverride = MaxSupportQuestRank
	}
	return s
}

func normalizeHashList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		t := strings.ToUpper(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "0X") {
			t = "0x" + t[2:]
		} else {
			t = "0x" + t
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// DefaultSettingsPath returns os.UserConfigDir()/GBFR-LobbyBrowser/settings.json.
func DefaultSettingsPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, AppDirName, SettingsFileName), nil
}

// Load reads settings from DefaultSettingsPath(), returning DefaultSettings() if absent.
func Load() (Settings, error) {
	path, err := DefaultSettingsPath()
	if err != nil {
		return DefaultSettings(), err
	}
	return LoadFrom(path)
}

// LoadFrom reads and normalizes settings from path, returning DefaultSettings() if the file does not exist.
func LoadFrom(path string) (Settings, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultSettings(), nil
		}
		return DefaultSettings(), err
	}
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return DefaultSettings(), err
	}
	return s.Normalized(), nil
}

// Save writes normalized settings atomically to DefaultSettingsPath().
func Save(s Settings) error {
	path, err := DefaultSettingsPath()
	if err != nil {
		return err
	}
	return SaveTo(path, s)
}

// SaveTo writes normalized settings atomically to path using a temp file and rename.
func SaveTo(path string, s Settings) error {
	s = s.Normalized()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, "settings-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
