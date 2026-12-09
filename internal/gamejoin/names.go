package gamejoin

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	memResolveRetryWait = 5 * time.Second
	charaSentinelID     = uint32(0x887AE0B0)
	maxUserPtr          = uint64(0x00007FFFFFFFFFFF)
	minUserPtr          = uint64(0x0000000000010000)

	peerIdentityTTL     = 10 * time.Minute
	peerIdentityMaxSize = 64
)

// Deterministic AOB signatures (each has a unique match in granblue_fantasy_relink.exe .text).
const (
	aobLobbyMgrPtr        = "8B 41 04 BE FF FF FF FF 83 F8 03 0F 85 ?? ?? ?? ?? 48 89 CF 48 8B 81 80 04 00 00 48 85 C0 74 ?? 80 38 00 74 ?? 48 8B 05 ?? ?? ?? ?? 48 8B 40 18 48 85 C0 74 ?? 48 8B 48 68 48 8B 01 FF 90 10 01 00 00"
	aobLobbyOwnerSlotFn   = "48 8B 91 ?? ?? 00 00 48 8B 89 ?? ?? 00 00 B8 FF FF FF FF 48 39 CA 74 17 0F 1F 84 00 00 00 00 00 80 7A 02 00 75 0A 48 83 C2 ?? 48 39 CA 75 F1 C3 8B 42 ?? C3"
	aobSaveRootPtr        = "48 8B 0D ?? ?? ?? ?? 48 8D 54 24 64 E8 ?? ?? ?? ?? 48 8B 0D ?? ?? ?? ?? 8B 94 24 18 03 00 00 E8"
	aobSaveRootTables     = "49 8D B5 ?? ?? 00 00 49 83 BD ?? ?? 00 00 00 75 25 49 83 BD ?? ?? 00 00 00 75 1B 49 83 BD ?? ?? 00 00 00 75 11 49 83 BD ?? ?? 00 00 00 75 07 49 8D B5 ?? ?? 00 00"
	aobDeserializeProfile = "48 89 D6 48 89 CF 48 8D 91 DA 02 00 00 48 8D 8E ?? ?? 00 00 E8 ?? ?? ?? ?? 8B 87 B4 02 00 00 89 86 ?? ?? 00 00 8B 87 B8 02 00 00 89 86 ?? ?? 00 00"
	aobLocalProfilePtr    = "48 8B 0D ?? ?? ?? ?? 48 8D 55 D8 41 B8 F8 2F 27 13 E8"
	aobLocalNameCase      = "41 81 F8 F8 2F 27 13 0F 84 ?? ?? ?? ?? 41 81 F8 20 E9 68 15 0F 85 ?? ?? ?? ?? 31 C0 80 7E"
	aobSBASlotHandles     = "C7 44 24 24 FF FF FF FF 8B 05 ?? ?? ?? ?? 85 C0 74 ?? 48 8B 15 ?? ?? ?? ?? 4C 8B 05 ?? ?? ?? ?? 48 8B 0D ?? ?? ?? ?? FF C8"
)

// memoryLobbyMember represents one member entry decoded from LobbyPlayFab's member vector.
type memoryLobbyMember struct {
	EntityID        string
	Slot            int
	JoinSeq         int
	Platform        string
	PlatformAccount string
	PlatformName    string
	IsLocal         bool
	IsOwner         bool
}

// memoryNameSnapshot holds the result of a deterministic direct-memory read from GBFR.
type memoryNameSnapshot struct {
	PID             uint32
	LobbyMembers    []memoryLobbyMember
	SlotInGameNames map[int]string
	LocalInGameName string
	Err             string
}

type gameMemOffsets struct {
	hasLobby          bool
	lobbyMgrPtrRVA    uint32
	lobbyVecBegin     uint32
	lobbyVecEnd       uint32
	lobbyMemberStride uint32
	lobbySlotOff      uint32

	hasSaveRoot    bool
	saveRootRVA    uint32
	onlineTableOff uint32
	activeTableOff uint32
	charaNameOff   uint32
	charaSlotOff   uint32
	charaIDOff     uint32

	hasLocalProfile    bool
	localProfilePtrRVA uint32
	localNameOff       uint32

	hasSBA            bool
	sbaSlotHandlesRVA uint32
	entityTableRVA    uint32
}

