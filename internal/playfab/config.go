package playfab

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

// DefaultTitleID is the production PlayFab Title ID for Granblue Fantasy: Relink (2.0.x).
const DefaultTitleID = "142F31"

const (
	configHost    = "conf-f3btg-relink.granbluefantasy.jp"
	configHMACKey = "fksheryrms"
	configMessage = "config-relink-live-p"
	configAEADKey = "kdfg8kojildksuie23jsdfg8fg7klsdx"
)

type remoteConfig struct {
	PlayfabTitleID string `json:"PlayfabTitleId"`
}

// ConfigBlobURL computes the live production remote config URL for GBFR.
func ConfigBlobURL() string {
	mac := hmac.New(sha256.New, []byte(configHMACKey))
	mac.Write([]byte(configMessage))
	digest := hex.EncodeToString(mac.Sum(nil))
	return fmt.Sprintf("https://%s/dat/config/%s.blob", configHost, digest)
}

// DecryptConfigBlob decodes and decrypts a base64 ChaCha20-Poly1305 config blob.
func DecryptConfigBlob(b64Body []byte) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b64Body)))
	if err != nil {
		return "", fmt.Errorf("base64 decode config blob: %w", err)
	}
	if len(raw) < chacha20poly1305.NonceSize+chacha20poly1305.Overhead {
		return "", fmt.Errorf("config blob too short (%d bytes)", len(raw))
	}
	aead, err := chacha20poly1305.New([]byte(configAEADKey))
	if err != nil {
		return "", err
	}
	nonce := raw[:chacha20poly1305.NonceSize]
	ct := raw[chacha20poly1305.NonceSize:]
	pt, err := aead.Open(nil, nonce, ct, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt config blob: %w", err)
	}
	var cfg remoteConfig
	if err := json.Unmarshal(pt, &cfg); err != nil {
		return "", fmt.Errorf("parse config json: %w", err)
	}
	id := strings.TrimSpace(cfg.PlayfabTitleID)
	if id == "" {
		return "", fmt.Errorf("empty PlayfabTitleId in config")
	}
	return id, nil
}

// FetchProductionTitleID queries the official GBFR config CDN for the current
// PlayFab Title ID and falls back to DefaultTitleID on error.
func FetchProductionTitleID(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ConfigBlobURL(), nil)
	if err != nil {
		return DefaultTitleID
	}
	req.Header.Set("User-Agent", "GBFR-LobbyBrowser/1.0")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return DefaultTitleID
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return DefaultTitleID
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return DefaultTitleID
	}
	if id, err := DecryptConfigBlob(body); err == nil && id != "" {
		return id
	}
	return DefaultTitleID
}
