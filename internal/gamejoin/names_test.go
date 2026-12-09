package gamejoin

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPartyPeerSlotDefaultUnmarshal(t *testing.T) {
	// Older 2026-12-09.1/.2 DLLs omit "slot" -> must decode as -1 (not 0).
	var pOld PartyPeer
	if err := json.Unmarshal([]byte(`{"entity_id":"ABC","name":"OldPeer","unique_id":2,"rtt_ms":40}`), &pOld); err != nil {
		t.Fatalf("unmarshal old peer failed: %v", err)
	}
	if pOld.Slot != -1 {
		t.Fatalf("omitted slot decoded as %d, want -1", pOld.Slot)
	}

	// Explicit null "slot" -> must also decode as -1.
	var pNull PartyPeer
	if err := json.Unmarshal([]byte(`{"entity_id":"ABC","slot":null}`), &pNull); err != nil {
		t.Fatalf("unmarshal null slot failed: %v", err)
	}
	if pNull.Slot != -1 {
		t.Fatalf("null slot decoded as %d, want -1", pNull.Slot)
	}

	// Explicit slot 0 + new Phase-3 fields -> must decode as 0!
	var pZero PartyPeer
	raw := `{"local":false,"leader":true,"slot":0,"entity_id":"0E64FA7ED7746799","name":"团长","in_game_name":"团长","platform_name":"gran_ns2","platform":"Switch 2","unique_id":2,"rtt_ms":35,"connection_state":"connected","is_relay":false,"connection_type":"direct"}`
	if err := json.Unmarshal([]byte(raw), &pZero); err != nil {
		t.Fatalf("unmarshal new peer failed: %v", err)
	}
	if pZero.Slot != 0 || !pZero.Leader || pZero.InGameName != "团长" || pZero.PlatformName != "gran_ns2" || pZero.Platform != "Switch 2" {
		t.Fatalf("unexpected decoded peer: %+v", pZero)
	}
}

func makeTestMSVCStringSSO(s string) []byte {
	buf := make([]byte, 0x20)
	copy(buf[:15], s)
	binary.LittleEndian.PutUint64(buf[0x10:0x18], uint64(len(s)))
	binary.LittleEndian.PutUint64(buf[0x18:0x20], 0x0F)
	return buf
}

func makeTestMSVCStringHeap(ptr uint64, length uint64) []byte {
	buf := make([]byte, 0x20)
	binary.LittleEndian.PutUint64(buf[0x00:0x08], ptr)
	binary.LittleEndian.PutUint64(buf[0x10:0x18], length)
	binary.LittleEndian.PutUint64(buf[0x18:0x20], 0x2F)
	return buf
}

func TestParseMSVCStringAndLobbyMember(t *testing.T) {
	heap := map[uintptr][]byte{
		0x20001000: []byte("0E64FA7ED7746799"),
		0x20002000: []byte("LongSwitch2PlayerName"),
	}
	readHeap := func(addr uintptr, size uint64) ([]byte, error) {
		b, ok := heap[addr]
		if !ok {
			return nil, fmt.Errorf("missing heap addr 0x%x", addr)
		}
		return b, nil
	}

	if got := parseMSVCString(makeTestMSVCStringSSO("苦瓜"), readHeap); got != "苦瓜" {
		t.Fatalf("SSO parse = %q, want 苦瓜", got)
	}
	if got := parseMSVCString(makeTestMSVCStringHeap(0x20002000, uint64(len("LongSwitch2PlayerName"))), readHeap); got != "LongSwitch2PlayerName" {
		t.Fatalf("heap parse = %q", got)
	}
	if got := cleanGameNickname([]byte("bad\x01name")); got != "" {
		t.Fatalf("expected control char rejected, got %q", got)
	}

	// Build 0x60 LobbyPlayFab member entry for Switch 2 host (platformID = 5).
	raw := make([]byte, 0x60)
	raw[0x01] = 0 // IsLocal
	raw[0x02] = 1 // IsOwner
	copy(raw[0x08:0x28], makeTestMSVCStringHeap(0x20001000, 16))
	binary.LittleEndian.PutUint32(raw[0x28:0x2C], 2) // slot 2
	binary.LittleEndian.PutUint32(raw[0x2C:0x30], 1) // joinSeq 1
	binary.LittleEndian.PutUint32(raw[0x30:0x34], 5) // Switch 2
	binary.LittleEndian.PutUint64(raw[0x38:0x40], 76561198000000001)
	copy(raw[0x40:0x60], makeTestMSVCStringSSO("ns2_host"))

	m, ok := parseLobbyMember(raw, 0x28, readHeap)
	if !ok {
		t.Fatalf("parseLobbyMember returned !ok")
	}
	if m.EntityID != "E64FA7ED7746799" || m.Slot != 2 || m.JoinSeq != 1 || m.Platform != "Switch 2" ||
		m.PlatformName != "ns2_host" || !m.IsOwner || m.IsLocal {
		t.Fatalf("unexpected LobbyMember: %+v", m)
	}

	// Unsynced zeroed platformID=0 with zero account & empty name must leave Platform empty (not "Windows").
	rawZero := make([]byte, 0x60)
	copy(rawZero[0x08:0x28], makeTestMSVCStringSSO("AABBCCDD"))
	binary.LittleEndian.PutUint32(rawZero[0x28:0x2C], 0)
	binary.LittleEndian.PutUint32(rawZero[0x30:0x34], 0)
	mZero, ok := parseLobbyMember(rawZero, 0x28, readHeap)
	if !ok || mZero.Platform != "" {
		t.Fatalf("unsynced zero platform must stay empty, got ok=%v member=%+v", ok, mZero)
	}

	// Explicit Windows platformID=0 with valid account -> "Windows".
	binary.LittleEndian.PutUint64(rawZero[0x38:0x40], 123456)
	mWin, ok := parseLobbyMember(rawZero, 0x28, readHeap)
	if !ok || mWin.Platform != "Windows" {
		t.Fatalf("explicit Windows platform expected, got ok=%v member=%+v", ok, mWin)
	}
}

