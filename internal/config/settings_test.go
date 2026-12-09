package config

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultSettingsAndMissingFile(t *testing.T) {
	def := DefaultSettings()
	if def.FontSize != 13 || def.OverlayEnabled || def.OverlayOpacity != 0.85 ||
		def.OverlayTextOpacity != 1.0 || def.OverlayBgOpacity != 0.85 ||
		def.OverlayWidth != 440 || def.OverlayHeight != 198 {
		t.Fatalf("unexpected defaults: %+v", def)
	}

	missingPath := filepath.Join(t.TempDir(), "nonexistent", "settings.json")
	loaded, err := LoadFrom(missingPath)
	if err != nil {
		t.Fatalf("LoadFrom missing file returned error: %v", err)
	}
	if loaded != def {
		t.Fatalf("LoadFrom missing = %+v, want %+v", loaded, def)
	}
}

func TestSettingsClamping(t *testing.T) {
	cases := []struct {
		name string
		in   Settings
		want Settings
	}{
		{
			name: "zero_fills_defaults",
			in:   Settings{},
			want: DefaultSettings(),
		},
		{
			name: "below_minimums",
			in: Settings{
				FontSize:           5,
				OverlayEnabled:     true,
				OverlayOpacity:     0.05,
				OverlayTextOpacity: 0.1,
				OverlayBgOpacity:   -0.4,
				OverlayWidth:       120,
				OverlayHeight:      90,
			},
			want: Settings{
				FontSize:           10,
				OverlayEnabled:     true,
				OverlayOpacity:     0.25,
				OverlayTextOpacity: 0.25,
				OverlayBgOpacity:   0.0,
				OverlayWidth:       320,
				OverlayHeight:      160,
			},
		},
		{
			name: "above_maximums",
			in: Settings{
				FontSize:           42,
				OverlayEnabled:     true,
				OverlayOpacity:     1.9,
				OverlayTextOpacity: 1.8,
				OverlayBgOpacity:   1.5,
				OverlayWidth:       800,
				OverlayHeight:      600,
			},
			want: Settings{
				FontSize:           22,
				OverlayEnabled:     true,
				OverlayOpacity:     1.0,
				OverlayTextOpacity: 1.0,
				OverlayBgOpacity:   1.0,
				OverlayWidth:       800,
				OverlayHeight:      600,
			},
		},
		{
			name: "nan_and_inf_fallback",
			in: Settings{
				FontSize:           math.NaN(),
				OverlayOpacity:     math.Inf(1),
				OverlayTextOpacity: math.NaN(),
				OverlayBgOpacity:   math.Inf(-1),
				OverlayWidth:       -10,
				OverlayHeight:      -20,
			},
			want: Settings{
				FontSize:           13,
				OverlayOpacity:     0.85,
				OverlayTextOpacity: 1.0,
				OverlayBgOpacity:   0.85,
				OverlayWidth:       320,
				OverlayHeight:      160,
			},
		},
		{
			name: "legacy_overlay_opacity_migrates_to_bg",
			in: Settings{
				FontSize:       15,
				OverlayEnabled: true,
				OverlayOpacity: 0.65,
				OverlayWidth:   440,
				OverlayHeight:  260,
			},
			want: Settings{
				FontSize:           15,
				OverlayEnabled:     true,
				OverlayOpacity:     0.65,
				OverlayTextOpacity: 1.0,
				OverlayBgOpacity:   0.65,
				OverlayWidth:       440,
				OverlayHeight:      260,
			},
		},
		{
			name: "explicit_zero_bg_opacity_preserved",
			in: Settings{
				FontSize:           13,
				OverlayEnabled:     true,
				OverlayOpacity:     0.85,
				OverlayTextOpacity: 0.8,
				OverlayBgOpacity:   0.0,
				OverlayWidth:       440,
				OverlayHeight:      196,
			},
			want: Settings{
				FontSize:           13,
				OverlayEnabled:     true,
				OverlayOpacity:     0.85,
				OverlayTextOpacity: 0.8,
				OverlayBgOpacity:   0.0,
				OverlayWidth:       440,
				OverlayHeight:      196,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in.Normalized()
			if got != tc.want {
				t.Fatalf("Normalized() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAtomicSaveAndReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "settings.json")

	want := Settings{
		FontSize:           17,
		OverlayEnabled:     true,
		OverlayOpacity:     0.65,
		OverlayTextOpacity: 0.9,
		OverlayBgOpacity:   0.35,
		OverlayWidth:       520,
		OverlayHeight:      310,
	}
	if err := SaveTo(path, want); err != nil {
		t.Fatalf("SaveTo failed: %v", err)
	}

	// Verify no temporary files remain after atomic rename.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("unexpected leftover temp file: %s", e.Name())
		}
	}

	got, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom failed: %v", err)
	}
	if got != want {
		t.Fatalf("reloaded = %+v, want %+v", got, want)
	}

	// Explicit 0% background opacity must survive SaveTo + LoadFrom without reverting to default.
	zeroBg := Settings{
		FontSize:           13,
		OverlayEnabled:     true,
		OverlayOpacity:     0.25,
		OverlayTextOpacity: 0.8,
		OverlayBgOpacity:   0.0,
		OverlayWidth:       440,
		OverlayHeight:      196,
	}
	if err := SaveTo(path, zeroBg); err != nil {
		t.Fatalf("SaveTo zeroBg failed: %v", err)
	}
	gotZero, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom zeroBg failed: %v", err)
	}
	if gotZero != zeroBg {
		t.Fatalf("reloaded zeroBg = %+v, want %+v", gotZero, zeroBg)
	}

	// Overwrite with out-of-range values and verify clamped persistence.
	if err := SaveTo(path, Settings{
		FontSize:           99,
		OverlayOpacity:     0.1,
		OverlayTextOpacity: 0.1,
		OverlayBgOpacity:   -0.2,
		OverlayWidth:       200,
		OverlayHeight:      100,
	}); err != nil {
		t.Fatalf("SaveTo overwrite failed: %v", err)
	}
	got2, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom after overwrite failed: %v", err)
	}
	if got2.FontSize != 22 || got2.OverlayOpacity != 0.25 ||
		got2.OverlayTextOpacity != 0.25 || got2.OverlayBgOpacity != 0.0 ||
		got2.OverlayWidth != 320 || got2.OverlayHeight != 160 {
		t.Fatalf("expected clamped settings on reload, got %+v", got2)
	}

	// Legacy settings JSON without overlay_text_opacity / overlay_bg_opacity migrates overlay_opacity to bg.
	legacyPath := filepath.Join(dir, "legacy.json")
	legacyJSON := `{"font_size":15,"overlay_enabled":true,"overlay_opacity":0.65,"overlay_width":440,"overlay_height":260}`
	if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o644); err != nil {
		t.Fatalf("WriteFile legacy failed: %v", err)
	}
	gotLegacy, err := LoadFrom(legacyPath)
	if err != nil {
		t.Fatalf("LoadFrom legacy failed: %v", err)
	}
	if gotLegacy.OverlayBgOpacity != 0.65 || gotLegacy.OverlayTextOpacity != 1.0 {
		t.Fatalf("legacy migration got text=%v bg=%v, want text=1.0 bg=0.65",
			gotLegacy.OverlayTextOpacity, gotLegacy.OverlayBgOpacity)
	}
}

func TestLoadCorruptJSONReturnsDefaultsAndError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{not valid json"), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	got, err := LoadFrom(path)
	if err == nil {
		t.Fatalf("expected error on corrupt JSON")
	}
	if got != DefaultSettings() {
		t.Fatalf("expected defaults on corrupt JSON, got %+v", got)
	}
}