func normalizeEntityID(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	trimmed := strings.TrimLeft(s, "0")
	if trimmed == "" {
		return "0"
	}
	return trimmed
}

func memoryPlatformLabel(id int) string {
	switch id {
	case 0:
		return "Windows"
	case 1:
		return "Steam"
	case 2:
		return "PS4"
	case 3:
		return "PS5"
	case 4:
		return "Xbox"
	case 5:
		return "Switch 2"
	default:
		return ""
	}
}

func parseAOB(sig string) ([]byte, []byte) {
	fields := strings.Fields(sig)
	pattern := make([]byte, len(fields))
	mask := make([]byte, len(fields))
	for i, token := range fields {
		if token == "?" || token == "??" {
			mask[i] = 0x00
			continue
		}
		v, err := strconv.ParseUint(token, 16, 8)
		if err != nil {
			mask[i] = 0x00
			continue
		}
		pattern[i] = byte(v)
		mask[i] = 0xFF
	}
	return pattern, mask
}

// findAOBUnique finds pattern/mask in data, returning (offset, true) only on a single unique match.
func findAOBUnique(data, pattern, mask []byte) (int, bool) {
	pLen := len(pattern)
	if pLen == 0 || len(mask) != pLen || len(data) < pLen {
		return -1, false
	}
	anchorIdx := -1
	for i := 0; i < pLen; i++ {
		if mask[i] == 0xFF {
			anchorIdx = i
			break
		}
	}
	if anchorIdx < 0 {
		return -1, false
	}
	anchorByte := pattern[anchorIdx]
	found := -1
	limit := len(data) - pLen
	pos := 0
	for pos <= limit {
		rel := bytes.IndexByte(data[pos+anchorIdx:limit+anchorIdx+1], anchorByte)
		if rel < 0 {
			break
		}
		idx := pos + rel
		matched := true
		for j := 0; j < pLen; j++ {
			if mask[j] == 0xFF && data[idx+j] != pattern[j] {
				matched = false
				break
			}
		}
		if matched {
			if found >= 0 {
				return -1, false
			}
			found = idx
		}
		pos = idx + 1
	}
	if found < 0 {
		return -1, false
	}
	return found, true
}

func resolveRIPRelRVA(text []byte, textRVA uint32, matchOff, dispOff int) (uint32, bool) {
	if matchOff < 0 || dispOff < 0 || matchOff+dispOff+4 > len(text) {
		return 0, false
	}
	disp := int32(binary.LittleEndian.Uint32(text[matchOff+dispOff : matchOff+dispOff+4]))
	target := int64(textRVA) + int64(matchOff) + int64(dispOff) + 4 + int64(disp)
	if target <= 0 || target > 0x7FFFFFFF {
		return 0, false
	}
	return uint32(target), true
}

