//go:build windows

package gamejoin

import (
	"encoding/binary"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modNtdll                      = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryInformationProcess = modNtdll.NewProc("NtQueryInformationProcess")
)

type gameMemReader struct {
	mu                 sync.Mutex
	pid                uint32
	modBase            uintptr
	offsets            gameMemOffsets
	offsetsResolved    bool
	lastResolveAttempt time.Time
}

var defaultMemReader gameMemReader

// getModuleBase reads the main module base address from the remote process's 64-bit PEB (+0x10).
func getModuleBase(hProcess windows.Handle) (uintptr, error) {
	type processBasicInformation struct {
		ExitStatus                   uintptr
		PebBaseAddress               uintptr
		AffinityMask                 uintptr
		BasePriority                 uintptr
		UniqueProcessId              uintptr
		InheritedFromUniqueProcessId uintptr
	}

	var pbi processBasicInformation
	var retLen uint32
	r1, _, _ := procNtQueryInformationProcess.Call(
		uintptr(hProcess),
		0, // ProcessBasicInformation
		uintptr(unsafe.Pointer(&pbi)),
		unsafe.Sizeof(pbi),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if r1 != 0 {
		return 0, fmt.Errorf("NtQueryInformationProcess failed: NTSTATUS 0x%X", r1)
	}
	if pbi.PebBaseAddress == 0 {
		return 0, fmt.Errorf("PEB address is zero")
	}

	buf, err := readMemBytes(hProcess, pbi.PebBaseAddress+0x10, 8)
	if err != nil {
		return 0, fmt.Errorf("read PEB.ImageBaseAddress: %w", err)
	}
	imageBase := uintptr(binary.LittleEndian.Uint64(buf))
	if imageBase == 0 {
		return 0, fmt.Errorf("ImageBaseAddress is zero")
	}
	return imageBase, nil
}

func readMemBytes(h windows.Handle, addr uintptr, size int) ([]byte, error) {
	if addr == 0 || size <= 0 {
		return nil, fmt.Errorf("invalid read")
	}
	buf := make([]byte, size)
	var read uintptr
	if err := windows.ReadProcessMemory(h, addr, &buf[0], uintptr(size), &read); err != nil {
		return nil, err
	}
	if int(read) < size {
		return nil, fmt.Errorf("short read: %d/%d", read, size)
	}
	return buf, nil
}

func readMemU64(h windows.Handle, addr uintptr) (uint64, bool) {
	buf, err := readMemBytes(h, addr, 8)
	if err != nil {
		return 0, false
	}
	return binary.LittleEndian.Uint64(buf), true
}

func readMemU32(h windows.Handle, addr uintptr) (uint32, bool) {
	buf, err := readMemBytes(h, addr, 4)
	if err != nil {
		return 0, false
	}
	return binary.LittleEndian.Uint32(buf), true
}

func readTextSection(h windows.Handle, modBase uintptr) ([]byte, uint32, error) {
	hdr, err := readMemBytes(h, modBase, 0x1000)
	if err != nil {
		return nil, 0, err
	}
	textRVA, textSize, ok := findPETextSection(hdr)
	if !ok {
		return nil, 0, fmt.Errorf("PE .text section not found")
	}
	const maxTextSize = 128 << 20
	if textSize > maxTextSize {
		textSize = maxTextSize
	}
	text := make([]byte, textSize)
	const chunkSize = 4 << 20
	for off := uint32(0); off < textSize; off += chunkSize {
		n := uint32(chunkSize)
		if textSize-off < n {
			n = textSize - off
		}
		var read uintptr
		if err := windows.ReadProcessMemory(h, modBase+uintptr(textRVA)+uintptr(off), &text[off], uintptr(n), &read); err != nil {
			if read == 0 {
				continue
			}
		}
	}
	return text, textRVA, nil
}

func (r *gameMemReader) resolveOffsets(h windows.Handle, pid uint32, modBase uintptr) (gameMemOffsets, bool) {
	r.mu.Lock()
	if r.pid == pid && r.modBase == modBase {
		if r.offsetsResolved {
			off := r.offsets
			r.mu.Unlock()
			return off, true
		}
		if time.Since(r.lastResolveAttempt) < memResolveRetryWait {
			r.mu.Unlock()
			return gameMemOffsets{}, false
		}
	}
	r.mu.Unlock()

	text, textRVA, err := readTextSection(h, modBase)
	now := time.Now()
	if err != nil {
		r.mu.Lock()
		r.pid = pid
		r.modBase = modBase
		r.offsetsResolved = false
		r.lastResolveAttempt = now
		r.mu.Unlock()
		return gameMemOffsets{}, false
	}
	offsets := resolveMemOffsetsFromText(text, textRVA)
	anyResolved := offsets.hasLobby || offsets.hasSaveRoot || offsets.hasLocalProfile || offsets.hasSBA

	r.mu.Lock()
	r.pid = pid
	r.modBase = modBase
	r.offsets = offsets
	r.offsetsResolved = anyResolved
	r.lastResolveAttempt = now
	r.mu.Unlock()
	return offsets, anyResolved
}

func (r *gameMemReader) reset() {
	r.mu.Lock()
	r.pid = 0
	r.modBase = 0
	r.offsets = gameMemOffsets{}
	r.offsetsResolved = false
	r.lastResolveAttempt = time.Time{}
	r.mu.Unlock()
}

// readGameMemoryNames deterministically reads GBFR's LobbyPlayFab member table,
// LocalProfile, SaveRoot online/active CharaData tables, and SBA_SLOT_HANDLES.
func readGameMemoryNames() memoryNameSnapshot {
	snap := memoryNameSnapshot{
		SlotInGameNames: map[int]string{},
	}
	pid := findGamePID()
	if pid == 0 {
		defaultMemReader.reset()
		snap.Err = "game process not running"
		return snap
	}
	snap.PID = pid

	h, err := windows.OpenProcess(windows.PROCESS_VM_READ|windows.PROCESS_QUERY_INFORMATION, false, pid)
	if err != nil {
		snap.Err = "OpenProcess: " + err.Error()
		return snap
	}
	defer windows.CloseHandle(h)

	modBase, err := getModuleBase(h)
	if err != nil {
		snap.Err = "getModuleBase: " + err.Error()
		return snap
	}

	offsets, ok := defaultMemReader.resolveOffsets(h, pid, modBase)
	if !ok {
		snap.Err = "AOB resolve failed"
		return snap
	}

	readHeap := func(addr uintptr, size uint64) ([]byte, error) {
		if size == 0 || size > 256 {
			return nil, fmt.Errorf("invalid size")
		}
		return readMemBytes(h, addr, int(size))
	}

	if offsets.hasLobby {
		snap.LobbyMembers = readLobbyPlayFabMembers(h, modBase, offsets, readHeap)
	}
	if offsets.hasLocalProfile {
		snap.LocalInGameName = readLocalProfileName(h, modBase, offsets)
	}
	if offsets.hasSaveRoot {
		readSaveRootInGameNames(h, modBase, offsets, readHeap, snap.SlotInGameNames)
	}
	if offsets.hasSBA && len(snap.SlotInGameNames) < 4 {
		readSBAInGameNames(h, modBase, offsets, readHeap, snap.SlotInGameNames)
	}

	return snap
}

func readLobbyPlayFabMembers(h windows.Handle, modBase uintptr, offsets gameMemOffsets, readHeap func(uintptr, uint64) ([]byte, error)) []memoryLobbyMember {
	g, ok := readMemU64(h, modBase+uintptr(offsets.lobbyMgrPtrRVA))
	if !ok || !isValidUserPtr(g) {
		return nil
	}
	p1, ok := readMemU64(h, uintptr(g)+0x18)
	if !ok || !isValidUserPtr(p1) {
		return nil
	}
	lobby, ok := readMemU64(h, uintptr(p1)+0x68)
	if !ok || !isValidUserPtr(lobby) {
		return nil
	}
	begin, ok1 := readMemU64(h, uintptr(lobby)+uintptr(offsets.lobbyVecBegin))
	end, ok2 := readMemU64(h, uintptr(lobby)+uintptr(offsets.lobbyVecEnd))
	stride := uint64(offsets.lobbyMemberStride)
	if !ok1 || !ok2 || !isValidUserPtr(begin) || end <= begin || stride < 0x60 {
		return nil
	}
	span := end - begin
	if span%stride != 0 {
		return nil
	}
	count := span / stride
	if count == 0 || count > 16 {
		return nil
	}
	raw, err := readMemBytes(h, uintptr(begin), int(span))
	if err != nil {
		return nil
	}
	members := make([]memoryLobbyMember, 0, count)
	for i := uint64(0); i < count; i++ {
		elem := raw[i*stride : (i+1)*stride]
		if member, ok := parseLobbyMember(elem, offsets.lobbySlotOff, readHeap); ok {
			members = append(members, member)
		}
	}
	return members
}

func readLocalProfileName(h windows.Handle, modBase uintptr, offsets gameMemOffsets) string {
	localProf, ok := readMemU64(h, modBase+uintptr(offsets.localProfilePtrRVA))
	if !ok || !isValidUserPtr(localProf) {
		return ""
	}
	buf, err := readMemBytes(h, uintptr(localProf)+uintptr(offsets.localNameOff), 64)
	if err != nil {
		return ""
	}
	return cleanGameNickname(buf)
}

func readSaveRootInGameNames(h windows.Handle, modBase uintptr, offsets gameMemOffsets, readHeap func(uintptr, uint64) ([]byte, error), dst map[int]string) {
	saveRoot, ok := readMemU64(h, modBase+uintptr(offsets.saveRootRVA))
	if !ok || !isValidUserPtr(saveRoot) {
		return
	}
	tables := []uint32{offsets.onlineTableOff, offsets.activeTableOff}
	for _, tableOff := range tables {
		for i := 0; i < 4; i++ {
			charaPtr, ok := readMemU64(h, uintptr(saveRoot)+uintptr(tableOff)+uintptr(i*0x20+0x18))
			if !ok || !isValidUserPtr(charaPtr) {
				continue
			}
			headSize := int(offsets.charaIDOff-offsets.charaNameOff) + 4
			if headSize < 0x34 || headSize > 0x200 {
				continue
			}
			headBuf, err := readMemBytes(h, uintptr(charaPtr)+uintptr(offsets.charaNameOff), headSize)
			if err != nil {
				continue
			}
			slotRel := int(offsets.charaSlotOff - offsets.charaNameOff)
			idRel := int(offsets.charaIDOff - offsets.charaNameOff)
			slot := int32(binary.LittleEndian.Uint32(headBuf[slotRel : slotRel+4]))
			charaID := binary.LittleEndian.Uint32(headBuf[idRel : idRel+4])
			if slot < 0 || slot > 3 {
				continue
			}
			if _, exists := dst[int(slot)]; exists {
				continue
			}

			recordMode, _ := readMemU32(h, uintptr(charaPtr)+uintptr(offsets.charaNameOff)+0x5F84)
			snapPtr, snapPtrOK := readMemU64(h, uintptr(charaPtr)+uintptr(offsets.charaNameOff)+0x5F38)
			var snapReadable bool
			var snapIsOnline uint32
			if snapPtrOK && isValidUserPtr(snapPtr) {
				if onlineVal, ok := readMemU32(h, uintptr(snapPtr)+0x1C8); ok {
					snapReadable = true
					snapIsOnline = onlineVal
				}
			}
			if !isValidCharaEntry(slot, charaID, recordMode, snapReadable, snapIsOnline) {
				continue
			}
			nameEnd := 0x29
			if nameEnd > slotRel {
				nameEnd = slotRel
			}
			name := cleanGameNickname(headBuf[:nameEnd])
			if name == "" && snapReadable && snapIsOnline != 0 {
				if strBuf, err := readMemBytes(h, uintptr(snapPtr)+0x208, 0x20); err == nil {
					name = parseMSVCString(strBuf, readHeap)
				}
			}
			if name != "" {
				dst[int(slot)] = name
			}
		}
	}
}

func readSBAInGameNames(h windows.Handle, modBase uintptr, offsets gameMemOffsets, readHeap func(uintptr, uint64) ([]byte, error), dst map[int]string) {
	entTbl, ok := readMemU64(h, modBase+uintptr(offsets.entityTableRVA))
	if !ok || !isValidUserPtr(entTbl) {
		return
	}
	entPtrArr, ok1 := readMemU64(h, uintptr(entTbl)+0x20)
	entIDArr, ok2 := readMemU64(h, uintptr(entTbl)+0x48)
	if !ok1 || !ok2 || !isValidUserPtr(entPtrArr) || !isValidUserPtr(entIDArr) {
		return
	}
	handlesBuf, err := readMemBytes(h, modBase+uintptr(offsets.sbaSlotHandlesRVA), 4*0x18)
	if err != nil {
		return
	}
	for i := 0; i < 4; i++ {
		entry := handlesBuf[i*0x18 : (i+1)*0x18]
		idxPlus1 := binary.LittleEndian.Uint32(entry[0:4])
		entity := binary.LittleEndian.Uint64(entry[8:16])
		entID := binary.LittleEndian.Uint64(entry[16:24])
		if idxPlus1 == 0 || idxPlus1 > 65536 || !isValidUserPtr(entity) {
			continue
		}
		tableIdx := uintptr(idxPlus1-1) * 8
		gotEnt, ok1 := readMemU64(h, uintptr(entPtrArr)+tableIdx)
		gotID, ok2 := readMemU64(h, uintptr(entIDArr)+tableIdx)
		if !ok1 || !ok2 || gotEnt != entity || gotID != entID {
			continue
		}
		slotObj, ok := readMemU64(h, uintptr(entity)+0x58)
		if !ok || !isValidUserPtr(slotObj) {
			continue
		}
		slotRaw, ok := readMemU32(h, uintptr(slotObj)+0x14)
		if !ok {
			continue
		}
		slot := int(int32(slotRaw))
		if slot < 0 || slot > 3 {
			continue
		}
		if _, exists := dst[slot]; exists {
			continue
		}
		actor, ok := readMemU64(h, uintptr(entity)+0x70)
		if !ok || !isValidUserPtr(actor) {
			continue
		}
		snapPtr, ok := readMemU64(h, uintptr(actor)+0x153B0+0x5EA0)
		if !ok || !isValidUserPtr(snapPtr) {
			continue
		}
		isOnline, ok := readMemU32(h, uintptr(snapPtr)+0x1C8)
		if !ok || isOnline == 0 {
			continue
		}
		strBuf, err := readMemBytes(h, uintptr(snapPtr)+0x208, 0x20)
		if err != nil {
			continue
		}
		if name := parseMSVCString(strBuf, readHeap); name != "" {
			dst[slot] = name
		}
	}
}