func TestIsValidCharaEntryAIFilter(t *testing.T) {
	if isValidCharaEntry(-1, 0x1234, 4, true, 1) {
		t.Fatalf("negative slot must be rejected")
	}
	if isValidCharaEntry(0, 0, 4, true, 1) || isValidCharaEntry(0, charaSentinelID, 4, true, 1) {
		t.Fatalf("zero/sentinel charaID must be rejected")
	}
	if isValidCharaEntry(1, 0x1234, 5, true, 1) {
		t.Fatalf("recordMode==5 (AI companion) must be rejected")
	}
	if isValidCharaEntry(1, 0x1234, 2, true, 0) {
		t.Fatalf("readable offline snapshot with recordMode!=4 must be rejected")
	}
	if !isValidCharaEntry(1, 0x1234, 4, true, 0) {
		t.Fatalf("remote recordMode==4 must be accepted")
	}
	if !isValidCharaEntry(0, 0x1234, 1, true, 1) {
		t.Fatalf("online player must be accepted")
	}
}

func TestResolveMemOffsetsFromSyntheticText(t *testing.T) {
	// Place all 8 AOB patterns into a synthetic .text section and verify exact RVA & struct offset extraction.
	text := make([]byte, 0x2000)
	const textRVA = uint32(0x1000)

	writeSig := func(at int, sig string) {
		pat, _ := parseAOB(sig)
		copy(text[at:], pat)
	}

	// 1. aobLobbyMgrPtr at 0x100, disp at +40 -> target RVA 0x500000
	writeSig(0x100, aobLobbyMgrPtr)
	binary.LittleEndian.PutUint32(text[0x100+40:0x100+44], uint32(int32(0x500000-(textRVA+0x100+44))))

	// 2. aobLobbyOwnerSlotFn at 0x200
	writeSig(0x200, aobLobbyOwnerSlotFn)
	binary.LittleEndian.PutUint32(text[0x200+3:0x200+7], 0x180)
	binary.LittleEndian.PutUint32(text[0x200+10:0x200+14], 0x188)
	text[0x200+41] = 0x60
	text[0x200+50] = 0x28

	// 3. aobSaveRootPtr at 0x300, disp at +3 -> target RVA 0x510000
	writeSig(0x300, aobSaveRootPtr)
	binary.LittleEndian.PutUint32(text[0x300+3:0x300+7], uint32(int32(0x510000-(textRVA+0x300+7))))

	// 4. aobSaveRootTables at 0x400
	writeSig(0x400, aobSaveRootTables)
	binary.LittleEndian.PutUint32(text[0x400+3:0x400+7], 0xDC0)
	binary.LittleEndian.PutUint32(text[0x400+50:0x400+54], 0xD40)

	// 5. aobDeserializeProfile at 0x500
	writeSig(0x500, aobDeserializeProfile)
	binary.LittleEndian.PutUint32(text[0x500+16:0x500+20], 0x34F8)
	binary.LittleEndian.PutUint32(text[0x500+33:0x500+37], 0x3524)
	binary.LittleEndian.PutUint32(text[0x500+45:0x500+49], 0x3528)

	// 6. aobLocalProfilePtr at 0x600, disp at +3 -> target RVA 0x520000
	writeSig(0x600, aobLocalProfilePtr)
	binary.LittleEndian.PutUint32(text[0x600+3:0x600+7], uint32(int32(0x520000-(textRVA+0x600+7))))

	// 7. aobLocalNameCase at 0x700 -> rel32 at +9 jumps to 0x740 containing 48 81 C6 34 04 00 00
	writeSig(0x700, aobLocalNameCase)
	binary.LittleEndian.PutUint32(text[0x700+9:0x700+13], uint32(int32(0x740-(0x700+13))))
	text[0x740], text[0x741], text[0x742] = 0x48, 0x81, 0xC6
	binary.LittleEndian.PutUint32(text[0x743:0x747], 0x434)

	// 8. aobSBASlotHandles at 0x800, sba disp at +10 -> 0x530000, ent disp at +21 -> 0x540000
	writeSig(0x800, aobSBASlotHandles)
	binary.LittleEndian.PutUint32(text[0x800+10:0x800+14], uint32(int32(0x530000-(textRVA+0x800+14))))
	binary.LittleEndian.PutUint32(text[0x800+21:0x800+25], uint32(int32(0x540000-(textRVA+0x800+25))))

	off := resolveMemOffsetsFromText(text, textRVA)
	if !off.hasLobby || off.lobbyMgrPtrRVA != 0x500000 || off.lobbyVecBegin != 0x180 || off.lobbyMemberStride != 0x60 || off.lobbySlotOff != 0x28 {
		t.Fatalf("unexpected lobby offsets: %+v", off)
	}
	if !off.hasSaveRoot || off.saveRootRVA != 0x510000 || off.onlineTableOff != 0xDC0 || off.activeTableOff != 0xD40 ||
		off.charaNameOff != 0x34F8 || off.charaSlotOff != 0x3524 || off.charaIDOff != 0x3528 {
		t.Fatalf("unexpected saveRoot offsets: %+v", off)
	}
	if !off.hasLocalProfile || off.localProfilePtrRVA != 0x520000 || off.localNameOff != 0x434 {
		t.Fatalf("unexpected localProfile offsets: %+v", off)
	}
	if !off.hasSBA || off.sbaSlotHandlesRVA != 0x530000 || off.entityTableRVA != 0x540000 {
		t.Fatalf("unexpected SBA offsets: %+v", off)
	}
}

