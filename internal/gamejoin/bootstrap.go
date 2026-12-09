package gamejoin

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// BridgeSignatureMarker is an exported symbol string unique to gbfr_join_bridge / xinput9_1_0.dll.
const BridgeSignatureMarker = "GbfrJoinSession"

// DeployProxyDLL installs or updates <gameDir>/xinput9_1_0.dll with dllBytes.
// It is idempotent by SHA-256, preserves unrelated third-party xinput9_1_0.dll files once as
// xinput9_1_0.dll.user.bak, and handles NTFS rename-away (.old) if an older build is mapped.
func DeployProxyDLL(gameDir string, dllBytes []byte) error {
	gameDir = strings.TrimSpace(gameDir)
	if gameDir == "" {
		return errors.New("empty game directory")
	}
	if len(dllBytes) == 0 {
		return errors.New("empty companion DLL payload")
	}

	target := filepath.Join(gameDir, "xinput9_1_0.dll")
	oldPath := target + ".old"
	_ = os.Remove(oldPath)

	wantHash := sha256.Sum256(dllBytes)
	if existing, err := os.ReadFile(target); err == nil {
		if sha256.Sum256(existing) == wantHash {
			return nil
		}
		if !bytes.Contains(existing, []byte(BridgeSignatureMarker)) {
			bakPath := target + ".user.bak"
			if _, statErr := os.Stat(bakPath); os.IsNotExist(statErr) {
				_ = os.WriteFile(bakPath, existing, 0o644)
			}
		}
	}

	tmpPath := filepath.Join(gameDir, ".xinput9_1_0.dll.tmp")
	if err := os.WriteFile(tmpPath, dllBytes, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		// On Windows NTFS a mapped DLL cannot be overwritten, but it can be renamed away
		// so the freshly written DLL takes effect on the next game launch.
		_ = os.Remove(oldPath)
		if renErr := os.Rename(target, oldPath); renErr == nil {
			if err2 := os.Rename(tmpPath, target); err2 == nil {
				return nil
			}
		}
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func sanitizeBuildVer(buildVer string) string {
	buildVer = strings.TrimSpace(buildVer)
	if buildVer == "" {
		return "embedded"
	}
	var b strings.Builder
	for _, r := range buildVer {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "embedded"
	}
	return b.String()
}

// StageRuntimeBridgeDLL extracts dllBytes to <baseDir>/gbfr-lobby-browser/bridge/gbfr_join_bridge_<ver>.dll
// using a distinct module filename so LoadLibraryW never collides with System32\xinput9_1_0.dll.
func StageRuntimeBridgeDLL(baseDir string, dllBytes []byte, buildVer string) (string, error) {
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		return "", errors.New("empty cache directory")
	}
	if len(dllBytes) == 0 {
		return "", errors.New("empty companion DLL payload")
	}

	dir := filepath.Join(baseDir, "gbfr-lobby-browser", "bridge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(dir, fmt.Sprintf("gbfr_join_bridge_%s.dll", sanitizeBuildVer(buildVer)))
	wantHash := sha256.Sum256(dllBytes)
	if existing, err := os.ReadFile(target); err == nil && sha256.Sum256(existing) == wantHash {
		return target, nil
	}

	tmpPath := target + ".tmp"
	if err := os.WriteFile(tmpPath, dllBytes, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		// If the staged DLL is already mapped in the running game with matching name, keep using it.
		if _, statErr := os.Stat(target); statErr == nil {
			return target, nil
		}
		return "", err
	}
	return target, nil
}

// isSystemXInputPath reports whether modPath points to Windows' built-in System32/SysWOW64 xinput9_1_0.dll.
func isSystemXInputPath(modPath string) bool {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(modPath), "/", `\`))
	return strings.Contains(norm, `\windows\system32\`) || strings.Contains(norm, `\windows\syswow64\`)
}
