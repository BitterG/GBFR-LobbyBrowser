package config

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
)

const (
	AppDirName       = "GBFR-LobbyBrowser"
	SettingsFileName = "settings.json"

	DefaultFontSize       = 13.0
	MinFontSize           = 10.0
	MaxFontSize           = 22.0
	DefaultOverlayOpacity = 0.85
	MinOverlayOpacity     = 0.25
	MaxOverlayOpacity     = 1.0
	DefaultOverlayWidth   = 440
	MinOverlayWidth       = 320
	DefaultOverlayHeight  = 260
	MinOverlayHeight      = 160
)

// Settings stores user-configurable UI and overlay preferences.
type Settings struct {
	FontSize       float64 `json:"font_size"`
	OverlayEnabled bool    `json:"overlay_enabled"`
	OverlayOpacity float64 `json:"overlay_opacity"`
	OverlayWidth   int     `json:"overlay_width"`
	OverlayHeight  int     `json:"overlay_height"`
}

// DefaultSettings returns the out-of-the-box configuration.
func DefaultSettings() Settings {
	return Settings{
		FontSize:       DefaultFontSize,
		OverlayEnabled: false,
		OverlayOpacity: DefaultOverlayOpacity,
		OverlayWidth:   DefaultOverlayWidth,
		OverlayHeight:  DefaultOverlayHeight,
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

// Normalized returns a copy of s with defaults filled for zero fields and bounds clamped.
func (s Settings) Normalized() Settings {
	if s.FontSize == 0 {
		s.FontSize = DefaultFontSize
	} else {
		s.FontSize = ClampFontSize(s.FontSize)
	}

	if s.OverlayOpacity == 0 {
		s.OverlayOpacity = DefaultOverlayOpacity
	} else {
		s.OverlayOpacity = ClampOverlayOpacity(s.OverlayOpacity)
	}

	if s.OverlayWidth == 0 {
		s.OverlayWidth = DefaultOverlayWidth
	} else if s.OverlayWidth < MinOverlayWidth {
		s.OverlayWidth = MinOverlayWidth
	}

	if s.OverlayHeight == 0 {
		s.OverlayHeight = DefaultOverlayHeight
	} else if s.OverlayHeight < MinOverlayHeight {
		s.OverlayHeight = MinOverlayHeight
	}
	return s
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
	s := DefaultSettings()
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