func TestGetPartyStatusMemoryEnrichmentAndIdentityCache(t *testing.T) {
	// Simulate an older 2026-12-09.2 DLL that omits "slot", "leader", and "in_game_name",
	// and has 3 Party endpoints while a 4th Switch 2 member is still connecting in LobbyPlayFab.
	var partyJSON string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/party" {
			_, _ = w.Write([]byte(partyJSON))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	memSnap := memoryNameSnapshot{
		PID:             1234,
		LocalInGameName: "苦瓜",
		SlotInGameNames: map[int]string{
			0: "团长大人",
			1: "苦瓜",
			2: "伊欧",
			3: "老男人",
		},
		LobbyMembers: []memoryLobbyMember{
			{EntityID: "E64FA7ED7746799", Slot: 0, JoinSeq: 1, Platform: "PS5", PlatformName: "host_psn", IsOwner: true},
			{EntityID: "LOCAL111122223333", Slot: 1, JoinSeq: 2, Platform: "Steam", PlatformName: "kugua_steam", IsLocal: true},
			{EntityID: "BBBB222233334444", Slot: 2, JoinSeq: 3, Platform: "Steam", PlatformName: "io_steam"},
			{EntityID: "CCCC333344445555", Slot: 3, JoinSeq: 4, Platform: "Switch 2", PlatformName: "eugen_ns2"},
		},
	}
	c.memSnapshotFn = func() memoryNameSnapshot { return memSnap }

	// Note: Party returns 16-char zero-padded "0E64FA7ED7746799" while LobbyPlayFab has 15-char "E64FA7ED7746799".
	partyJSON = `{
		"ok": true, "party_hooked": true, "in_network": true, "connection_state": "connected",
		"region": "japanwest", "relay_rtt_ms": 38, "local_entity_id": "LOCAL111122223333",
		"peers": [
			{"local": true,  "entity_id": "LOCAL111122223333", "name": "", "unique_id": 1, "rtt_ms": -1, "connection_state": "connecting", "is_relay": false, "connection_type": "unknown"},
			{"local": false, "entity_id": "0E64FA7ED7746799",  "name": "", "unique_id": 2, "rtt_ms": 44, "connection_state": "connected",  "is_relay": false, "connection_type": "direct"},
			{"local": false, "entity_id": "BBBB222233334444",  "name": "", "unique_id": 3, "rtt_ms": 62, "connection_state": "connected",  "is_relay": true,  "connection_type": "relay"}
		]
	}`

	st, err := c.GetPartyStatus(context.Background())
	if err != nil {
		t.Fatalf("GetPartyStatus failed: %v", err)
	}
	if len(st.Peers) != 4 {
		t.Fatalf("expected 4 peers after merging connecting Switch 2 member, got %d: %+v", len(st.Peers), st.Peers)
	}

	byNorm := map[string]PartyPeer{}
	for _, p := range st.Peers {
		byNorm[normalizeEntityID(p.EntityID)] = p
	}
	host := byNorm["E64FA7ED7746799"]
	if !host.Leader || host.Slot != 0 || host.InGameName != "团长大人" || host.Platform != "PS5" || host.PlatformName != "host_psn" {
		t.Fatalf("unexpected enriched host peer: %+v", host)
	}
	loc := byNorm["LOCAL111122223333"]
	if !loc.Local || loc.Slot != 1 || loc.InGameName != "苦瓜" || loc.Platform != "Steam" {
		t.Fatalf("unexpected enriched local peer: %+v", loc)
	}
	ns2 := byNorm["CCCC333344445555"]
	if ns2.Slot != 3 || ns2.InGameName != "老男人" || ns2.Platform != "Switch 2" || ns2.ConnectionState != "connecting" || ns2.UniqueID != 0 {
		t.Fatalf("unexpected merged connecting Switch 2 peer: %+v", ns2)
	}

	// Simulate Quest -> Town transition: SaveRoot & LobbyPlayFab momentarily return empty snapshot.
	// The 10-minute EntityID identity cache must restore every teammate's in-game name & platform!
	c.memSnapshotFn = func() memoryNameSnapshot { return memoryNameSnapshot{} }
	st2, err := c.GetPartyStatus(context.Background())
	if err != nil {
		t.Fatalf("GetPartyStatus after transition failed: %v", err)
	}
	for _, p := range st2.Peers {
		if p.InGameName == "" || p.Platform == "" {
			t.Fatalf("expected identity cache to preserve name & platform across transition, got %+v", p)
		}
	}
}

