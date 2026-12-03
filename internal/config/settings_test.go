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
	if def.FontSize != 13 || def.OverlayEnabled || def.OverlayOpacity != 0.85 || def.OverlayWidth != 440 || def.OverlayHeight != 260 {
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
				FontSize:       5,
				OverlayEnabled: true,
				OverlayOpacity: 0.05,
				OverlayWidth:   120,
				OverlayHeight:  90,
			},
			want: Settings{
				FontSize:       10,
				OverlayEnabled: true,
				OverlayOpacity: 0.25,
				OverlayWidth:   320,
				OverlayHeight:  160,
			},
		},
		{
			name: "above_maximums",
			in: Settings{
				FontSize:       42,
				OverlayEnabled: true,
				OverlayOpacity: 1.9,
				OverlayWidth:   800,
				OverlayHeight:  600,
			},
			want: Settings{
				FontSize:       22,
				OverlayEnabled: true,
				OverlayOpacity: 1.0,
				OverlayWidth:   800,
				OverlayHeight:  600,
			},
		},
		{
			name: "nan_and_inf_fallback",
			in: Settings{
				FontSize:       math.NaN(),
				OverlayOpacity: math.Inf(1),
				OverlayWidth:   -10,
				OverlayHeight:  -20,
			},
			want: Settings{
				FontSize:       13,
				OverlayOpacity: 0.85,
				OverlayWidth:   320,
				OverlayHeight:  160,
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
		FontSize:       17,
		OverlayEnabled: true,
		OverlayOpacity: 0.65,
		OverlayWidth:   520,
		OverlayHeight:  310,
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

	// Overwrite with out-of-range values and verify clamped persistence.
	if err := SaveTo(path, Settings{FontSize: 99, OverlayOpacity: 0.1, OverlayWidth: 200, OverlayHeight: 100}); err != nil {
		t.Fatalf("SaveTo overwrite failed: %v", err)
	}
	got2, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom after overwrite failed: %v", err)
	}
	if got2.FontSize != 22 || got2.OverlayOpacity != 0.25 || got2.OverlayWidth != 320 || got2.OverlayHeight != 160 {
		t.Fatalf("expected clamped settings on reload, got %+v", got2)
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