func resolveMemOffsetsFromText(text []byte, textRVA uint32) gameMemOffsets {
	offsets := gameMemOffsets{
		lobbyVecBegin:     0x180,
		lobbyVecEnd:       0x188,
		lobbyMemberStride: 0x60,
		lobbySlotOff:      0x28,
		onlineTableOff:    0xDC0,
		activeTableOff:    0xD40,
		charaNameOff:      0x34F8,
		charaSlotOff:      0x3524,
		charaIDOff:        0x3528,
		localNameOff:      0x434,
	}

	if pat, mask := parseAOB(aobLobbyMgrPtr); len(pat) > 0 {
		if off, ok := findAOBUnique(text, pat, mask); ok {
			if rva, ok := resolveRIPRelRVA(text, textRVA, off, 40); ok {
				offsets.lobbyMgrPtrRVA = rva
				offsets.hasLobby = true
			}
		}
	}
	if pat, mask := parseAOB(aobLobbyOwnerSlotFn); len(pat) > 0 {
		if off, ok := findAOBUnique(text, pat, mask); ok && off+51 < len(text) {
			vecBegin := binary.LittleEndian.Uint32(text[off+3 : off+7])
			vecEnd := binary.LittleEndian.Uint32(text[off+10 : off+14])
			stride := uint32(text[off+41])
			slotOff := uint32(text[off+50])
			if vecEnd > vecBegin && stride >= 0x60 && slotOff >= 0x20 && slotOff < stride {
				offsets.lobbyVecBegin = vecBegin
				offsets.lobbyVecEnd = vecEnd
				offsets.lobbyMemberStride = stride
				offsets.lobbySlotOff = slotOff
			}
		}
	}

	if pat, mask := parseAOB(aobSaveRootPtr); len(pat) > 0 {
		if off, ok := findAOBUnique(text, pat, mask); ok {
			if rva, ok := resolveRIPRelRVA(text, textRVA, off, 3); ok {
				offsets.saveRootRVA = rva
				offsets.hasSaveRoot = true
			}
		}
	}
	if pat, mask := parseAOB(aobSaveRootTables); len(pat) > 0 {
		if off, ok := findAOBUnique(text, pat, mask); ok && off+54 <= len(text) {
			onlineOff := binary.LittleEndian.Uint32(text[off+3 : off+7])
			activeOff := binary.LittleEndian.Uint32(text[off+50 : off+54])
			if onlineOff > 0 && activeOff > 0 {
				offsets.onlineTableOff = onlineOff
				offsets.activeTableOff = activeOff
			}
		}
	}
	if pat, mask := parseAOB(aobDeserializeProfile); len(pat) > 0 {
		if off, ok := findAOBUnique(text, pat, mask); ok && off+49 <= len(text) {
			nameOff := binary.LittleEndian.Uint32(text[off+16 : off+20])
			slotOff := binary.LittleEndian.Uint32(text[off+33 : off+37])
			idOff := binary.LittleEndian.Uint32(text[off+45 : off+49])
			if nameOff > 0 && slotOff > nameOff && idOff > slotOff {
				offsets.charaNameOff = nameOff
				offsets.charaSlotOff = slotOff
				offsets.charaIDOff = idOff
			}
		}
	}

	if pat, mask := parseAOB(aobLocalProfilePtr); len(pat) > 0 {
		if off, ok := findAOBUnique(text, pat, mask); ok {
			if rva, ok := resolveRIPRelRVA(text, textRVA, off, 3); ok {
				offsets.localProfilePtrRVA = rva
				offsets.hasLocalProfile = true
			}
		}
	}
	if pat, mask := parseAOB(aobLocalNameCase); len(pat) > 0 {
		if off, ok := findAOBUnique(text, pat, mask); ok && off+13 <= len(text) {
			rel := int32(binary.LittleEndian.Uint32(text[off+9 : off+13]))
			target := off + 13 + int(rel)
			if target >= 0 && target+7 <= len(text) &&
				text[target] == 0x48 && text[target+1] == 0x81 && text[target+2] == 0xC6 {
				localOff := binary.LittleEndian.Uint32(text[target+3 : target+7])
				if localOff > 0 && localOff < 0x10000 {
					offsets.localNameOff = localOff
				}
			}
		}
	}

	if pat, mask := parseAOB(aobSBASlotHandles); len(pat) > 0 {
		if off, ok := findAOBUnique(text, pat, mask); ok {
			sbaRVA, ok1 := resolveRIPRelRVA(text, textRVA, off, 10)
			entRVA, ok2 := resolveRIPRelRVA(text, textRVA, off, 21)
			if ok1 && ok2 {
				offsets.sbaSlotHandlesRVA = sbaRVA
				offsets.entityTableRVA = entRVA
				offsets.hasSBA = true
			}
		}
	}

	return offsets
}

