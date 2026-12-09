package gamejoin

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDeployProxyDLLAndStageRuntimeDLL(t *testing.T) {
	dir := t.TempDir()
	payloadV1 := []byte("MZ-fake-v1-" + BridgeSignatureMarker + "-payload")
	payloadV2 := []byte("MZ-fake-v2-" + BridgeSignatureMarker + "-payload-upgraded")

	// 1. Fresh deploy creates xinput9_1_0.dll and cleans stale .old file.
	staleOld := filepath.Join(dir, "xinput9_1_0.dll.old")
	if err := os.WriteFile(staleOld, []byte("stale"), 0o644); err != nil {
		t.Fatalf("write stale .old: %v", err)
	}
	if err := DeployProxyDLL(dir, payloadV1); err != nil {
		t.Fatalf("fresh DeployProxyDLL failed: %v", err)
	}
	target := filepath.Join(dir, "xinput9_1_0.dll")
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, payloadV1) {
		t.Fatalf("unexpected deployed bytes: err=%v len=%d", err, len(got))
	}
	if _, err := os.Stat(staleOld); !os.IsNotExist(err) {
		t.Fatalf("expected stale .old file to be removed")
	}
	if _, err := os.Stat(target + ".user.bak"); !os.IsNotExist(err) {
		t.Fatalf("fresh deploy must not create .user.bak")
	}

	// 2. Idempotent repeat deploy leaves file untouched.
	if err := DeployProxyDLL(dir, payloadV1); err != nil {
		t.Fatalf("idempotent DeployProxyDLL failed: %v", err)
	}

	// 3. Upgrading our own older DLL replaces without creating .user.bak.
	if err := DeployProxyDLL(dir, payloadV2); err != nil {
		t.Fatalf("upgrade DeployProxyDLL failed: %v", err)
	}
	got, err = os.ReadFile(target)
	if err != nil || !bytes.Equal(got, payloadV2) {
		t.Fatalf("expected upgraded payloadV2, got %q err=%v", string(got), err)
	}
	if _, err := os.Stat(target + ".user.bak"); !os.IsNotExist(err) {
		t.Fatalf("upgrading own bridge DLL must not create .user.bak")
	}

	// 4. Replacing an unknown third-party xinput9_1_0.dll backs it up once to .user.bak.
	thirdParty := []byte("MZ-third-party-mod-without-our-marker")
	if err := os.WriteFile(target, thirdParty, 0o644); err != nil {
		t.Fatalf("write third-party dll: %v", err)
	}
	if err := DeployProxyDLL(dir, payloadV1); err != nil {
		t.Fatalf("DeployProxyDLL over third-party failed: %v", err)
	}
	bakBytes, err := os.ReadFile(target + ".user.bak")
	if err != nil || !bytes.Equal(bakBytes, thirdParty) {
		t.Fatalf("expected .user.bak to preserve third-party DLL, err=%v", err)
	}

	// Subsequent overwrite of another non-marker file must not clobber existing .user.bak.
	if err := os.WriteFile(target, []byte("other-third-party"), 0o644); err != nil {
		t.Fatalf("write other third-party dll: %v", err)
	}
	if err := DeployProxyDLL(dir, payloadV2); err != nil {
		t.Fatalf("second DeployProxyDLL failed: %v", err)
	}
	bakBytes, err = os.ReadFile(target + ".user.bak")
	if err != nil || !bytes.Equal(bakBytes, thirdParty) {
		t.Fatalf("expected original .user.bak to remain intact, got %q", string(bakBytes))
	}

	// 5. StageRuntimeBridgeDLL writes versioned DLL and is idempotent.
	cacheBase := t.TempDir()
	stagedPath, err := StageRuntimeBridgeDLL(cacheBase, payloadV2, "2026-12-09.3")
	if err != nil {
		t.Fatalf("StageRuntimeBridgeDLL failed: %v", err)
	}
	if filepath.Base(stagedPath) != "gbfr_join_bridge_2026-12-09.3.dll" {
		t.Fatalf("unexpected staged filename: %s", stagedPath)
	}
	stagedBytes, err := os.ReadFile(stagedPath)
	if err != nil || !bytes.Equal(stagedBytes, payloadV2) {
		t.Fatalf("unexpected staged DLL bytes: err=%v", err)
	}
	stagedPath2, err := StageRuntimeBridgeDLL(cacheBase, payloadV2, "2026-12-09.3")
	if err != nil || stagedPath2 != stagedPath {
		t.Fatalf("second StageRuntimeBridgeDLL mismatch: %q vs %q err=%v", stagedPath2, stagedPath, err)
	}
}

func TestIsSystemXInputPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{`C:\WINDOWS\SYSTEM32\XINPUT9_1_0.dll`, true},
		{`c:/Windows/SysWOW64/xinput9_1_0.dll`, true},
		{`E:\SteamLibrary\steamapps\common\Granblue Fantasy Relink\xinput9_1_0.dll`, false},
		{`C:\Users\me\AppData\Local\gbfr-lobby-browser\bridge\gbfr_join_bridge_2026-12-09.3.dll`, false},
	}
	for _, tc := range cases {
		if got := isSystemXInputPath(tc.path); got != tc.want {
			t.Errorf("isSystemXInputPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}
