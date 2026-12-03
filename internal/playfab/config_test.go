package playfab

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"testing"

	"golang.org/x/crypto/chacha20poly1305"
)

func TestDecryptConfigBlob(t *testing.T) {
	aead, err := chacha20poly1305.New([]byte(configAEADKey))
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, chacha20poly1305.NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	pt := []byte(`{"PlayfabTitleId":"142F31","GameapiUrl":"https://gameapi-relink-er.granbluefantasy.jp"}`)
	sealed := aead.Seal(nonce, nonce, pt, nil)
	b64 := []byte(base64.StdEncoding.EncodeToString(sealed))

	id, err := DecryptConfigBlob(b64)
	if err != nil {
		t.Fatalf("DecryptConfigBlob failed: %v", err)
	}
	if id != "142F31" {
		t.Fatalf("got TitleID %q, want 142F31", id)
	}
}

func TestParseRawLobby(t *testing.T) {
	raw := rawLobby{
		LobbyID:        "0e488a49-c8c0-41b2-aa7c-0566360466af.r-20260323",
		MaxPlayers:     4,
		CurrentPlayers: 2,
		MembershipLock: "Unlocked",
		SearchData: map[string]string{
			"number_key1":  "1",
			"number_key9":  "1",
			"number_key12": "4223776",
			"number_key13": "100",
			"number_key15": "34500",
			"number_key22": "0",
			"string_key2":  "C7J1P676GJEQAMKL",
			"string_key3":  "5555555555",
			"string_key5":  `{"leader_name":"Gran","leader_platform":3,"leader_platform_account_id":"123","leader_platform_user_name":"gran_psn","lobby_password":"5555555555"}`,
			"string_key6":  `{"quest_rank":7,"strength":34500,"region":1}`,
		},
	}

	lb := ParseRawLobby(raw)
	if lb.SessionID != "C7J1P676GJEQAMKL" {
		t.Fatalf("SessionID = %q", lb.SessionID)
	}
	if lb.HasPassword || lb.IsLocked || lb.InProgress {
		t.Fatalf("expected open public lobby, got pw=%v locked=%v inProg=%v", lb.HasPassword, lb.IsLocked, lb.InProgress)
	}
	if !lb.IsQuestMatch || lb.QuestHex != "407320" {
		t.Fatalf("unexpected quest match %v %q", lb.IsQuestMatch, lb.QuestHex)
	}
	if lb.PlatformLabel != "PS5" || lb.RegionLabel != "日本" {
		t.Fatalf("unexpected platform/region: %q / %q", lb.PlatformLabel, lb.RegionLabel)
	}
	if _, err := json.Marshal(lb); err != nil {
		t.Fatal(err)
	}
}