func findPETextSection(hdr []byte) (uint32, uint32, bool) {
	if len(hdr) < 0x40 || hdr[0] != 'M' || hdr[1] != 'Z' {
		return 0, 0, false
	}
	peOff := int(binary.LittleEndian.Uint32(hdr[0x3C:0x40]))
	if peOff < 0x40 || peOff+24 > len(hdr) {
		return 0, 0, false
	}
	if hdr[peOff] != 'P' || hdr[peOff+1] != 'E' || hdr[peOff+2] != 0 || hdr[peOff+3] != 0 {
		return 0, 0, false
	}
	numSections := int(binary.LittleEndian.Uint16(hdr[peOff+6 : peOff+8]))
	optHdrSize := int(binary.LittleEndian.Uint16(hdr[peOff+20 : peOff+22]))
	secStart := peOff + 24 + optHdrSize
	if numSections <= 0 || numSections > 64 || secStart < 0 || secStart+numSections*40 > len(hdr) {
		return 0, 0, false
	}
	var fallbackRVA, fallbackSize uint32
	for i := 0; i < numSections; i++ {
		sec := hdr[secStart+i*40 : secStart+(i+1)*40]
		name := string(bytes.TrimRight(sec[0:8], "\x00"))
		vSize := binary.LittleEndian.Uint32(sec[8:12])
		vAddr := binary.LittleEndian.Uint32(sec[12:16])
		rawSize := binary.LittleEndian.Uint32(sec[16:20])
		chars := binary.LittleEndian.Uint32(sec[36:40])
		size := vSize
		if size == 0 {
			size = rawSize
		}
		if size == 0 || vAddr == 0 {
			continue
		}
		if name == ".text" {
			return vAddr, size, true
		}
		if fallbackRVA == 0 && chars&0x20000000 != 0 {
			fallbackRVA = vAddr
			fallbackSize = size
		}
	}
	if fallbackRVA != 0 {
		return fallbackRVA, fallbackSize, true
	}
	return 0, 0, false
}

func isValidUserPtr(addr uint64) bool {
	return addr >= minUserPtr && addr <= maxUserPtr
}

func cleanGameNickname(raw []byte) string {
	if nul := bytes.IndexByte(raw, 0); nul >= 0 {
		raw = raw[:nul]
	}
	if len(raw) == 0 || !utf8.Valid(raw) {
		return ""
	}
	text := strings.TrimSpace(string(raw))
	if text == "" || len(text) > 128 {
		return ""
	}
	for _, r := range text {
		if unicode.IsControl(r) || !unicode.IsPrint(r) {
			return ""
		}
	}
	return text
}

func parseMSVCString(raw []byte, readHeap func(addr uintptr, size uint64) ([]byte, error)) string {
	if len(raw) < 0x20 {
		return ""
	}
	size := binary.LittleEndian.Uint64(raw[0x10:0x18])
	capVal := binary.LittleEndian.Uint64(raw[0x18:0x20])
	if size == 0 || size > 128 || capVal < size || capVal > 4096 {
		return ""
	}
	var data []byte
	if capVal >= 0x10 {
		if readHeap == nil {
			return ""
		}
		ptr := binary.LittleEndian.Uint64(raw[0x00:0x08])
		if !isValidUserPtr(ptr) {
			return ""
		}
		buf, err := readHeap(uintptr(ptr), size)
		if err != nil || uint64(len(buf)) < size {
			return ""
		}
		data = buf[:size]
	} else {
		data = raw[:size]
	}
	return cleanGameNickname(data)
}

func parseLobbyMember(raw []byte, slotOff uint32, readHeap func(addr uintptr, size uint64) ([]byte, error)) (memoryLobbyMember, bool) {
	if len(raw) < 0x60 {
		return memoryLobbyMember{}, false
	}
	entityRaw := parseMSVCString(raw[0x08:0x28], readHeap)
	entityID := normalizeEntityID(entityRaw)
	if entityID == "" {
		return memoryLobbyMember{}, false
	}
	if slotOff < 0x28 || int(slotOff)+4 > len(raw) {
		slotOff = 0x28
	}
	slot := int(int32(binary.LittleEndian.Uint32(raw[slotOff : slotOff+4])))
	if slot < 0 || slot > 7 {
		slot = -1
	}
	joinSeq := int(int32(binary.LittleEndian.Uint32(raw[0x2C:0x30])))
	platformID := int(int32(binary.LittleEndian.Uint32(raw[0x30:0x34])))
	accountNum := binary.LittleEndian.Uint64(raw[0x38:0x40])
	account := ""
	if accountNum != 0 {
		account = strconv.FormatUint(accountNum, 10)
	}
	platformName := parseMSVCString(raw[0x40:0x60], readHeap)
	platform := memoryPlatformLabel(platformID)
	if platformID == 0 && accountNum == 0 && platformName == "" {
		platform = ""
	}

	return memoryLobbyMember{
		EntityID:        entityID,
		Slot:            slot,
		JoinSeq:         joinSeq,
		Platform:        platform,
		PlatformAccount: account,
		PlatformName:    platformName,
		IsLocal:         raw[0x01] != 0,
		IsOwner:         raw[0x02] != 0,
	}, true
}