func TestPeerIdentityCacheTTLAndLRU(t *testing.T) {
	cache := newPeerIdentityCache()
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	// Insert 65 distinct entities to verify max 64 LRU eviction.
	for i := 0; i < 65; i++ {
		cache.applyAndRemember([]PartyPeer{
			{EntityID: fmt.Sprintf("E%04d", i), InGameName: fmt.Sprintf("P%d", i), Platform: "Steam"},
		}, t0.Add(time.Duration(i)*time.Second))
	}
	if len(cache.entries) != peerIdentityMaxSize {
		t.Fatalf("cache size = %d, want %d", len(cache.entries), peerIdentityMaxSize)
	}
	if _, ok := cache.entries["E0000"]; ok {
		t.Fatalf("expected oldest entry E0000 to be evicted")
	}

	// Advance past 10-minute TTL -> entries expire cleanly.
	got := cache.applyAndRemember([]PartyPeer{
		{EntityID: "E0064"},
	}, t0.Add(peerIdentityTTL+2*time.Minute))
	if got[0].InGameName != "" {
		t.Fatalf("expected expired cache entry not to restore name, got %q", got[0].InGameName)
	}
}

func TestEnrichPeersOutOfOrderJoinSeqHostFallback(t *testing.T) {
	// When IsOwner is false on all members, the member with the smallest positive
	// JoinSeq must win even when appearing after a member with a larger JoinSeq.
	peers := []PartyPeer{
		{EntityID: "LATER3333", Slot: -1, UniqueID: 2},
		{EntityID: "FIRST1111", Slot: -1, UniqueID: 3},
	}
	mem := memoryNameSnapshot{
		LobbyMembers: []memoryLobbyMember{
			{EntityID: "LATER3333", Slot: 1, JoinSeq: 3, IsOwner: false},
			{EntityID: "FIRST1111", Slot: 0, JoinSeq: 1, IsOwner: false},
		},
		SlotInGameNames: map[int]string{
			0: "EarliestHost",
			1: "LaterGuest",
		},
	}
	enriched := enrichPeersFromMemory(peers, "", mem)
	if enriched[0].Leader {
		t.Fatalf("expected JoinSeq=3 peer not to be marked Leader: %+v", enriched[0])
	}
	if !enriched[1].Leader || enriched[1].InGameName != "EarliestHost" {
		t.Fatalf("expected JoinSeq=1 peer to be marked Leader with in-game name, got %+v", enriched[1])
	}
}