func isValidCharaEntry(slot int32, charaID uint32, recordMode uint32, snapReadable bool, snapIsOnline uint32) bool {
	if slot < 0 || slot > 3 {
		return false
	}
	if charaID == 0 || charaID == charaSentinelID {
		return false
	}
	// record_mode == 5 marks AI companions carrying the local player's name.
	if recordMode == 5 {
		return false
	}
	// Readable snapshot explicitly marked offline (not remote online record_mode 4) is AI.
	if snapReadable && snapIsOnline == 0 && recordMode != 4 {
		return false
	}
	return true
}

func needsMemoryNameEnrichment(peers []PartyPeer) bool {
	for _, p := range peers {
		if strings.TrimSpace(p.InGameName) == "" || p.Slot < 0 {
			return true
		}
	}
	return false
}

// enrichPeersFromMemory fills missing in-game names, slots, platforms, and host flags
// from a direct-memory snapshot and merges any connecting LobbyPlayFab members not yet in peers.
func enrichPeersFromMemory(peers []PartyPeer, localEntityID string, mem memoryNameSnapshot) []PartyPeer {
	if len(mem.LobbyMembers) == 0 && len(mem.SlotInGameNames) == 0 && strings.TrimSpace(mem.LocalInGameName) == "" {
		return peers
	}

	memByEntity := make(map[string]memoryLobbyMember, len(mem.LobbyMembers))
	ownerEntity := ""
	minJoinEntity := ""
	minJoinSeq := 0
	for _, m := range mem.LobbyMembers {
		key := normalizeEntityID(m.EntityID)
		if key == "" {
			continue
		}
		memByEntity[key] = m
		if m.IsOwner && ownerEntity == "" {
			ownerEntity = key
		}
		if m.JoinSeq > 0 && (minJoinSeq == 0 || m.JoinSeq < minJoinSeq) {
			minJoinSeq = m.JoinSeq
			minJoinEntity = key
		}
	}
	hostEntity := ownerEntity
	if hostEntity == "" {
		hostEntity = minJoinEntity
	}

	localNorm := normalizeEntityID(localEntityID)
	out := make([]PartyPeer, len(peers))
	copy(out, peers)

	seenEntities := make(map[string]bool, len(out)+len(mem.LobbyMembers))
	matchedMemEntity := false
	for i := range out {
		p := &out[i]
		key := normalizeEntityID(p.EntityID)
		if key != "" {
			seenEntities[key] = true
		}
		if mm, ok := memByEntity[key]; ok {
			matchedMemEntity = true
			if mm.IsLocal {
				p.Local = true
			}
			if p.Slot < 0 && mm.Slot >= 0 {
				p.Slot = mm.Slot
			}
			if strings.TrimSpace(p.Platform) == "" && mm.Platform != "" {
				p.Platform = mm.Platform
			}
			if strings.TrimSpace(p.PlatformName) == "" && mm.PlatformName != "" {
				p.PlatformName = mm.PlatformName
			}
		}
		if !p.Local && localNorm != "" && key == localNorm {
			p.Local = true
		}
		if hostEntity != "" && key == hostEntity {
			p.Leader = true
		}

		if strings.TrimSpace(p.InGameName) == "" {
			if p.Local && strings.TrimSpace(mem.LocalInGameName) != "" {
				p.InGameName = strings.TrimSpace(mem.LocalInGameName)
			} else if p.Slot >= 0 {
				if ig := strings.TrimSpace(mem.SlotInGameNames[p.Slot]); ig != "" {
					p.InGameName = ig
				}
			}
			if p.Local && strings.TrimSpace(p.InGameName) == "" && p.Slot >= 0 {
				if ig := strings.TrimSpace(mem.SlotInGameNames[p.Slot]); ig != "" {
					p.InGameName = ig
				}
			}
		}
		if strings.TrimSpace(p.InGameName) != "" {
			p.Name = strings.TrimSpace(p.InGameName)
		} else if strings.TrimSpace(p.Name) == "" && strings.TrimSpace(p.PlatformName) != "" {
			p.Name = strings.TrimSpace(p.PlatformName)
		}
	}

	// Merge connecting LobbyPlayFab members not yet present in Party endpoints
	// when the LobbyPlayFab vector matches the active room.
	if len(mem.LobbyMembers) > 0 && (matchedMemEntity || (localNorm != "" && memByEntity[localNorm].EntityID != "")) {
		for _, mm := range mem.LobbyMembers {
			key := normalizeEntityID(mm.EntityID)
			if key == "" || seenEntities[key] {
				continue
			}
			isLocal := mm.IsLocal || (localNorm != "" && key == localNorm)
			ig := ""
			if isLocal && strings.TrimSpace(mem.LocalInGameName) != "" {
				ig = strings.TrimSpace(mem.LocalInGameName)
			} else if mm.Slot >= 0 {
				ig = strings.TrimSpace(mem.SlotInGameNames[mm.Slot])
			}
			name := ig
			if name == "" {
				name = mm.PlatformName
			}
			out = append(out, PartyPeer{
				Local:           isLocal,
				Leader:          mm.IsOwner || (hostEntity != "" && key == hostEntity),
				Slot:            mm.Slot,
				EntityID:        mm.EntityID,
				Name:            name,
				InGameName:      ig,
				PlatformName:    mm.PlatformName,
				Platform:        mm.Platform,
				UniqueID:        0,
				RTTMs:           -1,
				ConnectionState: "connecting",
				IsRelay:         false,
				ConnectionType:  "unknown",
			})
			seenEntities[key] = true
		}
	}

	return out
}

type peerIdentityEntry struct {
	InGameName   string
	PlatformName string
	Platform     string
	LastSeen     time.Time
}

// peerIdentityCache remembers resolved player identities by normalized PlayFab EntityID
// for up to 10 minutes (max 64 entries) so Quest <-> Town transitions never lose names.
type peerIdentityCache struct {
	mu      sync.Mutex
	entries map[string]peerIdentityEntry
}

func newPeerIdentityCache() *peerIdentityCache {
	return &peerIdentityCache{
		entries: make(map[string]peerIdentityEntry),
	}
}

func (c *peerIdentityCache) applyAndRemember(peers []PartyPeer, now time.Time) []PartyPeer {
	if now.IsZero() {
		now = time.Now()
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.entries == nil {
		c.entries = make(map[string]peerIdentityEntry)
	}
	for k, entry := range c.entries {
		if now.Sub(entry.LastSeen) > peerIdentityTTL {
			delete(c.entries, k)
		}
	}

	out := make([]PartyPeer, len(peers))
	copy(out, peers)

	for i := range out {
		p := &out[i]
		key := normalizeEntityID(p.EntityID)
		if key == "" {
			continue
		}
		cached, hasCached := c.entries[key]
		if hasCached {
			if strings.TrimSpace(p.InGameName) == "" && cached.InGameName != "" {
				p.InGameName = cached.InGameName
			}
			if strings.TrimSpace(p.PlatformName) == "" && cached.PlatformName != "" {
				p.PlatformName = cached.PlatformName
			}
			if strings.TrimSpace(p.Platform) == "" && cached.Platform != "" {
				p.Platform = cached.Platform
			}
		}
		if strings.TrimSpace(p.InGameName) != "" {
			p.Name = strings.TrimSpace(p.InGameName)
		} else if strings.TrimSpace(p.Name) == "" && strings.TrimSpace(p.PlatformName) != "" {
			p.Name = strings.TrimSpace(p.PlatformName)
		}

		updated := cached
		if v := strings.TrimSpace(p.InGameName); v != "" {
			updated.InGameName = v
		}
		if v := strings.TrimSpace(p.PlatformName); v != "" {
			updated.PlatformName = v
		}
		if v := strings.TrimSpace(p.Platform); v != "" {
			updated.Platform = v
		}
		updated.LastSeen = now
		if updated.InGameName != "" || updated.PlatformName != "" || updated.Platform != "" {
			c.entries[key] = updated
		}
	}

	for len(c.entries) > peerIdentityMaxSize {
		oldestKey := ""
		var oldestTime time.Time
		for k, entry := range c.entries {
			if oldestKey == "" || entry.LastSeen.Before(oldestTime) {
				oldestKey = k
				oldestTime = entry.LastSeen
			}
		}
		if oldestKey == "" {
			break
		}
		delete(c.entries, oldestKey)
	}

	return out
}
