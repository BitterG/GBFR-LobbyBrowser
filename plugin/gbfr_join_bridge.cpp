#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif

#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>

#include <algorithm>
#include <atomic>
#include <cctype>
#include <cstddef>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <string>
#include <unordered_map>
#include <unordered_set>
#include <vector>

namespace {

using RunCallbacksFn = void(__cdecl*)();

using PartyHandle = void*;
using PartyNetworkHandle = void*;
using PartyEndpointHandle = void*;
using PartyDeviceHandle = void*;
using PartyError = uint32_t;

constexpr PartyError kPartyErrorSuccess = 0;
constexpr uint32_t kPartyNetworkStatAvgRelayRttMs = 0;
constexpr uint32_t kPartyEndpointStatAvgDeviceRttMs = 8;
constexpr uint32_t kPartyDeviceConnRelayServer = 0;
constexpr uint32_t kPartyDeviceConnDirectPeer = 1;

#pragma pack(push, 1)
// Layout verified against PartyWin.dll PartyNetworkGetNetworkDescriptor (0x18001db90):
// 0x00: networkIdentifier[37], 0x25: regionName[20], 0x39: opaqueNetworkInformation[300], total 0x165 (357) bytes.
struct PartyNetworkDescriptor {
    char networkIdentifier[37];
    char regionName[20];
    uint8_t opaqueNetworkInformation[300];
};
#pragma pack(pop)
static_assert(sizeof(PartyNetworkDescriptor) == 357, "PartyNetworkDescriptor ABI size mismatch");

using FnPartyStartProcessingStateChanges = PartyError(WINAPI*)(PartyHandle, uint32_t*, const void* const**);
using FnPartyCleanup = PartyError(WINAPI*)(PartyHandle);
using FnPartyGetNetworks = PartyError(WINAPI*)(PartyHandle, uint32_t*, PartyNetworkHandle**);
using FnPartyNetworkGetNetworkDescriptor = PartyError(WINAPI*)(PartyNetworkHandle, PartyNetworkDescriptor*);
using FnPartyNetworkGetNetworkStatistics = PartyError(WINAPI*)(PartyNetworkHandle, uint32_t, const uint32_t*, uint64_t*);
using FnPartyNetworkGetEndpoints = PartyError(WINAPI*)(PartyNetworkHandle, uint32_t*, PartyEndpointHandle**);
using FnPartyEndpointIsLocal = PartyError(WINAPI*)(PartyEndpointHandle, uint8_t*);
using FnPartyEndpointGetEntityId = PartyError(WINAPI*)(PartyEndpointHandle, const char**);
using FnPartyEndpointGetUniqueIdentifier = PartyError(WINAPI*)(PartyEndpointHandle, uint16_t*);
using FnPartyEndpointGetDevice = PartyError(WINAPI*)(PartyEndpointHandle, PartyDeviceHandle*);
using FnPartyEndpointGetEndpointStatistics = PartyError(WINAPI*)(
    PartyEndpointHandle,
    uint32_t,
    const PartyEndpointHandle*,
    uint32_t,
    const uint32_t*,
    uint64_t*);
using FnPartyNetworkGetDeviceConnectionType = PartyError(WINAPI*)(
    PartyNetworkHandle,
    PartyDeviceHandle,
    uint32_t*);

using FnJoinLobbyMethod = uintptr_t(__fastcall*)(void*, uint8_t*);
using FnEnterQuickMatchFSM = bool(__fastcall*)(void* gameMgr);
using FnQuickMatchTick = uint64_t(__fastcall*)(void* fsm, int32_t state, uint32_t substate);
using FnSearchLobby = uint64_t(__fastcall*)(void* self, const void* param);
using FnIsSearchFinished = bool(__fastcall*)(void* self);
using FnGetSearchResults = void*(__fastcall*)(void* self);
using FnCheckReady1 = uint16_t(__fastcall*)();
using FnCheckReady2 = uint8_t(__fastcall*)();
using FnAcceptQuest = void(__fastcall*)(void* questMgr, uint32_t questId);
using FnClearQuest = bool(__fastcall*)(void* questMgr);
using FnSetReadyFlag = void(__fastcall*)(void* readyMgr, uint16_t flag, uint8_t value);
using FnIsInLobby = uint8_t(__fastcall*)(void* lobbyPlayFab);
using FnHudQuestReadyConfirm = void(__fastcall*)(void** ppHudCtrl);
using FnFindViewByHash = void(__fastcall*)(void* uiFsmMgr, void** outViewPtr, uint32_t viewHash);
using FnIsQuestReadyFlowOpen = bool(__cdecl*)();
using FnSetMatchingParams = void(__fastcall*)(void* gameMgr, const void* params24);
using FnIsBlockingOverlayOpen = uint8_t(__fastcall*)(uint32_t hash);

struct GameRichPresenceJoinRequested_t {
    uint64_t steamIDFriend;
    char connect[256];
};

using JoinCallbackFn = void(__fastcall*)(void*, const GameRichPresenceJoinRequested_t*);

constexpr uint32_t kJoinCallbackID = 0x151;
constexpr const char* kBridgeBuild = "2026-12-19.9";
constexpr uint16_t kBridgePort = 28810;
constexpr DWORD kErrDeviceNotConnected = 1167;
constexpr ULONGLONG kPartySampleIntervalMs = 1000;
constexpr ULONGLONG kPartyStaleTimeoutMs = 2500;
constexpr ULONGLONG kQuestJoinWaitTimeoutMs = 20000;
constexpr ULONGLONG kQuestPinSafetyTtlMs = 180000;
constexpr ULONGLONG kHudWaitTimeoutMs = 2500;
constexpr int kMaxRbTreeWalkSteps = 256;

// Real System32\xinput9_1_0.dll forwarding state
using FnXInputGetState = DWORD(WINAPI*)(DWORD, void*);
using FnXInputSetState = DWORD(WINAPI*)(DWORD, void*);
using FnXInputGetCapabilities = DWORD(WINAPI*)(DWORD, DWORD, void*);
using FnXInputGetDSoundGuids = DWORD(WINAPI*)(DWORD, void*, void*);

INIT_ONCE g_xinputOnce = INIT_ONCE_STATIC_INIT;
HMODULE g_realXInput = nullptr;
FnXInputGetState g_realGetState = nullptr;
FnXInputSetState g_realSetState = nullptr;
FnXInputGetCapabilities g_realGetCapabilities = nullptr;
FnXInputGetDSoundGuids g_realGetDSoundGuids = nullptr;

BOOL CALLBACK InitRealXInput(PINIT_ONCE, PVOID, PVOID*) {
    wchar_t sysDir[MAX_PATH]{};
    UINT n = GetSystemDirectoryW(sysDir, MAX_PATH);
    if (n == 0 || n >= MAX_PATH - 20) {
        return TRUE;
    }
    std::wstring path(sysDir);
    if (!path.empty() && path.back() != L'\\') {
        path.push_back(L'\\');
    }
    path += L"xinput9_1_0.dll";
    g_realXInput = LoadLibraryW(path.c_str());
    if (g_realXInput) {
        g_realGetState = reinterpret_cast<FnXInputGetState>(reinterpret_cast<void*>(GetProcAddress(g_realXInput, "XInputGetState")));
        g_realSetState = reinterpret_cast<FnXInputSetState>(reinterpret_cast<void*>(GetProcAddress(g_realXInput, "XInputSetState")));
        g_realGetCapabilities = reinterpret_cast<FnXInputGetCapabilities>(reinterpret_cast<void*>(GetProcAddress(g_realXInput, "XInputGetCapabilities")));
        g_realGetDSoundGuids = reinterpret_cast<FnXInputGetDSoundGuids>(reinterpret_cast<void*>(GetProcAddress(g_realXInput, "XInputGetDSoundAudioDeviceGuids")));
    }
    return TRUE;
}

void EnsureRealXInput() {
    InitOnceExecuteOnce(&g_xinputOnce, InitRealXInput, nullptr, nullptr);
}

void** g_iatRunCallbacks = nullptr;
RunCallbacksFn g_origRunCallbacks = nullptr;
uintptr_t* g_joinCallbackObjPtr = nullptr;

void** g_iatPartyStartProcessing = nullptr;
FnPartyStartProcessingStateChanges g_origPartyStartProcessing = nullptr;
void** g_iatPartyCleanup = nullptr;
FnPartyCleanup g_origPartyCleanup = nullptr;

uintptr_t* g_ppLobbyHolderRoot = nullptr;
void** g_vtableQuestJoinSlot = nullptr;
FnJoinLobbyMethod g_origJoinLobbyMethod = nullptr;

// --- Quest Match FSM / Search pinning targets (ASLR-safe AOB resolved) -----
FnEnterQuickMatchFSM g_fnEnterQuickMatchFSM = nullptr;
FnCheckReady1 g_fnCheckReady1 = nullptr;
FnCheckReady2 g_fnCheckReady2 = nullptr;
FnAcceptQuest g_fnAcceptQuest = nullptr;
FnClearQuest g_fnClearQuest = nullptr;
FnSetReadyFlag g_fnSetReadyFlag = nullptr;

// Real Quest-Match UI entry targets (docs/quest-match-real-path.md §6)
FnHudQuestReadyConfirm g_fnHudQuestReadyConfirm = nullptr;
FnFindViewByHash g_fnFindViewByHash = nullptr;
FnIsQuestReadyFlowOpen g_fnIsQuestReadyFlowOpen = nullptr;
FnSetMatchingParams g_fnSetMatchingParams = nullptr;
FnIsBlockingOverlayOpen g_fnIsBlockingOverlayOpen = nullptr;

uintptr_t* g_ppNetworkCtx = nullptr;
uintptr_t* g_ppJoinLobbyMgr = nullptr;
uintptr_t* g_ppPlayFabMgr = nullptr;
uintptr_t* g_ppGameMgr = nullptr;
uintptr_t* g_ppQuestMgr = nullptr;
uintptr_t* g_ppReadyMgr = nullptr;
uintptr_t* g_ppReadyTable = nullptr;
uintptr_t* g_ppModalDialogMgr = nullptr;
uintptr_t* g_ppUiFsmMgr = nullptr;
uintptr_t* g_ppUiFlowMgr = nullptr;
uintptr_t* g_ppCutsceneBlock = nullptr;
uintptr_t* g_ppInputLock = nullptr;
volatile int32_t* g_pSceneState = nullptr;

void** g_quickMatchHostVtbl = nullptr;
void** g_vtableQuickMatchTickSlot = nullptr;
FnQuickMatchTick g_origQuickMatchTick = nullptr;

void** g_lobbySearchVtbl = nullptr;
void** g_vtableSearchLobbySlot = nullptr;
FnSearchLobby g_origSearchLobby = nullptr;
void** g_vtableIsSearchFinishedSlot = nullptr;
FnIsSearchFinished g_origIsSearchFinished = nullptr;
void** g_vtableGetSearchResultsSlot = nullptr;
FnGetSearchResults g_origGetSearchResults = nullptr;

struct PartyProcs {
    bool resolved = false;
    FnPartyGetNetworks getNetworks = nullptr;
    FnPartyNetworkGetNetworkDescriptor getNetworkDescriptor = nullptr;
    FnPartyNetworkGetNetworkStatistics getNetworkStatistics = nullptr;
    FnPartyNetworkGetEndpoints getEndpoints = nullptr;
    FnPartyEndpointIsLocal endpointIsLocal = nullptr;
    FnPartyEndpointGetEntityId endpointGetEntityId = nullptr;
    FnPartyEndpointGetUniqueIdentifier endpointGetUniqueId = nullptr;
    FnPartyEndpointGetDevice endpointGetDevice = nullptr;
    FnPartyEndpointGetEndpointStatistics endpointGetStatistics = nullptr;
    FnPartyNetworkGetDeviceConnectionType getDeviceConnType = nullptr;
};

PartyProcs g_partyProcs{};

CRITICAL_SECTION g_lock;
bool g_lockInit = false;
CRITICAL_SECTION g_partyLock;
bool g_partyLockInit = false;

std::atomic<bool> g_hasHook{false};
std::atomic<bool> g_hasPartyHook{false};
std::atomic<bool> g_hasQuestHook{false};
std::atomic<bool> g_hasQuestMatchHooks{false};
std::atomic<bool> g_hasRealQmEntry{false};
std::atomic<bool> g_hasPending{false};
std::atomic<bool> g_stopping{false};
std::atomic<PartyHandle> g_partyHandle{nullptr};

// Free Lobby (+connect_lobby) pending state
std::string g_pendingSession;
HANDLE g_doneEvent = nullptr;
bool g_lastDispatchOK = false;

// --- MSVC std::string & LobbyPlayFabSearch fake result structs ----------------
struct MsvcString {
    union {
        char buf[16];
        const char* ptr;
    };
    uint64_t size;
    uint64_t cap;
};
static_assert(sizeof(MsvcString) == 0x20, "MsvcString size mismatch");

struct FakeLobbyInfo {
    uint8_t pad00[0x08];
    MsvcString str08;
    MsvcString str28;
    uint8_t isQuestMatch;
    uint8_t pad49[0x1F];
    int32_t questId;
    uint8_t pad6C[0x0C];
    MsvcString lobbyId;
    uint32_t pad98;
    int32_t field9C;
    uint8_t padA0[0x08];
    MsvcString strA8;
    MsvcString connectionString;
    uint8_t padE8[0x08];
    MsvcString strF0;
    MsvcString str110;
    MsvcString str130;
    uint8_t field150;
    uint8_t pad151[0x07];
};
static_assert(sizeof(FakeLobbyInfo) == 0x158, "FakeLobbyInfo size mismatch");
static_assert(offsetof(FakeLobbyInfo, str08) == 0x08, "str08 offset mismatch");
static_assert(offsetof(FakeLobbyInfo, str28) == 0x28, "str28 offset mismatch");
static_assert(offsetof(FakeLobbyInfo, isQuestMatch) == 0x48, "isQuestMatch offset mismatch");
static_assert(offsetof(FakeLobbyInfo, questId) == 0x68, "questId offset mismatch");
static_assert(offsetof(FakeLobbyInfo, lobbyId) == 0x78, "lobbyId offset mismatch");
static_assert(offsetof(FakeLobbyInfo, field9C) == 0x9C, "field9C offset mismatch");
static_assert(offsetof(FakeLobbyInfo, strA8) == 0xA8, "strA8 offset mismatch");
static_assert(offsetof(FakeLobbyInfo, connectionString) == 0xC8, "connectionString offset mismatch");
static_assert(offsetof(FakeLobbyInfo, strF0) == 0xF0, "strF0 offset mismatch");
static_assert(offsetof(FakeLobbyInfo, str110) == 0x110, "str110 offset mismatch");
static_assert(offsetof(FakeLobbyInfo, str130) == 0x130, "str130 offset mismatch");
static_assert(offsetof(FakeLobbyInfo, field150) == 0x150, "field150 offset mismatch");

struct FakeLobbyVector {
    FakeLobbyInfo* first;
    FakeLobbyInfo* last;
    FakeLobbyInfo* end;
};

// Persistent buffers read by MatchingImpl (deep-copied, never freed by game)
FakeLobbyInfo g_fakeLobbyInfo{};
FakeLobbyVector g_fakeSearchVec{&g_fakeLobbyInfo, &g_fakeLobbyInfo + 1, &g_fakeLobbyInfo + 1};
FakeLobbyVector g_emptySearchVec{nullptr, nullptr, nullptr};
char g_fakeLobbyIdBuf[256]{};
char g_fakeConnStrBuf[1024]{};

// Quest Match FSM pinning state
enum class PinPhase : int32_t {
    Idle = 0,
    WaitHudOpen = 1,
    Matching = 2,
};

const char* PinPhaseName(int32_t phase) {
    switch (static_cast<PinPhase>(phase)) {
        case PinPhase::WaitHudOpen: return "wait_hud";
        case PinPhase::Matching: return "matching";
        default: return "idle";
    }
}

std::atomic<bool> g_hasPinPending{false};
std::atomic<bool> g_pinActive{false};
std::atomic<int32_t> g_pinPhase{static_cast<int32_t>(PinPhase::Idle)};
std::string g_pinReqLobbyID;
std::string g_pinReqConnStr;
uint32_t g_pinReqQuestID = 0;
std::atomic<uint32_t> g_pinQuestId{0};
std::atomic<uint32_t> g_pinAcceptedQuest{0};
std::atomic<uint32_t> g_pinSearchHits{0};
std::atomic<uint32_t> g_pinGetResHits{0};
std::atomic<uint32_t> g_pinJoinHits{0};
std::atomic<uint64_t> g_searchLobbyCalls{0};
std::atomic<uint64_t> g_isSearchFinCalls{0};
std::atomic<uint64_t> g_getResCalls{0};
std::atomic<uint64_t> g_readySetCount{0};
std::atomic<int> g_readyRequest{0};
std::atomic<int> g_readyResult{-1};
std::atomic<int> g_readyFlagMask{0};
std::atomic<int> g_readyClear{0};
std::atomic<int> g_readyAll{0};
std::atomic<bool> g_pinJoinedLobby{false};
std::atomic<bool> g_pinHttpSignaled{false};
std::atomic<bool> g_key17Held{false};
std::atomic<bool> g_snapUiFlowOpen{false};
std::atomic<int32_t> g_snapHudState{-1};
uint32_t g_pinWaitTicks = 0;
uint32_t g_lastRetryCappedSearchHits = 0;
ULONGLONG g_pinWaitDeadlineMs = 0;
ULONGLONG g_pinArmedAtMs = 0;
uint8_t g_savedMatchParams[24]{};
bool g_hasSavedMatchParams = false;
uintptr_t g_savedKey17Node = 0;
int64_t g_savedKey17Val = 0;
bool g_hasSavedKey17 = false;
HANDLE g_pinEnterEvent = nullptr;
HANDLE g_pinDoneEvent = nullptr;
int g_pinEnterHTTPCode = 500;
std::string g_pinEnterError;
int g_pinFailHttpCode = 409;
std::string g_pinFailError;
std::atomic<int32_t> g_pinFinalRes{-1};
std::atomic<int32_t> g_pinLastErr{0};
std::atomic<int32_t> g_pinLastState{-1};
std::atomic<int32_t> g_pinLastSubstate{-1};
std::atomic<uint64_t> g_runCbTicks{0};
std::string g_qmDiagReason;

// --- JoinLobby hook diagnostics (readable through GET /health) ---------------
// LobbyPlayFab layout used below (verified against sub_143BC7AB0 / sub_143BD10F0):
//   +0x14  : int   last operation result / error code (34 = lobby data mismatch)
//   +0x219 : u8    isQuestMatch captured from the join request
//   +0x21C : u32   quest id captured from the join request (0 = unknown)
//   +0x222 : u8    1 while a lobby join is pending
std::atomic<uintptr_t> g_diagLobbyObj{0};
std::string g_diagReqLobbyID;
std::string g_diagMatchKind;     // "qm_pin" | "none"
bool g_diagPatchApplied = false;
unsigned g_diagFlagBefore = 0;
unsigned g_diagFlagAfter = 0;
uint32_t g_diagQuestBefore = 0;
uint32_t g_diagQuestAfter = 0;
std::atomic<uint64_t> g_diagHookHits{0};
std::atomic<uint64_t> g_diagUnreadableReq{0};

bool IsReadableRange(const void* ptr, size_t size);

// LobbyPlayFab state trace: every observable change of (err, isQuest, quest, joining)
// is appended so the post-join sequence is visible even after the game clears fields.
struct LobbySample {
    ULONGLONG t;
    int err;
    int isQuest;
    uint32_t quest;
    int joining;
};
constexpr int kLobbyTraceCap = 24;
LobbySample g_lobbyTrace[kLobbyTraceCap];
int g_lobbyTraceCount = 0;

// Last POST /join payload, echoed back by /health so the Go -> plugin hop is provable.
std::string g_diagLastReqSession;
std::string g_diagLastReqLobbyID;
uint32_t g_diagLastReqQuestID = 0;
bool g_diagLastReqIsQuest = false;
bool g_diagLastReqOK = false;
std::string g_diagLastReqError;

std::string g_cachedPartyJson;
std::atomic<ULONGLONG> g_lastPartyCallMs{0};
std::atomic<ULONGLONG> g_lastPartySampleMs{0};
std::atomic<ULONGLONG> g_probeActiveUntilMs{0};
std::atomic<ULONGLONG> g_partyPollUntilMs{0};

inline bool IsProbeActive(ULONGLONG now) {
    return now < g_probeActiveUntilMs.load(std::memory_order_relaxed);
}

struct ExeReadableRange {
    uintptr_t start;
    uintptr_t end;
};
constexpr int kMaxExeReadableRanges = 16;
uintptr_t g_exeBase = 0;
uintptr_t g_exeEnd = 0;
ExeReadableRange g_exeReadableRanges[kMaxExeReadableRanges]{};
int g_exeReadableRangeCount = 0;

void InitExeImageBounds() {
    if (g_exeBase != 0 && g_exeEnd > g_exeBase) {
        return;
    }
    uintptr_t base = reinterpret_cast<uintptr_t>(GetModuleHandleW(nullptr));
    if (!base) {
        return;
    }
    const auto* dos = reinterpret_cast<const IMAGE_DOS_HEADER*>(base);
    if (dos->e_magic != IMAGE_DOS_SIGNATURE) {
        return;
    }
    const auto* nt = reinterpret_cast<const IMAGE_NT_HEADERS64*>(base + dos->e_lfanew);
    if (nt->Signature != IMAGE_NT_SIGNATURE || nt->OptionalHeader.SizeOfImage == 0) {
        return;
    }
    const IMAGE_SECTION_HEADER* sec = IMAGE_FIRST_SECTION(nt);
    int count = 0;
    for (WORD i = 0; i < nt->FileHeader.NumberOfSections && count < kMaxExeReadableRanges; ++i) {
        if ((sec[i].Characteristics & IMAGE_SCN_MEM_READ) == 0 ||
            (sec[i].Characteristics & IMAGE_SCN_MEM_DISCARDABLE) != 0) {
            continue;
        }
        size_t sz = sec[i].Misc.VirtualSize > sec[i].SizeOfRawData
                        ? sec[i].Misc.VirtualSize
                        : sec[i].SizeOfRawData;
        if (sz == 0) {
            continue;
        }
        uintptr_t s = base + sec[i].VirtualAddress;
        uintptr_t e = s + sz;
        if (e > s) {
            g_exeReadableRanges[count].start = s;
            g_exeReadableRanges[count].end = e;
            ++count;
        }
    }
    g_exeReadableRangeCount = count;
    g_exeBase = base;
    g_exeEnd = base + static_cast<uintptr_t>(nt->OptionalHeader.SizeOfImage);
}

inline bool IsInExeImage(const void* ptr, size_t size) {
    if (!ptr || g_exeBase == 0 || g_exeEnd <= g_exeBase) {
        return false;
    }
    uintptr_t start = reinterpret_cast<uintptr_t>(ptr);
    uintptr_t end = start + size;
    if (end < start || start < g_exeBase || end > g_exeEnd) {
        return false;
    }
    for (int i = 0; i < g_exeReadableRangeCount; ++i) {
        if (start >= g_exeReadableRanges[i].start && end <= g_exeReadableRanges[i].end) {
            return true;
        }
    }
    return false;
}

HANDLE g_workerThread = nullptr;
SOCKET g_listenSock = INVALID_SOCKET;

bool IsValidSessionID(const char* s) {
    if (!s) return false;
    size_t n = std::strlen(s);
    if (n == 0 || n > 64) return false;
    for (size_t i = 0; i < n; ++i) {
        unsigned char ch = static_cast<unsigned char>(s[i]);
        if (!std::isalnum(ch) && ch != '_' && ch != '-') {
            return false;
        }
    }
    return true;
}

bool IsReadableRange(const void* ptr, size_t size) {
    if (!ptr) return false;
    if (size == 0) return true;
    if (IsInExeImage(ptr, size)) {
        return true;
    }
    uintptr_t start = reinterpret_cast<uintptr_t>(ptr);
    uintptr_t end = start + size;
    if (end < start) return false;
    uintptr_t cur = start;
    for (int iter = 0; iter < 64 && cur < end; ++iter) {
        MEMORY_BASIC_INFORMATION mbi{};
        if (VirtualQuery(reinterpret_cast<const void*>(cur), &mbi, sizeof(mbi)) == 0) {
            return false;
        }
        if (mbi.State != MEM_COMMIT) return false;
        if (mbi.Protect & (PAGE_NOACCESS | PAGE_GUARD)) return false;
        if (mbi.RegionSize == 0) return false;
        uintptr_t regionEnd = reinterpret_cast<uintptr_t>(mbi.BaseAddress) + mbi.RegionSize;
        if (regionEnd <= cur) return false;
        cur = regionEnd;
    }
    return cur >= end;
}

bool SafeReadCString(const char* ptr, size_t maxLen, std::string& out, bool requireNullTerm = false) {
    out.clear();
    if (!ptr || maxLen == 0) {
        return false;
    }
    uintptr_t cur = reinterpret_cast<uintptr_t>(ptr);
    uintptr_t checkedEnd = 0;
    out.reserve(maxLen < 64 ? maxLen : 64);
    for (size_t i = 0; i < maxLen; ++i) {
        if (cur >= checkedEnd) {
            MEMORY_BASIC_INFORMATION mbi{};
            if (VirtualQuery(reinterpret_cast<const void*>(cur), &mbi, sizeof(mbi)) == 0) {
                out.clear();
                return false;
            }
            if (mbi.State != MEM_COMMIT ||
                (mbi.Protect & (PAGE_NOACCESS | PAGE_GUARD)) ||
                mbi.RegionSize == 0) {
                out.clear();
                return false;
            }
            uintptr_t regionEnd = reinterpret_cast<uintptr_t>(mbi.BaseAddress) + mbi.RegionSize;
            if (regionEnd <= cur) {
                out.clear();
                return false;
            }
            checkedEnd = regionEnd;
        }
        char ch = *reinterpret_cast<const char*>(cur);
        if (ch == '\0') {
            return true;
        }
        out.push_back(ch);
        ++cur;
    }
    if (requireNullTerm) {
        out.clear();
        return false;
    }
    return true;
}

// Verified against PlayFabMultiplayerWin.dll + 0x143BD3A01 / sub_143BD2B90 / sub_143BD3780:
// PFLobbyGetMemberProperty(lobby, const PFEntityKey* member, key, out).
// member->id matches PartyEndpointGetEntityId output directly (verified via sub_14255EC70).
struct PFEntityKey {
    const char* id;
    const char* type;
};
static_assert(sizeof(PFEntityKey) == 16, "PFEntityKey ABI size mismatch");

struct PeerIdentity {
    std::string inGameName;
    std::string name;      // platform username (member_platform_user_name / LobbyPlayFab +0x40)
    std::string platform;
    ULONGLONG updatedMs = 0;
};

CRITICAL_SECTION g_peerMetaLock;
bool g_peerMetaLockInit = false;
CRITICAL_SECTION g_ghostLock;
bool g_ghostLockInit = false;

constexpr size_t kMaxPeerMetaEntries = 256;
std::unordered_map<std::string, PeerIdentity> g_peerMetaByEntityId;
std::string g_lastIdContainer;
std::string g_lastLeaderName;

constexpr uintptr_t kMinUserPtr = 0x10000ULL;
constexpr uintptr_t kMaxUserPtr = 0x00007FFFFFFFFFFFULL;
constexpr uint32_t kCharaSentinelID = 0x887AE0B0u;

inline bool IsValidUserPtr(uintptr_t addr) {
    return addr >= kMinUserPtr && addr <= kMaxUserPtr;
}

// Kernel-safe in-process memory read (no MSVC SEH needed under MinGW g++).
// Used ONLY in 1 Hz CollectPartySnapshotJson when /party is actively polled.
bool SafeCopyMem(uintptr_t addr, void* dst, size_t size) {
    if (!dst || size == 0 || !IsValidUserPtr(addr)) {
        return false;
    }
    uintptr_t end = addr + size;
    if (end < addr || end > kMaxUserPtr) {
        return false;
    }
    SIZE_T nRead = 0;
    return ReadProcessMemory(GetCurrentProcess(), reinterpret_cast<LPCVOID>(addr), dst, size, &nRead) != 0 &&
           nRead == size;
}

bool SafeReadU64(uintptr_t addr, uint64_t& out) {
    return SafeCopyMem(addr, &out, sizeof(out));
}

bool SafeReadU32(uintptr_t addr, uint32_t& out) {
    return SafeCopyMem(addr, &out, sizeof(out));
}

// Validates UTF-8, rejects control chars & invalid sequences, trims ASCII spaces, allows 1..128 bytes.
std::string CleanGameNickname(const uint8_t* raw, size_t maxLen) {
    if (!raw || maxLen == 0) {
        return {};
    }
    size_t len = 0;
    while (len < maxLen && raw[len] != 0) {
        ++len;
    }
    size_t start = 0;
    while (start < len && std::isspace(static_cast<unsigned char>(raw[start]))) {
        ++start;
    }
    while (len > start && std::isspace(static_cast<unsigned char>(raw[len - 1]))) {
        --len;
    }
    size_t trimmedLen = len - start;
    if (trimmedLen == 0 || trimmedLen > 128) {
        return {};
    }
    const uint8_t* p = raw + start;
    size_t i = 0;
    while (i < trimmedLen) {
        uint8_t b0 = p[i];
        uint32_t cp = 0;
        size_t seqLen = 0;
        if (b0 < 0x80) {
            cp = b0;
            seqLen = 1;
        } else if (b0 >= 0xC2 && b0 <= 0xDF) {
            if (i + 1 >= trimmedLen) return {};
            uint8_t b1 = p[i + 1];
            if ((b1 & 0xC0) != 0x80) return {};
            cp = (static_cast<uint32_t>(b0 & 0x1F) << 6) | static_cast<uint32_t>(b1 & 0x3F);
            seqLen = 2;
        } else if (b0 >= 0xE0 && b0 <= 0xEF) {
            if (i + 2 >= trimmedLen) return {};
            uint8_t b1 = p[i + 1];
            uint8_t b2 = p[i + 2];
            if ((b1 & 0xC0) != 0x80 || (b2 & 0xC0) != 0x80) return {};
            if (b0 == 0xE0 && b1 < 0xA0) return {};
            if (b0 == 0xED && b1 >= 0xA0) return {};  // UTF-16 surrogates
            cp = (static_cast<uint32_t>(b0 & 0x0F) << 12) |
                 (static_cast<uint32_t>(b1 & 0x3F) << 6) |
                 static_cast<uint32_t>(b2 & 0x3F);
            seqLen = 3;
        } else if (b0 >= 0xF0 && b0 <= 0xF4) {
            if (i + 3 >= trimmedLen) return {};
            uint8_t b1 = p[i + 1];
            uint8_t b2 = p[i + 2];
            uint8_t b3 = p[i + 3];
            if ((b1 & 0xC0) != 0x80 || (b2 & 0xC0) != 0x80 || (b3 & 0xC0) != 0x80) return {};
            if (b0 == 0xF0 && b1 < 0x90) return {};
            if (b0 == 0xF4 && b1 >= 0x90) return {};
            cp = (static_cast<uint32_t>(b0 & 0x07) << 18) |
                 (static_cast<uint32_t>(b1 & 0x3F) << 12) |
                 (static_cast<uint32_t>(b2 & 0x3F) << 6) |
                 static_cast<uint32_t>(b3 & 0x3F);
            seqLen = 4;
        } else {
            return {};
        }
        if (cp < 0x20 || (cp >= 0x7F && cp <= 0x9F) || cp == 0xFFFD || cp > 0x10FFFF) {
            return {};
        }
        i += seqLen;
    }
    return std::string(reinterpret_cast<const char*>(p), trimmedLen);
}

// Reads a 32-byte MSVC x64 std::string using kernel-safe SafeCopyMem.
std::string SafeReadMsvcString(const uint8_t* raw32) {
    if (!raw32) {
        return {};
    }
    uint64_t sz = 0;
    uint64_t cap = 0;
    std::memcpy(&sz, raw32 + 0x10, sizeof(sz));
    std::memcpy(&cap, raw32 + 0x18, sizeof(cap));
    if (sz == 0 || sz > 128 || cap < sz || cap > 4096) {
        return {};
    }
    if (cap >= 0x10) {
        uintptr_t ptr = 0;
        std::memcpy(&ptr, raw32, sizeof(ptr));
        uint8_t buf[128];
        if (!SafeCopyMem(ptr, buf, static_cast<size_t>(sz))) {
            return {};
        }
        return CleanGameNickname(buf, static_cast<size_t>(sz));
    }
    return CleanGameNickname(raw32, static_cast<size_t>(sz));
}

// Verified against IDA 0x140AF0030: 0=Windows, 1=Steam, 2=PS4, 3=PS5, 5=Switch 2.
const char* PlatformLabelFromId(int32_t id) {
    switch (id) {
        case 0: return "Windows";
        case 1: return "Steam";
        case 2: return "PS4";
        case 3: return "PS5";
        case 5: return "Switch 2";
        default: return "";
    }
}

std::string NormalizePlatformLabel(const std::string& raw) {
    if (raw.empty()) {
        return {};
    }
    std::string lower;
    lower.reserve(raw.size());
    for (unsigned char ch : raw) {
        if (!std::isspace(ch)) {
            lower.push_back(static_cast<char>(std::tolower(ch)));
        }
    }
    if (lower == "0" || lower == "windows") return "Windows";
    if (lower == "1" || lower == "steam") return "Steam";
    if (lower == "2" || lower == "ps4" || lower == "playstation4") return "PS4";
    if (lower == "3" || lower == "ps5" || lower == "playstation5") return "PS5";
    if (lower == "5" || lower == "switch" || lower == "switch2" || lower == "ns2") return "Switch 2";
    return raw;
}

std::string NormalizeEntityId(const std::string& raw) {
    if (raw.empty()) {
        return {};
    }
    size_t start = 0;
    while (start + 1 < raw.size() && raw[start] == '0') {
        ++start;
    }
    std::string out;
    out.reserve(raw.size() - start);
    for (size_t i = start; i < raw.size(); ++i) {
        out.push_back(static_cast<char>(std::toupper(static_cast<unsigned char>(raw[i]))));
    }
    return out;
}

bool ExtractEntityIdFromMember(const void* member, std::string& outId) {
    outId.clear();
    if (!member || !IsReadableRange(member, sizeof(PFEntityKey))) {
        return false;
    }
    PFEntityKey ek{};
    std::memcpy(&ek, member, sizeof(ek));
    if (!ek.id) {
        return false;
    }
    std::string id;
    if (!SafeReadCString(ek.id, 64, id, true) || id.empty()) {
        return false;
    }
    for (unsigned char ch : id) {
        if (ch < 0x21 || ch > 0x7E) {
            return false;
        }
    }
    outId.swap(id);
    return true;
}

// Upsert helper (caller must hold g_peerMetaLock). Never overwrites a non-empty field with "".
void UpsertPeerIdentityLocked(
    const std::string& normKey,
    const std::string& inGameName,
    const std::string& platformName,
    const std::string& platform,
    ULONGLONG now) {
    if (normKey.empty()) {
        return;
    }
    auto it = g_peerMetaByEntityId.find(normKey);
    if (it == g_peerMetaByEntityId.end()) {
        if (g_peerMetaByEntityId.size() >= kMaxPeerMetaEntries) {
            auto oldest = g_peerMetaByEntityId.begin();
            for (auto jt = g_peerMetaByEntityId.begin(); jt != g_peerMetaByEntityId.end(); ++jt) {
                if (jt->second.updatedMs < oldest->second.updatedMs) {
                    oldest = jt;
                }
            }
            if (oldest != g_peerMetaByEntityId.end()) {
                g_peerMetaByEntityId.erase(oldest);
            }
        }
        it = g_peerMetaByEntityId.emplace(normKey, PeerIdentity{}).first;
    }
    if (!inGameName.empty()) {
        it->second.inGameName = inGameName;
    }
    if (!platformName.empty()) {
        it->second.name = platformName;
    }
    if (!platform.empty()) {
        it->second.platform = NormalizePlatformLabel(platform);
    }
    it->second.updatedMs = now;
}

// Persistent session-wide entityId -> {inGameName, name, platform} cache (never wiped on PartyCleanup/lobby switch).
void RecordPeerMetaField(const std::string& entityId, bool isName, const std::string& value, ULONGLONG now) {
    if (!g_peerMetaLockInit || entityId.empty() || value.empty()) {
        return;
    }
    std::string normKey = NormalizeEntityId(entityId);
    if (normKey.empty()) {
        return;
    }
    EnterCriticalSection(&g_peerMetaLock);
    if (isName) {
        UpsertPeerIdentityLocked(normKey, {}, value, {}, now);
    } else {
        UpsertPeerIdentityLocked(normKey, {}, {}, value, now);
    }
    LeaveCriticalSection(&g_peerMetaLock);
}

void RecordPeerMeta(const std::string& entityId, const std::string& key, const std::string& value) {
    if (key == "member_platform_user_name") {
        RecordPeerMetaField(entityId, true, value, GetTickCount64());
    } else if (key == "member_platform") {
        RecordPeerMetaField(entityId, false, value, GetTickCount64());
    }
}

void RecordIdContainer(const std::string& idContainer) {
    if (!g_peerMetaLockInit) {
        return;
    }
    EnterCriticalSection(&g_peerMetaLock);
    g_lastIdContainer = idContainer;
    LeaveCriticalSection(&g_peerMetaLock);
}

void RecordLeaderName(const std::string& leaderName) {
    if (!g_peerMetaLockInit || leaderName.empty()) {
        return;
    }
    EnterCriticalSection(&g_peerMetaLock);
    g_lastLeaderName = leaderName;
    LeaveCriticalSection(&g_peerMetaLock);
}

void ClearIdContainer() {
    if (!g_peerMetaLockInit) {
        return;
    }
    EnterCriticalSection(&g_peerMetaLock);
    g_lastIdContainer.clear();
    g_lastLeaderName.clear();
    LeaveCriticalSection(&g_peerMetaLock);
}

struct IdContainerSlot {
    int slot = -1;
    std::string entityId;
    std::string normId;
    int joinOrder = 0;
};

// Parses lobby property "id_container" ("<total> 0:<eid0>:<flag0> 1:<eid1>:<flag1> ...")
// and extracts active slots where <eid> is non-empty and <flag> != 0.
std::vector<IdContainerSlot> ParseIdContainerSlots(const std::string& raw) {
    std::vector<IdContainerSlot> result;
    size_t pos = 0;
    while (pos < raw.size()) {
        while (pos < raw.size() && std::isspace(static_cast<unsigned char>(raw[pos]))) {
            ++pos;
        }
        if (pos >= raw.size()) {
            break;
        }
        size_t end = pos;
        while (end < raw.size() && !std::isspace(static_cast<unsigned char>(raw[end]))) {
            ++end;
        }
        std::string tok = raw.substr(pos, end - pos);
        pos = end;

        size_t c1 = tok.find(':');
        if (c1 == std::string::npos) {
            continue;
        }
        size_t c2 = tok.find(':', c1 + 1);
        if (c2 == std::string::npos) {
            continue;
        }
        std::string slotStr = tok.substr(0, c1);
        std::string eid = tok.substr(c1 + 1, c2 - c1 - 1);
        std::string flagStr = tok.substr(c2 + 1);
        if (eid.empty() || eid.size() > 64 || flagStr.empty()) {
            continue;
        }
        char* flagEnd = nullptr;
        long flagVal = std::strtol(flagStr.c_str(), &flagEnd, 10);
        if (flagEnd == flagStr.c_str() || flagVal == 0) {
            continue;
        }
        bool validEid = true;
        bool allZero = true;
        for (unsigned char ch : eid) {
            if (ch < 0x21 || ch > 0x7E) {
                validEid = false;
                break;
            }
            if (ch != '0') {
                allZero = false;
            }
        }
        if (!validEid || allZero) {
            continue;
        }
        int slotIdx = -1;
        if (!slotStr.empty()) {
            char* slotEnd = nullptr;
            long sVal = std::strtol(slotStr.c_str(), &slotEnd, 10);
            if (slotEnd != slotStr.c_str() && sVal >= 0 && sVal <= 7) {
                slotIdx = static_cast<int>(sVal);
            }
        }
        IdContainerSlot entry{};
        entry.slot = slotIdx;
        entry.entityId = eid;
        entry.normId = NormalizeEntityId(eid);
        entry.joinOrder = static_cast<int>(flagVal);
        if (!entry.normId.empty()) {
            result.push_back(entry);
        }
    }
    return result;
}

// --- Deterministic player in-game nickname & LobbyPlayFab member targets -----
struct PlayerNameTargets {
    bool hasLobby = false;
    uintptr_t ppLobbyMgr = 0;
    uint32_t lobbyVecBegin = 0x180;
    uint32_t lobbyVecEnd = 0x188;
    uint32_t lobbyMemberStride = 0x60;
    uint32_t lobbySlotOff = 0x28;

    bool hasSaveRoot = false;
    uintptr_t ppSaveRoot = 0;
    uint32_t onlineTableOff = 0xDC0;
    uint32_t activeTableOff = 0xD40;
    uint32_t charaNameOff = 0x34F8;
    uint32_t charaSlotOff = 0x3524;
    uint32_t charaIDOff = 0x3528;

    bool hasLocalProfile = false;
    uintptr_t ppLocalProfile = 0;
    uint32_t localNameOff = 0x434;

    bool hasSBA = false;
    uintptr_t pSbaSlotHandles = 0;
    uintptr_t ppEntityTable = 0;
};

PlayerNameTargets g_nameTargets{};
std::atomic<bool> g_playerNameTargetsAttempted{false};
std::atomic<bool> g_playerNameTargetsReady{false};

void ResolvePlayerNameTargets();

// --- Lobby / room departure probe ------------------------------------------
// Read-only telemetry for the "room fills up -> 准备出发 -> nothing happens" hang.
// Observes (1) which PlayFab lobby / search property keys the game polls and what
// values it reads back, (2) which lobby state-change types keep arriving, and
// (3) a per-frame trace of the quest-match FSM, lobby object and quest manager.
// No game state is written here.
using FnPFLobbyGetProp = int32_t(__fastcall*)(void* lobby, const char* key, const char** value);
using FnPFLobbyGetMemberProp = int32_t(__fastcall*)(void* lobby, void* member, const char* key, const char** value);
// 与 PFLobbyGetMemberProperty 同构：lobby 在第一个参数，少了它会把 member 当 lobby 用 → 崩溃
using FnPFLobbyGetMemberPropertyKeys = int32_t(__fastcall*)(void* lobby, void* member, uint32_t* count, const char*** keys);
using FnStartProcessingLobbyStateChanges = int32_t(__fastcall*)(
    void* handle,
    uint32_t* count,
    const void* const** changes);

void** g_iatGetLobbyProp = nullptr;
void** g_iatGetSearchProp = nullptr;
void** g_iatGetMemberProp = nullptr;
void** g_iatStartLobbySC = nullptr;
FnPFLobbyGetProp g_origGetLobbyProp = nullptr;
FnPFLobbyGetProp g_origGetSearchProp = nullptr;
FnPFLobbyGetMemberProp g_origGetMemberProp = nullptr;

FnStartProcessingLobbyStateChanges g_origStartLobbySC = nullptr;
std::atomic<bool> g_hasLobbyProbe{false};
FnPFLobbyGetMemberPropertyKeys g_fnGetMemberPropKeys = nullptr;
void* g_enumeratedLobby = nullptr;
char g_enumeratedMemberIds[8][65] = {};
int g_enumeratedMemberCount = 0;

constexpr int kPropSlots = 20;
constexpr int kScTypes = 20;
constexpr int kRoomTraceCap = 48;

struct PropSample {
    char key[40];
    char value[72];
    uint32_t count;
    int32_t lastHr;
    unsigned long long firstMs;
    unsigned long long lastMs;
};

PropSample g_lobbyProps[kPropSlots];
PropSample g_searchProps[kPropSlots];
PropSample g_memberProps[kPropSlots];
std::atomic<uint64_t> g_lobbyPropCalls{0};
std::atomic<uint64_t> g_searchPropCalls{0};
std::atomic<uint64_t> g_memberPropCalls{0};
std::atomic<uint64_t> g_lobbyScCalls{0};
std::atomic<uint64_t> g_lobbyScTotal{0};
uint32_t g_lobbyScHist[kScTypes];
uint32_t g_partyScHist[32];
std::atomic<uint64_t> g_partyScCalls{0};
std::atomic<uint64_t> g_partyScTotal{0};
CRITICAL_SECTION g_probeLock;
bool g_probeLockInit = false;

struct RoomSample {
    unsigned long long t;
    int scene;
    int netMode;
    int fsmState;
    int fsmResult;
    int fsmErr;
    int lpErr;
    int lpJoining;
    uint32_t questId;
    uint32_t lpQuest;
    uint64_t readyBits;
    uint8_t readyAll[32];
    uint64_t propCalls;
    uint64_t scTotal;
};

RoomSample g_roomTrace[kRoomTraceCap];
int g_roomTraceCount = 0;
int g_roomTraceNext = 0;

// Raw heads of the most recent Party / Lobby state changes, so the actual
// structure layout and the room traffic can be inspected without a debugger.
// Only the first 64 / 48 bytes are kept, deduplicated by content.
constexpr int kPartyMsgCap = 8;
constexpr int kPartyMsgBytes = 64;
struct PartyMsgSample {
    unsigned long long t;
    uint8_t bytes[kPartyMsgBytes];
};
PartyMsgSample g_partyMsgs[kPartyMsgCap];
int g_partyMsgCount = 0;
int g_partyMsgNext = 0;

constexpr int kLobbyScCap = 8;
constexpr int kLobbyScBytes = 48;
struct LobbyScSample {
    unsigned long long t;
    int32_t type;
    uint8_t bytes[kLobbyScBytes];
};
LobbyScSample g_lobbyScSamples[kLobbyScCap];
int g_lobbyScSampleCount = 0;
int g_lobbyScSampleNext = 0;

bool TryInstallLobbyProbe();
void SampleRoomState();

// 新房间加入完成后清空成员属性探针，保证 /health 里的顺序就是本房间的入队顺序。
void ClearMemberPropsProbe() {
    if (!g_probeLockInit) {
        return;
    }
    EnterCriticalSection(&g_probeLock);
    std::memset(g_memberProps, 0, sizeof(g_memberProps));
    std::memset(g_enumeratedMemberIds, 0, sizeof(g_enumeratedMemberIds));
    g_enumeratedMemberCount = 0;
    g_enumeratedLobby = nullptr;
    LeaveCriticalSection(&g_probeLock);
}

void RecordProp(PropSample* table, const char* key, const char* value, int32_t hr) {
    if (!key || !g_probeLockInit) {
        return;
    }
    EnterCriticalSection(&g_probeLock);
    int slot = -1;
    for (int i = 0; i < kPropSlots; ++i) {
        if (table[i].key[0] != 0 && std::strncmp(table[i].key, key, sizeof(table[i].key) - 1) == 0) {
            slot = i;
            break;
        }
    }
    if (slot < 0) {
        for (int i = 0; i < kPropSlots; ++i) {
            if (table[i].key[0] == 0) {
                slot = i;
                break;
            }
        }
    }
    if (slot >= 0) {
        PropSample& s = table[slot];
        if (s.key[0] == 0) {
            std::snprintf(s.key, sizeof(s.key), "%s", key);
            s.firstMs = GetTickCount64();
        }
        s.count++;
        s.lastHr = hr;
        s.lastMs = GetTickCount64();
        if (value) {
            std::snprintf(s.value, sizeof(s.value), "%s", value);
        } else {
            s.value[0] = '\0';
        }
    }
    LeaveCriticalSection(&g_probeLock);
}

int32_t __fastcall HookedGetLobbyProperty(void* lobby, const char* key, const char** value) {
    int32_t hr = g_origGetLobbyProp ? g_origGetLobbyProp(lobby, key, value) : -1;
    ULONGLONG now = GetTickCount64();
    bool probeOn = IsProbeActive(now);

    if (hr >= 0 && key && value && *value) {
        if (key[0] == 'i' && std::strcmp(key, "id_container") == 0) {
            std::string idContainerStr;
            if (SafeReadCString(*value, 512, idContainerStr, false) && !idContainerStr.empty()) {
                RecordIdContainer(idContainerStr);
            }
        } else if (key[0] == 'l' && std::strcmp(key, "leader_name") == 0) {
            std::string leaderRaw;
            if (SafeReadCString(*value, 128, leaderRaw, false)) {
                std::string cleaned = CleanGameNickname(
                    reinterpret_cast<const uint8_t*>(leaderRaw.data()), leaderRaw.size());
                if (!cleaned.empty()) {
                    RecordLeaderName(cleaned);
                }
            }
        }
    }
    if (!probeOn) {
        return hr;
    }

    g_lobbyPropCalls.fetch_add(1, std::memory_order_relaxed);
    const char* text = nullptr;
    if (hr >= 0 && value && IsReadableRange(value, sizeof(void*))) {
        const char* raw = nullptr;
        std::memcpy(&raw, value, sizeof(raw));
        if (raw && IsReadableRange(raw, 1)) {
            text = raw;
        }
    }
    RecordProp(g_lobbyProps, key, text, hr);
    return hr;
}

int32_t __fastcall HookedGetSearchProperty(void* lobby, const char* key, const char** value) {
    int32_t hr = g_origGetSearchProp ? g_origGetSearchProp(lobby, key, value) : -1;
    if (!IsProbeActive(GetTickCount64())) {
        return hr;
    }
    g_searchPropCalls.fetch_add(1, std::memory_order_relaxed);
    const char* text = nullptr;
    if (hr >= 0 && value && IsReadableRange(value, sizeof(void*))) {
        const char* raw = nullptr;
        std::memcpy(&raw, value, sizeof(raw));
        if (raw && IsReadableRange(raw, 1)) {
            text = raw;
        }
    }
    RecordProp(g_searchProps, key, text, hr);
    return hr;
}

// PFLobbyGetMemberProperty(PFLobbyHandle lobby, const PFEntityKey* member,
//                          const char* key, const char** value)
// Verified against the call at 0x143BD3A01 (and all 6 callsites in sub_143BD2B90 + sub_143BD3780):
// rcx=lobby, rdx=const PFEntityKey* member, r8=key, r9=out.
// NOTE: forwarding all four arguments is mandatory - dropping r9 makes PlayFab
// write the value pointer through whatever garbage is left in r9.
int32_t __fastcall HookedGetMemberProperty(void* lobby, void* member, const char* key, const char** value) {
    int32_t hr = g_origGetMemberProp
        ? g_origGetMemberProp(lobby, member, key, value)
        : -1;
    ULONGLONG now = GetTickCount64();
    bool probeOn = IsProbeActive(now);

    if (!probeOn) {
        if (hr >= 0 && member && key && key[0] == 'm' && value && *value) {
            bool isName = (std::strcmp(key, "member_platform_user_name") == 0);
            bool isPlatform = !isName && (std::strcmp(key, "member_platform") == 0);
            if (isName || isPlatform) {
                std::string entityId;
                std::string valStr;
                if (ExtractEntityIdFromMember(member, entityId) &&
                    SafeReadCString(*value, 128, valStr, false)) {
                    RecordPeerMetaField(entityId, isName, valStr, now);
                }
            }
        }
        return hr;
    }

    g_memberPropCalls.fetch_add(1, std::memory_order_relaxed);

    std::string keyStr;
    if (key) {
        SafeReadCString(key, 64, keyStr, true);
    }

    std::string valStr;
    bool hasVal = false;
    if (hr >= 0 && value && IsReadableRange(value, sizeof(void*))) {
        const char* raw = nullptr;
        std::memcpy(&raw, value, sizeof(raw));
        if (raw && SafeReadCString(raw, 128, valStr, false)) {
            hasVal = true;
        }
    }

    std::string entityId;
    bool hasEntityId = (hr >= 0) && ExtractEntityIdFromMember(member, entityId);
    if (hasEntityId && hasVal && !keyStr.empty()) {
        RecordPeerMeta(entityId, keyStr, valStr);
    }

    // Keep one entry per member: suffix the key with the member id (or handle fallback).
    char handleSuffix[24];
    if (hasEntityId) {
        std::snprintf(handleSuffix, sizeof(handleSuffix), "@%.12s", entityId.c_str());
    } else {
        std::snprintf(handleSuffix, sizeof(handleSuffix), "@%llx",
                      static_cast<unsigned long long>(reinterpret_cast<uintptr_t>(member) & 0xFFFFFF));
    }
    char keyWithMember[56];
    std::snprintf(keyWithMember, sizeof(keyWithMember), "%s%s",
                  keyStr.empty() ? "?" : keyStr.c_str(), handleSuffix);
    RecordProp(g_memberProps, keyWithMember, hasVal ? valStr.c_str() : nullptr, hr);

    // Probe-only: enumerate all property keys once per member entity.
    if (hr >= 0 && member && lobby && g_origGetMemberProp) {
        char dedupKey[65];
        if (hasEntityId) {
            std::snprintf(dedupKey, sizeof(dedupKey), "%s", entityId.c_str());
        } else {
            std::snprintf(dedupKey, sizeof(dedupKey), "ptr:%llx",
                          static_cast<unsigned long long>(reinterpret_cast<uintptr_t>(member)));
        }
        bool already = false;
        if (g_probeLockInit) {
            EnterCriticalSection(&g_probeLock);
            if (g_enumeratedLobby && g_enumeratedLobby != lobby) {
                std::memset(g_enumeratedMemberIds, 0, sizeof(g_enumeratedMemberIds));
                g_enumeratedMemberCount = 0;
            }
            g_enumeratedLobby = lobby;
            for (int i = 0; i < g_enumeratedMemberCount; ++i) {
                if (std::strcmp(g_enumeratedMemberIds[i], dedupKey) == 0) {
                    already = true;
                    break;
                }
            }
            if (!already && g_enumeratedMemberCount < 8) {
                std::snprintf(g_enumeratedMemberIds[g_enumeratedMemberCount],
                              sizeof(g_enumeratedMemberIds[0]), "%s", dedupKey);
                g_enumeratedMemberCount++;
            }
            LeaveCriticalSection(&g_probeLock);
        }
        if (!already) {
            if (!g_fnGetMemberPropKeys) {
                HMODULE mod = GetModuleHandleA("PlayFabMultiplayerWin.dll");
                if (mod) {
                    g_fnGetMemberPropKeys = reinterpret_cast<FnPFLobbyGetMemberPropertyKeys>(
                        reinterpret_cast<void*>(GetProcAddress(mod, "PFLobbyGetMemberPropertyKeys")));
                }
            }
            if (g_fnGetMemberPropKeys) {
                uint32_t keyCount = 0;
                const char** keys = nullptr;
                if (g_fnGetMemberPropKeys(lobby, member, &keyCount, &keys) == 0 && keys &&
                    keyCount > 0 && keyCount <= 64 &&
                    IsReadableRange(keys, static_cast<size_t>(keyCount) * sizeof(void*))) {
                    if (keyCount > 12) {
                        keyCount = 12;
                    }
                    for (uint32_t k = 0; k < keyCount; ++k) {
                        const char* propKey = keys[k];
                        std::string propKeyStr;
                        if (!propKey || !SafeReadCString(propKey, 64, propKeyStr, true) || propKeyStr.empty()) {
                            continue;
                        }
                        const char* propValue = nullptr;
                        std::string propValStr;
                        if (g_origGetMemberProp(lobby, member, propKey, &propValue) != 0 ||
                            !propValue || !SafeReadCString(propValue, 128, propValStr, false)) {
                            continue;
                        }
                        if (hasEntityId) {
                            RecordPeerMeta(entityId, propKeyStr, propValStr);
                        }
                        char enumKey[56];
                        std::snprintf(enumKey, sizeof(enumKey), "%s%s", propKeyStr.c_str(), handleSuffix);
                        RecordProp(g_memberProps, enumKey, propValStr.c_str(), 0);
                    }
                }
            }
        }
    }
    return hr;
}

int32_t __fastcall HookedStartProcessingLobbyStateChanges(
    void* handle,
    uint32_t* count,
    const void* const** changes) {
    int32_t hr = g_origStartLobbySC ? g_origStartLobbySC(handle, count, changes) : -1;
    if (hr < 0 || !count) {
        return hr;
    }
    ULONGLONG now = GetTickCount64();
    if (!IsProbeActive(now) || !g_probeLockInit) {
        return hr;
    }
    uint32_t n = *count;
    g_lobbyScCalls.fetch_add(1, std::memory_order_relaxed);
    if (n == 0) {
        return hr;
    }
    g_lobbyScTotal.fetch_add(n, std::memory_order_relaxed);
    uint32_t capped = n > 64 ? 64 : n;
    if (changes && IsReadableRange(changes, static_cast<size_t>(capped) * sizeof(void*))) {
        EnterCriticalSection(&g_probeLock);
        for (uint32_t i = 0; i < capped; ++i) {
            const void* sc = changes[i];
            if (!sc || !IsReadableRange(sc, sizeof(int32_t))) {
                continue;
            }
            int32_t type = 0;
            std::memcpy(&type, sc, sizeof(type));
            if (type >= 0 && type < kScTypes) {
                g_lobbyScHist[type]++;
            }
            if (type >= 0 && type <= 15 && IsReadableRange(sc, kLobbyScBytes)) {
                LobbyScSample sample{};
                sample.t = now;
                sample.type = type;
                std::memcpy(sample.bytes, sc, kLobbyScBytes);
                bool duplicate = false;
                if (g_lobbyScSampleCount > 0) {
                    const LobbyScSample& prev =
                        g_lobbyScSamples[(g_lobbyScSampleNext + kLobbyScCap - 1) % kLobbyScCap];
                    duplicate = prev.type == sample.type &&
                                std::memcmp(prev.bytes, sample.bytes, kLobbyScBytes) == 0;
                }
                if (!duplicate) {
                    g_lobbyScSamples[g_lobbyScSampleNext] = sample;
                    g_lobbyScSampleNext = (g_lobbyScSampleNext + 1) % kLobbyScCap;
                    if (g_lobbyScSampleCount < kLobbyScCap) {
                        g_lobbyScSampleCount++;
                    }
                }
            }
        }
        LeaveCriticalSection(&g_probeLock);
    }
    return hr;
}

void SampleRoomState() {
    static unsigned long long lastSampleMs = 0;
    unsigned long long now = GetTickCount64();
    if (lastSampleMs != 0 && now >= lastSampleMs && now - lastSampleMs < 200) {
        return;
    }
    lastSampleMs = now;

    RoomSample s{};
    s.t = now;
    s.scene = (g_pSceneState && IsReadableRange(const_cast<const int32_t*>(g_pSceneState), sizeof(int32_t)))
                  ? static_cast<int>(*g_pSceneState)
                  : -1;

    uintptr_t netCtx = (g_ppNetworkCtx && IsReadableRange(g_ppNetworkCtx, sizeof(uintptr_t))) ? *g_ppNetworkCtx : 0;
    s.netMode = (netCtx && IsReadableRange(reinterpret_cast<const void*>(netCtx + 4), sizeof(int32_t)))
                    ? static_cast<int>(*reinterpret_cast<const int32_t*>(netCtx + 4))
                    : -1;

    s.fsmState = -1;
    s.fsmResult = -1;
    s.fsmErr = -1;
    uintptr_t gameMgr = (g_ppGameMgr && IsReadableRange(g_ppGameMgr, sizeof(uintptr_t))) ? *g_ppGameMgr : 0;
    if (gameMgr && IsReadableRange(reinterpret_cast<const void*>(gameMgr + 0x6CD68), sizeof(uintptr_t))) {
        uintptr_t* slot = *reinterpret_cast<uintptr_t**>(gameMgr + 0x6CD68);
        if (slot && IsReadableRange(slot, sizeof(uintptr_t)) && *slot &&
            IsReadableRange(reinterpret_cast<const void*>(*slot), 0x38)) {
            uintptr_t fsm = *slot;
            std::memcpy(&s.fsmResult, reinterpret_cast<const void*>(fsm + 0x08), sizeof(int32_t));
            std::memcpy(&s.fsmState, reinterpret_cast<const void*>(fsm + 0x10), sizeof(int32_t));
            std::memcpy(&s.fsmErr, reinterpret_cast<const void*>(fsm + 0x34), sizeof(int32_t));
        }
    }

    s.lpErr = -1;
    s.lpJoining = -1;
    s.lpQuest = 0;
    uintptr_t lobbyObj = g_diagLobbyObj.load(std::memory_order_acquire);
    if (lobbyObj && IsReadableRange(reinterpret_cast<const void*>(lobbyObj), 0x230)) {
        const uint8_t* lp = reinterpret_cast<const uint8_t*>(lobbyObj);
        std::memcpy(&s.lpErr, lp + 0x14, sizeof(int32_t));
        s.lpJoining = lp[0x222];
        std::memcpy(&s.lpQuest, lp + 0x21C, sizeof(uint32_t));
    }

    s.questId = 0;
    uintptr_t questMgr = (g_ppQuestMgr && IsReadableRange(g_ppQuestMgr, sizeof(uintptr_t))) ? *g_ppQuestMgr : 0;
    if (questMgr && IsReadableRange(reinterpret_cast<const void*>(questMgr), 0x650)) {
        std::memcpy(&s.questId, reinterpret_cast<const void*>(questMgr + 0x64C), sizeof(uint32_t));
    }

    s.propCalls = g_lobbyPropCalls.load(std::memory_order_relaxed) + g_searchPropCalls.load(std::memory_order_relaxed);
    s.scTotal = g_lobbyScTotal.load(std::memory_order_relaxed);

    s.readyBits = 0;
    std::memset(s.readyAll, 0, sizeof(s.readyAll));
    uintptr_t readyMgr = (g_ppReadyMgr && IsReadableRange(g_ppReadyMgr, sizeof(uintptr_t))) ? *g_ppReadyMgr : 0;
    if (readyMgr && IsReadableRange(reinterpret_cast<const void*>(readyMgr + 0x08), sizeof(uint64_t))) {
        std::memcpy(&s.readyBits, reinterpret_cast<const void*>(readyMgr + 0x08), sizeof(uint64_t));
    }
    if (readyMgr && IsReadableRange(reinterpret_cast<const void*>(readyMgr + 0x08), 32)) {
        std::memcpy(s.readyAll, reinterpret_cast<const void*>(readyMgr + 0x08), 32);
    }

    if (g_roomTraceCount > 0) {
        const RoomSample& prev = g_roomTrace[(g_roomTraceNext + kRoomTraceCap - 1) % kRoomTraceCap];
        if (prev.scene == s.scene && prev.netMode == s.netMode && prev.fsmState == s.fsmState &&
            prev.fsmResult == s.fsmResult && prev.fsmErr == s.fsmErr && prev.lpErr == s.lpErr &&
            prev.lpJoining == s.lpJoining && prev.questId == s.questId && prev.lpQuest == s.lpQuest &&
            prev.readyBits == s.readyBits && std::memcmp(prev.readyAll, s.readyAll, 32) == 0 &&
            prev.scTotal == s.scTotal) {
            return;
        }
    }
    if (!g_probeLockInit) {
        return;
    }
    EnterCriticalSection(&g_probeLock);
    g_roomTrace[g_roomTraceNext] = s;
    g_roomTraceNext = (g_roomTraceNext + 1) % kRoomTraceCap;
    if (g_roomTraceCount < kRoomTraceCap) {
        g_roomTraceCount++;
    }
    LeaveCriticalSection(&g_probeLock);
}

void** FindEXEImportSlot(const char* funcName) {
    uintptr_t base = reinterpret_cast<uintptr_t>(GetModuleHandleW(nullptr));
    if (!base) return nullptr;

    const auto* dos = reinterpret_cast<const IMAGE_DOS_HEADER*>(base);
    if (dos->e_magic != IMAGE_DOS_SIGNATURE) return nullptr;
    const auto* nt = reinterpret_cast<const IMAGE_NT_HEADERS64*>(base + dos->e_lfanew);
    if (nt->Signature != IMAGE_NT_SIGNATURE) return nullptr;

    const auto& impDir = nt->OptionalHeader.DataDirectory[IMAGE_DIRECTORY_ENTRY_IMPORT];
    if (impDir.VirtualAddress == 0) return nullptr;

    const auto* desc = reinterpret_cast<const IMAGE_IMPORT_DESCRIPTOR*>(base + impDir.VirtualAddress);
    while (desc->Name != 0) {
        uintptr_t origFirst = desc->OriginalFirstThunk ? desc->OriginalFirstThunk : desc->FirstThunk;
        const auto* thunk = reinterpret_cast<const IMAGE_THUNK_DATA64*>(base + origFirst);
        auto* iat = reinterpret_cast<void**>(base + desc->FirstThunk);
        for (size_t i = 0; thunk[i].u1.AddressOfData != 0; ++i) {
            if ((thunk[i].u1.Ordinal & IMAGE_ORDINAL_FLAG64) == 0) {
                const auto* ibn = reinterpret_cast<const IMAGE_IMPORT_BY_NAME*>(base + thunk[i].u1.AddressOfData);
                if (std::strcmp(reinterpret_cast<const char*>(ibn->Name), funcName) == 0) {
                    return &iat[i];
                }
            }
        }
        ++desc;
    }
    return nullptr;
}

bool PatchIATSlot(void** slot, void* hookFn, void** origOut) {
    if (!slot || !IsReadableRange(slot, sizeof(void*)) || *slot == nullptr) {
        return false;
    }
    if (*slot == hookFn) {
        return true;
    }
    DWORD oldProt = 0;
    if (!VirtualProtect(slot, sizeof(void*), PAGE_READWRITE, &oldProt)) {
        return false;
    }
    if (origOut) {
        *origOut = *slot;
    }
    *slot = hookFn;
    DWORD unused = 0;
    VirtualProtect(slot, sizeof(void*), oldProt, &unused);
    return true;
}

void RestoreIATSlot(void** slot, void* hookFn, void* origFn) {
    if (!slot || !origFn || !IsReadableRange(slot, sizeof(void*)) || *slot != hookFn) {
        return;
    }
    DWORD oldProt = 0;
    if (VirtualProtect(slot, sizeof(void*), PAGE_READWRITE, &oldProt)) {
        *slot = origFn;
        DWORD unused = 0;
        VirtualProtect(slot, sizeof(void*), oldProt, &unused);
    }
}

const IMAGE_SECTION_HEADER* FindPESection(uintptr_t base, const char* name) {
    if (!base || !name) return nullptr;
    const auto* dos = reinterpret_cast<const IMAGE_DOS_HEADER*>(base);
    if (dos->e_magic != IMAGE_DOS_SIGNATURE) return nullptr;
    const auto* nt = reinterpret_cast<const IMAGE_NT_HEADERS64*>(base + dos->e_lfanew);
    if (nt->Signature != IMAGE_NT_SIGNATURE) return nullptr;

    const IMAGE_SECTION_HEADER* sec = IMAGE_FIRST_SECTION(nt);
    size_t nameLen = std::strlen(name);
    for (WORD i = 0; i < nt->FileHeader.NumberOfSections; ++i) {
        const char* secName = reinterpret_cast<const char*>(sec[i].Name);
        if (std::strncmp(secName, name, 8) == 0 ||
            (nameLen == 8 && std::memcmp(secName, name, 8) == 0)) {
            return &sec[i];
        }
    }
    return nullptr;
}

bool ResolveTargets() {
    uintptr_t base = reinterpret_cast<uintptr_t>(GetModuleHandleW(nullptr));
    if (!base) return false;

    void** iatSlot = FindEXEImportSlot("SteamAPI_RunCallbacks");
    if (!iatSlot) return false;

    const IMAGE_SECTION_HEADER* textSec = FindPESection(base, ".text");
    if (!textSec) return false;

    const uint8_t* textPtr = reinterpret_cast<const uint8_t*>(base + textSec->VirtualAddress);
    size_t textSize = textSec->Misc.VirtualSize;
    static const uint8_t kNeedle[7] = {0xBA, 0x51, 0x01, 0x00, 0x00, 0xFF, 0x15};

    uintptr_t* resolvedObjPtr = nullptr;
    for (size_t i = 80; i + sizeof(kNeedle) <= textSize; ++i) {
        if (std::memcmp(textPtr + i, kNeedle, sizeof(kNeedle)) == 0) {
            for (size_t j = i - 80; j + 7 <= i; ++j) {
                if (textPtr[j] == 0x48 && textPtr[j + 1] == 0x89 && textPtr[j + 2] == 0x0D) {
                    int32_t disp = 0;
                    std::memcpy(&disp, textPtr + j + 3, sizeof(disp));
                    uintptr_t nextRip = reinterpret_cast<uintptr_t>(textPtr + j + 7);
                    resolvedObjPtr = reinterpret_cast<uintptr_t*>(nextRip + disp);
                    break;
                }
            }
            if (resolvedObjPtr) break;
        }
    }
    if (!resolvedObjPtr) return false;

    g_iatRunCallbacks = iatSlot;
    g_joinCallbackObjPtr = resolvedObjPtr;
    return true;
}

bool ResolveQuestJoinSlot() {
    if (g_vtableQuestJoinSlot) {
        return true;
    }
    uintptr_t base = reinterpret_cast<uintptr_t>(GetModuleHandleW(nullptr));
    if (!base) return false;

    const IMAGE_SECTION_HEADER* textSec = FindPESection(base, ".text");
    const IMAGE_SECTION_HEADER* rdataSec = FindPESection(base, ".rdata");
    if (!textSec || !rdataSec) return false;

    const uint8_t* textPtr = reinterpret_cast<const uint8_t*>(base + textSec->VirtualAddress);
    size_t textSize = textSec->Misc.VirtualSize;
    static const uint8_t kQuestJoinPrologue[48] = {
        0x55, 0x41, 0x57, 0x41, 0x56, 0x41, 0x55, 0x41, 0x54, 0x56, 0x57, 0x53,
        0x48, 0x81, 0xEC, 0x38, 0x01, 0x00, 0x00, 0x48, 0x8D, 0xAC, 0x24, 0x80,
        0x00, 0x00, 0x00, 0x48, 0xC7, 0x85, 0xB0, 0x00, 0x00, 0x00, 0xFE, 0xFF,
        0xFF, 0xFF, 0x41, 0xBE, 0x04, 0x00, 0x00, 0x00, 0x80, 0xB9, 0x22, 0x02
    };
    static const uint8_t kQuestJoinCheck[6] = {0x0F, 0xB6, 0x57, 0x61, 0x85, 0xC0};

    uintptr_t fnAddr = 0;
    size_t textMatches = 0;
    for (size_t i = 0; i + 0x30E <= textSize; ++i) {
        if (std::memcmp(textPtr + i, kQuestJoinPrologue, sizeof(kQuestJoinPrologue)) == 0 &&
            std::memcmp(textPtr + i + 0x308, kQuestJoinCheck, sizeof(kQuestJoinCheck)) == 0) {
            fnAddr = reinterpret_cast<uintptr_t>(textPtr + i);
            ++textMatches;
        }
    }
    if (textMatches != 1 || fnAddr == 0) {
        return false;
    }

    const uint8_t* rdataPtr = reinterpret_cast<const uint8_t*>(base + rdataSec->VirtualAddress);
    size_t rdataSize = rdataSec->Misc.VirtualSize;
    void** foundSlot = nullptr;
    size_t rdataMatches = 0;
    for (size_t i = 0; i + sizeof(uintptr_t) <= rdataSize; i += sizeof(uintptr_t)) {
        uintptr_t val = 0;
        std::memcpy(&val, rdataPtr + i, sizeof(val));
        if (val == fnAddr) {
            foundSlot = reinterpret_cast<void**>(const_cast<uint8_t*>(rdataPtr + i));
            ++rdataMatches;
        }
    }
    if (rdataMatches != 1 || !foundSlot) {
        return false;
    }

    g_vtableQuestJoinSlot = foundSlot;

    // Same function loads the network manager global right before taking the
    // lobby-holder pointer:
    //   0x143BC7B06  mov  rax, cs:qword_147D596B8   ; manager (fn + 0x56)
    //   0x143BC7B0D  mov  r13, [rax+18h]            ; holder
    //   0x143BC7D8D  add  r13, 90h                  ; PFLobbyHandle slot
    // Resolving it here keeps the handle lookup ASLR-safe.
    const uint8_t* managerRef = reinterpret_cast<const uint8_t*>(fnAddr) + 0x56;
    if (managerRef[0] == 0x48 && managerRef[1] == 0x8B && managerRef[2] == 0x05) {
        int32_t disp = 0;
        std::memcpy(&disp, managerRef + 3, sizeof(disp));
        uintptr_t target = reinterpret_cast<uintptr_t>(managerRef) + 7 + static_cast<intptr_t>(disp);
        if (target > 0) {
            g_ppLobbyHolderRoot = reinterpret_cast<uintptr_t*>(target);
        }
    }
    return true;
}
const uint8_t* FindUniquePattern(
    const uint8_t* start,
    size_t size,
    const uint8_t* bytes,
    const char* mask,
    size_t len) {
    if (!start || !bytes || !mask || len == 0 || size < len) {
        return nullptr;
    }
    const uint8_t* found = nullptr;
    size_t matches = 0;
    for (size_t i = 0; i + len <= size; ++i) {
        bool ok = true;
        for (size_t j = 0; j < len; ++j) {
            if (mask[j] != '?' && start[i + j] != bytes[j]) {
                ok = false;
                break;
            }
        }
        if (ok) {
            found = start + i;
            ++matches;
            if (matches > 1) {
                return nullptr;
            }
        }
    }
    return matches == 1 ? found : nullptr;
}

uintptr_t ResolveRip(
    const uint8_t* insn,
    size_t dispOff,
    size_t insnLen,
    const uint8_t* secStart,
    size_t secSize) {
    if (!insn || !secStart || insn < secStart) {
        return 0;
    }
    size_t off = static_cast<size_t>(insn - secStart);
    if (off + insnLen > secSize || dispOff + sizeof(int32_t) > insnLen) {
        return 0;
    }
    if (!IsReadableRange(insn, insnLen)) {
        return 0;
    }
    int32_t disp = 0;
    std::memcpy(&disp, insn + dispOff, sizeof(disp));
    intptr_t target = static_cast<intptr_t>(reinterpret_cast<uintptr_t>(insn) + insnLen) + static_cast<intptr_t>(disp);
    return target > 0 ? static_cast<uintptr_t>(target) : 0;
}

bool ResolveQuestMatchTargets() {
    if (g_vtableQuickMatchTickSlot && g_vtableSearchLobbySlot &&
        g_vtableIsSearchFinishedSlot && g_vtableGetSearchResultsSlot &&
        g_fnEnterQuickMatchFSM && g_fnCheckReady1 && g_fnCheckReady2 &&
        g_fnAcceptQuest && g_fnClearQuest && g_fnSetReadyFlag &&
        g_ppNetworkCtx && g_ppJoinLobbyMgr && g_ppPlayFabMgr &&
        g_ppGameMgr && g_ppQuestMgr && g_ppReadyMgr &&
        g_ppModalDialogMgr && g_pSceneState &&
        g_hasRealQmEntry.load(std::memory_order_acquire)) {
        return true;
    }

    uintptr_t base = reinterpret_cast<uintptr_t>(GetModuleHandleW(nullptr));
    if (!base) return false;
    const IMAGE_SECTION_HEADER* textSec = FindPESection(base, ".text");
    const IMAGE_SECTION_HEADER* rdataSec = FindPESection(base, ".rdata");
    if (!textSec || !rdataSec) return false;

    const uint8_t* textPtr = reinterpret_cast<const uint8_t*>(base + textSec->VirtualAddress);
    size_t textSize = textSec->Misc.VirtualSize;
    const uint8_t* rdataPtr = reinterpret_cast<const uint8_t*>(base + rdataSec->VirtualAddress);
    size_t rdataSize = rdataSec->Misc.VirtualSize;

    // 1. AOB_EnterQuickMatchFSM
    static const uint8_t kEnterBytes[] = {
        0x55, 0x56, 0x57, 0x48, 0x83, 0xEC, 0x30, 0x48, 0x8D, 0x6C, 0x24, 0x30,
        0x48, 0xC7, 0x45, 0xF8, 0xFE, 0xFF, 0xFF, 0xFF, 0x48, 0x89, 0xCE, 0x48,
        0x8B, 0x05, 0x00, 0x00, 0x00, 0x00, 0x8B, 0x40, 0x04, 0x83, 0xF8, 0x03,
        0x0F, 0x85, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8B, 0x05, 0x00, 0x00, 0x00,
        0x00, 0x80, 0x38, 0x00, 0x0F, 0x84, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8B,
        0x05, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8B, 0x40, 0x18, 0x48, 0x85, 0xC0
    };
    static const char kEnterMask[] =
        "xxxxxxxxxxxxxxxxxxxxxxxxxx????xxxxxxxx????xxx????xxxxx????xxx????xxxxxxx";
    static_assert(sizeof(kEnterBytes) == sizeof(kEnterMask) - 1, "kEnter mask mismatch");
    const uint8_t* enterMatch = FindUniquePattern(textPtr, textSize, kEnterBytes, kEnterMask, sizeof(kEnterBytes));
    if (!enterMatch) return false;

    // 2. AOB_QuickMatchHostVtable
    static const uint8_t kQmHostBytes[] = {
        0x48, 0x8B, 0xBE, 0x68, 0xCD, 0x06, 0x00, 0x48, 0x8B, 0x47, 0x08, 0x48,
        0x85, 0xC0, 0x74, 0x07, 0x48, 0x8D, 0x4F, 0x10, 0xFF, 0x50, 0x10, 0x48,
        0x8D, 0x4F, 0x10, 0xC6, 0x47, 0x1C, 0x00, 0x48, 0xC7, 0x47, 0x20, 0xFF,
        0xFF, 0xFF, 0xFF, 0xC7, 0x47, 0x28, 0x00, 0x00, 0x00, 0x00, 0xC6, 0x47,
        0x30, 0x00, 0xC6, 0x47, 0x34, 0x00, 0x48, 0x8D, 0x05, 0x00, 0x00, 0x00,
        0x00, 0x48, 0x89, 0x47, 0x10, 0xC6, 0x47, 0x3C, 0x00
    };
    static const char kQmHostMask[] =
        "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx????xxxxxxxx";
    static_assert(sizeof(kQmHostBytes) == sizeof(kQmHostMask) - 1, "kQmHost mask mismatch");
    const uint8_t* qmHostMatch = FindUniquePattern(textPtr, textSize, kQmHostBytes, kQmHostMask, sizeof(kQmHostBytes));
    if (!qmHostMatch) return false;

    // 3. AOB_QuickMatchState1
    static const uint8_t kQmState1Bytes[] = {
        0x56, 0x57, 0x53, 0x48, 0x83, 0xEC, 0x40, 0x83, 0xFA, 0x04, 0x0F, 0x87,
        0x00, 0x00, 0x00, 0x00, 0x48, 0x89, 0xCE, 0x89, 0xD0, 0x48, 0x8D, 0x0D,
        0x00, 0x00, 0x00, 0x00, 0x48, 0x63, 0x04, 0x81, 0x48, 0x01, 0xC8, 0xFF,
        0xE0, 0x48, 0x8B, 0x05, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8B, 0x15
    };
    static const char kQmState1Mask[] =
        "xxxxxxxxxxxx????xxxxxxxx????xxxxxxxxxxxx????xxx";
    static_assert(sizeof(kQmState1Bytes) == sizeof(kQmState1Mask) - 1, "kQmState1 mask mismatch");
    const uint8_t* qmState1Match = FindUniquePattern(textPtr, textSize, kQmState1Bytes, kQmState1Mask, sizeof(kQmState1Bytes));
    if (!qmState1Match) return false;

    // 4. AOB_TownSceneState
    static const uint8_t kSceneBytes[] = {
        0x8B, 0x05, 0x00, 0x00, 0x00, 0x00, 0x83, 0xF8, 0x03, 0x0F, 0x85, 0x00,
        0x00, 0x00, 0x00, 0x8B, 0x05, 0x00, 0x00, 0x00, 0x00
    };
    static const char kSceneMask[] = "xx????xxxxx????xx????";
    static_assert(sizeof(kSceneBytes) == sizeof(kSceneMask) - 1, "kScene mask mismatch");
    const uint8_t* sceneMatch = FindUniquePattern(textPtr, textSize, kSceneBytes, kSceneMask, sizeof(kSceneBytes));
    if (!sceneMatch) return false;

    // 5. AOB_LobbyPlayFabSearchVtable + SearchLobby + IsSearchFinished cross-check
    static const uint8_t kSearchVtblBytes[] = {
        0x89, 0x47, 0x08, 0xC5, 0xC8, 0x57, 0xF6, 0xC5, 0xF8, 0x11, 0x77, 0x10,
        0x48, 0xC7, 0x47, 0x20, 0x00, 0x00, 0x00, 0x00, 0x48, 0xC7, 0x47, 0x28,
        0x0F, 0x00, 0x00, 0x00, 0x48, 0x8D, 0x05, 0x00, 0x00, 0x00, 0x00, 0x48,
        0x89, 0x07
    };
    static const char kSearchVtblMask[] = "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx????xxx";
    static_assert(sizeof(kSearchVtblBytes) == sizeof(kSearchVtblMask) - 1, "kSearchVtbl mask mismatch");
    const uint8_t* searchVtblMatch = FindUniquePattern(
        textPtr, textSize, kSearchVtblBytes, kSearchVtblMask, sizeof(kSearchVtblBytes));
    if (!searchVtblMatch) return false;

    static const uint8_t kSearchLobbyBytes[] = {
        0x55, 0x41, 0x57, 0x41, 0x56, 0x41, 0x55, 0x41, 0x54, 0x56, 0x57, 0x53,
        0x48, 0x81, 0xEC, 0xD8, 0x00, 0x00, 0x00, 0x48, 0x8D, 0xAC, 0x24, 0x80,
        0x00, 0x00, 0x00, 0x48, 0xC7, 0x45, 0x50, 0xFE, 0xFF, 0xFF, 0xFF, 0x41,
        0xBE, 0x0B, 0x00, 0x00, 0x00, 0x80, 0xB9, 0x70, 0x01, 0x00, 0x00, 0x00
    };
    static const char kSearchLobbyMask[] = "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx";
    static_assert(sizeof(kSearchLobbyBytes) == sizeof(kSearchLobbyMask) - 1, "kSearchLobby mask mismatch");
    const uint8_t* searchLobbyAddr = FindUniquePattern(
        textPtr, textSize, kSearchLobbyBytes, kSearchLobbyMask, sizeof(kSearchLobbyBytes));
    if (!searchLobbyAddr) return false;

    static const uint8_t kIsSearchFinBytes[] = {
        0x80, 0xB9, 0x70, 0x01, 0x00, 0x00, 0x00, 0x0F, 0x94, 0xC0, 0xC3, 0xCC,
        0xCC, 0xCC, 0xCC, 0xCC, 0x48, 0x8D, 0x81, 0x58, 0x01, 0x00, 0x00, 0xC3
    };
    static const char kIsSearchFinMask[] = "xxxxxxxxxxxxxxxxxxxxxxxx";
    static_assert(sizeof(kIsSearchFinBytes) == sizeof(kIsSearchFinMask) - 1, "kIsSearchFin mask mismatch");
    const uint8_t* isSearchFinAddr = FindUniquePattern(
        textPtr, textSize, kIsSearchFinBytes, kIsSearchFinMask, sizeof(kIsSearchFinBytes));
    if (!isSearchFinAddr) return false;

    // 7. AOB_CheckReady1 & AOB_CheckReady2
    static const uint8_t kCheckReady1Bytes[] = {
        0x56, 0x57, 0x55, 0x53, 0x48, 0x83, 0xEC, 0x28, 0xB3, 0x01, 0x80, 0x3D,
        0x00, 0x00, 0x00, 0x00, 0x00, 0x74, 0x08, 0x40, 0xB7, 0x01, 0xE9, 0x00,
        0x00, 0x00, 0x00, 0x48, 0x8B, 0x35
    };
    static const char kCheckReady1Mask[] = "xxxxxxxxxxxx????xxxxxxx????xxx";
    static_assert(sizeof(kCheckReady1Bytes) == sizeof(kCheckReady1Mask) - 1, "kCheckReady1 mask mismatch");
    const uint8_t* checkReady1Addr = FindUniquePattern(
        textPtr, textSize, kCheckReady1Bytes, kCheckReady1Mask, sizeof(kCheckReady1Bytes));
    if (!checkReady1Addr) return false;

    static const uint8_t kCheckReady2Bytes[] = {
        0x56, 0x57, 0x48, 0x83, 0xEC, 0x28, 0x48, 0x8B, 0x3D, 0x00, 0x00, 0x00,
        0x00, 0x48, 0x8B, 0x0D, 0x00, 0x00, 0x00, 0x00, 0xE8, 0x00, 0x00, 0x00,
        0x00, 0x83, 0xF8, 0xFF, 0x74, 0x31
    };
    static const char kCheckReady2Mask[] = "xxxxxxxxx????xxx????x????xxxxx";
    static_assert(sizeof(kCheckReady2Bytes) == sizeof(kCheckReady2Mask) - 1, "kCheckReady2 mask mismatch");
    const uint8_t* checkReady2Addr = FindUniquePattern(
        textPtr, textSize, kCheckReady2Bytes, kCheckReady2Mask, sizeof(kCheckReady2Bytes));
    if (!checkReady2Addr) return false;

    static const uint8_t kAcceptQuestBytes[] = {
        0x56, 0x57, 0x48, 0x83, 0xEC, 0x48, 0x89, 0xD6, 0x48, 0x89, 0xCF, 0x48,
        0x8B, 0x05, 0x00, 0x00, 0x00, 0x00, 0x0F, 0xB6, 0x88, 0x48, 0xCD, 0x06,
        0x00, 0x48, 0xC1, 0xE1, 0x02, 0x48, 0x81, 0xC9, 0x38, 0xC8, 0x06, 0x00,
        0x44, 0x8B, 0x04, 0x08, 0x48, 0x89, 0xF9, 0xE8
    };
    static const char kAcceptQuestMask[] = "xxxxxxxxxxxxxx????xxxxxxxxxxxxxxxxxxxxxxxxxx";
    static_assert(sizeof(kAcceptQuestBytes) == sizeof(kAcceptQuestMask) - 1, "kAcceptQuest mask mismatch");
    const uint8_t* acceptQuestAddr = FindUniquePattern(
        textPtr, textSize, kAcceptQuestBytes, kAcceptQuestMask, sizeof(kAcceptQuestBytes));
    if (!acceptQuestAddr) return false;

    static const uint8_t kClearQuestBytes[] = {
        0x55, 0x41, 0x56, 0x56, 0x57, 0x53, 0x48, 0x83, 0xEC, 0x40, 0x48, 0x8D,
        0x6C, 0x24, 0x40, 0x48, 0xC7, 0x45, 0xF8, 0xFE, 0xFF, 0xFF, 0xFF, 0x8B,
        0xB9, 0x4C, 0x06, 0x00, 0x00, 0xF7, 0xC7, 0x00, 0x00, 0xF0, 0x00, 0x0F,
        0x84, 0x00, 0x00, 0x00, 0x00, 0x48, 0x89, 0xCB, 0x48, 0x8D, 0xB1, 0xA0
    };
    static const char kClearQuestMask[] = "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx????xxxxxxx";
    static_assert(sizeof(kClearQuestBytes) == sizeof(kClearQuestMask) - 1, "kClearQuest mask mismatch");
    const uint8_t* clearQuestAddr = FindUniquePattern(
        textPtr, textSize, kClearQuestBytes, kClearQuestMask, sizeof(kClearQuestBytes));
    if (!clearQuestAddr) return false;

    static const uint8_t kSmQuestBytes[] = {
        0x66, 0xC7, 0x45, 0xE0, 0x00, 0x01, 0xC6, 0x45, 0xE2, 0x00, 0xC6, 0x45,
        0xE8, 0x01, 0x88, 0x55, 0xA0, 0x48, 0x8B, 0x0D, 0x00, 0x00, 0x00, 0x00,
        0x48, 0x8D, 0x55, 0xF0, 0xE8, 0x00, 0x00, 0x00, 0x00, 0x8B, 0x5D, 0xF0,
        0x8B, 0x05, 0x00, 0x00, 0x00, 0x00, 0x45, 0x84
    };
    static const char kSmQuestMask[] = "xxxxxxxxxxxxxxxxxxxx????xxxxx????xxxxx????xx";
    static_assert(sizeof(kSmQuestBytes) == sizeof(kSmQuestMask) - 1, "kSmQuest mask mismatch");
    const uint8_t* smQuestMatch = FindUniquePattern(
        textPtr, textSize, kSmQuestBytes, kSmQuestMask, sizeof(kSmQuestBytes));
    if (!smQuestMatch) return false;

    static const uint8_t kSetReadyFlagBytes[] = {
        0x56, 0x57, 0x53, 0x48, 0x83, 0xEC, 0x20, 0x44, 0x89, 0xC3, 0x89, 0xD6,
        0x48, 0x89, 0xCF, 0x48, 0x8B, 0x0D, 0x00, 0x00, 0x00, 0x00, 0xE8, 0x00,
        0x00, 0x00, 0x00, 0x48, 0x89, 0xF9, 0x89, 0xC2, 0x41, 0x89, 0xF0, 0x41,
        0x89, 0xD9, 0x48, 0x83, 0xC4, 0x20, 0x5B, 0x5F, 0x5E, 0xE9, 0x00, 0x00,
        0x00, 0x00
    };
    static const char kSetReadyFlagMask[] =
        "xxxxxxxxxxxxxxxxxx????x????xxxxxxxxxxxxxxxxxxx????";
    static_assert(sizeof(kSetReadyFlagBytes) == sizeof(kSetReadyFlagMask) - 1, "kSetReadyFlag mask mismatch");
    const uint8_t* setReadyFlagAddr = FindUniquePattern(
        textPtr, textSize, kSetReadyFlagBytes, kSetReadyFlagMask, sizeof(kSetReadyFlagBytes));
    if (!setReadyFlagAddr) return false;

    static const uint8_t kReadyMgrRefBytes[] = {
        0x48, 0x8B, 0x05, 0x00, 0x00, 0x00, 0x00, 0x8B, 0x40, 0x04, 0x83, 0xF8,
        0x03, 0x75, 0x23, 0x48, 0x8B, 0x35, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8B,
        0x0D, 0x00, 0x00, 0x00, 0x00, 0xE8, 0x00, 0x00, 0x00, 0x00, 0x48, 0x89,
        0xF1, 0x89, 0xC2, 0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9, 0xE8, 0x00, 0x00,
        0x00, 0x00
    };
    static const char kReadyMgrRefMask[] =
        "xxx????xxxxxxxxxxx????xxx????x????xxxxxxxxxxxx????";
    static_assert(sizeof(kReadyMgrRefBytes) == sizeof(kReadyMgrRefMask) - 1, "kReadyMgrRef mask mismatch");
    const uint8_t* readyMgrRefMatch = FindUniquePattern(
        textPtr, textSize, kReadyMgrRefBytes, kReadyMgrRefMask, sizeof(kReadyMgrRefBytes));
    if (!readyMgrRefMatch) return false;

    uintptr_t ppNetworkCtx = ResolveRip(enterMatch + 0x17, 3, 7, textPtr, textSize);
    uintptr_t ppJoinLobbyMgr = ResolveRip(enterMatch + 0x2A, 3, 7, textPtr, textSize);
    uintptr_t ppPlayFabMgr = ResolveRip(enterMatch + 0x3A, 3, 7, textPtr, textSize);
    uintptr_t qmHostVtblAddr = ResolveRip(qmHostMatch + 0x36, 3, 7, textPtr, textSize);
    uintptr_t ppGameMgr = ResolveRip(qmState1Match + 0x25, 3, 7, textPtr, textSize);
    uintptr_t ppQuestMgr = ResolveRip(smQuestMatch + 0x11, 3, 7, textPtr, textSize);
    uintptr_t ppReadyMgr = ResolveRip(readyMgrRefMatch + 0x0F, 3, 7, textPtr, textSize);
    uintptr_t ppModalDialogMgr = ResolveRip(qmState1Match + 0x2C, 3, 7, textPtr, textSize);
    uintptr_t pSceneState = ResolveRip(sceneMatch, 2, 6, textPtr, textSize);
    uintptr_t searchVtblAddr = ResolveRip(searchVtblMatch + 0x1C, 3, 7, textPtr, textSize);

    if (!ppNetworkCtx || !ppJoinLobbyMgr || !ppPlayFabMgr || !qmHostVtblAddr ||
        !ppGameMgr || !ppQuestMgr || !ppReadyMgr || !ppModalDialogMgr ||
        !pSceneState || !searchVtblAddr) {
        return false;
    }

    uintptr_t rdataStart = reinterpret_cast<uintptr_t>(rdataPtr);
    uintptr_t rdataEnd = rdataStart + rdataSize;
    if (qmHostVtblAddr < rdataStart || qmHostVtblAddr + 7 * sizeof(void*) > rdataEnd ||
        searchVtblAddr < rdataStart || searchVtblAddr + 6 * sizeof(void*) > rdataEnd) {
        return false;
    }

    auto** qmVtbl = reinterpret_cast<void**>(qmHostVtblAddr);
    auto** searchVtbl = reinterpret_cast<void**>(searchVtblAddr);
    if (!IsReadableRange(qmVtbl, 7 * sizeof(void*)) ||
        !IsReadableRange(searchVtbl, 6 * sizeof(void*))) {
        return false;
    }

    if (searchVtbl[3] != reinterpret_cast<void*>(const_cast<uint8_t*>(searchLobbyAddr)) ||
        searchVtbl[4] != reinterpret_cast<void*>(const_cast<uint8_t*>(isSearchFinAddr)) ||
        searchVtbl[5] != reinterpret_cast<void*>(const_cast<uint8_t*>(isSearchFinAddr + 0x10))) {
        return false;
    }

    g_fnEnterQuickMatchFSM = reinterpret_cast<FnEnterQuickMatchFSM>(const_cast<uint8_t*>(enterMatch));
    g_fnCheckReady1 = reinterpret_cast<FnCheckReady1>(const_cast<uint8_t*>(checkReady1Addr));
    g_fnCheckReady2 = reinterpret_cast<FnCheckReady2>(const_cast<uint8_t*>(checkReady2Addr));
    g_fnAcceptQuest = reinterpret_cast<FnAcceptQuest>(const_cast<uint8_t*>(acceptQuestAddr));
    g_fnClearQuest = reinterpret_cast<FnClearQuest>(const_cast<uint8_t*>(clearQuestAddr));
    g_fnSetReadyFlag = reinterpret_cast<FnSetReadyFlag>(const_cast<uint8_t*>(setReadyFlagAddr));

    g_ppNetworkCtx = reinterpret_cast<uintptr_t*>(ppNetworkCtx);
    g_ppJoinLobbyMgr = reinterpret_cast<uintptr_t*>(ppJoinLobbyMgr);
    g_ppPlayFabMgr = reinterpret_cast<uintptr_t*>(ppPlayFabMgr);
    g_ppGameMgr = reinterpret_cast<uintptr_t*>(ppGameMgr);
    g_ppQuestMgr = reinterpret_cast<uintptr_t*>(ppQuestMgr);
    g_ppReadyMgr = reinterpret_cast<uintptr_t*>(ppReadyMgr);
    g_ppModalDialogMgr = reinterpret_cast<uintptr_t*>(ppModalDialogMgr);
    g_pSceneState = reinterpret_cast<volatile int32_t*>(pSceneState);

    g_quickMatchHostVtbl = qmVtbl;
    g_vtableQuickMatchTickSlot = &qmVtbl[6];
    g_lobbySearchVtbl = searchVtbl;
    g_vtableSearchLobbySlot = &searchVtbl[3];
    g_vtableIsSearchFinishedSlot = &searchVtbl[4];
    g_vtableGetSearchResultsSlot = &searchVtbl[5];

    // Real Quest-Match UI entry AOBs (docs/quest-match-real-path.md §6.1-§6.4)
    // 6.1 ControllerHudQuestReady::OnConfirmPressed (RVA 0x265DD10, 42 bytes)
    static const uint8_t kHudConfirmBytes[] = {
        0x55, 0x41, 0x56, 0x56, 0x57, 0x53, 0x48, 0x81, 0xEC, 0xC0, 0x00, 0x00,
        0x00, 0x48, 0x8D, 0xAC, 0x24, 0x80, 0x00, 0x00, 0x00, 0x48, 0xC7, 0x45,
        0x38, 0xFE, 0xFF, 0xFF, 0xFF, 0x48, 0x8B, 0x31, 0xB9, 0xBA, 0x4D, 0x63,
        0x76, 0xE8, 0x00, 0x00, 0x00, 0x00
    };
    static const char kHudConfirmMask[] =
        "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx????";
    static_assert(sizeof(kHudConfirmBytes) == sizeof(kHudConfirmMask) - 1, "kHudConfirm mask mismatch");

    // 6.2 UiFsmMgr::FindViewByHash (RVA 0xAA2D40) & g_ppUiFsmMgr via QuestReadyHudOK (35 bytes)
    static const uint8_t kFindViewRefBytes[] = {
        0x41, 0x56, 0x56, 0x57, 0x53, 0x48, 0x83, 0xEC, 0x38, 0x48, 0x8B, 0x35,
        0x00, 0x00, 0x00, 0x00, 0x48, 0x8D, 0x54, 0x24, 0x30, 0x48, 0x89, 0xF1,
        0x41, 0xB8, 0x64, 0xE3, 0xE1, 0xF2, 0xE8, 0x00, 0x00, 0x00, 0x00
    };
    static const char kFindViewRefMask[] =
        "xxxxxxxxxxxx????xxxxxxxxxxxxxxx????";
    static_assert(sizeof(kFindViewRefBytes) == sizeof(kFindViewRefMask) - 1, "kFindViewRef mask mismatch");

    // 6.3 IsQuestReadyFlowOpen (RVA 0x3289F00) & g_ppUiFlowMgr (47 bytes)
    static const uint8_t kIsFlowOpenBytes[] = {
        0x48, 0x8B, 0x05, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8B, 0x48, 0x40, 0x48,
        0x8B, 0x50, 0x48, 0x48, 0x39, 0xD1, 0x74, 0x26, 0x00, 0x00, 0x00, 0x00,
        0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x4C, 0x8B, 0x41, 0x18,
        0x41, 0x81, 0xB8, 0x48, 0x01, 0x00, 0x00, 0xC1, 0x2A, 0x36, 0x08
    };
    static const char kIsFlowOpenMask[] =
        "xxx????xxxxxxxxxxxxx????????????xxxxxxxxxxxxxxx";
    static_assert(sizeof(kIsFlowOpenBytes) == sizeof(kIsFlowOpenMask) - 1, "kIsFlowOpen mask mismatch");

    // 6.4 GameMgr::SetMatchingParams (RVA 0x39F1A0, 52 bytes)
    static const uint8_t kSetMatchingParamsBytes[] = {
        0x55, 0x41, 0x57, 0x41, 0x56, 0x41, 0x55, 0x41, 0x54, 0x56, 0x57, 0x53,
        0x48, 0x83, 0xEC, 0x68, 0x48, 0x8D, 0x6C, 0x24, 0x60, 0x48, 0xC7, 0x45,
        0x00, 0xFE, 0xFF, 0xFF, 0xFF, 0x48, 0x89, 0xD0, 0x49, 0x89, 0xCC, 0x8B,
        0x99, 0xB8, 0xBE, 0x01, 0x00, 0x48, 0x8B, 0x52, 0x10, 0x48, 0x89, 0x91,
        0xC8, 0xBE, 0x01, 0x00
    };
    static const char kSetMatchingParamsMask[] =
        "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx";
    static_assert(sizeof(kSetMatchingParamsBytes) == sizeof(kSetMatchingParamsMask) - 1,
                  "kSetMatchingParams mask mismatch");

    const uint8_t* hudConfirmMatch = FindUniquePattern(
        textPtr, textSize, kHudConfirmBytes, kHudConfirmMask, sizeof(kHudConfirmBytes));
    const uint8_t* findViewRefMatch = FindUniquePattern(
        textPtr, textSize, kFindViewRefBytes, kFindViewRefMask, sizeof(kFindViewRefBytes));
    const uint8_t* isFlowOpenMatch = FindUniquePattern(
        textPtr, textSize, kIsFlowOpenBytes, kIsFlowOpenMask, sizeof(kIsFlowOpenBytes));
    const uint8_t* setMatchingParamsMatch = FindUniquePattern(
        textPtr, textSize, kSetMatchingParamsBytes, kSetMatchingParamsMask, sizeof(kSetMatchingParamsBytes));

    if (hudConfirmMatch && findViewRefMatch && isFlowOpenMatch && setMatchingParamsMatch) {
        uintptr_t ppUiFsmMgr = ResolveRip(findViewRefMatch + 0x09, 3, 7, textPtr, textSize);
        uintptr_t fnFindView = ResolveRip(findViewRefMatch + 0x1E, 1, 5, textPtr, textSize);
        uintptr_t ppUiFlowMgr = ResolveRip(isFlowOpenMatch, 3, 7, textPtr, textSize);
        uintptr_t textStart = reinterpret_cast<uintptr_t>(textPtr);
        uintptr_t textEnd = textStart + textSize;
        if (ppUiFsmMgr && ppUiFlowMgr && fnFindView >= textStart && fnFindView < textEnd) {
            g_fnHudQuestReadyConfirm = reinterpret_cast<FnHudQuestReadyConfirm>(const_cast<uint8_t*>(hudConfirmMatch));
            g_fnFindViewByHash = reinterpret_cast<FnFindViewByHash>(fnFindView);
            g_fnIsQuestReadyFlowOpen = reinterpret_cast<FnIsQuestReadyFlowOpen>(const_cast<uint8_t*>(isFlowOpenMatch));
            g_fnSetMatchingParams = reinterpret_cast<FnSetMatchingParams>(const_cast<uint8_t*>(setMatchingParamsMatch));
            g_ppUiFsmMgr = reinterpret_cast<uintptr_t*>(ppUiFsmMgr);
            g_ppUiFlowMgr = reinterpret_cast<uintptr_t*>(ppUiFlowMgr);

            // Optional diagnostic pre-check symbols from OnConfirmPressed (§6.1)
            uintptr_t fnOverlay = ResolveRip(hudConfirmMatch + 0x25, 1, 5, textPtr, textSize);
            if (fnOverlay >= textStart && fnOverlay < textEnd) {
                g_fnIsBlockingOverlayOpen = reinterpret_cast<FnIsBlockingOverlayOpen>(fnOverlay);
            }
            size_t confirmOff = static_cast<size_t>(hudConfirmMatch - textPtr);
            if (confirmOff + 0x49 <= textSize) {
                if ((hudConfirmMatch[0x32] == 0x48 || hudConfirmMatch[0x32] == 0x4C) &&
                    hudConfirmMatch[0x33] == 0x8B && (hudConfirmMatch[0x34] & 0xC7) == 0x05) {
                    uintptr_t ppCutscene = ResolveRip(hudConfirmMatch + 0x32, 3, 7, textPtr, textSize);
                    if (ppCutscene) {
                        g_ppCutsceneBlock = reinterpret_cast<uintptr_t*>(ppCutscene);
                    }
                }
                if ((hudConfirmMatch[0x42] == 0x48 || hudConfirmMatch[0x42] == 0x4C) &&
                    hudConfirmMatch[0x43] == 0x8B && (hudConfirmMatch[0x44] & 0xC7) == 0x05) {
                    uintptr_t ppInput = ResolveRip(hudConfirmMatch + 0x42, 3, 7, textPtr, textSize);
                    if (ppInput) {
                        g_ppInputLock = reinterpret_cast<uintptr_t*>(ppInput);
                    }
                }
            }
            g_hasRealQmEntry.store(true, std::memory_order_release);
        }
    }
    return true;
}

bool IsQuickMatchFsmActive() {
    if (!g_ppGameMgr || !IsReadableRange(g_ppGameMgr, sizeof(uintptr_t))) {
        return false;
    }
    uintptr_t gameMgr = *g_ppGameMgr;
    if (!gameMgr || !IsReadableRange(reinterpret_cast<const void*>(gameMgr + 0x6CD68), sizeof(uintptr_t))) {
        return false;
    }
    uintptr_t* fsmSlot = *reinterpret_cast<uintptr_t**>(gameMgr + 0x6CD68);
    return fsmSlot && IsReadableRange(fsmSlot, sizeof(uintptr_t)) && *fsmSlot != 0;
}

// Main thread only: queries LobbyPlayFab::IsInLobby vtable slot 34.
bool IsInPlayFabLobby() {
    if (!g_ppNetworkCtx || !IsReadableRange(g_ppNetworkCtx, sizeof(uintptr_t))) {
        return false;
    }
    uintptr_t netCtx = *g_ppNetworkCtx;
    if (!netCtx || !IsReadableRange(reinterpret_cast<const void*>(netCtx + 0x04), sizeof(int32_t))) {
        return false;
    }
    if (*reinterpret_cast<const int32_t*>(netCtx + 0x04) != 3) {
        return false;
    }
    if (!g_ppPlayFabMgr || !IsReadableRange(g_ppPlayFabMgr, sizeof(uintptr_t))) {
        return false;
    }
    uintptr_t pfMgr = *g_ppPlayFabMgr;
    if (!pfMgr || !IsReadableRange(reinterpret_cast<const void*>(pfMgr), 0x20)) {
        return false;
    }
    uintptr_t pfSub = *reinterpret_cast<const uintptr_t*>(pfMgr + 0x18);
    if (!pfSub || !IsReadableRange(reinterpret_cast<const void*>(pfSub), 0x70)) {
        return false;
    }
    uintptr_t lobbyPlayFab = *reinterpret_cast<const uintptr_t*>(pfSub + 0x68);
    if (!lobbyPlayFab || !IsReadableRange(reinterpret_cast<const void*>(lobbyPlayFab), sizeof(uintptr_t))) {
        return false;
    }
    uintptr_t vtbl = *reinterpret_cast<const uintptr_t*>(lobbyPlayFab);
    if (!vtbl || !IsReadableRange(reinterpret_cast<const void*>(vtbl + 34 * sizeof(uintptr_t)), sizeof(uintptr_t))) {
        return false;
    }
    auto fnIsInLobby = reinterpret_cast<FnIsInLobby>(
        *reinterpret_cast<const uintptr_t*>(vtbl + 34 * sizeof(uintptr_t)));
    return fnIsInLobby && fnIsInLobby(reinterpret_cast<void*>(lobbyPlayFab)) != 0;
}

void AppendJsonString(std::string& out, const char* s);

// Safe on any thread: pure pointer chasing, no game vfunc calls.
uintptr_t FindLobbyPlayFabObject() {
    if (!g_ppPlayFabMgr || !IsReadableRange(g_ppPlayFabMgr, sizeof(uintptr_t))) {
        return 0;
    }
    uintptr_t pfMgr = *g_ppPlayFabMgr;
    if (!pfMgr || !IsReadableRange(reinterpret_cast<const void*>(pfMgr), 0x20)) {
        return 0;
    }
    uintptr_t pfSub = *reinterpret_cast<const uintptr_t*>(pfMgr + 0x18);
    if (!pfSub || !IsReadableRange(reinterpret_cast<const void*>(pfSub), 0x70)) {
        return 0;
    }
    uintptr_t lobbyPlayFab = *reinterpret_cast<const uintptr_t*>(pfSub + 0x68);
    if (!lobbyPlayFab || !IsReadableRange(reinterpret_cast<const void*>(lobbyPlayFab), 0x230)) {
        return 0;
    }
    return lobbyPlayFab;
}

// NOTE: querying PlayFab getters on the lobby handle crashed the game (the
// handle kept in the game's structures was stale/unverified), so this endpoint
// is memory-read only now: it reports where the game keeps its lobby data and
// dumps the raw bytes so the layout can be read without any API calls.
std::string BuildLobbyMembersJson() {
    uintptr_t lobbyObj = g_diagLobbyObj.load(std::memory_order_acquire);
    if (!lobbyObj || !IsReadableRange(reinterpret_cast<const void*>(lobbyObj), 0x240)) {
        lobbyObj = FindLobbyPlayFabObject();
    }
    if (!lobbyObj) {
        return "{\"ok\":false,\"why\":\"no_lobby_object\"}";
    }

    uintptr_t netCtx = (g_ppNetworkCtx && IsReadableRange(g_ppNetworkCtx, sizeof(uintptr_t))) ? *g_ppNetworkCtx : 0;
    int32_t netMode = -1;
    if (netCtx && IsReadableRange(reinterpret_cast<const void*>(netCtx + 4), sizeof(int32_t))) {
        std::memcpy(&netMode, reinterpret_cast<const void*>(netCtx + 4), sizeof(netMode));
    }

    int32_t joinErr = 0;
    std::memcpy(&joinErr, reinterpret_cast<const void*>(lobbyObj + 0x14), sizeof(joinErr));
    int joining = reinterpret_cast<const uint8_t*>(lobbyObj)[0x222];

    char hex[3 * 0xA0 + 1];
    hex[0] = '\0';
    if (IsReadableRange(reinterpret_cast<const void*>(lobbyObj + 0x1A0), 0xA0)) {
        const uint8_t* p = reinterpret_cast<const uint8_t*>(lobbyObj + 0x1A0);
        for (int i = 0; i < 0xA0; ++i) {
            std::snprintf(hex + i * 3, 4, "%02x ", p[i]);
        }
    }
    char head[192];
    std::snprintf(head, sizeof(head),
                  "{\"ok\":true,\"mode\":\"memory_only\",\"net_mode\":%d,\"join_err\":%d,\"joining\":%d,"
                  "\"lobby_obj\":\"0x%llx\",\"holder_90\":\"0x%llx\",\"lp_1d0\":\"0x%llx\"",
                  static_cast<int>(netMode), static_cast<int>(joinErr), joining,
                  static_cast<unsigned long long>(lobbyObj),
                  static_cast<unsigned long long>(0), static_cast<unsigned long long>(0));
    std::string out(head);
    void* cand = nullptr;
    if (IsReadableRange(reinterpret_cast<const void*>(lobbyObj + 0x1D0), sizeof(void*))) {
        std::memcpy(&cand, reinterpret_cast<const void*>(lobbyObj + 0x1D0), sizeof(void*));
    }
    char candBuf[40];
    std::snprintf(candBuf, sizeof(candBuf), ",\"lp_1d0_hex\":\"0x%llx\"",
                  static_cast<unsigned long long>(reinterpret_cast<uintptr_t>(cand)));
    out.append(candBuf);
    out.append(",\"hex_1a0\":");
    AppendJsonString(out, hex);
    out.push_back('}');
    return out;
}

// Departure readiness table read by sub_143ACFD30 / sub_143AD0010.
// Slot i: flag byte at 9 + 8*i (0x20 = ready), signed byte at 11 + 8*i.
std::string BuildReadyTableJson() {
    if (!g_ppReadyTable || !IsReadableRange(g_ppReadyTable, sizeof(uintptr_t))) {
        return "{\"ok\":false,\"why\":\"unresolved\"}";
    }
    uintptr_t table = *g_ppReadyTable;
    if (!table || !IsReadableRange(reinterpret_cast<const void*>(table), 0x60)) {
        return "{\"ok\":false,\"why\":\"no_table\"}";
    }
    const uint8_t* p = reinterpret_cast<const uint8_t*>(table);
    std::string out = "{\"ok\":true,\"ptr\":\"0x";
    char buf[64];
    std::snprintf(buf, sizeof(buf), "%llx", static_cast<unsigned long long>(table));
    out.append(buf);
    out.append("\",\"slots\":[");
    for (int i = 0; i < 4; ++i) {
        int off = 9 + 8 * i;
        int ready = ((p[off] & 0x20) != 0) ? 1 : 0;
        int signedByte = static_cast<int>(static_cast<int8_t>(p[off + 2]));
        if (i != 0) {
            out.push_back(',');
        }
        std::snprintf(buf, sizeof(buf), "{\"ready\":%d,\"sb\":%d,\"b0\":%d,\"b1\":%d}",
                      ready, signedByte, static_cast<int>(p[off - 1]), static_cast<int>(p[off]));
        out.append(buf);
    }
    out.append("],\"hex\":\"");
    for (int i = 0; i < 0x60; ++i) {
        std::snprintf(buf, sizeof(buf), "%02x", p[i]);
        out.append(buf);
    }
    out.append("\"}");
    return out;
}

void ClearPinnedQuestIfNeeded() {
    uint32_t accepted = g_pinAcceptedQuest.exchange(0, std::memory_order_acq_rel);
    if (accepted == 0 || !g_fnClearQuest || !g_ppQuestMgr || !IsReadableRange(g_ppQuestMgr, sizeof(uintptr_t))) {
        return;
    }
    uintptr_t questMgr = *g_ppQuestMgr;
    if (!questMgr || !IsReadableRange(reinterpret_cast<const void*>(questMgr), 0x650)) {
        return;
    }
    uint32_t curQuest = *reinterpret_cast<const uint32_t*>(questMgr + 0x64C);
    if (curQuest == accepted || (!IsInPlayFabLobby() && curQuest != 0)) {
        g_fnClearQuest(reinterpret_cast<void*>(questMgr));
    }
}

// Main thread only: safely queries IsQuestReadyFlowOpen (0x08362AC1 active/pending).
bool SafeIsQuestReadyFlowOpen() {
    if (!g_fnIsQuestReadyFlowOpen || !g_ppUiFlowMgr ||
        !IsReadableRange(g_ppUiFlowMgr, sizeof(uintptr_t))) {
        return false;
    }
    uintptr_t flowMgr = *g_ppUiFlowMgr;
    if (!flowMgr || !IsReadableRange(reinterpret_cast<const void*>(flowMgr), 0xE8)) {
        return false;
    }
    return g_fnIsQuestReadyFlowOpen();
}

// Main thread only: locates live ControllerHudQuestReady* inside view 0xF2E1E364 (docs/quest-match-real-path.md §7.2).
void* FindHudQuestReadyController() {
    if (!g_pSceneState || !IsReadableRange(const_cast<const int32_t*>(g_pSceneState), sizeof(int32_t)) ||
        *g_pSceneState != 3) {
        return nullptr;
    }
    if (!g_ppUiFsmMgr || !g_fnFindViewByHash || !IsReadableRange(g_ppUiFsmMgr, sizeof(uintptr_t))) {
        return nullptr;
    }
    void* uiFsmMgr = *reinterpret_cast<void**>(g_ppUiFsmMgr);
    if (!uiFsmMgr || !IsReadableRange(uiFsmMgr, 0x220)) {
        return nullptr;
    }

    void* view = nullptr;
    g_fnFindViewByHash(uiFsmMgr, &view, 0xF2E1E364u);  // HudQuestReady view
    if (!view || !IsReadableRange(view, 0x28)) {
        return nullptr;
    }

    uintptr_t begin = *reinterpret_cast<const uintptr_t*>(reinterpret_cast<const uint8_t*>(view) + 0x18);
    uintptr_t end = *reinterpret_cast<const uintptr_t*>(reinterpret_cast<const uint8_t*>(view) + 0x20);
    if (!begin || end <= begin || (end - begin) > 0x2000 || ((end - begin) & 0xF) != 0) {
        return nullptr;
    }

    for (uintptr_t it = begin; it < end; it += 16) {
        if (!IsReadableRange(reinterpret_cast<const void*>(it), sizeof(void*))) {
            break;
        }
        void* comp = *reinterpret_cast<void* const*>(it);
        if (!comp || !IsReadableRange(comp, 0x190)) {
            continue;
        }
        uintptr_t vtbl = *reinterpret_cast<const uintptr_t*>(comp);
        if (!vtbl || !IsReadableRange(reinterpret_cast<const void*>(vtbl + 0x10), sizeof(void*))) {
            continue;
        }
        using FnGetTypeHash = uint32_t*(__fastcall*)(void*, uint32_t*);
        auto fnGetHash = reinterpret_cast<FnGetTypeHash>(
            *reinterpret_cast<const uintptr_t*>(vtbl + 0x10));
        uint32_t typeHash = 0;
        if (fnGetHash) {
            fnGetHash(comp, &typeHash);
            if (typeHash == 0x0714F5A1u) {  // ControllerHudQuestReady
                return comp;
            }
        }
    }
    return nullptr;
}

// Main thread only: holds netCtx+0x270 config key 17 at 0 for the full MatchingImpl lifecycle.
void HoldConfigKey17Zero() {
    if (g_hasSavedKey17 && g_savedKey17Node != 0) {
        *reinterpret_cast<int64_t*>(g_savedKey17Node + 0x18) = 0;
        g_key17Held.store(true, std::memory_order_release);
        return;
    }
    if (!g_ppNetworkCtx || !IsReadableRange(g_ppNetworkCtx, sizeof(uintptr_t))) {
        return;
    }
    uintptr_t netCtx = *g_ppNetworkCtx;
    if (!netCtx || !IsReadableRange(reinterpret_cast<const void*>(netCtx + 0x270), sizeof(uintptr_t))) {
        return;
    }
    uintptr_t head = *reinterpret_cast<const uintptr_t*>(netCtx + 0x270);
    if (!head || !IsReadableRange(reinterpret_cast<const void*>(head), sizeof(uintptr_t))) {
        return;
    }
    uintptr_t node = *reinterpret_cast<const uintptr_t*>(head);
    for (int step = 0; step < kMaxRbTreeWalkSteps && node && node != head; ++step) {
        if (!IsReadableRange(reinterpret_cast<const void*>(node), 0x20)) {
            break;
        }
        if (*reinterpret_cast<const uint8_t*>(node + 0x10) == 17) {
            int64_t val = *reinterpret_cast<const int64_t*>(node + 0x18);
            if (val > 0) {
                g_savedKey17Node = node;
                g_savedKey17Val = val;
                g_hasSavedKey17 = true;
                g_key17Held.store(true, std::memory_order_release);
                *reinterpret_cast<int64_t*>(node + 0x18) = 0;
            }
            break;
        }
        node = *reinterpret_cast<const uintptr_t*>(node);
    }
}

void RestoreSavedKey17() {
    if (!g_hasSavedKey17) {
        g_key17Held.store(false, std::memory_order_release);
        return;
    }
    uintptr_t node = g_savedKey17Node;
    int64_t val = g_savedKey17Val;
    g_savedKey17Node = 0;
    g_savedKey17Val = 0;
    g_hasSavedKey17 = false;
    g_key17Held.store(false, std::memory_order_release);
    if (node && IsReadableRange(reinterpret_cast<const void*>(node), 0x20) &&
        *reinterpret_cast<const uint8_t*>(node + 0x10) == 17) {
        *reinterpret_cast<int64_t*>(node + 0x18) = val;
    }
}

void RestoreSavedMatchParams() {
    if (!g_hasSavedMatchParams) {
        return;
    }
    g_hasSavedMatchParams = false;
    if (!g_fnSetMatchingParams || !g_ppGameMgr || !IsReadableRange(g_ppGameMgr, sizeof(uintptr_t))) {
        return;
    }
    uintptr_t gameMgr = *g_ppGameMgr;
    if (!gameMgr || !IsReadableRange(reinterpret_cast<const void*>(gameMgr + 0x1BEB8), 24)) {
        return;
    }
    g_fnSetMatchingParams(reinterpret_cast<void*>(gameMgr), g_savedMatchParams);
}

// Main thread only: restores saved matching params and clears pinned quest after an aborted QM pin.
// Never writes ReadyMgr bits (0/13/29/31) - UI flow 0x08362AC1 owns ReadyMgr natively.
void CleanupAbortedQuestMatch() {
    RestoreSavedMatchParams();
    ClearPinnedQuestIfNeeded();
}

void InitEmptyMsvcString(MsvcString& s) {
    std::memset(&s, 0, sizeof(s));
    s.cap = 15;
}

void InitMsvcStringView(MsvcString& s, const std::string& val, char* extBuf, size_t extCap) {
    InitEmptyMsvcString(s);
    if (val.empty()) {
        return;
    }
    if (val.size() < 16) {
        std::memcpy(s.buf, val.data(), val.size());
        s.buf[val.size()] = '\0';
        s.size = val.size();
        s.cap = 15;
    } else if (extBuf && val.size() < extCap) {
        std::memcpy(extBuf, val.data(), val.size());
        extBuf[val.size()] = '\0';
        s.ptr = extBuf;
        s.size = val.size();
        s.cap = val.size() | 0xFULL;
    }
}

void PopulateFakeLobbyInfo(const std::string& lobbyID, const std::string& connStr, uint32_t questID) {
    std::memset(&g_fakeLobbyInfo, 0, sizeof(g_fakeLobbyInfo));
    std::memset(g_fakeLobbyIdBuf, 0, sizeof(g_fakeLobbyIdBuf));
    std::memset(g_fakeConnStrBuf, 0, sizeof(g_fakeConnStrBuf));

    InitEmptyMsvcString(g_fakeLobbyInfo.str08);
    InitEmptyMsvcString(g_fakeLobbyInfo.str28);
    InitMsvcStringView(g_fakeLobbyInfo.lobbyId, lobbyID, g_fakeLobbyIdBuf, sizeof(g_fakeLobbyIdBuf));
    InitEmptyMsvcString(g_fakeLobbyInfo.strA8);
    InitMsvcStringView(g_fakeLobbyInfo.connectionString, connStr, g_fakeConnStrBuf, sizeof(g_fakeConnStrBuf));
    InitEmptyMsvcString(g_fakeLobbyInfo.strF0);
    InitEmptyMsvcString(g_fakeLobbyInfo.str110);
    InitEmptyMsvcString(g_fakeLobbyInfo.str130);

    g_fakeLobbyInfo.isQuestMatch = 1;
    g_fakeLobbyInfo.questId = static_cast<int32_t>(questID);
    g_fakeLobbyInfo.field9C = -1;
    g_fakeLobbyInfo.field150 = 0;

    g_fakeSearchVec.first = &g_fakeLobbyInfo;
    g_fakeSearchVec.last = &g_fakeLobbyInfo + 1;
    g_fakeSearchVec.end = &g_fakeLobbyInfo + 1;
}

bool CheckQuestMatchPreconditions(
    uintptr_t& outGameMgr,
    int& outHttpCode,
    std::string& outErr,
    std::string& outDetail) {
    outGameMgr = 0;
    outDetail.clear();
    if (!g_hasQuestHook.load(std::memory_order_acquire) ||
        !g_hasQuestMatchHooks.load(std::memory_order_acquire) ||
        !g_hasRealQmEntry.load(std::memory_order_acquire) ||
        !g_fnAcceptQuest || !g_fnClearQuest ||
        !g_fnHudQuestReadyConfirm || !g_fnFindViewByHash ||
        !g_fnIsQuestReadyFlowOpen || !g_fnSetMatchingParams ||
        !g_ppGameMgr || !g_ppQuestMgr || !g_ppNetworkCtx ||
        !g_ppJoinLobbyMgr || !g_ppPlayFabMgr || !g_ppModalDialogMgr ||
        !g_ppUiFsmMgr || !g_ppUiFlowMgr || !g_pSceneState) {
        outHttpCode = 503;
        outErr = "hooks_unavailable";
        outDetail = g_hasRealQmEntry.load(std::memory_order_acquire)
                        ? "hooks_not_installed"
                        : "real_qm_entry_unresolved";
        return false;
    }

    if (!IsReadableRange(g_ppGameMgr, sizeof(uintptr_t)) ||
        !IsReadableRange(g_ppQuestMgr, sizeof(uintptr_t)) ||
        !IsReadableRange(g_ppNetworkCtx, sizeof(uintptr_t)) ||
        !IsReadableRange(g_ppJoinLobbyMgr, sizeof(uintptr_t)) ||
        !IsReadableRange(g_ppPlayFabMgr, sizeof(uintptr_t)) ||
        !IsReadableRange(g_ppModalDialogMgr, sizeof(uintptr_t)) ||
        !IsReadableRange(g_ppUiFsmMgr, sizeof(uintptr_t)) ||
        !IsReadableRange(g_ppUiFlowMgr, sizeof(uintptr_t)) ||
        !IsReadableRange(const_cast<const int32_t*>(g_pSceneState), sizeof(int32_t))) {
        outHttpCode = 503;
        outErr = "hooks_unavailable";
        outDetail = "globals_unreadable";
        return false;
    }

    uintptr_t gameMgr = *g_ppGameMgr;
    uintptr_t questMgr = *g_ppQuestMgr;
    uintptr_t netCtx = *g_ppNetworkCtx;
    uintptr_t jlMgr = *g_ppJoinLobbyMgr;
    uintptr_t pfMgr = *g_ppPlayFabMgr;
    if (!gameMgr || !questMgr || !netCtx) {
        outHttpCode = 503;
        outErr = "hooks_unavailable";
        char buf[64];
        std::snprintf(buf, sizeof(buf), "null_ptr:gm=%d,qm=%d,nc=%d",
                      gameMgr ? 1 : 0, questMgr ? 1 : 0, netCtx ? 1 : 0);
        outDetail = buf;
        return false;
    }

    int32_t sceneState = *g_pSceneState;
    if (sceneState != 3) {
        outHttpCode = 409;
        outErr = "not_in_town";
        char buf[48];
        std::snprintf(buf, sizeof(buf), "not_in_town:scene=%d", static_cast<int>(sceneState));
        outDetail = buf;
        return false;
    }

    if (!IsReadableRange(reinterpret_cast<const void*>(questMgr), 0xA40)) {
        outHttpCode = 503;
        outErr = "hooks_unavailable";
        outDetail = "unreadable_questmgr";
        return false;
    }
    if (!IsReadableRange(reinterpret_cast<const void*>(gameMgr + 0x1BEB8), 24)) {
        outHttpCode = 503;
        outErr = "hooks_unavailable";
        outDetail = "unreadable_match_params";
        return false;
    }

    if (!IsReadableRange(reinterpret_cast<const void*>(netCtx), 0x20)) {
        outHttpCode = 503;
        outErr = "hooks_unavailable";
        outDetail = "unreadable_netctx";
        return false;
    }
    int32_t netMode = *reinterpret_cast<const int32_t*>(netCtx + 0x04);
    if (netMode == 3) {
        if (!jlMgr || !pfMgr) {
            outHttpCode = 409;
            outErr = "matchmaking_busy";
            outDetail = "online_transitioning";
            return false;
        }
        if (!IsReadableRange(reinterpret_cast<const void*>(jlMgr), 0x28)) {
            outHttpCode = 503;
            outErr = "hooks_unavailable";
            outDetail = "unreadable_jlmgr";
            return false;
        }
        if (*reinterpret_cast<const uint8_t*>(jlMgr) == 0) {
            outHttpCode = 409;
            outErr = "matchmaking_busy";
            outDetail = "jl_uninit";
            return false;
        }

        if (IsReadableRange(reinterpret_cast<const void*>(pfMgr), 0x20)) {
            uintptr_t pfSub = *reinterpret_cast<const uintptr_t*>(pfMgr + 0x18);
            if (pfSub && IsReadableRange(reinterpret_cast<const void*>(pfSub), 0x70)) {
                uintptr_t lobbyPlayFab = *reinterpret_cast<const uintptr_t*>(pfSub + 0x68);
                if (lobbyPlayFab && IsReadableRange(reinterpret_cast<const void*>(lobbyPlayFab), sizeof(uintptr_t))) {
                    uintptr_t vtbl = *reinterpret_cast<const uintptr_t*>(lobbyPlayFab);
                    if (vtbl && IsReadableRange(reinterpret_cast<const void*>(vtbl + 34 * sizeof(uintptr_t)), sizeof(uintptr_t))) {
                        auto fnIsInLobby = reinterpret_cast<FnIsInLobby>(
                            *reinterpret_cast<const uintptr_t*>(vtbl + 34 * sizeof(uintptr_t)));
                        if (fnIsInLobby && fnIsInLobby(reinterpret_cast<void*>(lobbyPlayFab)) != 0) {
                            outHttpCode = 409;
                            outErr = "already_in_online_session";
                            outDetail = "already_in_lobby";
                            return false;
                        }
                    }
                }
            }
        }

        uintptr_t joinLobby = *reinterpret_cast<const uintptr_t*>(jlMgr + 0x20);
        if (!joinLobby || !IsReadableRange(reinterpret_cast<const void*>(joinLobby + 0x1D0), 0x50)) {
            outHttpCode = 409;
            outErr = "matchmaking_busy";
            outDetail = "joinlobby_null_or_unreadable";
            return false;
        }
        if (*reinterpret_cast<const uint8_t*>(joinLobby + 0x1DC) != 0 ||
            *reinterpret_cast<const uintptr_t*>(joinLobby + 0x1D0) != 0 ||
            *reinterpret_cast<const uintptr_t*>(joinLobby + 0x1F8) != 0 ||
            *reinterpret_cast<const uintptr_t*>(joinLobby + 0x218) != 0) {
            outHttpCode = 409;
            outErr = "matchmaking_busy";
            outDetail = "joinlobby_busy";
            return false;
        }
    } else if (jlMgr && IsReadableRange(reinterpret_cast<const void*>(jlMgr), 0x28) &&
               *reinterpret_cast<const uint8_t*>(jlMgr) != 0) {
        uintptr_t joinLobby = *reinterpret_cast<const uintptr_t*>(jlMgr + 0x20);
        if (joinLobby && IsReadableRange(reinterpret_cast<const void*>(joinLobby + 0x1D0), 0x50)) {
            if (*reinterpret_cast<const uint8_t*>(joinLobby + 0x1DC) != 0 ||
                *reinterpret_cast<const uintptr_t*>(joinLobby + 0x1D0) != 0 ||
                *reinterpret_cast<const uintptr_t*>(joinLobby + 0x1F8) != 0 ||
                *reinterpret_cast<const uintptr_t*>(joinLobby + 0x218) != 0) {
                outHttpCode = 409;
                outErr = "matchmaking_busy";
                outDetail = "joinlobby_busy";
                return false;
            }
        }
    }

    if (!IsReadableRange(reinterpret_cast<const void*>(gameMgr + 0x6C80C), 0x40) ||
        !IsReadableRange(reinterpret_cast<const void*>(gameMgr + 0x6CD68), sizeof(uintptr_t))) {
        outHttpCode = 503;
        outErr = "hooks_unavailable";
        outDetail = "unreadable_gamemgr";
        return false;
    }
    uintptr_t* fsmSlot = *reinterpret_cast<uintptr_t**>(gameMgr + 0x6CD68);
    if (!fsmSlot || !IsReadableRange(fsmSlot, sizeof(uintptr_t)) || *fsmSlot != 0) {
        outHttpCode = 409;
        outErr = "quest_match_active";
        outDetail = "fsm_slot_active";
        return false;
    }
    if (*reinterpret_cast<const uint8_t*>(gameMgr + 0x6C848) != 0 ||
        *reinterpret_cast<const uint32_t*>(gameMgr + 0x6C824) != 0 ||
        *reinterpret_cast<const uint32_t*>(gameMgr + 0x6C80C) == 1) {
        outHttpCode = 409;
        outErr = "quest_match_active";
        outDetail = "quest_flags_active";
        return false;
    }

    uintptr_t modal = *g_ppModalDialogMgr;
    if (modal && IsReadableRange(reinterpret_cast<const void*>(modal), 0x68)) {
        uint64_t idx = *reinterpret_cast<const uint64_t*>(modal + 0x60);
        uintptr_t arr = *reinterpret_cast<const uintptr_t*>(modal + 0x50);
        if (idx == 0) {
            idx = *reinterpret_cast<const uint64_t*>(modal + 0x40);
            arr = *reinterpret_cast<const uintptr_t*>(modal + 0x30);
        }
        if (idx == 0) {
            idx = *reinterpret_cast<const uint64_t*>(modal + 0x20);
            arr = *reinterpret_cast<const uintptr_t*>(modal + 0x10);
        }
        if (idx > 0 && arr) {
            uintptr_t entry = arr + static_cast<uintptr_t>(20ULL * (idx - 1));
            if (IsReadableRange(reinterpret_cast<const void*>(entry), 20)) {
                if (*reinterpret_cast<const int32_t*>(entry + 12) == 1 ||
                    *reinterpret_cast<const uint8_t*>(entry + 18) != 0) {
                    outHttpCode = 409;
                    outErr = "dialog_or_party_busy";
                    outDetail = "modal_busy";
                    return false;
                }
            }
        }
    }

    if (SafeIsQuestReadyFlowOpen()) {
        outHttpCode = 409;
        outErr = "quest_match_active";
        outDetail = "ui_flow_already_open";
        return false;
    }

    if (!FindHudQuestReadyController()) {
        outHttpCode = 409;
        outErr = "hud_unavailable";
        outDetail = "hud_ctrl_not_found";
        return false;
    }

    // Optional fast pre-checks mirroring ControllerHudQuestReady::OnConfirmPressed guards (§7.3)
    if (g_fnIsBlockingOverlayOpen && g_fnIsBlockingOverlayOpen(0x76634DBAu) != 0) {
        outHttpCode = 409;
        outErr = "dialog_or_party_busy";
        outDetail = "blocking_overlay_open";
        return false;
    }
    if (g_ppCutsceneBlock && IsReadableRange(g_ppCutsceneBlock, sizeof(uintptr_t))) {
        uintptr_t csPtr = *g_ppCutsceneBlock;
        if (csPtr && IsReadableRange(reinterpret_cast<const void*>(csPtr), sizeof(uint32_t)) &&
            *reinterpret_cast<const uint32_t*>(csPtr) > 1) {
            outHttpCode = 409;
            outErr = "dialog_or_party_busy";
            outDetail = "cutscene_active";
            return false;
        }
    }
    if (g_ppInputLock && IsReadableRange(g_ppInputLock, sizeof(uintptr_t))) {
        uintptr_t lockPtr = *g_ppInputLock;
        if (lockPtr && IsReadableRange(reinterpret_cast<const void*>(lockPtr + 0x1A), sizeof(uint8_t)) &&
            (*reinterpret_cast<const uint8_t*>(lockPtr + 0x1A) & 1) != 0) {
            outHttpCode = 409;
            outErr = "dialog_or_party_busy";
            outDetail = "input_locked";
            return false;
        }
    }

    outGameMgr = gameMgr;
    outDetail = "ok";
    return true;
}

std::string ReadMsvcStdString(const uint8_t* strObj) {
    if (!strObj || !IsReadableRange(strObj, 0x20)) {
        return {};
    }
    size_t len = 0;
    size_t cap = 0;
    std::memcpy(&len, strObj + 0x10, sizeof(len));
    std::memcpy(&cap, strObj + 0x18, sizeof(cap));
    if (len == 0 || len > 4096 || len > cap) {
        return {};
    }
    const char* ptr = nullptr;
    if (cap >= 16) {
        std::memcpy(&ptr, strObj, sizeof(ptr));
    } else {
        ptr = reinterpret_cast<const char*>(strObj);
    }
    if (!ptr || !IsReadableRange(ptr, len)) {
        return {};
    }
    return std::string(ptr, len);
}

uintptr_t __fastcall HookedJoinLobbyMethod(void* lobbySubObj, uint8_t* joinReq) {
    g_diagHookHits.fetch_add(1, std::memory_order_release);
    if (lobbySubObj) {
        g_diagLobbyObj.store(reinterpret_cast<uintptr_t>(lobbySubObj), std::memory_order_release);
    }
    if (!joinReq || !IsReadableRange(joinReq, 0x68)) {
        g_diagUnreadableReq.fetch_add(1, std::memory_order_release);
    } else {
        // Request layout (hw::network::LobbyPlayFab::JoinLobby, vtable slot 10):
        //   +0x20 : std::string  PlayFab connectionString/lobby id
        //   +0x61 : u8           isQuestMatch
        //   +0x64 : u32          quest id (kept only when (id & 0xF00000) != 0)
        std::string reqLobbyID = ReadMsvcStdString(joinReq + 0x20);
        unsigned flagBefore = joinReq[0x61];
        uint32_t questBefore = 0;
        std::memcpy(&questBefore, joinReq + 0x64, sizeof(questBefore));

        bool applied = false;
        const char* matchKind = "none";
        if (g_pinActive.load(std::memory_order_acquire) && joinReq[0x61] != 0) {
            g_pinJoinHits.fetch_add(1, std::memory_order_release);
            uint32_t pinQuest = g_pinQuestId.load(std::memory_order_acquire);
            std::memcpy(joinReq + 0x64, &pinQuest, sizeof(pinQuest));
            applied = true;
            matchKind = "qm_pin";
        }

        uint32_t questAfter = 0;
        std::memcpy(&questAfter, joinReq + 0x64, sizeof(questAfter));

        EnterCriticalSection(&g_lock);
        g_diagReqLobbyID = reqLobbyID;
        g_diagMatchKind = matchKind;
        g_diagPatchApplied = applied;
        g_diagFlagBefore = flagBefore;
        g_diagFlagAfter = joinReq[0x61];
        g_diagQuestBefore = questBefore;
        g_diagQuestAfter = questAfter;
        LeaveCriticalSection(&g_lock);
    }
    return g_origJoinLobbyMethod ? g_origJoinLobbyMethod(lobbySubObj, joinReq) : 0;
}

uint64_t __fastcall HookedQuickMatchTick(void* fsm, int32_t state, uint32_t substate) {
    bool pinActive = g_pinActive.load(std::memory_order_acquire);
    if (!pinActive) {
        return g_origQuickMatchTick ? g_origQuickMatchTick(fsm, state, substate) : 0;
    }
    g_pinLastState.store(state, std::memory_order_release);
    g_pinLastSubstate.store(static_cast<int32_t>(substate), std::memory_order_release);

    if (fsm) {
        auto capMatchingRetries = [](uint32_t maxRetries) {
            if (!g_ppJoinLobbyMgr || !IsReadableRange(g_ppJoinLobbyMgr, sizeof(uintptr_t))) {
                return;
            }
            uintptr_t jlMgr = *g_ppJoinLobbyMgr;
            if (!jlMgr || !IsReadableRange(reinterpret_cast<const void*>(jlMgr + 0x20), sizeof(uintptr_t))) {
                return;
            }
            uintptr_t joinLobby = *reinterpret_cast<const uintptr_t*>(jlMgr + 0x20);
            if (!joinLobby || !IsReadableRange(reinterpret_cast<const void*>(joinLobby + 0x1D0), sizeof(uintptr_t))) {
                return;
            }
            uintptr_t matchingImpl = *reinterpret_cast<const uintptr_t*>(joinLobby + 0x1D0);
            if (matchingImpl && IsReadableRange(reinterpret_cast<const void*>(matchingImpl + 0xB0), sizeof(uint32_t))) {
                uint32_t* retryCnt = reinterpret_cast<uint32_t*>(matchingImpl + 0xB0);
                if (*retryCnt > maxRetries) {
                    *retryCnt = maxRetries;
                }
            }
        };

        if (state == 0) {
            // Keep config key 17 zeroed before Online/LobbyPlayFab initialization if already populated.
            if (g_hasSavedKey17 && g_savedKey17Node != 0) {
                HoldConfigKey17Zero();
            } else {
                static ULONGLONG lastKey17ScanMs = 0;
                ULONGLONG now = GetTickCount64();
                if (lastKey17ScanMs == 0 || now < lastKey17ScanMs || now - lastKey17ScanMs >= 100) {
                    lastKey17ScanMs = now;
                    HoldConfigKey17Zero();
                }
            }
        } else if (state == 1 && substate == 2) {
            capMatchingRetries(1);
            if (g_ppGameMgr && IsReadableRange(g_ppGameMgr, sizeof(uintptr_t))) {
                uintptr_t gameMgr = *g_ppGameMgr;
                if (gameMgr && IsReadableRange(reinterpret_cast<const void*>(gameMgr + 0x6C810), sizeof(uint64_t))) {
                    *reinterpret_cast<uint64_t*>(gameMgr + 0x6C810) = 0;
                }
            }
            // Hold config key 17 at 0 across the entire MatchingImpl lifecycle until postState == -1.
            HoldConfigKey17Zero();
        } else if (state == 1 && substate == 4) {
            uint32_t searchHits = g_pinSearchHits.load(std::memory_order_acquire);
            if (searchHits > 0 && searchHits != g_lastRetryCappedSearchHits) {
                g_lastRetryCappedSearchHits = searchHits;
                capMatchingRetries(0);
            }
        } else if (state == 3 && substate == 2) {
            // Always active while g_pinActive is true (even after g_pinJoinedLobby turns true):
            // rewrite non-success errors to 15 (Cancelled) so QuickMatchStateHost never falls
            // through to State 4 (CreateLobby + Town reload).
            int32_t err = *reinterpret_cast<const int32_t*>(reinterpret_cast<const uint8_t*>(fsm) + 0x34);
            if (err != 0 && err != 14) {
                g_pinLastErr.store(err, std::memory_order_release);
                *reinterpret_cast<int32_t*>(reinterpret_cast<uint8_t*>(fsm) + 0x34) = 15;
            }
        }
    }

    uint64_t ret = g_origQuickMatchTick ? g_origQuickMatchTick(fsm, state, substate) : 0;

    // Early HTTP 200 handoff as soon as PlayFab Lobby join completes (throttled 100ms, without disarming g_pinActive!).
    if (!g_pinHttpSignaled.load(std::memory_order_acquire) &&
        g_pinJoinHits.load(std::memory_order_acquire) > 0) {
        static ULONGLONG lastLobbyPollMs = 0;
        ULONGLONG now = GetTickCount64();
        if (lastLobbyPollMs == 0 || now < lastLobbyPollMs || now - lastLobbyPollMs >= 100) {
            lastLobbyPollMs = now;
            if (IsInPlayFabLobby()) {
                g_pinJoinedLobby.store(true, std::memory_order_release);
                g_pinHttpSignaled.store(true, std::memory_order_release);
                g_pinFinalRes.store(0, std::memory_order_release);
                if (g_pinDoneEvent) {
                    SetEvent(g_pinDoneEvent);
                }
            }
        }
    }

    // True pin disarm only when QuickMatchStateHost exits (postState == -1).
    if (fsm) {
        int32_t postState = *reinterpret_cast<const int32_t*>(reinterpret_cast<const uint8_t*>(fsm) + 0x10);
        if (postState == -1) {
            int32_t finalRes = *reinterpret_cast<const int32_t*>(reinterpret_cast<const uint8_t*>(fsm) + 0x08);
            RestoreSavedKey17();
            g_pinActive.store(false, std::memory_order_release);
            g_pinPhase.store(static_cast<int32_t>(PinPhase::Idle), std::memory_order_release);
            if (finalRes == 0) {
                g_pinAcceptedQuest.store(0, std::memory_order_release);
                g_hasSavedMatchParams = false;
                // UI flow 0x08362AC1 now owns the room and runs CheckMatchingResult ->
                // ChangePartyJoinEnable (bit 29) -> DecisionStartQuestOnMulti (syncStart) ->
                // QuestReadyStartQuest (scene 3 -> 4 -> 5 -> 6).
            } else {
                if (!IsInPlayFabLobby()) {
                    CleanupAbortedQuestMatch();
                } else {
                    g_hasSavedMatchParams = false;
                }
            }
            if (!g_pinHttpSignaled.exchange(true, std::memory_order_acq_rel)) {
                g_pinFinalRes.store(finalRes, std::memory_order_release);
                if (g_pinDoneEvent) {
                    SetEvent(g_pinDoneEvent);
                }
            }
        }
    }

    return ret;
}

uint64_t __fastcall HookedSearchLobby(void* self, const void* param) {
    g_searchLobbyCalls.fetch_add(1, std::memory_order_relaxed);
    if (g_pinActive.load(std::memory_order_acquire)) {
        g_pinSearchHits.fetch_add(1, std::memory_order_release);
        return 0;
    }
    return g_origSearchLobby ? g_origSearchLobby(self, param) : 0;
}

bool __fastcall HookedIsSearchFinished(void* self) {
    g_isSearchFinCalls.fetch_add(1, std::memory_order_relaxed);
    if (g_pinActive.load(std::memory_order_acquire)) {
        return true;
    }
    return g_origIsSearchFinished ? g_origIsSearchFinished(self) : false;
}

void* __fastcall HookedGetSearchResults(void* self) {
    g_getResCalls.fetch_add(1, std::memory_order_relaxed);
    if (g_pinActive.load(std::memory_order_acquire)) {
        g_pinGetResHits.fetch_add(1, std::memory_order_release);
        if (g_pinSearchHits.load(std::memory_order_acquire) > 1) {
            return &g_emptySearchVec;
        }
        return &g_fakeSearchVec;
    }
    return g_origGetSearchResults ? g_origGetSearchResults(self) : nullptr;
}

void SampleLobbyStateLocked() {
    uintptr_t obj = g_diagLobbyObj.load(std::memory_order_acquire);
    if (!obj || !IsReadableRange(reinterpret_cast<const void*>(obj), 0x230)) {
        return;
    }
    const uint8_t* lp = reinterpret_cast<const uint8_t*>(obj);
    LobbySample s{};
    s.t = GetTickCount64();
    int32_t errValue = 0;
    std::memcpy(&errValue, lp + 0x14, sizeof(errValue));
    s.err = errValue;
    s.isQuest = lp[0x219];
    std::memcpy(&s.quest, lp + 0x21C, sizeof(s.quest));
    s.joining = lp[0x222];

    if (g_lobbyTraceCount > 0) {
        const LobbySample& last = g_lobbyTrace[g_lobbyTraceCount - 1];
        if (last.err == s.err && last.isQuest == s.isQuest && last.quest == s.quest && last.joining == s.joining) {
            return;
        }
    }
    if (g_lobbyTraceCount < kLobbyTraceCap) {
        g_lobbyTrace[g_lobbyTraceCount++] = s;
    } else {
        for (int i = 1; i < kLobbyTraceCap; ++i) {
            g_lobbyTrace[i - 1] = g_lobbyTrace[i];
        }
        g_lobbyTrace[kLobbyTraceCap - 1] = s;
        g_lobbyTraceCount = kLobbyTraceCap;
    }
}

std::string BuildLobbyTraceJsonLocked() {
    std::string out;
    out.reserve(64 + g_lobbyTraceCount * 64);
    out.push_back('[');
    for (int i = 0; i < g_lobbyTraceCount; ++i) {
        char buf[96];
        std::snprintf(buf, sizeof(buf),
                      "%s{\"t_ms\":%llu,\"err\":%d,\"is_quest\":%d,\"quest\":%lu,\"joining\":%d}",
                      i == 0 ? "" : ",",
                      static_cast<unsigned long long>(g_lobbyTrace[i].t),
                      g_lobbyTrace[i].err,
                      g_lobbyTrace[i].isQuest,
                      static_cast<unsigned long>(g_lobbyTrace[i].quest),
                      g_lobbyTrace[i].joining);
        out.append(buf);
    }
    out.push_back(']');
    return out;
}

bool EnsurePartyProcs() {
    if (g_partyProcs.resolved) {
        return true;
    }
    HMODULE mod = GetModuleHandleW(L"PartyWin.dll");
    if (!mod) {
        return false;
    }
    PartyProcs procs{};
    procs.getNetworks = reinterpret_cast<FnPartyGetNetworks>(reinterpret_cast<void*>(GetProcAddress(mod, "PartyGetNetworks")));
    procs.getNetworkDescriptor = reinterpret_cast<FnPartyNetworkGetNetworkDescriptor>(reinterpret_cast<void*>(GetProcAddress(mod, "PartyNetworkGetNetworkDescriptor")));
    procs.getNetworkStatistics = reinterpret_cast<FnPartyNetworkGetNetworkStatistics>(reinterpret_cast<void*>(GetProcAddress(mod, "PartyNetworkGetNetworkStatistics")));
    procs.getEndpoints = reinterpret_cast<FnPartyNetworkGetEndpoints>(reinterpret_cast<void*>(GetProcAddress(mod, "PartyNetworkGetEndpoints")));
    procs.endpointIsLocal = reinterpret_cast<FnPartyEndpointIsLocal>(reinterpret_cast<void*>(GetProcAddress(mod, "PartyEndpointIsLocal")));
    procs.endpointGetEntityId = reinterpret_cast<FnPartyEndpointGetEntityId>(reinterpret_cast<void*>(GetProcAddress(mod, "PartyEndpointGetEntityId")));
    procs.endpointGetUniqueId = reinterpret_cast<FnPartyEndpointGetUniqueIdentifier>(reinterpret_cast<void*>(GetProcAddress(mod, "PartyEndpointGetUniqueIdentifier")));
    procs.endpointGetDevice = reinterpret_cast<FnPartyEndpointGetDevice>(reinterpret_cast<void*>(GetProcAddress(mod, "PartyEndpointGetDevice")));
    procs.endpointGetStatistics = reinterpret_cast<FnPartyEndpointGetEndpointStatistics>(reinterpret_cast<void*>(GetProcAddress(mod, "PartyEndpointGetEndpointStatistics")));
    procs.getDeviceConnType = reinterpret_cast<FnPartyNetworkGetDeviceConnectionType>(reinterpret_cast<void*>(GetProcAddress(mod, "PartyNetworkGetDeviceConnectionType")));

    if (!procs.getNetworks || !procs.getNetworkDescriptor || !procs.getNetworkStatistics ||
        !procs.getEndpoints || !procs.endpointIsLocal || !procs.endpointGetEntityId ||
        !procs.endpointGetUniqueId || !procs.endpointGetDevice || !procs.endpointGetStatistics ||
        !procs.getDeviceConnType) {
        return false;
    }
    procs.resolved = true;
    g_partyProcs = procs;
    return true;
}

void AppendJsonString(std::string& out, const char* s) {
    out.push_back('"');
    if (s) {
        for (const unsigned char* p = reinterpret_cast<const unsigned char*>(s); *p; ++p) {
            unsigned char ch = *p;
            switch (ch) {
                case '"': out.append("\\\""); break;
                case '\\': out.append("\\\\"); break;
                case '\b': out.append("\\b"); break;
                case '\f': out.append("\\f"); break;
                case '\n': out.append("\\n"); break;
                case '\r': out.append("\\r"); break;
                case '\t': out.append("\\t"); break;
                default:
                    if (ch < 0x20) {
                        char esc[7];
                        std::snprintf(esc, sizeof(esc), "\\u%04x", ch);
                        out.append(esc);
                    } else {
                        out.push_back(static_cast<char>(ch));
                    }
                    break;
            }
        }
    }
    out.push_back('"');
}

std::string AppendProbeProps(const PropSample* table, size_t count) {
    std::string out = "[";
    bool first = true;
    unsigned long long now = GetTickCount64();
    for (size_t i = 0; i < count; ++i) {
        if (table[i].key[0] == 0 || table[i].count == 0) {
            continue;
        }
        if (!first) {
            out.push_back(',');
        }
        first = false;
        out.append("{\"k\":");
        AppendJsonString(out, table[i].key);
        out.append(",\"v\":");
        AppendJsonString(out, table[i].value);
        char buf[96];
        unsigned long long age = (table[i].lastMs != 0 && now >= table[i].lastMs) ? now - table[i].lastMs : 0;
        unsigned long long firstAge = (table[i].firstMs != 0 && now >= table[i].firstMs) ? now - table[i].firstMs : 0;
        std::snprintf(buf, sizeof(buf), ",\"n\":%lu,\"hr\":%d,\"age_ms\":%llu,\"first_ms\":%llu}",
                      static_cast<unsigned long>(table[i].count),
                      static_cast<int>(table[i].lastHr),
                      age,
                      firstAge);
        out.append(buf);
    }
    out.push_back(']');
    return out;
}

std::string BuildProbeJson() {
    std::string lobbyProps;
    std::string searchProps;
    std::string memberProps;
    std::string scHist;
    std::string roomTrace;
    uint64_t lobbyCalls = g_lobbyPropCalls.load(std::memory_order_relaxed);
    uint64_t searchCalls = g_searchPropCalls.load(std::memory_order_relaxed);
    uint64_t memberCalls = g_memberPropCalls.load(std::memory_order_relaxed);
    uint64_t scCalls = g_lobbyScCalls.load(std::memory_order_relaxed);
    uint64_t scTotal = g_lobbyScTotal.load(std::memory_order_relaxed);
    int traceCount = 0;
    int traceNext = 0;
    RoomSample trace[kRoomTraceCap];

    if (g_probeLockInit) {
        EnterCriticalSection(&g_probeLock);
        lobbyProps = AppendProbeProps(g_lobbyProps, kPropSlots);
        searchProps = AppendProbeProps(g_searchProps, kPropSlots);
        memberProps = AppendProbeProps(g_memberProps, kPropSlots);
        scHist = "{";
        bool firstHist = true;
        for (int i = 0; i < kScTypes; ++i) {
            if (g_lobbyScHist[i] == 0) {
                continue;
            }
            if (!firstHist) {
                scHist.push_back(',');
            }
            firstHist = false;
            char buf[40];
            std::snprintf(buf, sizeof(buf), "\"%d\":%lu", i, static_cast<unsigned long>(g_lobbyScHist[i]));
            scHist.append(buf);
        }
        scHist.push_back('}');
        traceCount = g_roomTraceCount;
        traceNext = g_roomTraceNext;
        std::memcpy(trace, g_roomTrace, sizeof(trace));
        LeaveCriticalSection(&g_probeLock);
    }

    std::string partyScHist = "{";
    {
        bool firstParty = true;
        if (g_probeLockInit) {
            EnterCriticalSection(&g_probeLock);
        }
        for (int i = 0; i < 32; ++i) {
            if (g_partyScHist[i] == 0) {
                continue;
            }
            if (!firstParty) {
                partyScHist.push_back(',');
            }
            firstParty = false;
            char buf[40];
            std::snprintf(buf, sizeof(buf), "\"%d\":%lu", i, static_cast<unsigned long>(g_partyScHist[i]));
            partyScHist.append(buf);
        }
        if (g_probeLockInit) {
            LeaveCriticalSection(&g_probeLock);
        }
        partyScHist.push_back('}');
    }

    std::string partyMsgs = "[";
    if (g_probeLockInit) {
        EnterCriticalSection(&g_probeLock);
        int cnt = g_partyMsgCount;
        int nxt = g_partyMsgNext;
        for (int i = 0; i < cnt; ++i) {
            int idx = (nxt - cnt + i + kPartyMsgCap * 2) % kPartyMsgCap;
            if (i != 0) {
                partyMsgs.push_back(',');
            }
            char hexbuf[kPartyMsgBytes * 2 + 1];
            for (int b = 0; b < kPartyMsgBytes; ++b) {
                std::snprintf(hexbuf + b * 2, 3, "%02x", g_partyMsgs[idx].bytes[b]);
            }
            hexbuf[kPartyMsgBytes * 2] = '\0';
            partyMsgs.append("{\"t\":");
            partyMsgs.append(std::to_string(g_partyMsgs[idx].t));
            partyMsgs.append(",\"hex\":\"");
            partyMsgs.append(hexbuf);
            partyMsgs.append("\"}");
        }
        LeaveCriticalSection(&g_probeLock);
    }
    partyMsgs.push_back(']');

    std::string lobbyScSamples = "[";
    if (g_probeLockInit) {
        EnterCriticalSection(&g_probeLock);
        int cnt = g_lobbyScSampleCount;
        int nxt = g_lobbyScSampleNext;
        for (int i = 0; i < cnt; ++i) {
            int idx = (nxt - cnt + i + kLobbyScCap * 2) % kLobbyScCap;
            if (i != 0) {
                lobbyScSamples.push_back(',');
            }
            char hexbuf[kLobbyScBytes * 2 + 1];
            for (int b = 0; b < kLobbyScBytes; ++b) {
                std::snprintf(hexbuf + b * 2, 3, "%02x", g_lobbyScSamples[idx].bytes[b]);
            }
            hexbuf[kLobbyScBytes * 2] = '\0';
            lobbyScSamples.append("{\"t\":");
            lobbyScSamples.append(std::to_string(g_lobbyScSamples[idx].t));
            lobbyScSamples.append(",\"type\":");
            lobbyScSamples.append(std::to_string(g_lobbyScSamples[idx].type));
            lobbyScSamples.append(",\"hex\":\"");
            lobbyScSamples.append(hexbuf);
            lobbyScSamples.append("\"}");
        }
        LeaveCriticalSection(&g_probeLock);
    }
    lobbyScSamples.push_back(']');

    roomTrace = "[";
    for (int i = 0; i < traceCount; ++i) {
        int idx = (traceNext - traceCount + i + kRoomTraceCap * 2) % kRoomTraceCap;
        const RoomSample& s = trace[idx];
        if (i != 0) {
            roomTrace.push_back(',');
        }
        char buf[320];
        char rbHex[65];
        for (int k = 0; k < 32; ++k) {
            std::snprintf(rbHex + k * 2, 3, "%02x", s.readyAll[k]);
        }
        rbHex[64] = '\0';
        std::snprintf(buf, sizeof(buf),
                      "{\"t\":%llu,\"scene\":%d,\"net\":%d,\"fsm\":[%d,%d,%d],"
                      "\"lp\":[%d,%d,%lu],\"quest\":%lu,\"ready\":%llu,\"rb\":\"%s\",\"props\":%llu,\"sc\":%llu}",
                      s.t, s.scene, s.netMode, s.fsmState, s.fsmResult, s.fsmErr,
                      s.lpErr, s.lpJoining, static_cast<unsigned long>(s.lpQuest),
                      static_cast<unsigned long>(s.questId),
                      static_cast<unsigned long long>(s.readyBits),
                      rbHex,
                      static_cast<unsigned long long>(s.propCalls),
                      static_cast<unsigned long long>(s.scTotal));
        roomTrace.append(buf);
    }
    roomTrace.push_back(']');

    std::string out = ",\"lobby_probe\":{\"installed\":";
    out.append(g_hasLobbyProbe.load(std::memory_order_acquire) ? "true" : "false");
    char head[224];
    std::snprintf(head, sizeof(head),
                  ",\"lobby_calls\":%llu,\"search_calls\":%llu,\"member_calls\":%llu,"
                  "\"sc_calls\":%llu,\"sc_total\":%llu",
                  static_cast<unsigned long long>(lobbyCalls),
                  static_cast<unsigned long long>(searchCalls),
                  static_cast<unsigned long long>(memberCalls),
                  static_cast<unsigned long long>(scCalls),
                  static_cast<unsigned long long>(scTotal));
    out.append(head);
    out.append(",\"lobby_props\":");
    out.append(lobbyProps);
    out.append(",\"search_props\":");
    out.append(searchProps);
    out.append(",\"member_props\":");
    out.append(memberProps);
    out.append(",\"sc_hist\":");
    out.append(scHist.empty() ? "{}" : scHist);
    out.append(",\"party_sc_hist\":");
    out.append(partyScHist);
    out.append(",\"party_msgs\":");
    out.append(partyMsgs);
    out.append(",\"lobby_sc_samples\":");
    out.append(lobbyScSamples);
    char partyHead[640];
    std::snprintf(partyHead, sizeof(partyHead),
                  ",\"party_sc_calls\":%llu,\"party_sc_total\":%llu,"
                  "\"search_lobby_calls\":%llu,\"is_finished_calls\":%llu,\"get_results_calls\":%llu,"
                  "\"ready_set\":%llu,\"ready_req_state\":%d,\"ready_req_result\":%d,"
                  "\"auto_ready_left\":0,\"local_slot\":-1,\"auto_ready_reason\":-1,\"auto_ready_next\":0",
                  static_cast<unsigned long long>(g_partyScCalls.load(std::memory_order_relaxed)),
                  static_cast<unsigned long long>(g_partyScTotal.load(std::memory_order_relaxed)),
                  static_cast<unsigned long long>(g_searchLobbyCalls.load(std::memory_order_relaxed)),
                  static_cast<unsigned long long>(g_isSearchFinCalls.load(std::memory_order_relaxed)),
                  static_cast<unsigned long long>(g_getResCalls.load(std::memory_order_relaxed)),
                  static_cast<unsigned long long>(g_readySetCount.load(std::memory_order_relaxed)),
                  static_cast<int>(g_readyRequest.load(std::memory_order_relaxed)),
                  static_cast<int>(g_readyResult.load(std::memory_order_relaxed)));
    out.append(partyHead);
    out.append(",\"room_trace\":");
    out.append(roomTrace);
    out.push_back('}');
    return out;
}

std::string BuildSimplePartyJson(bool hooked, const char* connState) {
    char buf[256];
    std::snprintf(buf, sizeof(buf),
                  "{\"ok\":true,\"party_hooked\":%s,\"in_network\":false,"
                  "\"connection_state\":\"%s\",\"region\":\"\","
                  "\"relay_rtt_ms\":-1,\"local_entity_id\":\"\",\"peers\":[]}",
                  hooked ? "true" : "false", connState);
    return std::string(buf);
}

// Resolves the 8 deterministic player-nickname AOBs once on WorkerThreadProc (ZERO per-frame work).
// Verified unique (n=1) matches in granblue_fantasy_relink.exe .text (ported from GBFR-PE-Patch-Tool).
void ResolvePlayerNameTargets() {
    if (g_playerNameTargetsAttempted.exchange(true, std::memory_order_acq_rel)) {
        return;
    }
    uintptr_t base = reinterpret_cast<uintptr_t>(GetModuleHandleW(nullptr));
    if (!base) {
        return;
    }
    const IMAGE_SECTION_HEADER* textSec = FindPESection(base, ".text");
    if (!textSec) {
        return;
    }
    const uint8_t* textPtr = reinterpret_cast<const uint8_t*>(base + textSec->VirtualAddress);
    size_t textSize = textSec->Misc.VirtualSize;

    PlayerNameTargets t{};

    // 1. aobLobbyMgrPtr (66 bytes, disp at +40, insn at +37 len 7)
    static const uint8_t kLobbyMgrBytes[] = {
        0x8B, 0x41, 0x04, 0xBE, 0xFF, 0xFF, 0xFF, 0xFF, 0x83, 0xF8, 0x03, 0x0F,
        0x85, 0x00, 0x00, 0x00, 0x00, 0x48, 0x89, 0xCF, 0x48, 0x8B, 0x81, 0x80,
        0x04, 0x00, 0x00, 0x48, 0x85, 0xC0, 0x74, 0x00, 0x80, 0x38, 0x00, 0x74,
        0x00, 0x48, 0x8B, 0x05, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8B, 0x40, 0x18,
        0x48, 0x85, 0xC0, 0x74, 0x00, 0x48, 0x8B, 0x48, 0x68, 0x48, 0x8B, 0x01,
        0xFF, 0x90, 0x10, 0x01, 0x00, 0x00
    };
    static const char kLobbyMgrMask[] =
        "xxxxxxxxxxxxx????xxxxxxxxxxxxxx?xxxx?xxx????xxxxxxxx?xxxxxxxxxxxxx";
    static_assert(sizeof(kLobbyMgrBytes) == sizeof(kLobbyMgrMask) - 1, "kLobbyMgr mask mismatch");
    if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kLobbyMgrBytes, kLobbyMgrMask, sizeof(kLobbyMgrBytes))) {
        uintptr_t addr = ResolveRip(m + 37, 3, 7, textPtr, textSize);
        if (addr) {
            t.ppLobbyMgr = addr;
            t.hasLobby = true;
        }
    }

    // 2. aobLobbyOwnerSlotFn (52 bytes: vecBegin@+3, vecEnd@+10, stride@+41, slotOff@+50)
    static const uint8_t kLobbyOwnerSlotBytes[] = {
        0x48, 0x8B, 0x91, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8B, 0x89, 0x00, 0x00,
        0x00, 0x00, 0xB8, 0xFF, 0xFF, 0xFF, 0xFF, 0x48, 0x39, 0xCA, 0x74, 0x17,
        0x0F, 0x1F, 0x84, 0x00, 0x00, 0x00, 0x00, 0x00, 0x80, 0x7A, 0x02, 0x00,
        0x75, 0x0A, 0x48, 0x83, 0xC2, 0x00, 0x48, 0x39, 0xCA, 0x75, 0xF1, 0xC3,
        0x8B, 0x42, 0x00, 0xC3
    };
    static const char kLobbyOwnerSlotMask[] =
        "xxx??xxxxx??xxxxxxxxxxxxxxxxxxxxxxxxxxxxx?xxxxxxxx?x";
    static_assert(sizeof(kLobbyOwnerSlotBytes) == sizeof(kLobbyOwnerSlotMask) - 1, "kLobbyOwnerSlot mask mismatch");
    if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kLobbyOwnerSlotBytes, kLobbyOwnerSlotMask, sizeof(kLobbyOwnerSlotBytes))) {
        uint32_t vecBegin = 0, vecEnd = 0;
        std::memcpy(&vecBegin, m + 3, sizeof(vecBegin));
        std::memcpy(&vecEnd, m + 10, sizeof(vecEnd));
        uint32_t stride = m[41];
        uint32_t slotOff = m[50];
        if (vecEnd > vecBegin && stride >= 0x60 && slotOff >= 0x20 && slotOff < stride) {
            t.lobbyVecBegin = vecBegin;
            t.lobbyVecEnd = vecEnd;
            t.lobbyMemberStride = stride;
            t.lobbySlotOff = slotOff;
        }
    }

    // 3. aobSaveRootPtr (32 bytes, disp at +3)
    static const uint8_t kSaveRootPtrBytes[] = {
        0x48, 0x8B, 0x0D, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8D, 0x54, 0x24, 0x64,
        0xE8, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8B, 0x0D, 0x00, 0x00, 0x00, 0x00,
        0x8B, 0x94, 0x24, 0x18, 0x03, 0x00, 0x00, 0xE8
    };
    static const char kSaveRootPtrMask[] =
        "xxx????xxxxxx????xxx????xxxxxxxx";
    static_assert(sizeof(kSaveRootPtrBytes) == sizeof(kSaveRootPtrMask) - 1, "kSaveRootPtr mask mismatch");
    if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kSaveRootPtrBytes, kSaveRootPtrMask, sizeof(kSaveRootPtrBytes))) {
        uintptr_t addr = ResolveRip(m, 3, 7, textPtr, textSize);
        if (addr) {
            t.ppSaveRoot = addr;
            t.hasSaveRoot = true;
        }
    }

    // 4. aobSaveRootTables (54 bytes: onlineTableOff@+3, activeTableOff@+50)
    static const uint8_t kSaveRootTablesBytes[] = {
        0x49, 0x8D, 0xB5, 0x00, 0x00, 0x00, 0x00, 0x49, 0x83, 0xBD, 0x00, 0x00,
        0x00, 0x00, 0x00, 0x75, 0x25, 0x49, 0x83, 0xBD, 0x00, 0x00, 0x00, 0x00,
        0x00, 0x75, 0x1B, 0x49, 0x83, 0xBD, 0x00, 0x00, 0x00, 0x00, 0x00, 0x75,
        0x11, 0x49, 0x83, 0xBD, 0x00, 0x00, 0x00, 0x00, 0x00, 0x75, 0x07, 0x49,
        0x8D, 0xB5, 0x00, 0x00, 0x00, 0x00
    };
    static const char kSaveRootTablesMask[] =
        "xxx??xxxxx??xxxxxxxx??xxxxxxxx??xxxxxxxx??xxxxxxxx??xx";
    static_assert(sizeof(kSaveRootTablesBytes) == sizeof(kSaveRootTablesMask) - 1, "kSaveRootTables mask mismatch");
    if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kSaveRootTablesBytes, kSaveRootTablesMask, sizeof(kSaveRootTablesBytes))) {
        uint32_t onlineOff = 0, activeOff = 0;
        std::memcpy(&onlineOff, m + 3, sizeof(onlineOff));
        std::memcpy(&activeOff, m + 50, sizeof(activeOff));
        if (onlineOff > 0 && activeOff > 0) {
            t.onlineTableOff = onlineOff;
            t.activeTableOff = activeOff;
        }
    }

    // 5. aobDeserializeProfile (49 bytes: charaNameOff@+16, charaSlotOff@+33, charaIDOff@+45)
    static const uint8_t kDeserializeProfileBytes[] = {
        0x48, 0x89, 0xD6, 0x48, 0x89, 0xCF, 0x48, 0x8D, 0x91, 0xDA, 0x02, 0x00,
        0x00, 0x48, 0x8D, 0x8E, 0x00, 0x00, 0x00, 0x00, 0xE8, 0x00, 0x00, 0x00,
        0x00, 0x8B, 0x87, 0xB4, 0x02, 0x00, 0x00, 0x89, 0x86, 0x00, 0x00, 0x00,
        0x00, 0x8B, 0x87, 0xB8, 0x02, 0x00, 0x00, 0x89, 0x86, 0x00, 0x00, 0x00,
        0x00
    };
    static const char kDeserializeProfileMask[] =
        "xxxxxxxxxxxxxxxx??xxx????xxxxxxxx??xxxxxxxxxx??xx";
    static_assert(sizeof(kDeserializeProfileBytes) == sizeof(kDeserializeProfileMask) - 1, "kDeserializeProfile mask mismatch");
    if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kDeserializeProfileBytes, kDeserializeProfileMask, sizeof(kDeserializeProfileBytes))) {
        uint32_t nameOff = 0, slotOff = 0, idOff = 0;
        std::memcpy(&nameOff, m + 16, sizeof(nameOff));
        std::memcpy(&slotOff, m + 33, sizeof(slotOff));
        std::memcpy(&idOff, m + 45, sizeof(idOff));
        if (nameOff > 0 && slotOff > nameOff && idOff > slotOff) {
            t.charaNameOff = nameOff;
            t.charaSlotOff = slotOff;
            t.charaIDOff = idOff;
        }
    }

    // 6. aobLocalProfilePtr (18 bytes, disp at +3)
    static const uint8_t kLocalProfilePtrBytes[] = {
        0x48, 0x8B, 0x0D, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8D, 0x55, 0xD8, 0x41,
        0xB8, 0xF8, 0x2F, 0x27, 0x13, 0xE8
    };
    static const char kLocalProfilePtrMask[] =
        "xxx????xxxxxxxxxxx";
    static_assert(sizeof(kLocalProfilePtrBytes) == sizeof(kLocalProfilePtrMask) - 1, "kLocalProfilePtr mask mismatch");
    if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kLocalProfilePtrBytes, kLocalProfilePtrMask, sizeof(kLocalProfilePtrBytes))) {
        uintptr_t addr = ResolveRip(m, 3, 7, textPtr, textSize);
        if (addr) {
            t.ppLocalProfile = addr;
            t.hasLocalProfile = true;
        }
    }

    // 7. aobLocalNameCase (30 bytes: rel32 at +9 -> 48 81 C6 <u32 localNameOff>)
    static const uint8_t kLocalNameCaseBytes[] = {
        0x41, 0x81, 0xF8, 0xF8, 0x2F, 0x27, 0x13, 0x0F, 0x84, 0x00, 0x00, 0x00,
        0x00, 0x41, 0x81, 0xF8, 0x20, 0xE9, 0x68, 0x15, 0x0F, 0x85, 0x00, 0x00,
        0x00, 0x00, 0x31, 0xC0, 0x80, 0x7E
    };
    static const char kLocalNameCaseMask[] =
        "xxxxxxxxx????xxxxxxxxx????xxxx";
    static_assert(sizeof(kLocalNameCaseBytes) == sizeof(kLocalNameCaseMask) - 1, "kLocalNameCase mask mismatch");
    if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kLocalNameCaseBytes, kLocalNameCaseMask, sizeof(kLocalNameCaseBytes))) {
        int32_t rel = 0;
        std::memcpy(&rel, m + 9, sizeof(rel));
        intptr_t targetOff = (m - textPtr) + 13 + static_cast<intptr_t>(rel);
        if (targetOff >= 0 && static_cast<size_t>(targetOff) + 7 <= textSize) {
            const uint8_t* target = textPtr + targetOff;
            if (target[0] == 0x48 && target[1] == 0x81 && target[2] == 0xC6) {
                uint32_t localOff = 0;
                std::memcpy(&localOff, target + 3, sizeof(localOff));
                if (localOff > 0 && localOff < 0x10000) {
                    t.localNameOff = localOff;
                }
            }
        }
    }

    // 8. aobSBASlotHandles (41 bytes: sbaSlotHandles@+8(disp+10,len6), entityTable@+18(disp+21,len7))
    static const uint8_t kSBASlotHandlesBytes[] = {
        0xC7, 0x44, 0x24, 0x24, 0xFF, 0xFF, 0xFF, 0xFF, 0x8B, 0x05, 0x00, 0x00,
        0x00, 0x00, 0x85, 0xC0, 0x74, 0x00, 0x48, 0x8B, 0x15, 0x00, 0x00, 0x00,
        0x00, 0x4C, 0x8B, 0x05, 0x00, 0x00, 0x00, 0x00, 0x48, 0x8B, 0x0D, 0x00,
        0x00, 0x00, 0x00, 0xFF, 0xC8
    };
    static const char kSBASlotHandlesMask[] =
        "xxxxxxxxxx????xxx?xxx????xxx????xxx????xx";
    static_assert(sizeof(kSBASlotHandlesBytes) == sizeof(kSBASlotHandlesMask) - 1, "kSBASlotHandles mask mismatch");
    if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kSBASlotHandlesBytes, kSBASlotHandlesMask, sizeof(kSBASlotHandlesBytes))) {
        uintptr_t sbaAddr = ResolveRip(m + 8, 2, 6, textPtr, textSize);
        uintptr_t entAddr = ResolveRip(m + 18, 3, 7, textPtr, textSize);
        if (sbaAddr && entAddr) {
            t.pSbaSlotHandles = sbaAddr;
            t.ppEntityTable = entAddr;
            t.hasSBA = true;
        }
    }

    g_nameTargets = t;
    g_playerNameTargetsReady.store(true, std::memory_order_release);
}

struct MemLobbyMember {
    std::string entityId;
    std::string normId;
    int slot = -1;
    int joinSeq = 0;
    std::string platform;
    std::string platformName;
    bool isLocal = false;
    bool isOwner = false;
};

struct DeterministicNamesSnapshot {
    std::vector<MemLobbyMember> lobbyMembers;
    std::string slotInGame[4];
    std::string localInGameName;
};

bool IsValidCharaEntry(int32_t slot, uint32_t charaID, uint32_t recordMode, bool snapReadable, uint32_t snapIsOnline) {
    if (slot < 0 || slot > 3) {
        return false;
    }
    if (charaID == 0 || charaID == kCharaSentinelID) {
        return false;
    }
    if (recordMode == 5) {
        return false;
    }
    if (snapReadable && snapIsOnline == 0 && recordMode != 4) {
        return false;
    }
    return true;
}

void ReadLobbyPlayFabMembersSafe(const PlayerNameTargets& t, std::vector<MemLobbyMember>& outMembers) {
    uintptr_t lobbyObj = 0;
    uintptr_t ppMgr = g_ppPlayFabMgr ? reinterpret_cast<uintptr_t>(g_ppPlayFabMgr)
                                     : (t.hasLobby ? t.ppLobbyMgr : 0);
    if (ppMgr) {
        uint64_t g = 0, p1 = 0, lp = 0;
        if (SafeReadU64(ppMgr, g) && IsValidUserPtr(static_cast<uintptr_t>(g)) &&
            SafeReadU64(static_cast<uintptr_t>(g) + 0x18, p1) && IsValidUserPtr(static_cast<uintptr_t>(p1)) &&
            SafeReadU64(static_cast<uintptr_t>(p1) + 0x68, lp) && IsValidUserPtr(static_cast<uintptr_t>(lp))) {
            lobbyObj = static_cast<uintptr_t>(lp);
        }
    }
    if (!lobbyObj && t.hasLobby && t.ppLobbyMgr && t.ppLobbyMgr != ppMgr) {
        uint64_t g = 0, p1 = 0, lp = 0;
        if (SafeReadU64(t.ppLobbyMgr, g) && IsValidUserPtr(static_cast<uintptr_t>(g)) &&
            SafeReadU64(static_cast<uintptr_t>(g) + 0x18, p1) && IsValidUserPtr(static_cast<uintptr_t>(p1)) &&
            SafeReadU64(static_cast<uintptr_t>(p1) + 0x68, lp) && IsValidUserPtr(static_cast<uintptr_t>(lp))) {
            lobbyObj = static_cast<uintptr_t>(lp);
        }
    }
    if (!lobbyObj) {
        uintptr_t diagLobby = g_diagLobbyObj.load(std::memory_order_acquire);
        if (IsValidUserPtr(diagLobby)) {
            lobbyObj = diagLobby;
        }
    }
    if (!lobbyObj) {
        return;
    }

    uint64_t begin = 0, end = 0;
    uint32_t stride = t.lobbyMemberStride;
    if (!SafeReadU64(lobbyObj + t.lobbyVecBegin, begin) ||
        !SafeReadU64(lobbyObj + t.lobbyVecEnd, end) ||
        !IsValidUserPtr(static_cast<uintptr_t>(begin)) || end <= begin || stride < 0x60) {
        return;
    }
    uint64_t span = end - begin;
    if (span % stride != 0) {
        return;
    }
    uint64_t count = span / stride;
    if (count == 0 || count > 16) {
        return;
    }
    std::vector<uint8_t> raw(static_cast<size_t>(span));
    if (!SafeCopyMem(static_cast<uintptr_t>(begin), raw.data(), raw.size())) {
        return;
    }
    uint32_t slotOff = t.lobbySlotOff;
    if (slotOff < 0x28 || slotOff + 4 > stride) {
        slotOff = 0x28;
    }
    outMembers.reserve(static_cast<size_t>(count));
    for (uint64_t i = 0; i < count; ++i) {
        const uint8_t* elem = raw.data() + static_cast<size_t>(i * stride);
        std::string eidRaw = SafeReadMsvcString(elem + 0x08);
        std::string normId = NormalizeEntityId(eidRaw);
        if (normId.empty()) {
            continue;
        }
        int32_t slotVal = -1;
        std::memcpy(&slotVal, elem + slotOff, sizeof(slotVal));
        if (slotVal < 0 || slotVal > 7) {
            slotVal = -1;
        }
        int32_t joinSeq = 0;
        std::memcpy(&joinSeq, elem + 0x2C, sizeof(joinSeq));
        int32_t platformId = -1;
        std::memcpy(&platformId, elem + 0x30, sizeof(platformId));
        uint64_t accountNum = 0;
        std::memcpy(&accountNum, elem + 0x38, sizeof(accountNum));
        std::string platformName = SafeReadMsvcString(elem + 0x40);
        std::string platform = PlatformLabelFromId(platformId);
        if (platformId == 0 && accountNum == 0 && platformName.empty()) {
            platform.clear();
        }
        MemLobbyMember m{};
        m.entityId = eidRaw;
        m.normId = normId;
        m.slot = slotVal;
        m.joinSeq = joinSeq;
        m.platform = platform;
        m.platformName = platformName;
        m.isLocal = (elem[0x01] != 0);
        m.isOwner = (elem[0x02] != 0);
        outMembers.push_back(m);
    }
}

void ReadDeterministicGameNames(DeterministicNamesSnapshot& out) {
    if (!g_playerNameTargetsReady.load(std::memory_order_acquire)) {
        return;
    }
    const PlayerNameTargets& t = g_nameTargets;

    // a. LobbyPlayFab member vector
    ReadLobbyPlayFabMembersSafe(t, out.lobbyMembers);

    // b. Local player's in-game name from LocalProfile
    if (t.hasLocalProfile && t.ppLocalProfile) {
        uint64_t localProf = 0;
        if (SafeReadU64(t.ppLocalProfile, localProf) && IsValidUserPtr(static_cast<uintptr_t>(localProf))) {
            uint8_t nameBuf[64]{};
            if (SafeCopyMem(static_cast<uintptr_t>(localProf) + t.localNameOff, nameBuf, sizeof(nameBuf))) {
                out.localInGameName = CleanGameNickname(nameBuf, sizeof(nameBuf));
            }
        }
    }

    // c. 4-slot in-game names from SaveRoot (onlineTableOff first, then activeTableOff)
    if (t.hasSaveRoot && t.ppSaveRoot) {
        uint64_t saveRoot = 0;
        if (SafeReadU64(t.ppSaveRoot, saveRoot) && IsValidUserPtr(static_cast<uintptr_t>(saveRoot))) {
            const uint32_t tables[2] = {t.onlineTableOff, t.activeTableOff};
            uint32_t headSize = (t.charaIDOff >= t.charaNameOff) ? ((t.charaIDOff - t.charaNameOff) + 4) : 0;
            if (headSize >= 0x34 && headSize <= 0x200) {
                uint32_t slotRel = t.charaSlotOff - t.charaNameOff;
                uint32_t idRel = t.charaIDOff - t.charaNameOff;
                uint8_t headBuf[0x200];
                for (int ti = 0; ti < 2; ++ti) {
                    for (int i = 0; i < 4; ++i) {
                        uint64_t charaPtr = 0;
                        uintptr_t entryPtrAddr = static_cast<uintptr_t>(saveRoot) + tables[ti] +
                                                 static_cast<uintptr_t>(i * 0x20 + 0x18);
                        if (!SafeReadU64(entryPtrAddr, charaPtr) ||
                            !IsValidUserPtr(static_cast<uintptr_t>(charaPtr))) {
                            continue;
                        }
                        if (!SafeCopyMem(static_cast<uintptr_t>(charaPtr) + t.charaNameOff, headBuf, headSize)) {
                            continue;
                        }
                        int32_t slot = -1;
                        uint32_t charaID = 0;
                        std::memcpy(&slot, headBuf + slotRel, sizeof(slot));
                        std::memcpy(&charaID, headBuf + idRel, sizeof(charaID));
                        if (slot < 0 || slot > 3 || !out.slotInGame[slot].empty()) {
                            continue;
                        }
                        uint32_t recordMode = 0;
                        SafeReadU32(static_cast<uintptr_t>(charaPtr) + t.charaNameOff + 0x5F84, recordMode);
                        uint64_t snapPtr = 0;
                        bool snapReadable = false;
                        uint32_t snapIsOnline = 0;
                        if (SafeReadU64(static_cast<uintptr_t>(charaPtr) + t.charaNameOff + 0x5F38, snapPtr) &&
                            IsValidUserPtr(static_cast<uintptr_t>(snapPtr))) {
                            if (SafeReadU32(static_cast<uintptr_t>(snapPtr) + 0x1C8, snapIsOnline)) {
                                snapReadable = true;
                            }
                        }
                        if (!IsValidCharaEntry(slot, charaID, recordMode, snapReadable, snapIsOnline)) {
                            continue;
                        }
                        size_t nameEnd = 0x29;
                        if (nameEnd > slotRel) {
                            nameEnd = slotRel;
                        }
                        std::string name = CleanGameNickname(headBuf, nameEnd);
                        if (name.empty() && snapReadable && snapIsOnline != 0) {
                            uint8_t strBuf[0x20];
                            if (SafeCopyMem(static_cast<uintptr_t>(snapPtr) + 0x208, strBuf, sizeof(strBuf))) {
                                name = SafeReadMsvcString(strBuf);
                            }
                        }
                        if (!name.empty()) {
                            out.slotInGame[slot] = name;
                        }
                    }
                }
            }
        }
    }

    // d. Fill missing slots from SBA_SLOT_HANDLES
    if (t.hasSBA && t.pSbaSlotHandles && t.ppEntityTable) {
        uint64_t entTbl = 0, entPtrArr = 0, entIDArr = 0;
        if (SafeReadU64(t.ppEntityTable, entTbl) && IsValidUserPtr(static_cast<uintptr_t>(entTbl)) &&
            SafeReadU64(static_cast<uintptr_t>(entTbl) + 0x20, entPtrArr) && IsValidUserPtr(static_cast<uintptr_t>(entPtrArr)) &&
            SafeReadU64(static_cast<uintptr_t>(entTbl) + 0x48, entIDArr) && IsValidUserPtr(static_cast<uintptr_t>(entIDArr))) {
            uint8_t handlesBuf[4 * 0x18];
            if (SafeCopyMem(t.pSbaSlotHandles, handlesBuf, sizeof(handlesBuf))) {
                for (int i = 0; i < 4; ++i) {
                    const uint8_t* entry = handlesBuf + i * 0x18;
                    uint32_t idxPlus1 = 0;
                    uint64_t entity = 0, entID = 0;
                    std::memcpy(&idxPlus1, entry + 0, sizeof(idxPlus1));
                    std::memcpy(&entity, entry + 8, sizeof(entity));
                    std::memcpy(&entID, entry + 16, sizeof(entID));
                    if (idxPlus1 == 0 || idxPlus1 > 65536 || !IsValidUserPtr(static_cast<uintptr_t>(entity))) {
                        continue;
                    }
                    uintptr_t tableIdx = static_cast<uintptr_t>(idxPlus1 - 1) * 8;
                    uint64_t gotEnt = 0, gotID = 0;
                    if (!SafeReadU64(static_cast<uintptr_t>(entPtrArr) + tableIdx, gotEnt) ||
                        !SafeReadU64(static_cast<uintptr_t>(entIDArr) + tableIdx, gotID) ||
                        gotEnt != entity || gotID != entID) {
                        continue;
                    }
                    uint64_t slotObj = 0;
                    uint32_t slotRaw = 0;
                    if (!SafeReadU64(static_cast<uintptr_t>(entity) + 0x58, slotObj) ||
                        !IsValidUserPtr(static_cast<uintptr_t>(slotObj)) ||
                        !SafeReadU32(static_cast<uintptr_t>(slotObj) + 0x14, slotRaw)) {
                        continue;
                    }
                    int32_t slot = static_cast<int32_t>(slotRaw);
                    if (slot < 0 || slot > 3 || !out.slotInGame[slot].empty()) {
                        continue;
                    }
                    uint64_t actor = 0, snapPtr = 0;
                    uint32_t isOnline = 0;
                    if (!SafeReadU64(static_cast<uintptr_t>(entity) + 0x70, actor) ||
                        !IsValidUserPtr(static_cast<uintptr_t>(actor)) ||
                        !SafeReadU64(static_cast<uintptr_t>(actor) + 0x153B0 + 0x5EA0, snapPtr) ||
                        !IsValidUserPtr(static_cast<uintptr_t>(snapPtr)) ||
                        !SafeReadU32(static_cast<uintptr_t>(snapPtr) + 0x1C8, isOnline) ||
                        isOnline == 0) {
                        continue;
                    }
                    uint8_t strBuf[0x20];
                    if (SafeCopyMem(static_cast<uintptr_t>(snapPtr) + 0x208, strBuf, sizeof(strBuf))) {
                        std::string name = SafeReadMsvcString(strBuf);
                        if (!name.empty()) {
                            out.slotInGame[slot] = name;
                        }
                    }
                }
            }
        }
    }
}

std::string CollectPartySnapshotJson(PartyHandle handle) {
    if (!handle || !EnsurePartyProcs()) {
        return BuildSimplePartyJson(g_hasPartyHook.load(std::memory_order_acquire), "not_in_room");
    }

    uint32_t netCount = 0;
    PartyNetworkHandle* nets = nullptr;
    if (g_partyProcs.getNetworks(handle, &netCount, &nets) != kPartyErrorSuccess ||
        netCount == 0 || !nets) {
        return BuildSimplePartyJson(true, "not_in_room");
    }

    PartyNetworkHandle net = nullptr;
    uint32_t epCount = 0;
    PartyEndpointHandle* eps = nullptr;
    bool bestHasLocal = false;
    for (uint32_t i = 0; i < netCount; ++i) {
        if (!nets[i]) continue;
        uint32_t cnt = 0;
        PartyEndpointHandle* list = nullptr;
        if (g_partyProcs.getEndpoints(nets[i], &cnt, &list) == kPartyErrorSuccess && cnt > 0 && list) {
            bool hasLocal = false;
            for (uint32_t j = 0; j < cnt; ++j) {
                if (!list[j]) continue;
                uint8_t isLocal = 0;
                if (g_partyProcs.endpointIsLocal(list[j], &isLocal) == kPartyErrorSuccess && isLocal != 0) {
                    hasLocal = true;
                    break;
                }
            }
            if (!net || cnt > epCount || (cnt == epCount && hasLocal && !bestHasLocal)) {
                net = nets[i];
                epCount = cnt;
                eps = list;
                bestHasLocal = hasLocal;
            }
        } else if (!net) {
            net = nets[i];
        }
    }
    if (!net) {
        return BuildSimplePartyJson(true, "not_in_room");
    }

    PartyNetworkDescriptor desc{};
    std::string region;
    if (g_partyProcs.getNetworkDescriptor(net, &desc) == kPartyErrorSuccess) {
        size_t rlen = 0;
        while (rlen < sizeof(desc.regionName) && desc.regionName[rlen] != '\0') {
            ++rlen;
        }
        region.assign(desc.regionName, rlen);
    }

    int relayRttMs = -1;
    uint64_t relayVal = 0;
    if (g_partyProcs.getNetworkStatistics(net, 1, &kPartyNetworkStatAvgRelayRttMs, &relayVal) == kPartyErrorSuccess &&
        relayVal <= 2147483647ULL) {
        relayRttMs = static_cast<int>(relayVal);
    }

    PartyEndpointHandle localEp = nullptr;
    std::string localEntityId;
    if (eps && epCount > 0) {
        for (uint32_t i = 0; i < epCount; ++i) {
            if (!eps[i]) continue;
            uint8_t isLocal = 0;
            if (g_partyProcs.endpointIsLocal(eps[i], &isLocal) == kPartyErrorSuccess && isLocal != 0) {
                localEp = eps[i];
                const char* eid = nullptr;
                if (g_partyProcs.endpointGetEntityId(eps[i], &eid) == kPartyErrorSuccess && eid) {
                    localEntityId = eid;
                }
                break;
            }
        }
    }

    // Snapshot cached peer identities, id_container, and leader_name in one lock acquire.
    std::unordered_map<std::string, PeerIdentity> peerMetaSnap;
    std::string idContainerSnap;
    std::string leaderNameSnap;
    if (g_peerMetaLockInit) {
        EnterCriticalSection(&g_peerMetaLock);
        peerMetaSnap = g_peerMetaByEntityId;
        idContainerSnap = g_lastIdContainer;
        leaderNameSnap = g_lastLeaderName;
        LeaveCriticalSection(&g_peerMetaLock);
    }

    // Read deterministic in-game names & LobbyPlayFab member table (1 Hz, kernel-safe ReadProcessMemory).
    DeterministicNamesSnapshot detNames{};
    ReadDeterministicGameNames(detNames);

    std::unordered_map<std::string, size_t> memIdxByNormId;
    std::string hostNormId;
    int minJoinSeq = 0;
    bool hasMinJoinSeq = false;
    for (size_t i = 0; i < detNames.lobbyMembers.size(); ++i) {
        const MemLobbyMember& mm = detNames.lobbyMembers[i];
        memIdxByNormId[mm.normId] = i;
        if (mm.isOwner && hostNormId.empty()) {
            hostNormId = mm.normId;
        }
        if (mm.joinSeq > 0 && (!hasMinJoinSeq || mm.joinSeq < minJoinSeq)) {
            minJoinSeq = mm.joinSeq;
            hasMinJoinSeq = true;
        }
    }
    if (hostNormId.empty() && hasMinJoinSeq) {
        for (const auto& mm : detNames.lobbyMembers) {
            if (mm.joinSeq == minJoinSeq) {
                hostNormId = mm.normId;
                break;
            }
        }
    }

    std::vector<IdContainerSlot> idSlots = ParseIdContainerSlots(idContainerSnap);
    std::unordered_map<std::string, int> idSlotByNormId;
    int minIdOrder = 0;
    bool hasMinIdOrder = false;
    std::string minIdOrderNormId;
    for (const auto& s : idSlots) {
        if (s.slot >= 0) {
            idSlotByNormId[s.normId] = s.slot;
        }
        if (s.joinOrder > 0 && (!hasMinIdOrder || s.joinOrder < minIdOrder)) {
            minIdOrder = s.joinOrder;
            hasMinIdOrder = true;
            minIdOrderNormId = s.normId;
        }
    }
    if (hostNormId.empty() && hasMinIdOrder) {
        hostNormId = minIdOrderNormId;
    }

    struct RawPeerRow {
        bool isLocal = false;
        std::string entityId;
        std::string normId;
        uint16_t uniqueId = 0;
        int rttMs = -1;
        std::string connState;
        bool isRelay = false;
        std::string connType;
    };

    std::vector<RawPeerRow> rawPeers;
    rawPeers.reserve(8);
    std::vector<std::string> emittedNormIds;
    emittedNormIds.reserve(8);
    auto hasEmittedNormId = [&emittedNormIds](const std::string& normId) -> bool {
        for (const auto& existing : emittedNormIds) {
            if (existing == normId) {
                return true;
            }
        }
        return false;
    };

    std::string normLocalId = NormalizeEntityId(localEntityId);
    if (eps && epCount > 0) {
        for (uint32_t i = 0; i < epCount; ++i) {
            if (!eps[i]) continue;
            uint8_t isLocal = 0;
            bool isLocalEndpoint = false;
            if (g_partyProcs.endpointIsLocal(eps[i], &isLocal) == kPartyErrorSuccess && isLocal != 0) {
                isLocalEndpoint = true;
            }

            std::string entityId;
            const char* eid = nullptr;
            if (g_partyProcs.endpointGetEntityId(eps[i], &eid) == kPartyErrorSuccess && eid) {
                entityId = eid;
            }
            std::string normId = NormalizeEntityId(entityId);
            if (!normId.empty()) {
                emittedNormIds.push_back(normId);
            }

            uint16_t uniqueId = 0;
            g_partyProcs.endpointGetUniqueId(eps[i], &uniqueId);

            bool isRelay = false;
            const char* connTypeStr = "unknown";
            PartyDeviceHandle dev = nullptr;
            if (g_partyProcs.endpointGetDevice(eps[i], &dev) == kPartyErrorSuccess && dev) {
                uint32_t connType = 0;
                if (g_partyProcs.getDeviceConnType(net, dev, &connType) == kPartyErrorSuccess) {
                    if (connType == kPartyDeviceConnRelayServer) {
                        isRelay = true;
                        connTypeStr = "relay";
                    } else if (connType == kPartyDeviceConnDirectPeer) {
                        isRelay = false;
                        connTypeStr = "direct";
                    }
                }
            }

            int rttMs = -1;
            if (localEp) {
                uint64_t epVal = 0;
                PartyEndpointHandle targetEp = eps[i];
                if (g_partyProcs.endpointGetStatistics(localEp, 1, &targetEp, 1, &kPartyEndpointStatAvgDeviceRttMs, &epVal) == kPartyErrorSuccess &&
                    epVal <= 2147483647ULL) {
                    rttMs = static_cast<int>(epVal);
                }
            }

            const char* peerConnState = "unknown";
            if (rttMs >= 0 || std::strcmp(connTypeStr, "unknown") != 0) {
                peerConnState = "connected";
            } else if (!entityId.empty() || uniqueId != 0) {
                peerConnState = "connecting";
            }

            RawPeerRow row{};
            row.isLocal = isLocalEndpoint;
            row.entityId = entityId;
            row.normId = normId;
            row.uniqueId = uniqueId;
            row.rttMs = rttMs;
            row.connState = peerConnState;
            row.isRelay = isRelay;
            row.connType = connTypeStr;
            rawPeers.push_back(row);
        }
    }

    // Merge connecting members not yet in eps: LobbyPlayFab vector first, then id_container.
    for (const auto& mm : detNames.lobbyMembers) {
        if (mm.normId.empty() || hasEmittedNormId(mm.normId)) {
            continue;
        }
        emittedNormIds.push_back(mm.normId);
        RawPeerRow row{};
        row.isLocal = mm.isLocal || (!normLocalId.empty() && mm.normId == normLocalId);
        row.entityId = mm.entityId;
        row.normId = mm.normId;
        row.uniqueId = 0;
        row.rttMs = -1;
        row.connState = "connecting";
        row.isRelay = false;
        row.connType = "unknown";
        rawPeers.push_back(row);
    }
    for (const auto& s : idSlots) {
        if (s.normId.empty() || hasEmittedNormId(s.normId)) {
            continue;
        }
        emittedNormIds.push_back(s.normId);
        RawPeerRow row{};
        row.isLocal = (!normLocalId.empty() && s.normId == normLocalId);
        row.entityId = s.entityId;
        row.normId = s.normId;
        row.uniqueId = 0;
        row.rttMs = -1;
        row.connState = "connecting";
        row.isRelay = false;
        row.connType = "unknown";
        rawPeers.push_back(row);
    }

    struct ResolvedPersist {
        std::string normId;
        std::string inGameName;
        std::string platformName;
        std::string platform;
    };
    std::vector<ResolvedPersist> toPersist;
    toPersist.reserve(rawPeers.size());

    std::string peersJson;
    peersJson.reserve(1024);
    peersJson.push_back('[');
    bool firstPeer = true;

    for (const auto& row : rawPeers) {
        const MemLobbyMember* mm = nullptr;
        if (!row.normId.empty()) {
            auto mit = memIdxByNormId.find(row.normId);
            if (mit != memIdxByNormId.end()) {
                mm = &detNames.lobbyMembers[mit->second];
            }
        }
        const PeerIdentity* cached = nullptr;
        if (!row.normId.empty()) {
            auto cit = peerMetaSnap.find(row.normId);
            if (cit != peerMetaSnap.end()) {
                cached = &cit->second;
            }
        }

        bool isLocal = row.isLocal || (mm && mm->isLocal) ||
                       (!normLocalId.empty() && !row.normId.empty() && row.normId == normLocalId);
        bool isLeader = false;
        if (!hostNormId.empty()) {
            isLeader = (!row.normId.empty() && row.normId == hostNormId);
        } else if (row.uniqueId == 1) {
            isLeader = true;
        }

        int slot = -1;
        if (mm && mm->slot >= 0) {
            slot = mm->slot;
        } else if (!row.normId.empty()) {
            auto sit = idSlotByNormId.find(row.normId);
            if (sit != idSlotByNormId.end()) {
                slot = sit->second;
            }
        }

        std::string platformName;
        if (mm && !mm->platformName.empty()) {
            platformName = mm->platformName;
        } else if (cached && !cached->name.empty()) {
            platformName = cached->name;
        }

        std::string platform;
        if (mm && !mm->platform.empty()) {
            platform = mm->platform;
        } else if (cached && !cached->platform.empty()) {
            platform = NormalizePlatformLabel(cached->platform);
        }

        std::string inGameName;
        if (isLocal && !detNames.localInGameName.empty()) {
            inGameName = detNames.localInGameName;
        } else if (slot >= 0 && slot < 4 && !detNames.slotInGame[slot].empty()) {
            inGameName = detNames.slotInGame[slot];
        }
        if (isLocal && inGameName.empty() && slot >= 0 && slot < 4 && !detNames.slotInGame[slot].empty()) {
            inGameName = detNames.slotInGame[slot];
        }
        if (inGameName.empty() && isLeader && !leaderNameSnap.empty()) {
            inGameName = leaderNameSnap;
        }
        if (inGameName.empty() && cached && !cached->inGameName.empty()) {
            inGameName = cached->inGameName;
        }

        std::string displayName = !inGameName.empty() ? inGameName : platformName;

        if (!row.normId.empty() &&
            (!inGameName.empty() || !platformName.empty() || !platform.empty())) {
            toPersist.push_back(ResolvedPersist{row.normId, inGameName, platformName, platform});
        }

        if (!firstPeer) {
            peersJson.push_back(',');
        }
        firstPeer = false;

        peersJson.append("{\"local\":");
        peersJson.append(isLocal ? "true" : "false");
        peersJson.append(",\"leader\":");
        peersJson.append(isLeader ? "true" : "false");
        char slotBuf[32];
        std::snprintf(slotBuf, sizeof(slotBuf), ",\"slot\":%d", slot);
        peersJson.append(slotBuf);
        peersJson.append(",\"entity_id\":");
        AppendJsonString(peersJson, row.entityId.c_str());
        peersJson.append(",\"name\":");
        AppendJsonString(peersJson, displayName.c_str());
        peersJson.append(",\"in_game_name\":");
        AppendJsonString(peersJson, inGameName.c_str());
        peersJson.append(",\"platform_name\":");
        AppendJsonString(peersJson, platformName.c_str());
        peersJson.append(",\"platform\":");
        AppendJsonString(peersJson, platform.c_str());
        char numBuf[192];
        std::snprintf(numBuf, sizeof(numBuf),
                      ",\"unique_id\":%u,\"rtt_ms\":%d,\"connection_state\":\"%s\","
                      "\"is_relay\":%s,\"connection_type\":\"%s\"}",
                      static_cast<unsigned>(row.uniqueId),
                      row.rttMs,
                      row.connState.c_str(),
                      row.isRelay ? "true" : "false",
                      row.connType.c_str());
        peersJson.append(numBuf);
    }
    peersJson.push_back(']');

    // Persist newly resolved in-game/platform identities back into session cache.
    if (!toPersist.empty() && g_peerMetaLockInit) {
        ULONGLONG now = GetTickCount64();
        EnterCriticalSection(&g_peerMetaLock);
        for (const auto& p : toPersist) {
            UpsertPeerIdentityLocked(p.normId, p.inGameName, p.platformName, p.platform, now);
        }
        LeaveCriticalSection(&g_peerMetaLock);
    }

    const char* topState = (localEp != nullptr) ? "connected" : "connecting";
    std::string out;
    out.reserve(256 + peersJson.size());
    char headBuf[160];
    std::snprintf(headBuf, sizeof(headBuf),
                  "{\"ok\":true,\"party_hooked\":true,\"in_network\":true,\"connection_state\":\"%s\",\"region\":",
                  topState);
    out.append(headBuf);
    AppendJsonString(out, region.c_str());
    std::snprintf(headBuf, sizeof(headBuf), ",\"relay_rtt_ms\":%d,\"local_entity_id\":", relayRttMs);
    out.append(headBuf);
    AppendJsonString(out, localEntityId.c_str());
    out.append(",\"peers\":");
    out.append(peersJson);
    out.push_back('}');
    return out;
}

PartyError WINAPI HookedPartyStartProcessingStateChanges(
    PartyHandle handle,
    uint32_t* stateChangeCount,
    const void* const** stateChanges) {
    PartyError err = g_origPartyStartProcessing
        ? g_origPartyStartProcessing(handle, stateChangeCount, stateChanges)
        : 0;
    ULONGLONG now = GetTickCount64();
    bool probeOn = IsProbeActive(now);

    // Party state-change histogram/dump runs ONLY while diagnostic probe is armed.
    if (probeOn && err == 0 && stateChangeCount && g_probeLockInit) {
        uint32_t n = *stateChangeCount;
        g_partyScCalls.fetch_add(1, std::memory_order_relaxed);
        if (n > 0) {
            g_partyScTotal.fetch_add(n, std::memory_order_relaxed);
            uint32_t capped = n > 64 ? 64 : n;
            if (stateChanges &&
                IsReadableRange(stateChanges, static_cast<size_t>(capped) * sizeof(void*))) {
                EnterCriticalSection(&g_probeLock);
                for (uint32_t i = 0; i < capped; ++i) {
                    const void* sc = stateChanges[i];
                    if (!sc || !IsReadableRange(sc, sizeof(int32_t))) {
                        continue;
                    }
                    int32_t type = 0;
                    std::memcpy(&type, sc, sizeof(type));
                    if (type >= 0 && type < 32) {
                        g_partyScHist[type]++;
                    }
                    if (type >= 0 && type <= 54 && IsReadableRange(sc, kPartyMsgBytes)) {
                        PartyMsgSample sample{};
                        sample.t = now;
                        std::memcpy(sample.bytes, sc, kPartyMsgBytes);
                        bool duplicate = false;
                        if (g_partyMsgCount > 0) {
                            const PartyMsgSample& prev =
                                g_partyMsgs[(g_partyMsgNext + kPartyMsgCap - 1) % kPartyMsgCap];
                            duplicate = std::memcmp(prev.bytes, sample.bytes, kPartyMsgBytes) == 0;
                        }
                        if (!duplicate) {
                            g_partyMsgs[g_partyMsgNext] = sample;
                            g_partyMsgNext = (g_partyMsgNext + 1) % kPartyMsgCap;
                            if (g_partyMsgCount < kPartyMsgCap) {
                                g_partyMsgCount++;
                            }
                        }
                    }
                }
                LeaveCriticalSection(&g_probeLock);
            }
        }
    }
    if (handle) {
        g_partyHandle.store(handle, std::memory_order_release);
        g_lastPartyCallMs.store(now, std::memory_order_release);
        if (now < g_partyPollUntilMs.load(std::memory_order_relaxed)) {
            ULONGLONG lastSample = g_lastPartySampleMs.load(std::memory_order_acquire);
            if (lastSample == 0 || (now >= lastSample && now - lastSample >= kPartySampleIntervalMs)) {
                if (g_lastPartySampleMs.compare_exchange_strong(lastSample, now, std::memory_order_acq_rel)) {
                    std::string snapshot = CollectPartySnapshotJson(handle);
                    EnterCriticalSection(&g_partyLock);
                    g_cachedPartyJson.swap(snapshot);
                    if (probeOn) {
                        SampleLobbyStateLocked();
                    }
                    LeaveCriticalSection(&g_partyLock);
                }
            }
        }
    }
    return err;
}

PartyError WINAPI HookedPartyCleanup(PartyHandle handle) {
    if (handle && g_partyHandle.load(std::memory_order_acquire) == handle) {
        g_partyHandle.store(nullptr, std::memory_order_release);
        g_lastPartyCallMs.store(0, std::memory_order_release);
        g_lastPartySampleMs.store(0, std::memory_order_release);
        EnterCriticalSection(&g_partyLock);
        g_cachedPartyJson = BuildSimplePartyJson(true, "not_in_room");
        LeaveCriticalSection(&g_partyLock);
        // Clear current room's id_container only; preserve persistent session-wide g_peerMetaByEntityId.
        ClearIdContainer();
        if (g_probeLockInit) {
            EnterCriticalSection(&g_probeLock);
            std::memset(g_enumeratedMemberIds, 0, sizeof(g_enumeratedMemberIds));
            g_enumeratedMemberCount = 0;
            g_enumeratedLobby = nullptr;
            LeaveCriticalSection(&g_probeLock);
        }
    }
    return g_origPartyCleanup ? g_origPartyCleanup(handle) : 0;
}

bool ValidateCallbackObj(uintptr_t& outObj, uintptr_t& outFunc) {
    if (!g_joinCallbackObjPtr || !IsReadableRange(g_joinCallbackObjPtr, sizeof(uintptr_t))) {
        return false;
    }
    uintptr_t obj = *g_joinCallbackObjPtr;
    if (!obj || !IsReadableRange(reinterpret_cast<const void*>(obj), 32)) {
        return false;
    }
    uint64_t flagsAndCb = *reinterpret_cast<const uint64_t*>(obj + 8);
    if (static_cast<uint32_t>(flagsAndCb >> 32) != kJoinCallbackID) {
        return false;
    }
    uintptr_t selfPtr = *reinterpret_cast<const uintptr_t*>(obj + 16);
    if (selfPtr != obj) {
        return false;
    }
    uintptr_t funcPtr = *reinterpret_cast<const uintptr_t*>(obj + 24);
    if (!funcPtr) {
        return false;
    }
    outObj = obj;
    outFunc = funcPtr;
    return true;
}

void SampleUiFlowDiagnosticsMainThread() {
    static ULONGLONG lastSampleMs = 0;
    ULONGLONG now = GetTickCount64();
    if (lastSampleMs != 0 && now >= lastSampleMs && now - lastSampleMs < 250) {
        return;
    }
    lastSampleMs = now;

    if (!g_hasRealQmEntry.load(std::memory_order_acquire)) {
        g_snapUiFlowOpen.store(false, std::memory_order_release);
        g_snapHudState.store(-1, std::memory_order_release);
        return;
    }

    g_snapUiFlowOpen.store(SafeIsQuestReadyFlowOpen(), std::memory_order_release);
    int32_t hudState = -1;
    void* hudCtrl = FindHudQuestReadyController();
    if (hudCtrl && IsReadableRange(hudCtrl, 0x190)) {
        std::memcpy(&hudState, reinterpret_cast<const uint8_t*>(hudCtrl) + 0x188, sizeof(hudState));
    }
    g_snapHudState.store(hudState, std::memory_order_release);
}

void __cdecl HookedRunCallbacks() {
    g_runCbTicks.fetch_add(1, std::memory_order_relaxed);
    if (g_origRunCallbacks) {
        g_origRunCallbacks();
    }
    if (!g_hasLobbyProbe.load(std::memory_order_acquire)) {
        TryInstallLobbyProbe();
    }
    ULONGLONG now = GetTickCount64();
    if (IsProbeActive(now)) {
        SampleUiFlowDiagnosticsMainThread();
        SampleRoomState();
    }

    // Stage B: Wait 2 frames after AcceptQuest + SetMatchingParams for ControllerHudQuestReady
    // to enter state 1 or 2, then arm pin and invoke OnConfirmPressed to open real UI flow 0x08362AC1.
    if (g_pinPhase.load(std::memory_order_acquire) == static_cast<int32_t>(PinPhase::WaitHudOpen)) {
        ++g_pinWaitTicks;
        int32_t curScene = (g_pSceneState && IsReadableRange(const_cast<const int32_t*>(g_pSceneState), sizeof(int32_t)))
            ? *g_pSceneState
            : -1;
        if (curScene != 3 || IsInPlayFabLobby() || SafeIsQuestReadyFlowOpen()) {
            g_pinPhase.store(static_cast<int32_t>(PinPhase::Idle), std::memory_order_release);
            if (!IsInPlayFabLobby() && !SafeIsQuestReadyFlowOpen()) {
                CleanupAbortedQuestMatch();
            } else {
                g_hasSavedMatchParams = false;
            }
            EnterCriticalSection(&g_lock);
            g_pinFailHttpCode = 409;
            g_pinFailError = "hud_wait_aborted";
            g_qmDiagReason = "hud_wait_aborted";
            LeaveCriticalSection(&g_lock);
            if (!g_pinHttpSignaled.exchange(true, std::memory_order_acq_rel)) {
                g_pinFinalRes.store(2, std::memory_order_release);
                if (g_pinDoneEvent) {
                    SetEvent(g_pinDoneEvent);
                }
            }
        } else if (g_pinWaitTicks >= 2) {
            void* hudCtrl = FindHudQuestReadyController();
            int32_t hudState = -1;
            if (hudCtrl && IsReadableRange(hudCtrl, 0x190)) {
                std::memcpy(&hudState, reinterpret_cast<const uint8_t*>(hudCtrl) + 0x188, sizeof(hudState));
            }
            g_snapHudState.store(hudState, std::memory_order_release);

            if (hudState == 1 || hudState == 2) {
                g_pinSearchHits.store(0, std::memory_order_release);
                g_lastRetryCappedSearchHits = 0;
                g_pinGetResHits.store(0, std::memory_order_release);
                g_pinJoinHits.store(0, std::memory_order_release);
                g_pinJoinedLobby.store(false, std::memory_order_release);
                g_pinHttpSignaled.store(false, std::memory_order_release);
                g_pinFinalRes.store(-1, std::memory_order_release);
                g_pinLastErr.store(0, std::memory_order_release);
                g_pinLastState.store(-1, std::memory_order_release);
                g_pinLastSubstate.store(-1, std::memory_order_release);

                if (g_ppGameMgr && IsReadableRange(g_ppGameMgr, sizeof(uintptr_t))) {
                    uintptr_t gameMgr = *g_ppGameMgr;
                    if (gameMgr && IsReadableRange(reinterpret_cast<const void*>(gameMgr + 0x6C810), sizeof(uint64_t))) {
                        *reinterpret_cast<uint64_t*>(gameMgr + 0x6C810) = 0;
                    }
                }
                ClearMemberPropsProbe();
                ClearIdContainer();
                HoldConfigKey17Zero();

                g_pinArmedAtMs = now;
                g_pinActive.store(true, std::memory_order_release);
                g_pinPhase.store(static_cast<int32_t>(PinPhase::Matching), std::memory_order_release);

                void* hudCtrlArg = hudCtrl;
                g_fnHudQuestReadyConfirm(&hudCtrlArg);

                uint32_t reqCheck = 0;
                if (g_ppQuestMgr && IsReadableRange(g_ppQuestMgr, sizeof(uintptr_t))) {
                    uintptr_t questMgr = *g_ppQuestMgr;
                    if (questMgr && IsReadableRange(reinterpret_cast<const void*>(questMgr + 0xA38), sizeof(uint32_t))) {
                        std::memcpy(&reqCheck, reinterpret_cast<const void*>(questMgr + 0xA38), sizeof(reqCheck));
                    }
                }
                bool flowOpen = SafeIsQuestReadyFlowOpen();
                g_snapUiFlowOpen.store(flowOpen, std::memory_order_release);

                if (reqCheck != 0) {
                    RestoreSavedKey17();
                    g_pinActive.store(false, std::memory_order_release);
                    g_pinPhase.store(static_cast<int32_t>(PinPhase::Idle), std::memory_order_release);
                    RestoreSavedMatchParams();
                    EnterCriticalSection(&g_lock);
                    g_pinFailHttpCode = 409;
                    g_pinFailError = "quest_requirements_not_met";
                    g_qmDiagReason = "quest_requirements_not_met";
                    LeaveCriticalSection(&g_lock);
                    if (!g_pinHttpSignaled.exchange(true, std::memory_order_acq_rel)) {
                        g_pinFinalRes.store(1, std::memory_order_release);
                        if (g_pinDoneEvent) {
                            SetEvent(g_pinDoneEvent);
                        }
                    }
                } else if (!flowOpen) {
                    RestoreSavedKey17();
                    g_pinActive.store(false, std::memory_order_release);
                    g_pinPhase.store(static_cast<int32_t>(PinPhase::Idle), std::memory_order_release);
                    CleanupAbortedQuestMatch();
                    EnterCriticalSection(&g_lock);
                    g_pinFailHttpCode = 409;
                    g_pinFailError = "hud_confirm_blocked";
                    g_qmDiagReason = "hud_confirm_blocked";
                    LeaveCriticalSection(&g_lock);
                    if (!g_pinHttpSignaled.exchange(true, std::memory_order_acq_rel)) {
                        g_pinFinalRes.store(1, std::memory_order_release);
                        if (g_pinDoneEvent) {
                            SetEvent(g_pinDoneEvent);
                        }
                    }
                } else {
                    EnterCriticalSection(&g_lock);
                    g_qmDiagReason = "matching";
                    LeaveCriticalSection(&g_lock);
                }
            } else if (now >= g_pinWaitDeadlineMs) {
                g_pinPhase.store(static_cast<int32_t>(PinPhase::Idle), std::memory_order_release);
                CleanupAbortedQuestMatch();
                EnterCriticalSection(&g_lock);
                g_pinFailHttpCode = 409;
                g_pinFailError = "hud_not_ready";
                g_qmDiagReason = "hud_not_ready";
                LeaveCriticalSection(&g_lock);
                if (!g_pinHttpSignaled.exchange(true, std::memory_order_acq_rel)) {
                    g_pinFinalRes.store(1, std::memory_order_release);
                    if (g_pinDoneEvent) {
                        SetEvent(g_pinDoneEvent);
                    }
                }
            }
        } else if (now >= g_pinWaitDeadlineMs) {
            g_pinPhase.store(static_cast<int32_t>(PinPhase::Idle), std::memory_order_release);
            CleanupAbortedQuestMatch();
            EnterCriticalSection(&g_lock);
            g_pinFailHttpCode = 409;
            g_pinFailError = "hud_not_ready";
            g_qmDiagReason = "hud_not_ready";
            LeaveCriticalSection(&g_lock);
            if (!g_pinHttpSignaled.exchange(true, std::memory_order_acq_rel)) {
                g_pinFinalRes.store(1, std::memory_order_release);
                if (g_pinDoneEvent) {
                    SetEvent(g_pinDoneEvent);
                }
            }
        }
    }

    // Stage C: Early HTTP 200 notification & 180s / flow-exit safety disarm while g_pinActive is armed (throttled 100ms).
    if (g_pinActive.load(std::memory_order_acquire)) {
        static ULONGLONG lastStageCPollMs = 0;
        if (lastStageCPollMs == 0 || now < lastStageCPollMs || now - lastStageCPollMs >= 100) {
            lastStageCPollMs = now;
            if (!g_pinHttpSignaled.load(std::memory_order_acquire) &&
                g_pinJoinHits.load(std::memory_order_acquire) > 0 && IsInPlayFabLobby()) {
                g_pinJoinedLobby.store(true, std::memory_order_release);
                g_pinHttpSignaled.store(true, std::memory_order_release);
                g_pinFinalRes.store(0, std::memory_order_release);
                if (g_pinDoneEvent) {
                    SetEvent(g_pinDoneEvent);
                }
            }

            bool elapsed3s = (g_pinArmedAtMs != 0 && now >= g_pinArmedAtMs && now - g_pinArmedAtMs > 3000);
            bool ttlExpired = (g_pinArmedAtMs != 0 && now >= g_pinArmedAtMs && now - g_pinArmedAtMs > kQuestPinSafetyTtlMs);
            bool fsmActive = IsQuickMatchFsmActive();
            bool flowOpen = SafeIsQuestReadyFlowOpen();
            if (ttlExpired || (elapsed3s && !fsmActive && !flowOpen)) {
                RestoreSavedKey17();
                g_pinActive.store(false, std::memory_order_release);
                g_pinPhase.store(static_cast<int32_t>(PinPhase::Idle), std::memory_order_release);
                if (!IsInPlayFabLobby() && !fsmActive && !flowOpen) {
                    CleanupAbortedQuestMatch();
                } else {
                    g_hasSavedMatchParams = false;
                }
                if (!g_pinHttpSignaled.exchange(true, std::memory_order_acq_rel)) {
                    int32_t curFinalRes = g_pinFinalRes.load(std::memory_order_acquire);
                    if (curFinalRes < 0) {
                        g_pinFinalRes.store(2, std::memory_order_release);
                    }
                    if (g_pinDoneEvent) {
                        SetEvent(g_pinDoneEvent);
                    }
                }
            }
        }
    }

    // On-demand diagnostic ready toggle (GET /ready). Never runs automatically.
    if (g_readyRequest.load(std::memory_order_acquire) == 1) {
        int mask = g_readyFlagMask.load(std::memory_order_acquire);
        int wantClear = g_readyClear.load(std::memory_order_acquire);
        int wantAll = g_readyAll.load(std::memory_order_acquire);
        int result = 3;
        if (g_fnSetReadyFlag && g_ppReadyMgr && IsReadableRange(g_ppReadyMgr, sizeof(uintptr_t))) {
            uintptr_t readyMgr = *g_ppReadyMgr;
            if (readyMgr && IsReadableRange(reinterpret_cast<const void*>(readyMgr), 0x28) &&
                g_pSceneState && IsReadableRange(const_cast<const int32_t*>(g_pSceneState), sizeof(int32_t)) &&
                *g_pSceneState == 3 && IsInPlayFabLobby()) {
                if (wantAll && !wantClear) {
                    for (int slot = 0; slot < 4; ++slot) {
                        uint64_t* word = reinterpret_cast<uint64_t*>(readyMgr + 8 + 8 * slot);
                        *word |= (1ULL << 29) | (1ULL << 0);
                    }
                    g_readyResult.store(1, std::memory_order_release);
                    g_readyRequest.store(2, std::memory_order_release);
                    return;
                }
                result = 0;
                for (int bit = 0; bit < 32; ++bit) {
                    if ((mask & (1 << bit)) == 0) {
                        continue;
                    }
                    g_fnSetReadyFlag(reinterpret_cast<void*>(readyMgr), static_cast<uint16_t>(bit),
                                     wantClear ? 0 : 1);
                    if (!wantClear) {
                        g_readySetCount.fetch_add(1, std::memory_order_relaxed);
                    }
                }
                result = 1;
            }
        }
        g_readyResult.store(result, std::memory_order_release);
        g_readyRequest.store(2, std::memory_order_release);
    }

    // 1. Free Lobby (+connect_lobby) dispatch
    if (g_hasPending.load(std::memory_order_acquire)) {
        std::string session;
        EnterCriticalSection(&g_lock);
        if (g_hasPending.load(std::memory_order_relaxed)) {
            session.swap(g_pendingSession);
            g_hasPending.store(false, std::memory_order_release);
        }
        LeaveCriticalSection(&g_lock);

        if (!session.empty()) {
            bool ok = false;
            uintptr_t obj = 0;
            uintptr_t funcPtr = 0;
            if (!g_pinActive.load(std::memory_order_acquire) &&
                g_pinPhase.load(std::memory_order_acquire) == static_cast<int32_t>(PinPhase::Idle) &&
                !IsQuickMatchFsmActive() &&
                ValidateCallbackObj(obj, funcPtr)) {
                GameRichPresenceJoinRequested_t ev{};
                ev.steamIDFriend = 0;
                std::snprintf(ev.connect, sizeof(ev.connect), "+connect_lobby %s", session.c_str());
                auto fn = reinterpret_cast<JoinCallbackFn>(funcPtr);
                fn(reinterpret_cast<void*>(obj), &ev);
                ok = true;
            }

            EnterCriticalSection(&g_lock);
            g_lastDispatchOK = ok;
            LeaveCriticalSection(&g_lock);
            if (g_doneEvent) {
                SetEvent(g_doneEvent);
            }
        }
    }

    // 2. Quest Match real UI-flow dispatch (Stage A: AcceptQuest + Open Matchmaking -> WaitHudOpen)
    if (g_hasPinPending.load(std::memory_order_acquire)) {
        std::string lobbyID;
        std::string connStr;
        uint32_t reqQuestID = 0;
        EnterCriticalSection(&g_lock);
        if (g_hasPinPending.load(std::memory_order_relaxed)) {
            lobbyID.swap(g_pinReqLobbyID);
            connStr.swap(g_pinReqConnStr);
            reqQuestID = g_pinReqQuestID;
            g_pinReqQuestID = 0;
            g_hasPinPending.store(false, std::memory_order_release);
        }
        LeaveCriticalSection(&g_lock);

        uint32_t pinQuest = ((reqQuestID & 0xF00000u) == 0x400000u) ? reqQuestID : 0u;
        if (pinQuest == 0) {
            EnterCriticalSection(&g_lock);
            g_pinEnterHTTPCode = 400;
            g_pinEnterError = "invalid_quest_id";
            g_qmDiagReason = "quest_id_not_multi";
            LeaveCriticalSection(&g_lock);
            if (g_pinEnterEvent) {
                SetEvent(g_pinEnterEvent);
            }
            return;
        }

        uintptr_t gameMgr = 0;
        int httpCode = 500;
        std::string errMsg;
        std::string diagDetail;
        if (!CheckQuestMatchPreconditions(gameMgr, httpCode, errMsg, diagDetail)) {
            EnterCriticalSection(&g_lock);
            g_pinEnterHTTPCode = httpCode;
            g_pinEnterError = errMsg;
            g_qmDiagReason = diagDetail;
            LeaveCriticalSection(&g_lock);
            if (g_pinEnterEvent) {
                SetEvent(g_pinEnterEvent);
            }
            return;
        }

        g_pinQuestId.store(pinQuest, std::memory_order_release);
        PopulateFakeLobbyInfo(lobbyID, connStr, pinQuest);
        g_pinLastErr.store(0, std::memory_order_release);
        g_pinFinalRes.store(-1, std::memory_order_release);
        g_pinLastState.store(-1, std::memory_order_release);
        g_pinLastSubstate.store(-1, std::memory_order_release);
        g_pinSearchHits.store(0, std::memory_order_release);
        g_pinGetResHits.store(0, std::memory_order_release);
        g_pinJoinHits.store(0, std::memory_order_release);
        g_pinAcceptedQuest.store(0, std::memory_order_release);
        g_pinJoinedLobby.store(false, std::memory_order_release);
        g_pinHttpSignaled.store(false, std::memory_order_release);
        EnterCriticalSection(&g_lock);
        g_pinFailHttpCode = 409;
        g_pinFailError.clear();
        LeaveCriticalSection(&g_lock);

        // Save 24-byte matching params at gameMgr+0x1BEB8 and set matchingType = 0 (Open Matchmaking)
        // so IsRandomMatching inside UI flow 0x08362AC1 enters StartMatchingHost instead of solo departure.
        std::memcpy(g_savedMatchParams, reinterpret_cast<const void*>(gameMgr + 0x1BEB8), sizeof(g_savedMatchParams));
        g_hasSavedMatchParams = true;
        uint8_t openParams[24];
        std::memcpy(openParams, g_savedMatchParams, sizeof(openParams));
        uint32_t openType = 0;
        std::memcpy(openParams, &openType, sizeof(openType));
        g_fnSetMatchingParams(reinterpret_cast<void*>(gameMgr), openParams);

        uintptr_t questMgr = *g_ppQuestMgr;
        uint32_t curQuest = *reinterpret_cast<const uint32_t*>(questMgr + 0x64C);
        if (curQuest != 0) {
            g_fnClearQuest(reinterpret_cast<void*>(questMgr));
            uint32_t afterClear = *reinterpret_cast<const uint32_t*>(questMgr + 0x64C);
            if (afterClear != 0) {
                *reinterpret_cast<uint32_t*>(questMgr + 0x64C) = 0;
            }
        }
        g_fnAcceptQuest(reinterpret_cast<void*>(questMgr), pinQuest);
        uint32_t afterAccept = *reinterpret_cast<const uint32_t*>(questMgr + 0x64C);
        if (afterAccept != pinQuest) {
            *reinterpret_cast<uint32_t*>(questMgr + 0x64C) = 0;
            g_fnAcceptQuest(reinterpret_cast<void*>(questMgr), pinQuest);
            afterAccept = *reinterpret_cast<const uint32_t*>(questMgr + 0x64C);
        }
        if (afterAccept != pinQuest) {
            RestoreSavedMatchParams();
            EnterCriticalSection(&g_lock);
            g_pinEnterHTTPCode = 500;
            g_pinEnterError = "accept_quest_failed";
            g_qmDiagReason = "accept_quest_failed";
            LeaveCriticalSection(&g_lock);
            if (g_pinEnterEvent) {
                SetEvent(g_pinEnterEvent);
            }
            return;
        }
        g_pinAcceptedQuest.store(pinQuest, std::memory_order_release);

        g_pinWaitTicks = 0;
        g_pinWaitDeadlineMs = GetTickCount64() + kHudWaitTimeoutMs;
        g_pinPhase.store(static_cast<int32_t>(PinPhase::WaitHudOpen), std::memory_order_release);

        EnterCriticalSection(&g_lock);
        g_pinEnterHTTPCode = 200;
        g_pinEnterError.clear();
        g_qmDiagReason = "wait_hud";
        LeaveCriticalSection(&g_lock);
        if (g_pinEnterEvent) {
            SetEvent(g_pinEnterEvent);
        }
    }
}

bool TryInstallIATHook() {
    if (g_hasHook.load(std::memory_order_acquire)) {
        return true;
    }
    if (!g_iatRunCallbacks && !ResolveTargets()) {
        return false;
    }
    void* orig = nullptr;
    if (!PatchIATSlot(g_iatRunCallbacks, reinterpret_cast<void*>(&HookedRunCallbacks), &orig)) {
        return false;
    }
    if (orig) {
        g_origRunCallbacks = reinterpret_cast<RunCallbacksFn>(orig);
    }
    g_hasHook.store(true, std::memory_order_release);
    return true;
}

bool TryInstallPartyIATHook() {
    if (g_hasPartyHook.load(std::memory_order_acquire)) {
        return true;
    }
    if (!g_iatPartyStartProcessing) {
        g_iatPartyStartProcessing = FindEXEImportSlot("PartyStartProcessingStateChanges");
    }
    if (!g_iatPartyStartProcessing) {
        return false;
    }
    void* origStart = nullptr;
    if (!PatchIATSlot(g_iatPartyStartProcessing, reinterpret_cast<void*>(&HookedPartyStartProcessingStateChanges), &origStart)) {
        return false;
    }
    if (origStart) {
        g_origPartyStartProcessing = reinterpret_cast<FnPartyStartProcessingStateChanges>(origStart);
    }

    if (!g_iatPartyCleanup) {
        g_iatPartyCleanup = FindEXEImportSlot("PartyCleanup");
    }
    if (g_iatPartyCleanup) {
        void* origCleanup = nullptr;
        if (PatchIATSlot(g_iatPartyCleanup, reinterpret_cast<void*>(&HookedPartyCleanup), &origCleanup) && origCleanup) {
            g_origPartyCleanup = reinterpret_cast<FnPartyCleanup>(origCleanup);
        }
    }

    g_hasPartyHook.store(true, std::memory_order_release);
    ResolvePlayerNameTargets();
    return true;
}

bool TryInstallQuestJoinHook() {
    if (g_hasQuestHook.load(std::memory_order_acquire)) {
        return true;
    }
    if (!g_vtableQuestJoinSlot && !ResolveQuestJoinSlot()) {
        return false;
    }
    void* origJoin = nullptr;
    if (!PatchIATSlot(g_vtableQuestJoinSlot, reinterpret_cast<void*>(&HookedJoinLobbyMethod), &origJoin)) {
        return false;
    }
    if (origJoin) {
        g_origJoinLobbyMethod = reinterpret_cast<FnJoinLobbyMethod>(origJoin);
    }
    g_hasQuestHook.store(true, std::memory_order_release);
    return true;
}

// Installs the read-only lobby departure probe (PlayFab lobby getters + lobby
// state-change pump). Never writes game state; observation only.
bool TryInstallLobbyProbe() {
    if (g_hasLobbyProbe.load(std::memory_order_acquire)) {
        return true;
    }
    bool lobbyHooked = false;
    bool searchHooked = false;
    bool memberHooked = false;
    bool scHooked = false;

    if (!g_iatGetLobbyProp) {
        g_iatGetLobbyProp = FindEXEImportSlot("PFLobbyGetLobbyProperty");
    }
    if (g_iatGetLobbyProp) {
        void* orig = nullptr;
        if (PatchIATSlot(g_iatGetLobbyProp, reinterpret_cast<void*>(&HookedGetLobbyProperty), &orig)) {
            if (orig) {
                g_origGetLobbyProp = reinterpret_cast<FnPFLobbyGetProp>(orig);
            }
            lobbyHooked = true;
        }
    }

    if (!g_iatGetSearchProp) {
        g_iatGetSearchProp = FindEXEImportSlot("PFLobbyGetSearchProperty");
    }
    if (g_iatGetSearchProp) {
        void* orig = nullptr;
        if (PatchIATSlot(g_iatGetSearchProp, reinterpret_cast<void*>(&HookedGetSearchProperty), &orig)) {
            if (orig) {
                g_origGetSearchProp = reinterpret_cast<FnPFLobbyGetProp>(orig);
            }
            searchHooked = true;
        }
    }

    if (!g_iatGetMemberProp) {
        g_iatGetMemberProp = FindEXEImportSlot("PFLobbyGetMemberProperty");
    }
    if (g_iatGetMemberProp) {
        void* orig = nullptr;
        if (PatchIATSlot(g_iatGetMemberProp, reinterpret_cast<void*>(&HookedGetMemberProperty), &orig)) {
            if (orig) {
                g_origGetMemberProp = reinterpret_cast<FnPFLobbyGetMemberProp>(orig);
            }
            memberHooked = true;
        }
    }

    if (!g_iatStartLobbySC) {
        g_iatStartLobbySC = FindEXEImportSlot("PFMultiplayerStartProcessingLobbyStateChanges");
    }
    if (g_iatStartLobbySC) {
        void* orig = nullptr;
        if (PatchIATSlot(g_iatStartLobbySC, reinterpret_cast<void*>(&HookedStartProcessingLobbyStateChanges), &orig)) {
            if (orig) {
                g_origStartLobbySC = reinterpret_cast<FnStartProcessingLobbyStateChanges>(orig);
            }
            scHooked = true;
        }
    }

    if (!lobbyHooked && !searchHooked && !memberHooked && !scHooked) {
        return false;
    }
    g_hasLobbyProbe.store(true, std::memory_order_release);
    return true;
}

bool TryInstallQuestMatchHooks() {
    if (g_hasQuestMatchHooks.load(std::memory_order_acquire)) {
        return true;
    }
    if (!ResolveQuestMatchTargets()) {
        return false;
    }
    // Ready-slot table used by the departure checks:
    //   sub_143ACFD30 (CheckReady1) loads it at +0x1B:  mov rsi, cs:qword_147131DE8
    // Slots are read as byte table: +9/+11, +17/+19, +25/+27, +33/+35 (0x20 = ready).
    if (!g_ppReadyTable && g_fnCheckReady1) {
        const uint8_t* ref = reinterpret_cast<const uint8_t*>(g_fnCheckReady1) + 0x1B;
        if (ref[0] == 0x48 && ref[1] == 0x8B && ref[2] == 0x35) {
            int32_t disp = 0;
            std::memcpy(&disp, ref + 3, sizeof(disp));
            uintptr_t target = reinterpret_cast<uintptr_t>(ref) + 7 + static_cast<intptr_t>(disp);
            if (target > 0) {
                g_ppReadyTable = reinterpret_cast<uintptr_t*>(target);
            }
        }
    }
    void* origTick = nullptr;
    if (!PatchIATSlot(g_vtableQuickMatchTickSlot, reinterpret_cast<void*>(&HookedQuickMatchTick), &origTick)) {
        return false;
    }
    if (origTick) {
        g_origQuickMatchTick = reinterpret_cast<FnQuickMatchTick>(origTick);
    }

    void* origSearch = nullptr;
    if (!PatchIATSlot(g_vtableSearchLobbySlot, reinterpret_cast<void*>(&HookedSearchLobby), &origSearch)) {
        RestoreIATSlot(g_vtableQuickMatchTickSlot, reinterpret_cast<void*>(&HookedQuickMatchTick), reinterpret_cast<void*>(g_origQuickMatchTick));
        return false;
    }
    if (origSearch) {
        g_origSearchLobby = reinterpret_cast<FnSearchLobby>(origSearch);
    }

    void* origIsFin = nullptr;
    if (!PatchIATSlot(g_vtableIsSearchFinishedSlot, reinterpret_cast<void*>(&HookedIsSearchFinished), &origIsFin)) {
        RestoreIATSlot(g_vtableSearchLobbySlot, reinterpret_cast<void*>(&HookedSearchLobby), reinterpret_cast<void*>(g_origSearchLobby));
        RestoreIATSlot(g_vtableQuickMatchTickSlot, reinterpret_cast<void*>(&HookedQuickMatchTick), reinterpret_cast<void*>(g_origQuickMatchTick));
        return false;
    }
    if (origIsFin) {
        g_origIsSearchFinished = reinterpret_cast<FnIsSearchFinished>(origIsFin);
    }

    void* origGetRes = nullptr;
    if (!PatchIATSlot(g_vtableGetSearchResultsSlot, reinterpret_cast<void*>(&HookedGetSearchResults), &origGetRes)) {
        RestoreIATSlot(g_vtableIsSearchFinishedSlot, reinterpret_cast<void*>(&HookedIsSearchFinished), reinterpret_cast<void*>(g_origIsSearchFinished));
        RestoreIATSlot(g_vtableSearchLobbySlot, reinterpret_cast<void*>(&HookedSearchLobby), reinterpret_cast<void*>(g_origSearchLobby));
        RestoreIATSlot(g_vtableQuickMatchTickSlot, reinterpret_cast<void*>(&HookedQuickMatchTick), reinterpret_cast<void*>(g_origQuickMatchTick));
        return false;
    }
    if (origGetRes) {
        g_origGetSearchResults = reinterpret_cast<FnGetSearchResults>(origGetRes);
    }

    g_hasQuestMatchHooks.store(true, std::memory_order_release);
    return true;
}

// --- Ghost / Fill-Support Character Filter & Custom Extension ----------------
// Verified against granblue_fantasy_relink.exe (2026-12-03 patch):
//   - ApplyGhostBufferedListEmpty::slot9 (0x141d2fba0) selects up to 3 0x508-byte
//     candidates from GhostManager[+0x20..+0x28] into MultiContainer+0x3250/3270/3290.
//   - sub_14049c890 serializes JSON "exclusion_chara_ids" in supporter/get_matching_list
//     (0x141d24e91) and supporter/get_list (0x141d26dec).
//   - g_ppSigilMgr (qword_147d24178) maps ANY sigil item hash (GEEN_*, all tiers) to
//     primaryTraitHash at entry[+0x00] and fixed secondaryTraitHash at entry[+0x04].
constexpr size_t kGhostEntrySize = 0x508;
constexpr size_t kGhostSigilSlots = 13;
constexpr uint32_t kGhostEmptyHash = 0x887AE0B0u;
constexpr uint32_t kGhostMaxMasteryLevel = 55u;
constexpr uint32_t kGhostMaxMinPower = 200000u;

// chara_master_exp.tbl 2.0.2 (index 1 = MLv 1, indices 51..55 = post-50 stars).
constexpr uint32_t kMasterExpThresholds[kGhostMaxMasteryLevel + 1] = {
    0u, 0u, 3000u, 6000u, 9000u, 12000u, 15000u, 20000u, 25000u, 30000u,
    37500u, 45000u, 52500u, 60000u, 67500u, 77500u, 87500u, 97500u, 109500u, 121500u,
    136500u, 151500u, 166500u, 181500u, 198500u, 215500u, 232500u, 249500u, 269500u, 289500u,
    339500u, 389500u, 439500u, 489500u, 539500u, 589500u, 639500u, 689500u, 739500u, 789500u,
    864500u, 939500u, 1014500u, 1089500u, 1164500u, 1239500u, 1314500u, 1389500u, 1464500u, 1539500u,
    1639499u, 1839499u, 2089499u, 2409499u, 2809499u, 3309499u,
};

uint8_t MasterLevelFromMsp(uint32_t msp) {
    uint8_t lv = 1;
    for (uint32_t i = 2; i <= kGhostMaxMasteryLevel; ++i) {
        if (msp >= kMasterExpThresholds[i]) {
            lv = static_cast<uint8_t>(i);
        } else {
            break;
        }
    }
    return lv;
}

using FnApplyGhostBuffered = void(__fastcall*)(void* self);
using FnSerializeExclCharaIds = void(__fastcall*)(void* jsonObj, void* tmpNameBuf, void* vecPtr);
using FnSetJsonInt64Field = double(__fastcall*)(void* jsonObj, void* tmpNameBuf, const char* key, const int64_t* valPtr);

struct GhostExclJsonVal {
    uint32_t type;
    uint32_t pad;
    uint64_t val;
};
struct GhostVecHdr {
    GhostExclJsonVal* begin;
    GhostExclJsonVal* end;
    GhostExclJsonVal* cap;
};

struct GhostSigilSlotSnap {
    uint32_t sigilHash = 0;
    uint32_t primaryTraitHash = 0;
    uint32_t secondaryTraitHash = 0;
    uint8_t level = 0;
};

struct GhostCandidateSnap {
    uint32_t charaId = 0;
    uint32_t masterExp = 0;
    uint32_t power = 0;
    uint8_t masteryLevel = 1;
    uint8_t sigilCount = 0;
    std::string playerName;
    uint32_t abilities[4]{};
    GhostSigilSlotSnap sigils[kGhostSigilSlots]{};
    bool kept = true;
    std::string reason;
};

uintptr_t* g_ppGhostMgr = nullptr;
uintptr_t* g_ppMultiContainer = nullptr;
uintptr_t* g_ppSigilMgr = nullptr;

void** g_vtableApplyGhostSlot = nullptr;
FnApplyGhostBuffered g_origApplyGhostBuffered = nullptr;
std::atomic<bool> g_hasGhostHook{false};

uint8_t* g_exclCharaFnAddr = nullptr;
uint8_t g_exclCharaOrigBytes[16]{};
void* g_exclCharaTrampoline = nullptr;
FnSerializeExclCharaIds g_origSerializeExclCharaIds = nullptr;
std::atomic<bool> g_hasGhostServerExclHook{false};

uint8_t* g_setJsonIntFnAddr = nullptr;
uint8_t g_setJsonIntOrigBytes[16]{};
void* g_setJsonIntTrampoline = nullptr;
FnSetJsonInt64Field g_origSetJsonInt64Field = nullptr;
void* g_questRankCallsiteRetAddr = nullptr;
std::atomic<bool> g_hasGhostQuestRankHook{false};
std::atomic<uint32_t> g_ghostQuestRankOverride{0}; // 0 = follow quest, 1..15 = force supporter/get_matching_list quest_rank
std::atomic<int64_t> g_ghostLastOrigQuestRank{-1};
std::atomic<int64_t> g_ghostLastSentQuestRank{-1};

std::atomic<bool> g_ghostFilterEnabled{false};
std::vector<uint32_t> g_ghostExcludeCharasVec;
std::unordered_set<uint32_t> g_ghostExcludeCharas;
std::unordered_set<uint32_t> g_ghostExcludeTraits;
std::unordered_set<uint32_t> g_ghostExcludeSigils;
std::atomic<uint32_t> g_ghostMinMasteryLevel{0};
std::atomic<uint32_t> g_ghostMinPower{0};
std::vector<std::vector<uint8_t>> g_ghostCustomBuilds; // Reserved for custom 0x508 support injection

std::vector<GhostCandidateSnap> g_lastGhostCandidates;
uint64_t g_ghostTotalSeen = 0;
uint64_t g_ghostTotalKept = 0;
uint64_t g_ghostTotalFiltered = 0;

bool LookupSigilTraitsReadOnly(uint32_t sigilHash, uint32_t& outPrimary, uint32_t& outFixedSecondary) {
    outPrimary = 0;
    outFixedSecondary = 0;
    if (sigilHash == 0 || sigilHash == kGhostEmptyHash || !g_ppSigilMgr) return false;
    uint64_t mgr = 0;
    if (!SafeReadU64(reinterpret_cast<uintptr_t>(g_ppSigilMgr), mgr) || !IsValidUserPtr(static_cast<uintptr_t>(mgr))) {
        return false;
    }
    uint32_t mask = 0;
    uint64_t sentinel = 0;
    uint64_t buckets = 0;
    if (!SafeReadU32(static_cast<uintptr_t>(mgr) + 0x30, mask) ||
        !SafeReadU64(static_cast<uintptr_t>(mgr) + 0x08, sentinel) ||
        !SafeReadU64(static_cast<uintptr_t>(mgr) + 0x18, buckets) ||
        !IsValidUserPtr(static_cast<uintptr_t>(buckets))) {
        return false;
    }
    if (mask == 0 || mask > 0xFFFF) return false;
    uint32_t idx = sigilHash & mask;
    uint64_t endNode = 0;
    uint64_t node = 0;
    uintptr_t bktAddr = static_cast<uintptr_t>(buckets) + static_cast<size_t>(idx) * 16;
    if (!SafeReadU64(bktAddr, endNode) || !SafeReadU64(bktAddr + 8, node)) {
        return false;
    }
    for (int step = 0; step < 64 && node != 0 && node != sentinel; ++step) {
        if (!IsValidUserPtr(static_cast<uintptr_t>(node))) break;
        uint32_t key = 0;
        if (!SafeReadU32(static_cast<uintptr_t>(node) + 0x10, key)) break;
        if (key == sigilHash) {
            uint64_t entry = 0;
            if (!SafeReadU64(static_cast<uintptr_t>(node) + 0x18, entry) || !IsValidUserPtr(static_cast<uintptr_t>(entry))) {
                return false;
            }
            SafeReadU32(static_cast<uintptr_t>(entry) + 0x00, outPrimary);
            SafeReadU32(static_cast<uintptr_t>(entry) + 0x04, outFixedSecondary);
            return outPrimary != 0;
        }
        if (node == endNode) break;
        if (!SafeReadU64(static_cast<uintptr_t>(node) + 0x08, node)) break;
    }
    return false;
}

void FormatHexU32(char out[12], uint32_t v) {
    std::snprintf(out, 12, "0x%08X", static_cast<unsigned int>(v));
}

void SnapshotGhostCandidate(const uint8_t* entry, GhostCandidateSnap& snap) {
    snap = GhostCandidateSnap{};
    std::memcpy(&snap.charaId, entry + 0x2B8, sizeof(uint32_t));
    std::memcpy(&snap.masterExp, entry + 0x2C0, sizeof(uint32_t));
    std::memcpy(&snap.power, entry + 0x40C, sizeof(uint32_t));
    snap.masteryLevel = MasterLevelFromMsp(snap.masterExp);
    char nameBuf[49]{};
    std::memcpy(nameBuf, entry + 0x2DA, 48);
    nameBuf[48] = '\0';
    snap.playerName = nameBuf;
    for (int i = 0; i < 4; ++i) {
        std::memcpy(&snap.abilities[i], entry + 0x198 + i * 4, sizeof(uint32_t));
    }
    for (size_t i = 0; i < kGhostSigilSlots; ++i) {
        GhostSigilSlotSnap& s = snap.sigils[i];
        std::memcpy(&s.sigilHash, entry + 0x1E4 + i * 4, sizeof(uint32_t));
        std::memcpy(&s.secondaryTraitHash, entry + 0x218 + i * 4, sizeof(uint32_t));
        s.level = entry[0x24C + i];
        if (s.sigilHash != 0 && s.sigilHash != kGhostEmptyHash) {
            snap.sigilCount++;
        }
        uint32_t fixedSec = 0;
        if (LookupSigilTraitsReadOnly(s.sigilHash, s.primaryTraitHash, fixedSec)) {
            if ((s.secondaryTraitHash == 0 || s.secondaryTraitHash == kGhostEmptyHash) &&
                fixedSec != 0 && fixedSec != kGhostEmptyHash) {
                s.secondaryTraitHash = fixedSec;
            }
        }
    }
}

bool ShouldKeepGhostLocked(const GhostCandidateSnap& snap, std::string& outReason, bool& outSoftFail) {
    outSoftFail = false;
    if (!g_ghostFilterEnabled.load(std::memory_order_acquire)) {
        outReason = "filter_disabled";
        return true;
    }
    if (snap.charaId == 0 || snap.charaId == kGhostEmptyHash) {
        outReason = "empty_chara";
        return false;
    }
    if (g_ghostExcludeCharas.count(snap.charaId) != 0) {
        char hx[12];
        FormatHexU32(hx, snap.charaId);
        outReason = std::string("excluded_chara:") + hx;
        return false;
    }
    for (size_t i = 0; i < kGhostSigilSlots; ++i) {
        const GhostSigilSlotSnap& s = snap.sigils[i];
        if (s.sigilHash != 0 && s.sigilHash != kGhostEmptyHash && g_ghostExcludeSigils.count(s.sigilHash) != 0) {
            char hx[12];
            FormatHexU32(hx, s.sigilHash);
            outReason = std::string("excluded_sigil:") + hx;
            return false;
        }
        if (s.primaryTraitHash != 0 && s.primaryTraitHash != kGhostEmptyHash && g_ghostExcludeTraits.count(s.primaryTraitHash) != 0) {
            char hx[12];
            FormatHexU32(hx, s.primaryTraitHash);
            outReason = std::string("excluded_trait:") + hx;
            return false;
        }
        if (s.secondaryTraitHash != 0 && s.secondaryTraitHash != kGhostEmptyHash && g_ghostExcludeTraits.count(s.secondaryTraitHash) != 0) {
            char hx[12];
            FormatHexU32(hx, s.secondaryTraitHash);
            outReason = std::string("excluded_trait:") + hx;
            return false;
        }
    }
    uint32_t minPower = g_ghostMinPower.load(std::memory_order_acquire);
    if (minPower > 0 && snap.power < minPower) {
        char buf[40];
        std::snprintf(buf, sizeof(buf), "low_power:%u<%u",
                      static_cast<unsigned int>(snap.power),
                      static_cast<unsigned int>(minPower));
        outReason = buf;
        outSoftFail = true;
        return false;
    }
    uint32_t minMastery = g_ghostMinMasteryLevel.load(std::memory_order_acquire);
    if (minMastery > 0 && static_cast<uint32_t>(snap.masteryLevel) < minMastery) {
        char buf[32];
        std::snprintf(buf, sizeof(buf), "low_mastery:%u<%u",
                      static_cast<unsigned int>(snap.masteryLevel),
                      static_cast<unsigned int>(minMastery));
        outReason = buf;
        outSoftFail = true;
        return false;
    }
    outReason = "ok";
    return true;
}

void ApplyCustomSupportBuildsLocked() {
    if (g_ghostCustomBuilds.empty() || !g_ppMultiContainer) return;
    uint64_t container = 0;
    if (!SafeReadU64(reinterpret_cast<uintptr_t>(g_ppMultiContainer), container) ||
        !IsValidUserPtr(static_cast<uintptr_t>(container))) {
        return;
    }
    static const size_t kSlotPtrOffsets[3] = {0x3250, 0x3270, 0x3290};
    size_t count = g_ghostCustomBuilds.size();
    if (count > 3) count = 3;
    for (size_t i = 0; i < count; ++i) {
        if (g_ghostCustomBuilds[i].size() != kGhostEntrySize) continue;
        uint64_t slotPtr = 0;
        if (!SafeReadU64(static_cast<uintptr_t>(container) + kSlotPtrOffsets[i], slotPtr) ||
            !IsValidUserPtr(static_cast<uintptr_t>(slotPtr)) ||
            !IsReadableRange(reinterpret_cast<const void*>(slotPtr), kGhostEntrySize)) {
            continue;
        }
        std::memcpy(reinterpret_cast<void*>(slotPtr), g_ghostCustomBuilds[i].data(), kGhostEntrySize);
        uint32_t flags = 0;
        std::memcpy(&flags, reinterpret_cast<const void*>(slotPtr + 0x2D4), sizeof(uint32_t));
        flags = (flags | 2u) & ~4u; // bit 1 = is_fill_support, clear bit 2 (preset)
        std::memcpy(reinterpret_cast<void*>(slotPtr + 0x2D4), &flags, sizeof(uint32_t));
    }
}

void __fastcall HookedApplyGhostBuffered(void* self) {
    if (self && IsReadableRange(self, 0x40)) {
        uint32_t mode = 0;
        std::memcpy(&mode, reinterpret_cast<const uint8_t*>(self) + 0x38, sizeof(uint32_t));
        if (mode == 1 && g_ppGhostMgr) {
            uint64_t ghostMgr = 0;
            if (SafeReadU64(reinterpret_cast<uintptr_t>(g_ppGhostMgr), ghostMgr) &&
                IsValidUserPtr(static_cast<uintptr_t>(ghostMgr))) {
                uint64_t vecBegin = 0, vecEnd = 0;
                if (SafeReadU64(static_cast<uintptr_t>(ghostMgr) + 0x20, vecBegin) &&
                    SafeReadU64(static_cast<uintptr_t>(ghostMgr) + 0x28, vecEnd) &&
                    vecBegin != 0 && vecEnd > vecBegin &&
                    ((vecEnd - vecBegin) % kGhostEntrySize) == 0 &&
                    ((vecEnd - vecBegin) / kGhostEntrySize) <= 64 &&
                    IsReadableRange(reinterpret_cast<const void*>(vecBegin), static_cast<size_t>(vecEnd - vecBegin))) {
                    size_t total = static_cast<size_t>((vecEnd - vecBegin) / kGhostEntrySize);
                    uint8_t* basePtr = reinterpret_cast<uint8_t*>(vecBegin);
                    std::vector<GhostCandidateSnap> snaps;
                    snaps.reserve(total);
                    std::vector<size_t> keptIndices;
                    keptIndices.reserve(total);

                    bool filterOn = g_ghostFilterEnabled.load(std::memory_order_acquire);
                    uint32_t minPowerVal = g_ghostMinPower.load(std::memory_order_acquire);
                    std::vector<size_t> fallbackIndices;
                    fallbackIndices.reserve(total);
                    EnterCriticalSection(&g_ghostLock);
                    for (size_t i = 0; i < total; ++i) {
                        uint8_t* entryPtr = basePtr + i * kGhostEntrySize;
                        GhostCandidateSnap snap;
                        SnapshotGhostCandidate(entryPtr, snap);
                        bool softFail = false;
                        snap.kept = ShouldKeepGhostLocked(snap, snap.reason, softFail);
                        if (snap.kept) {
                            keptIndices.push_back(i);
                        } else if (filterOn && softFail) {
                            fallbackIndices.push_back(i);
                        }
                        snaps.push_back(snap);
                    }
                    // Prioritize higher mastery, higher power, and fuller sigils for the top-3 slots.
                    if (filterOn) {
                        std::stable_sort(keptIndices.begin(), keptIndices.end(), [&](size_t a, size_t b) {
                            const GhostCandidateSnap& sa = snaps[a];
                            const GhostCandidateSnap& sb = snaps[b];
                            if (sa.masteryLevel != sb.masteryLevel) return sa.masteryLevel > sb.masteryLevel;
                            if (sa.power != sb.power) return sa.power > sb.power;
                            return sa.sigilCount > sb.sigilCount;
                        });
                        // If strict power/mastery matches don't fill 3 slots, backfill with the strongest
                        // allowed-character / trait-clean candidates instead of falling back to other characters.
                        if (keptIndices.size() < 3 && !fallbackIndices.empty()) {
                            std::stable_sort(fallbackIndices.begin(), fallbackIndices.end(), [&](size_t a, size_t b) {
                                const GhostCandidateSnap& sa = snaps[a];
                                const GhostCandidateSnap& sb = snaps[b];
                                if (minPowerVal > 0) {
                                    if (sa.power != sb.power) return sa.power > sb.power;
                                    if (sa.masteryLevel != sb.masteryLevel) return sa.masteryLevel > sb.masteryLevel;
                                } else {
                                    if (sa.masteryLevel != sb.masteryLevel) return sa.masteryLevel > sb.masteryLevel;
                                    if (sa.power != sb.power) return sa.power > sb.power;
                                }
                                return sa.sigilCount > sb.sigilCount;
                            });
                            size_t need = 3 - keptIndices.size();
                            for (size_t k = 0; k < fallbackIndices.size() && k < need; ++k) {
                                size_t idx = fallbackIndices[k];
                                snaps[idx].kept = true;
                                snaps[idx].reason = std::string("fallback_") + snaps[idx].reason;
                                keptIndices.push_back(idx);
                            }
                        }
                    }
                    for (const GhostCandidateSnap& sn : snaps) {
                        if (sn.kept) {
                            g_ghostTotalKept++;
                        } else {
                            g_ghostTotalFiltered++;
                        }
                        g_ghostTotalSeen++;
                    }
                    g_lastGhostCandidates.swap(snaps);
                    LeaveCriticalSection(&g_ghostLock);

                    if (filterOn && !keptIndices.empty()) {
                        std::vector<uint8_t> reordered(keptIndices.size() * kGhostEntrySize);
                        for (size_t dst = 0; dst < keptIndices.size(); ++dst) {
                            std::memcpy(reordered.data() + dst * kGhostEntrySize,
                                        basePtr + keptIndices[dst] * kGhostEntrySize,
                                        kGhostEntrySize);
                        }
                        std::memcpy(basePtr, reordered.data(), reordered.size());
                        uint64_t newEnd = vecBegin + static_cast<uint64_t>(keptIndices.size()) * kGhostEntrySize;
                        std::memcpy(reinterpret_cast<void*>(static_cast<uintptr_t>(ghostMgr) + 0x28), &newEnd, sizeof(uint64_t));
                    } else if (filterOn && keptIndices.size() < total) {
                        uint64_t newEnd = vecBegin;
                        std::memcpy(reinterpret_cast<void*>(static_cast<uintptr_t>(ghostMgr) + 0x28), &newEnd, sizeof(uint64_t));
                    }
                }
            }
        }
    }

    if (g_origApplyGhostBuffered) {
        g_origApplyGhostBuffered(self);
    }

    if (self && IsReadableRange(self, 0x40)) {
        uint32_t mode = 0;
        std::memcpy(&mode, reinterpret_cast<const uint8_t*>(self) + 0x38, sizeof(uint32_t));
        if (mode == 1) {
            EnterCriticalSection(&g_ghostLock);
            ApplyCustomSupportBuildsLocked();
            LeaveCriticalSection(&g_ghostLock);
        }
    }
}

void __fastcall HookedSerializeExclCharaIds(void* jsonObj, void* tmpNameBuf, void* vecPtr) {
    if (!g_origSerializeExclCharaIds) return;
    if (!g_ghostFilterEnabled.load(std::memory_order_acquire) || !vecPtr || !IsReadableRange(vecPtr, sizeof(GhostVecHdr))) {
        g_origSerializeExclCharaIds(jsonObj, tmpNameBuf, vecPtr);
        return;
    }

    std::vector<uint32_t> extra;
    EnterCriticalSection(&g_ghostLock);
    extra = g_ghostExcludeCharasVec;
    LeaveCriticalSection(&g_ghostLock);
    if (extra.empty()) {
        g_origSerializeExclCharaIds(jsonObj, tmpNameBuf, vecPtr);
        return;
    }

    const GhostVecHdr* origHdr = reinterpret_cast<const GhostVecHdr*>(vecPtr);
    size_t origCount = 0;
    if (origHdr->begin && origHdr->end && origHdr->end > origHdr->begin) {
        uintptr_t byteLen = reinterpret_cast<uintptr_t>(origHdr->end) - reinterpret_cast<uintptr_t>(origHdr->begin);
        if ((byteLen % sizeof(GhostExclJsonVal)) == 0 && (byteLen / sizeof(GhostExclJsonVal)) <= 64 &&
            IsReadableRange(origHdr->begin, static_cast<size_t>(byteLen))) {
            origCount = static_cast<size_t>(byteLen / sizeof(GhostExclJsonVal));
        }
    }

    std::vector<GhostExclJsonVal> merged;
    merged.reserve(origCount + extra.size());
    std::unordered_set<uint32_t> seen;
    for (size_t i = 0; i < origCount; ++i) {
        GhostExclJsonVal v = origHdr->begin[i];
        merged.push_back(v);
        if (v.type == 6 && v.val <= 0xFFFFFFFFull) {
            seen.insert(static_cast<uint32_t>(v.val));
        }
    }
    for (uint32_t cid : extra) {
        if (cid == 0 || cid == kGhostEmptyHash || seen.count(cid) != 0) continue;
        if (merged.size() >= 64) break;
        GhostExclJsonVal v{};
        v.type = 6;
        v.pad = 0;
        v.val = static_cast<uint64_t>(cid);
        merged.push_back(v);
        seen.insert(cid);
    }

    GhostVecHdr tmpHdr{};
    if (!merged.empty()) {
        tmpHdr.begin = merged.data();
        tmpHdr.end = merged.data() + merged.size();
        tmpHdr.cap = tmpHdr.end;
    }
    g_origSerializeExclCharaIds(jsonObj, tmpNameBuf, &tmpHdr);
}

double __fastcall HookedSetJsonInt64Field(void* jsonObj, void* tmpNameBuf, const char* key, const int64_t* valPtr) {
    if (!g_origSetJsonInt64Field) return 0.0;
    if (valPtr && __builtin_return_address(0) == g_questRankCallsiteRetAddr) {
        int64_t origRank = *valPtr;
        g_ghostLastOrigQuestRank.store(origRank, std::memory_order_release);
        uint32_t overrideRank = g_ghostQuestRankOverride.load(std::memory_order_acquire);
        if (g_ghostFilterEnabled.load(std::memory_order_acquire) && overrideRank > 0) {
            int64_t forced = static_cast<int64_t>(overrideRank);
            g_ghostLastSentQuestRank.store(forced, std::memory_order_release);
            return g_origSetJsonInt64Field(jsonObj, tmpNameBuf, key, &forced);
        }
        g_ghostLastSentQuestRank.store(origRank, std::memory_order_release);
    }
    return g_origSetJsonInt64Field(jsonObj, tmpNameBuf, key, valPtr);
}

bool TryInstallGhostHooks() {
    if (g_hasGhostHook.load(std::memory_order_acquire) &&
        g_hasGhostServerExclHook.load(std::memory_order_acquire) &&
        g_hasGhostQuestRankHook.load(std::memory_order_acquire)) {
        return true;
    }

    uintptr_t base = reinterpret_cast<uintptr_t>(GetModuleHandleW(nullptr));
    if (!base) return false;
    const IMAGE_SECTION_HEADER* textSec = FindPESection(base, ".text");
    const IMAGE_SECTION_HEADER* rdataSec = FindPESection(base, ".rdata");
    if (!textSec || !rdataSec) return false;
    const uint8_t* textPtr = reinterpret_cast<const uint8_t*>(base + textSec->VirtualAddress);
    size_t textSize = textSec->Misc.VirtualSize;
    const uint8_t* rdataPtr = reinterpret_cast<const uint8_t*>(base + rdataSec->VirtualAddress);
    size_t rdataSize = rdataSec->Misc.VirtualSize;

    // 1. g_ppSigilMgr from sub_1407b0b70 (unique 1-match AOB)
    if (!g_ppSigilMgr) {
        static const uint8_t kSigilMgrBytes[] = {
            0x48, 0x8B, 0x1D, 0x00, 0x00, 0x00, 0x00,
            0x4C, 0x8D, 0x7D, 0xC0,
            0x4C, 0x8D, 0xAE, 0xB8, 0x32, 0x00, 0x00,
            0x49, 0xC7, 0xC6, 0xF3, 0xFF, 0xFF, 0xFF,
            0xC5, 0xF8, 0x28, 0x35, 0x00, 0x00, 0x00, 0x00
        };
        static const char kSigilMgrMask[] = "xxx????xxxxxxxxxxxxxxxxxxxxxx????";
        static_assert(sizeof(kSigilMgrBytes) == sizeof(kSigilMgrMask) - 1, "kSigilMgr mask mismatch");
        if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kSigilMgrBytes, kSigilMgrMask, sizeof(kSigilMgrBytes))) {
            uintptr_t addr = ResolveRip(m, 3, 7, textPtr, textSize);
            if (addr) {
                g_ppSigilMgr = reinterpret_cast<uintptr_t*>(addr);
            }
        }
    }

    // 2. ApplyGhostBufferedListEmpty::slot9 (pure vtable hook!)
    if (!g_hasGhostHook.load(std::memory_order_acquire)) {
        static const uint8_t kApplyGhostBytes[] = {
            0x41, 0x57, 0x41, 0x56, 0x41, 0x55, 0x41, 0x54, 0x56, 0x57, 0x55, 0x53,
            0x48, 0x83, 0xEC, 0x68,
            0xC5, 0x79, 0x7F, 0x4C, 0x24, 0x50,
            0xC5, 0x79, 0x7F, 0x44, 0x24, 0x40,
            0xC5, 0xF9, 0x7F, 0x7C, 0x24, 0x30,
            0xC5, 0xF9, 0x7F, 0x74, 0x24, 0x20,
            0x48, 0x8B, 0x1D, 0x00, 0x00, 0x00, 0x00,
            0x83, 0x79, 0x38, 0x01,
            0x0F, 0x85, 0xCF, 0x00, 0x00, 0x00,
            0x48, 0x8B, 0x35, 0x00, 0x00, 0x00, 0x00
        };
        static const char kApplyGhostMask[] =
            "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx????xxxxxxxxxxxxx????";
        static_assert(sizeof(kApplyGhostBytes) == sizeof(kApplyGhostMask) - 1, "kApplyGhost mask mismatch");
        if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kApplyGhostBytes, kApplyGhostMask, sizeof(kApplyGhostBytes))) {
            uintptr_t fnAddr = reinterpret_cast<uintptr_t>(m);
            uintptr_t gmAddr = ResolveRip(m + 40, 3, 7, textPtr, textSize);
            uintptr_t mcAddr = ResolveRip(m + 57, 3, 7, textPtr, textSize);
            if (gmAddr && mcAddr) {
                g_ppGhostMgr = reinterpret_cast<uintptr_t*>(gmAddr);
                g_ppMultiContainer = reinterpret_cast<uintptr_t*>(mcAddr);
                // Locate unique pointer in .rdata
                void** foundSlot = nullptr;
                int hits = 0;
                for (size_t off = 0; off + sizeof(uintptr_t) <= rdataSize; off += sizeof(uintptr_t)) {
                    uintptr_t v = 0;
                    std::memcpy(&v, rdataPtr + off, sizeof(uintptr_t));
                    if (v == fnAddr) {
                        foundSlot = reinterpret_cast<void**>(const_cast<uint8_t*>(rdataPtr + off));
                        ++hits;
                    }
                }
                if (hits == 1 && foundSlot) {
                    void* orig = nullptr;
                    if (PatchIATSlot(foundSlot, reinterpret_cast<void*>(&HookedApplyGhostBuffered), &orig)) {
                        g_vtableApplyGhostSlot = foundSlot;
                        g_origApplyGhostBuffered = reinterpret_cast<FnApplyGhostBuffered>(orig);
                        g_hasGhostHook.store(true, std::memory_order_release);
                    }
                }
            }
        }
    }

    // 3. Server-side exclusion_chara_ids serializer (sub_14049c890) via unique callsite AOB + 16B trampoline
    if (!g_hasGhostServerExclHook.load(std::memory_order_acquire)) {
        static const uint8_t kExclCallBytes[] = {
            0x48, 0x8D, 0x8D, 0x20, 0x01, 0x00, 0x00,
            0x48, 0x8D, 0x95, 0x80, 0x07, 0x00, 0x00,
            0x4C, 0x8D, 0x85, 0x30, 0x06, 0x00, 0x00,
            0xE8, 0x00, 0x00, 0x00, 0x00
        };
        static const char kExclCallMask[] = "xxxxxxxxxxxxxxxxxxxxxx????";
        static_assert(sizeof(kExclCallBytes) == sizeof(kExclCallMask) - 1, "kExclCall mask mismatch");
        if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kExclCallBytes, kExclCallMask, sizeof(kExclCallBytes))) {
            uintptr_t targetVa = ResolveRip(m + 21, 1, 5, textPtr, textSize);
            static const uint8_t kExpectedPrologue[16] = {
                0x55, 0x41, 0x57, 0x41, 0x56, 0x41, 0x55, 0x41,
                0x54, 0x56, 0x57, 0x53, 0x48, 0x83, 0xEC, 0x68
            };
            if (targetVa && IsReadableRange(reinterpret_cast<const void*>(targetVa), 16) &&
                std::memcmp(reinterpret_cast<const void*>(targetVa), kExpectedPrologue, 16) == 0) {
                uint8_t* tramp = reinterpret_cast<uint8_t*>(
                    VirtualAlloc(nullptr, 64, MEM_COMMIT | MEM_RESERVE, PAGE_EXECUTE_READWRITE));
                if (tramp) {
                    std::memcpy(tramp, kExpectedPrologue, 16);
                    tramp[16] = 0xFF;
                    tramp[17] = 0x25;
                    std::memset(tramp + 18, 0, 4);
                    uint64_t backAddr = static_cast<uint64_t>(targetVa + 16);
                    std::memcpy(tramp + 22, &backAddr, 8);
                    FlushInstructionCache(GetCurrentProcess(), tramp, 30);

                    DWORD oldProt = 0;
                    if (VirtualProtect(reinterpret_cast<void*>(targetVa), 16, PAGE_EXECUTE_READWRITE, &oldProt)) {
                        std::memcpy(g_exclCharaOrigBytes, reinterpret_cast<const void*>(targetVa), 16);
                        uint8_t patch[16];
                        patch[0] = 0xFF;
                        patch[1] = 0x25;
                        std::memset(patch + 2, 0, 4);
                        uint64_t hookAddr = reinterpret_cast<uint64_t>(&HookedSerializeExclCharaIds);
                        std::memcpy(patch + 6, &hookAddr, 8);
                        patch[14] = 0x90;
                        patch[15] = 0x90;
                        std::memcpy(reinterpret_cast<void*>(targetVa), patch, 16);
                        DWORD tmpProt = 0;
                        VirtualProtect(reinterpret_cast<void*>(targetVa), 16, oldProt, &tmpProt);
                        FlushInstructionCache(GetCurrentProcess(), reinterpret_cast<void*>(targetVa), 16);

                        g_exclCharaFnAddr = reinterpret_cast<uint8_t*>(targetVa);
                        g_exclCharaTrampoline = tramp;
                        g_origSerializeExclCharaIds = reinterpret_cast<FnSerializeExclCharaIds>(tramp);
                        g_hasGhostServerExclHook.store(true, std::memory_order_release);
                    } else {
                        VirtualFree(tramp, 0, MEM_RELEASE);
                    }
                }
            }
        }
    }

    // 4. Server-side supporter/get_matching_list quest_rank override (sub_1403d44f0) via unique callsite AOB + 16B trampoline
    if (!g_hasGhostQuestRankHook.load(std::memory_order_acquire)) {
        static const uint8_t kQuestRankCallBytes[] = {
            0x48, 0x63, 0xC6,
            0x48, 0x89, 0x85, 0x30, 0x06, 0x00, 0x00,
            0x4C, 0x8D, 0x05, 0x00, 0x00, 0x00, 0x00,
            0x48, 0x8D, 0x8D, 0x20, 0x01, 0x00, 0x00,
            0x48, 0x8D, 0x95, 0x80, 0x07, 0x00, 0x00,
            0x4C, 0x8D, 0x8D, 0x30, 0x06, 0x00, 0x00,
            0xE8, 0x00, 0x00, 0x00, 0x00
        };
        static const char kQuestRankCallMask[] = "xxxxxxxxxxxxx????xxxxxxxxxxxxxxxxxxxxxx????";
        static_assert(sizeof(kQuestRankCallBytes) == sizeof(kQuestRankCallMask) - 1, "kQuestRankCall mask mismatch");
        if (const uint8_t* m = FindUniquePattern(textPtr, textSize, kQuestRankCallBytes, kQuestRankCallMask, sizeof(kQuestRankCallBytes))) {
            uintptr_t targetVa = ResolveRip(m + 38, 1, 5, textPtr, textSize);
            static const uint8_t kExpectedPrologue[16] = {
                0x55, 0x41, 0x57, 0x41, 0x56, 0x41, 0x55, 0x41,
                0x54, 0x56, 0x57, 0x53, 0x48, 0x83, 0xEC, 0x48
            };
            if (targetVa && IsReadableRange(reinterpret_cast<const void*>(targetVa), 16) &&
                std::memcmp(reinterpret_cast<const void*>(targetVa), kExpectedPrologue, 16) == 0) {
                uint8_t* tramp = reinterpret_cast<uint8_t*>(
                    VirtualAlloc(nullptr, 64, MEM_COMMIT | MEM_RESERVE, PAGE_EXECUTE_READWRITE));
                if (tramp) {
                    std::memcpy(tramp, kExpectedPrologue, 16);
                    tramp[16] = 0xFF;
                    tramp[17] = 0x25;
                    std::memset(tramp + 18, 0, 4);
                    uint64_t backAddr = static_cast<uint64_t>(targetVa + 16);
                    std::memcpy(tramp + 22, &backAddr, 8);
                    FlushInstructionCache(GetCurrentProcess(), tramp, 30);

                    DWORD oldProt = 0;
                    if (VirtualProtect(reinterpret_cast<void*>(targetVa), 16, PAGE_EXECUTE_READWRITE, &oldProt)) {
                        std::memcpy(g_setJsonIntOrigBytes, reinterpret_cast<const void*>(targetVa), 16);
                        uint8_t patch[16];
                        patch[0] = 0xFF;
                        patch[1] = 0x25;
                        std::memset(patch + 2, 0, 4);
                        uint64_t hookAddr = reinterpret_cast<uint64_t>(&HookedSetJsonInt64Field);
                        std::memcpy(patch + 6, &hookAddr, 8);
                        patch[14] = 0x90;
                        patch[15] = 0x90;
                        std::memcpy(reinterpret_cast<void*>(targetVa), patch, 16);
                        DWORD tmpProt = 0;
                        VirtualProtect(reinterpret_cast<void*>(targetVa), 16, oldProt, &tmpProt);
                        FlushInstructionCache(GetCurrentProcess(), reinterpret_cast<void*>(targetVa), 16);

                        g_questRankCallsiteRetAddr = const_cast<uint8_t*>(m + sizeof(kQuestRankCallBytes));
                        g_setJsonIntFnAddr = reinterpret_cast<uint8_t*>(targetVa);
                        g_setJsonIntTrampoline = tramp;
                        g_origSetJsonInt64Field = reinterpret_cast<FnSetJsonInt64Field>(tramp);
                        g_hasGhostQuestRankHook.store(true, std::memory_order_release);
                    } else {
                        VirtualFree(tramp, 0, MEM_RELEASE);
                    }
                }
            }
        }
    }

    return g_hasGhostHook.load(std::memory_order_acquire);
}

void RemoveGhostHooks() {
    if (g_hasGhostHook.load(std::memory_order_acquire)) {
        RestoreIATSlot(g_vtableApplyGhostSlot,
                       reinterpret_cast<void*>(&HookedApplyGhostBuffered),
                       reinterpret_cast<void*>(g_origApplyGhostBuffered));
        g_hasGhostHook.store(false, std::memory_order_release);
    }
    if (g_hasGhostQuestRankHook.load(std::memory_order_acquire) && g_setJsonIntFnAddr) {
        DWORD oldProt = 0;
        if (VirtualProtect(g_setJsonIntFnAddr, 16, PAGE_EXECUTE_READWRITE, &oldProt)) {
            std::memcpy(g_setJsonIntFnAddr, g_setJsonIntOrigBytes, 16);
            DWORD tmpProt = 0;
            VirtualProtect(g_setJsonIntFnAddr, 16, oldProt, &tmpProt);
            FlushInstructionCache(GetCurrentProcess(), g_setJsonIntFnAddr, 16);
        }
        g_setJsonIntFnAddr = nullptr;
        g_origSetJsonInt64Field = nullptr;
        g_questRankCallsiteRetAddr = nullptr;
        g_hasGhostQuestRankHook.store(false, std::memory_order_release);
        if (g_setJsonIntTrampoline) {
            VirtualFree(g_setJsonIntTrampoline, 0, MEM_RELEASE);
            g_setJsonIntTrampoline = nullptr;
        }
    }
    if (g_hasGhostServerExclHook.load(std::memory_order_acquire) && g_exclCharaFnAddr) {
        DWORD oldProt = 0;
        if (VirtualProtect(g_exclCharaFnAddr, 16, PAGE_EXECUTE_READWRITE, &oldProt)) {
            std::memcpy(g_exclCharaFnAddr, g_exclCharaOrigBytes, 16);
            DWORD tmpProt = 0;
            VirtualProtect(g_exclCharaFnAddr, 16, oldProt, &tmpProt);
            FlushInstructionCache(GetCurrentProcess(), g_exclCharaFnAddr, 16);
        }
        g_hasGhostServerExclHook.store(false, std::memory_order_release);
        g_exclCharaFnAddr = nullptr;
        g_origSerializeExclCharaIds = nullptr;
        // Intentionally avoid freeing trampoline immediately in case a thread is exiting it.
        g_exclCharaTrampoline = nullptr;
    }
}

bool ParseHexU32Str(const std::string& s, uint32_t& out) {
    const char* p = s.c_str();
    while (*p && std::isspace(static_cast<unsigned char>(*p))) ++p;
    if (!*p) return false;
    char* end = nullptr;
    unsigned long v = std::strtoul(p, &end, 16);
    if (end == p) return false;
    while (*end && std::isspace(static_cast<unsigned char>(*end))) ++end;
    if (*end != '\0') return false;
    out = static_cast<uint32_t>(v);
    return true;
}

bool ExtractJsonStringArray(const std::string& body, const char* key, std::vector<std::string>& out) {
    out.clear();
    std::string pat = std::string("\"") + key + "\"";
    size_t k = body.find(pat);
    if (k == std::string::npos) return false;
    size_t colon = body.find(':', k + pat.size());
    if (colon == std::string::npos) return false;
    size_t lb = body.find('[', colon + 1);
    if (lb == std::string::npos) return false;
    size_t pos = lb + 1;
    while (pos < body.size()) {
        while (pos < body.size() && (std::isspace(static_cast<unsigned char>(body[pos])) || body[pos] == ',')) ++pos;
        if (pos >= body.size() || body[pos] == ']') break;
        if (body[pos] != '"') return false;
        ++pos;
        std::string item;
        while (pos < body.size() && body[pos] != '"') {
            if (body[pos] == '\\' && pos + 1 < body.size()) {
                item.push_back(body[pos + 1]);
                pos += 2;
            } else {
                item.push_back(body[pos++]);
            }
        }
        if (pos >= body.size() || body[pos] != '"') return false;
        ++pos;
        out.push_back(item);
    }
    return true;
}

bool DecodeBase64(const std::string& in, std::vector<uint8_t>& out) {
    static const int8_t kDec[256] = {
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,62,-1,-1,-1,63,
        52,53,54,55,56,57,58,59,60,61,-1,-1,-1,-2,-1,-1,
        -1, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9,10,11,12,13,14,
        15,16,17,18,19,20,21,22,23,24,25,-1,-1,-1,-1,-1,
        -1,26,27,28,29,30,31,32,33,34,35,36,37,38,39,40,
        41,42,43,44,45,46,47,48,49,50,51,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1
    };
    out.clear();
    out.reserve((in.size() * 3) / 4);
    uint32_t acc = 0;
    int bits = -8;
    for (unsigned char c : in) {
        if (std::isspace(c)) continue;
        int8_t v = kDec[c];
        if (v == -2) break;
        if (v < 0) return false;
        acc = (acc << 6) | static_cast<uint32_t>(v);
        bits += 6;
        if (bits >= 0) {
            out.push_back(static_cast<uint8_t>((acc >> bits) & 0xFF));
            bits -= 8;
        }
    }
    return true;
}

std::string BuildGhostStatusJson() {
    std::string out;
    out.reserve(2048);
    char hx[12];
    EnterCriticalSection(&g_ghostLock);
    out.append("{\"ok\":true,\"build\":\"");
    out.append(kBridgeBuild);
    out.append("\",\"hooked\":");
    out.append(g_hasGhostHook.load(std::memory_order_acquire) ? "true" : "false");
    out.append(",\"server_excl_hooked\":");
    out.append(g_hasGhostServerExclHook.load(std::memory_order_acquire) ? "true" : "false");
    out.append(",\"quest_rank_hooked\":");
    out.append(g_hasGhostQuestRankHook.load(std::memory_order_acquire) ? "true" : "false");
    out.append(",\"sigil_mgr_ready\":");
    out.append(g_ppSigilMgr != nullptr ? "true" : "false");
    out.append(",\"enabled\":");
    out.append(g_ghostFilterEnabled.load(std::memory_order_acquire) ? "true" : "false");

    out.append(",\"exclude_charas\":[");
    for (size_t i = 0; i < g_ghostExcludeCharasVec.size(); ++i) {
        if (i) out.push_back(',');
        FormatHexU32(hx, g_ghostExcludeCharasVec[i]);
        AppendJsonString(out, hx);
    }
    out.append("],\"exclude_traits\":[");
    bool first = true;
    for (uint32_t h : g_ghostExcludeTraits) {
        if (!first) out.push_back(',');
        first = false;
        FormatHexU32(hx, h);
        AppendJsonString(out, hx);
    }
    out.append("],\"exclude_sigils\":[");
    first = true;
    for (uint32_t h : g_ghostExcludeSigils) {
        if (!first) out.push_back(',');
        first = false;
        FormatHexU32(hx, h);
        AppendJsonString(out, hx);
    }
    char numBuf[320];
    std::snprintf(numBuf, sizeof(numBuf),
                  "],\"min_mastery_level\":%u,\"min_power\":%u,\"quest_rank_override\":%u,\"last_orig_quest_rank\":%lld,\"last_sent_quest_rank\":%lld,\"custom_count\":%zu,\"stats\":{\"total_seen\":%llu,\"total_kept\":%llu,\"total_filtered\":%llu},\"last_candidates\":[",
                  static_cast<unsigned int>(g_ghostMinMasteryLevel.load(std::memory_order_acquire)),
                  static_cast<unsigned int>(g_ghostMinPower.load(std::memory_order_acquire)),
                  static_cast<unsigned int>(g_ghostQuestRankOverride.load(std::memory_order_acquire)),
                  static_cast<long long>(g_ghostLastOrigQuestRank.load(std::memory_order_acquire)),
                  static_cast<long long>(g_ghostLastSentQuestRank.load(std::memory_order_acquire)),
                  g_ghostCustomBuilds.size(),
                  static_cast<unsigned long long>(g_ghostTotalSeen),
                  static_cast<unsigned long long>(g_ghostTotalKept),
                  static_cast<unsigned long long>(g_ghostTotalFiltered));
    out.append(numBuf);
    for (size_t i = 0; i < g_lastGhostCandidates.size(); ++i) {
        if (i) out.push_back(',');
        const GhostCandidateSnap& c = g_lastGhostCandidates[i];
        out.append("{\"chara_id\":");
        FormatHexU32(hx, c.charaId);
        AppendJsonString(out, hx);
        out.append(",\"power\":");
        out.append(std::to_string(c.power));
        out.append(",\"master_exp\":");
        out.append(std::to_string(c.masterExp));
        out.append(",\"mastery_level\":");
        out.append(std::to_string(c.masteryLevel));
        out.append(",\"player_name\":");
        AppendJsonString(out, c.playerName.c_str());
        out.append(",\"kept\":");
        out.append(c.kept ? "true" : "false");
        out.append(",\"reason\":");
        AppendJsonString(out, c.reason.c_str());
        out.append(",\"sigils\":[");
        bool firstSig = true;
        for (size_t s = 0; s < kGhostSigilSlots; ++s) {
            const GhostSigilSlotSnap& sl = c.sigils[s];
            if ((sl.sigilHash == 0 || sl.sigilHash == kGhostEmptyHash) &&
                (sl.secondaryTraitHash == 0 || sl.secondaryTraitHash == kGhostEmptyHash)) {
                continue;
            }
            if (!firstSig) out.push_back(',');
            firstSig = false;
            out.append("{\"slot\":");
            out.append(std::to_string(s));
            out.append(",\"sigil\":");
            FormatHexU32(hx, sl.sigilHash);
            AppendJsonString(out, hx);
            out.append(",\"primary_trait\":");
            FormatHexU32(hx, sl.primaryTraitHash);
            AppendJsonString(out, hx);
            out.append(",\"secondary_trait\":");
            FormatHexU32(hx, sl.secondaryTraitHash);
            AppendJsonString(out, hx);
            out.append(",\"level\":");
            out.append(std::to_string(sl.level));
            out.push_back('}');
        }
        out.append("]}");
    }
    out.append("]}");
    LeaveCriticalSection(&g_ghostLock);
    return out;
}

void RemoveIATHook() {
    RemoveGhostHooks();
    RestoreSavedKey17();
    if (g_hasHook.load(std::memory_order_acquire)) {
        RestoreIATSlot(g_iatRunCallbacks, reinterpret_cast<void*>(&HookedRunCallbacks), reinterpret_cast<void*>(g_origRunCallbacks));
        g_hasHook.store(false, std::memory_order_release);
    }
    if (g_hasPartyHook.load(std::memory_order_acquire)) {
        RestoreIATSlot(g_iatPartyStartProcessing, reinterpret_cast<void*>(&HookedPartyStartProcessingStateChanges), reinterpret_cast<void*>(g_origPartyStartProcessing));
        RestoreIATSlot(g_iatPartyCleanup, reinterpret_cast<void*>(&HookedPartyCleanup), reinterpret_cast<void*>(g_origPartyCleanup));
        g_hasPartyHook.store(false, std::memory_order_release);
    }
    if (g_hasQuestHook.load(std::memory_order_acquire)) {
        RestoreIATSlot(g_vtableQuestJoinSlot, reinterpret_cast<void*>(&HookedJoinLobbyMethod), reinterpret_cast<void*>(g_origJoinLobbyMethod));
        g_hasQuestHook.store(false, std::memory_order_release);
    }
    if (g_hasQuestMatchHooks.load(std::memory_order_acquire)) {
        RestoreIATSlot(g_vtableGetSearchResultsSlot, reinterpret_cast<void*>(&HookedGetSearchResults), reinterpret_cast<void*>(g_origGetSearchResults));
        RestoreIATSlot(g_vtableIsSearchFinishedSlot, reinterpret_cast<void*>(&HookedIsSearchFinished), reinterpret_cast<void*>(g_origIsSearchFinished));
        RestoreIATSlot(g_vtableSearchLobbySlot, reinterpret_cast<void*>(&HookedSearchLobby), reinterpret_cast<void*>(g_origSearchLobby));
        RestoreIATSlot(g_vtableQuickMatchTickSlot, reinterpret_cast<void*>(&HookedQuickMatchTick), reinterpret_cast<void*>(g_origQuickMatchTick));
        g_hasQuestMatchHooks.store(false, std::memory_order_release);
    }
    if (g_hasLobbyProbe.load(std::memory_order_acquire)) {
        RestoreIATSlot(g_iatGetLobbyProp, reinterpret_cast<void*>(&HookedGetLobbyProperty), reinterpret_cast<void*>(g_origGetLobbyProp));
        RestoreIATSlot(g_iatGetSearchProp, reinterpret_cast<void*>(&HookedGetSearchProperty), reinterpret_cast<void*>(g_origGetSearchProp));
        RestoreIATSlot(g_iatGetMemberProp, reinterpret_cast<void*>(&HookedGetMemberProperty), reinterpret_cast<void*>(g_origGetMemberProp));
        RestoreIATSlot(g_iatStartLobbySC, reinterpret_cast<void*>(&HookedStartProcessingLobbyStateChanges), reinterpret_cast<void*>(g_origStartLobbySC));
        g_hasLobbyProbe.store(false, std::memory_order_release);
    }
}

bool ExtractJsonStringField(const std::string& body, const char* key, std::string& out) {
    std::string needle = std::string("\"") + key + "\"";
    size_t keyPos = body.find(needle);
    if (keyPos == std::string::npos) return false;
    size_t colonPos = body.find(':', keyPos + needle.size());
    if (colonPos == std::string::npos) return false;
    size_t pos = colonPos + 1;
    while (pos < body.size() && std::isspace(static_cast<unsigned char>(body[pos]))) {
        ++pos;
    }
    if (pos >= body.size() || body[pos] != '"') return false;
    ++pos;
    out.clear();
    while (pos < body.size()) {
        char ch = body[pos++];
        if (ch == '\\' && pos < body.size()) {
            char esc = body[pos++];
            switch (esc) {
                case '"': out.push_back('"'); break;
                case '\\': out.push_back('\\'); break;
                case '/': out.push_back('/'); break;
                case 'n': out.push_back('\n'); break;
                case 'r': out.push_back('\r'); break;
                case 't': out.push_back('\t'); break;
                default: out.push_back(esc); break;
            }
        } else if (ch == '"') {
            return true;
        } else {
            out.push_back(ch);
        }
    }
    return false;
}

bool ExtractJsonBoolField(const std::string& body, const char* key) {
    std::string needle = std::string("\"") + key + "\"";
    size_t keyPos = body.find(needle);
    if (keyPos == std::string::npos) return false;
    size_t colonPos = body.find(':', keyPos + needle.size());
    if (colonPos == std::string::npos) return false;
    size_t pos = colonPos + 1;
    while (pos < body.size() && std::isspace(static_cast<unsigned char>(body[pos]))) {
        ++pos;
    }
    return body.compare(pos, 4, "true") == 0;
}

bool ExtractJsonUIntField(const std::string& body, const char* key, uint32_t& out) {
    std::string needle = std::string("\"") + key + "\"";
    size_t keyPos = body.find(needle);
    if (keyPos == std::string::npos) return false;
    size_t colonPos = body.find(':', keyPos + needle.size());
    if (colonPos == std::string::npos) return false;
    size_t pos = colonPos + 1;
    while (pos < body.size() && std::isspace(static_cast<unsigned char>(body[pos]))) {
        ++pos;
    }
    if (pos < body.size() && body[pos] == '"') {
        ++pos;
    }
    if (pos >= body.size() || !std::isdigit(static_cast<unsigned char>(body[pos]))) return false;
    unsigned long long value = 0;
    while (pos < body.size() && std::isdigit(static_cast<unsigned char>(body[pos]))) {
        value = value * 10ULL + static_cast<unsigned long long>(body[pos] - '0');
        if (value > 0xFFFFFFFFULL) return false;
        ++pos;
    }
    out = static_cast<uint32_t>(value);
    return true;
}

void SendAll(SOCKET client, const char* data, size_t len) {
    size_t sent = 0;
    while (sent < len) {
        int n = send(client, data + sent, static_cast<int>(len - sent), 0);
        if (n <= 0) {
            break;
        }
        sent += static_cast<size_t>(n);
    }
}

void SendHTTP(SOCKET client, int code, const char* status, const std::string& jsonBody) {
    char header[256];
    int hlen = std::snprintf(
        header, sizeof(header),
        "HTTP/1.1 %d %s\r\n"
        "Content-Type: application/json; charset=utf-8\r\n"
        "Content-Length: %zu\r\n"
        "Connection: close\r\n\r\n",
        code, status, jsonBody.size());
    if (hlen > 0) {
        SendAll(client, header, static_cast<size_t>(hlen));
    }
    if (!jsonBody.empty()) {
        SendAll(client, jsonBody.data(), jsonBody.size());
    }
}

const char* HttpStatusText(int code) {
    switch (code) {
        case 200: return "OK";
        case 400: return "Bad Request";
        case 409: return "Conflict";
        case 500: return "Internal Server Error";
        case 503: return "Service Unavailable";
        case 504: return "Gateway Timeout";
        default: return "Error";
    }
}

std::string MakeErrorJson(const std::string& err) {
    std::string out = "{\"ok\":false,\"error\":";
    AppendJsonString(out, err.c_str());
    out.push_back('}');
    return out;
}

std::string MakeErrorJsonWithDetail(const std::string& err, const std::string& detail) {
    if (detail.empty()) {
        return MakeErrorJson(err);
    }
    std::string out = "{\"ok\":false,\"error\":";
    AppendJsonString(out, err.c_str());
    out.append(",\"detail\":");
    AppendJsonString(out, detail.c_str());
    out.push_back('}');
    return out;
}

bool DispatchSessionJoinOnMainThread(const std::string& sid) {
    EnterCriticalSection(&g_lock);
    if (g_doneEvent) ResetEvent(g_doneEvent);
    g_lastDispatchOK = false;
    g_pendingSession = sid;
    g_hasPending.store(true, std::memory_order_release);
    LeaveCriticalSection(&g_lock);

    DWORD waitRes = g_doneEvent ? WaitForSingleObject(g_doneEvent, 600) : WAIT_TIMEOUT;
    bool ok = false;
    if (waitRes == WAIT_OBJECT_0) {
        EnterCriticalSection(&g_lock);
        ok = g_lastDispatchOK;
        LeaveCriticalSection(&g_lock);
    } else {
        EnterCriticalSection(&g_lock);
        g_hasPending.store(false, std::memory_order_release);
        g_pendingSession.clear();
        LeaveCriticalSection(&g_lock);
    }
    return ok;
}

void DispatchQuestMatchJoin(
    const std::string& lobbyID,
    const std::string& connStr,
    uint32_t questID,
    int& outHttpCode,
    std::string& outBody,
    std::string& outErr) {
    if (!g_hasHook.load(std::memory_order_acquire)) {
        TryInstallIATHook();
    }
    if (!g_hasQuestHook.load(std::memory_order_acquire)) {
        TryInstallQuestJoinHook();
    }
    if (!g_hasQuestMatchHooks.load(std::memory_order_acquire)) {
        TryInstallQuestMatchHooks();
    }
    if (!g_hasHook.load(std::memory_order_acquire) ||
        !g_hasQuestHook.load(std::memory_order_acquire) ||
        !g_hasQuestMatchHooks.load(std::memory_order_acquire) ||
        !g_hasRealQmEntry.load(std::memory_order_acquire)) {
        const char* detail = g_hasRealQmEntry.load(std::memory_order_acquire)
            ? "hooks_not_installed"
            : "real_qm_entry_unresolved";
        EnterCriticalSection(&g_lock);
        g_qmDiagReason = detail;
        LeaveCriticalSection(&g_lock);
        outHttpCode = 503;
        outErr = "hooks_unavailable";
        outBody = MakeErrorJsonWithDetail(outErr, detail);
        return;
    }

    if (g_pinActive.load(std::memory_order_acquire) ||
        g_hasPinPending.load(std::memory_order_acquire) ||
        g_pinPhase.load(std::memory_order_acquire) != static_cast<int32_t>(PinPhase::Idle)) {
        outHttpCode = 409;
        outErr = "quest_match_active";
        outBody = MakeErrorJson(outErr);
        return;
    }

    EnterCriticalSection(&g_lock);
    if (g_pinEnterEvent) ResetEvent(g_pinEnterEvent);
    if (g_pinDoneEvent) ResetEvent(g_pinDoneEvent);
    g_pinReqLobbyID = lobbyID;
    g_pinReqConnStr = connStr;
    g_pinReqQuestID = questID;
    g_pinEnterHTTPCode = 503;
    g_pinEnterError = "hooks_unavailable";
    g_hasPinPending.store(true, std::memory_order_release);
    LeaveCriticalSection(&g_lock);

    DWORD enterWait = g_pinEnterEvent ? WaitForSingleObject(g_pinEnterEvent, 3000) : WAIT_TIMEOUT;
    if (enterWait != WAIT_OBJECT_0) {
        char buf[64];
        std::snprintf(buf, sizeof(buf), "enter_wait_timeout:ticks=%llu",
                      static_cast<unsigned long long>(g_runCbTicks.load(std::memory_order_acquire)));
        std::string timeoutDetail(buf);
        EnterCriticalSection(&g_lock);
        g_hasPinPending.store(false, std::memory_order_release);
        g_pinReqLobbyID.clear();
        g_pinReqConnStr.clear();
        g_pinReqQuestID = 0;
        g_qmDiagReason = timeoutDetail;
        LeaveCriticalSection(&g_lock);
        outHttpCode = 503;
        outErr = "hooks_unavailable";
        outBody = MakeErrorJsonWithDetail(outErr, timeoutDetail);
        return;
    }

    int enterCode = 500;
    std::string enterErr;
    std::string enterDetail;
    EnterCriticalSection(&g_lock);
    enterCode = g_pinEnterHTTPCode;
    enterErr = g_pinEnterError;
    enterDetail = g_qmDiagReason;
    LeaveCriticalSection(&g_lock);

    if (enterCode != 200) {
        outHttpCode = enterCode;
        outErr = enterErr.empty() ? "fsm_enter_failed" : enterErr;
        outBody = MakeErrorJsonWithDetail(outErr, enterDetail);
        return;
    }

    DWORD doneWait = g_pinDoneEvent
        ? WaitForSingleObject(g_pinDoneEvent, static_cast<DWORD>(kQuestJoinWaitTimeoutMs))
        : WAIT_TIMEOUT;
    if (doneWait != WAIT_OBJECT_0) {
        outHttpCode = 504;
        outErr = "quest_join_timeout";
        outBody = MakeErrorJson(outErr);
        return;
    }

    int32_t finalRes = g_pinFinalRes.load(std::memory_order_acquire);
    int32_t lobbyErr = g_pinLastErr.load(std::memory_order_acquire);
    if (finalRes == 0) {
        outHttpCode = 200;
        outErr.clear();
        outBody = "{\"ok\":true,\"lobby_id\":";
        AppendJsonString(outBody, lobbyID.c_str());
        char buf[96];
        std::snprintf(buf, sizeof(buf), ",\"quest_id\":%lu,\"fsm_result\":0}",
                      static_cast<unsigned long>(g_pinQuestId.load(std::memory_order_acquire)));
        outBody.append(buf);
        return;
    }

    std::string failErr;
    int failHttpCode = 409;
    EnterCriticalSection(&g_lock);
    failErr = g_pinFailError;
    failHttpCode = g_pinFailHttpCode;
    LeaveCriticalSection(&g_lock);
    if (!failErr.empty()) {
        outHttpCode = failHttpCode;
        outErr = failErr;
        outBody = MakeErrorJsonWithDetail(failErr, failErr);
        return;
    }

    outHttpCode = 409;
    outErr = "quest_join_aborted";
    char buf[128];
    std::snprintf(buf, sizeof(buf),
                  "{\"ok\":false,\"error\":\"quest_join_aborted\",\"fsm_result\":%d,\"lobby_err\":%d}",
                  static_cast<int>(finalRes),
                  static_cast<int>(lobbyErr));
    outBody = buf;
}

bool HasQueryParam(const std::string& query, const char* kv) {
    if (query.empty() || !kv) {
        return false;
    }
    size_t kvLen = std::strlen(kv);
    size_t pos = 0;
    while (pos < query.size()) {
        size_t amp = query.find('&', pos);
        size_t segLen = (amp == std::string::npos) ? (query.size() - pos) : (amp - pos);
        if (segLen == kvLen && query.compare(pos, kvLen, kv) == 0) {
            return true;
        }
        if (amp == std::string::npos) {
            break;
        }
        pos = amp + 1;
    }
    return false;
}

void HandleClient(SOCKET client) {
    DWORD tv = 1500;
    setsockopt(client, SOL_SOCKET, SO_RCVTIMEO, reinterpret_cast<const char*>(&tv), sizeof(tv));

    std::string req;
    req.reserve(2048);
    char buf[1024];
    size_t headerEnd = std::string::npos;
    size_t contentLen = 0;

    while (req.size() < 73728) {
        int n = recv(client, buf, sizeof(buf), 0);
        if (n <= 0) break;
        req.append(buf, static_cast<size_t>(n));
        if (headerEnd == std::string::npos) {
            headerEnd = req.find("\r\n\r\n");
            if (headerEnd != std::string::npos) {
                std::string hdrLower = req.substr(0, headerEnd);
                for (char& ch : hdrLower) {
                    ch = static_cast<char>(std::tolower(static_cast<unsigned char>(ch)));
                }
                size_t clPos = hdrLower.find("content-length:");
                if (clPos != std::string::npos) {
                    contentLen = static_cast<size_t>(std::strtoul(hdrLower.c_str() + clPos + 15, nullptr, 10));
                    if (contentLen > 65536) contentLen = 65536;
                }
            }
        }
        if (headerEnd != std::string::npos && req.size() >= headerEnd + 4 + contentLen) {
            break;
        }
    }

    if (headerEnd == std::string::npos) {
        SendHTTP(client, 400, "Bad Request", "{\"ok\":false,\"error\":\"malformed http\"}");
        return;
    }

    size_t lineEnd = req.find("\r\n");
    std::string reqLine = (lineEnd == std::string::npos) ? "" : req.substr(0, lineEnd);

    std::string reqTarget;
    if (reqLine.rfind("GET ", 0) == 0) {
        size_t sp = reqLine.find(' ', 4);
        reqTarget = (sp == std::string::npos) ? reqLine.substr(4) : reqLine.substr(4, sp - 4);
    }

    if (reqTarget == "/health" || reqTarget.rfind("/health?", 0) == 0) {
        bool isLite = false;
        bool probeOn = false;
        bool probeOff = false;
        size_t qPos = reqTarget.find('?');
        if (qPos != std::string::npos) {
            std::string query = reqTarget.substr(qPos + 1);
            isLite = HasQueryParam(query, "lite=1");
            probeOn = HasQueryParam(query, "probe=1");
            probeOff = HasQueryParam(query, "probe=0");
        }
        if (probeOff) {
            g_probeActiveUntilMs.store(0, std::memory_order_release);
        } else if (!isLite || probeOn) {
            g_probeActiveUntilMs.store(GetTickCount64() + 15000, std::memory_order_release);
        }
        if (!g_hasHook.load(std::memory_order_acquire)) {
            TryInstallIATHook();
        }
        if (!g_hasPartyHook.load(std::memory_order_acquire)) {
            TryInstallPartyIATHook();
        }
        if (!g_hasQuestHook.load(std::memory_order_acquire)) {
            TryInstallQuestJoinHook();
        }
        if (!g_hasQuestMatchHooks.load(std::memory_order_acquire)) {
            TryInstallQuestMatchHooks();
        }
        if (!g_hasLobbyProbe.load(std::memory_order_acquire)) {
            TryInstallLobbyProbe();
        }

        uintptr_t obj = 0, fn = 0;
        bool ready = ValidateCallbackObj(obj, fn);

        // LobbyPlayFab telemetry: shows how the game actually consumed our join request.
        int lpErr = -1, lpIsQuest = -1;
        long lpQuest = -1, lpJoining = -1;
        uintptr_t lobbyObj = g_diagLobbyObj.load(std::memory_order_acquire);
        if (lobbyObj && IsReadableRange(reinterpret_cast<const void*>(lobbyObj), 0x230)) {
            const uint8_t* lp = reinterpret_cast<const uint8_t*>(lobbyObj);
            int32_t tmp32 = 0;
            std::memcpy(&tmp32, lp + 0x14, sizeof(tmp32));
            lpErr = tmp32;
            lpIsQuest = lp[0x219];
            uint32_t q = 0;
            std::memcpy(&q, lp + 0x21C, sizeof(q));
            lpQuest = static_cast<long>(q);
            lpJoining = lp[0x222];
        }

        std::string traceJson;
        if (!isLite) {
            EnterCriticalSection(&g_partyLock);
            SampleLobbyStateLocked();
            traceJson = BuildLobbyTraceJsonLocked();
            LeaveCriticalSection(&g_partyLock);
        }

        std::string diagJson;
        std::string lastReqJson;
        EnterCriticalSection(&g_lock);
        diagJson.reserve(640);
        char diagBuf[384];
        diagJson.append("{\"lobby_id\":");
        AppendJsonString(diagJson, g_diagReqLobbyID.c_str());
        std::snprintf(diagBuf, sizeof(diagBuf),
                      ",\"match\":\"%s\",\"patched\":%s,\"flag_before\":%u,\"flag_after\":%u,"
                      "\"quest_before\":%lu,\"quest_after\":%lu,"
                      "\"lp_err\":%d,\"lp_is_quest\":%d,\"lp_quest\":%ld,\"lp_joining\":%ld,"
                      "\"hook_hits\":%llu,\"unreadable_req\":%llu}",
                      g_diagMatchKind.empty() ? "none" : g_diagMatchKind.c_str(),
                      g_diagPatchApplied ? "true" : "false",
                      g_diagFlagBefore,
                      g_diagFlagAfter,
                      static_cast<unsigned long>(g_diagQuestBefore),
                      static_cast<unsigned long>(g_diagQuestAfter),
                      lpErr,
                      lpIsQuest,
                      lpQuest,
                      lpJoining,
                      static_cast<unsigned long long>(g_diagHookHits.load(std::memory_order_acquire)),
                      static_cast<unsigned long long>(g_diagUnreadableReq.load(std::memory_order_acquire)));
        diagJson.append(diagBuf);

        lastReqJson.reserve(384);
        lastReqJson.append("{\"session_id\":");
        AppendJsonString(lastReqJson, g_diagLastReqSession.c_str());
        lastReqJson.append(",\"lobby_id\":");
        AppendJsonString(lastReqJson, g_diagLastReqLobbyID.c_str());
        std::snprintf(diagBuf, sizeof(diagBuf),
                      ",\"quest_id\":%lu,\"is_quest_match\":%s,\"ok\":%s,\"error\":",
                      static_cast<unsigned long>(g_diagLastReqQuestID),
                      g_diagLastReqIsQuest ? "true" : "false",
                      g_diagLastReqOK ? "true" : "false");
        lastReqJson.append(diagBuf);
        AppendJsonString(lastReqJson, g_diagLastReqError.c_str());
        lastReqJson.push_back('}');
        std::string diagReason = g_qmDiagReason;
        LeaveCriticalSection(&g_lock);

        int snapScene = -1;
        if (g_pSceneState && IsReadableRange(const_cast<const int32_t*>(g_pSceneState), sizeof(int32_t))) {
            snapScene = static_cast<int>(*g_pSceneState);
        }
        uintptr_t snapGmPtr = (g_ppGameMgr && IsReadableRange(g_ppGameMgr, sizeof(uintptr_t))) ? *g_ppGameMgr : 0;
        int snapGm = snapGmPtr != 0 ? 1 : 0;
        uintptr_t snapNcPtr = (g_ppNetworkCtx && IsReadableRange(g_ppNetworkCtx, sizeof(uintptr_t))) ? *g_ppNetworkCtx : 0;
        int snapNc = snapNcPtr != 0 ? 1 : 0;
        int snapNetMode = -1;
        if (snapNcPtr && IsReadableRange(reinterpret_cast<const void*>(snapNcPtr + 0x04), sizeof(int32_t))) {
            snapNetMode = static_cast<int>(*reinterpret_cast<const int32_t*>(snapNcPtr + 0x04));
        }
        uintptr_t snapJlPtr = (g_ppJoinLobbyMgr && IsReadableRange(g_ppJoinLobbyMgr, sizeof(uintptr_t))) ? *g_ppJoinLobbyMgr : 0;
        int snapJl = snapJlPtr != 0 ? 1 : 0;
        int snapPf = (g_ppPlayFabMgr && IsReadableRange(g_ppPlayFabMgr, sizeof(uintptr_t)) && *g_ppPlayFabMgr != 0) ? 1 : 0;

        int snapFsmSlot = -1;
        int snapFlag6c824 = -1;
        int snapFlag6cd49 = -1;
        int snapMatchType1beb8 = -1;
        int snapQmResult6c80c = -1;
        if (snapGmPtr) {
            if (IsReadableRange(reinterpret_cast<const void*>(snapGmPtr + 0x6CD68), sizeof(uintptr_t))) {
                uintptr_t* fsmSlot = *reinterpret_cast<uintptr_t**>(snapGmPtr + 0x6CD68);
                if (fsmSlot && IsReadableRange(fsmSlot, sizeof(uintptr_t))) {
                    snapFsmSlot = (*fsmSlot != 0) ? 1 : 0;
                }
            }
            if (IsReadableRange(reinterpret_cast<const void*>(snapGmPtr + 0x6C824), sizeof(uint32_t))) {
                snapFlag6c824 = static_cast<int>(*reinterpret_cast<const uint32_t*>(snapGmPtr + 0x6C824));
            }
            if (IsReadableRange(reinterpret_cast<const void*>(snapGmPtr + 0x6CD49), sizeof(uint8_t))) {
                snapFlag6cd49 = static_cast<int>(*reinterpret_cast<const uint8_t*>(snapGmPtr + 0x6CD49));
            }
            if (IsReadableRange(reinterpret_cast<const void*>(snapGmPtr + 0x1BEB8), sizeof(uint32_t))) {
                snapMatchType1beb8 = static_cast<int>(*reinterpret_cast<const uint32_t*>(snapGmPtr + 0x1BEB8));
            }
            if (IsReadableRange(reinterpret_cast<const void*>(snapGmPtr + 0x6C80C), sizeof(uint32_t))) {
                snapQmResult6c80c = static_cast<int>(*reinterpret_cast<const uint32_t*>(snapGmPtr + 0x6C80C));
            }
        }

        int snapReadySlot0 = -1;
        if (g_ppReadyMgr && IsReadableRange(g_ppReadyMgr, sizeof(uintptr_t))) {
            uintptr_t readyMgr = *g_ppReadyMgr;
            if (readyMgr && IsReadableRange(reinterpret_cast<const void*>(readyMgr), 0x10)) {
                snapReadySlot0 = ((*reinterpret_cast<const uint64_t*>(readyMgr + 0x08) & 1ULL) != 0) ? 1 : 0;
            }
        }

        unsigned long snapAcceptedQuest = 0;
        int snapReqCheckA38 = -1;
        if (g_ppQuestMgr && IsReadableRange(g_ppQuestMgr, sizeof(uintptr_t))) {
            uintptr_t qmPtr = *g_ppQuestMgr;
            if (qmPtr && IsReadableRange(reinterpret_cast<const void*>(qmPtr), 0x650)) {
                snapAcceptedQuest = static_cast<unsigned long>(*reinterpret_cast<const uint32_t*>(qmPtr + 0x64C));
            }
            if (qmPtr && IsReadableRange(reinterpret_cast<const void*>(qmPtr + 0xA38), sizeof(uint32_t))) {
                snapReqCheckA38 = static_cast<int>(*reinterpret_cast<const uint32_t*>(qmPtr + 0xA38));
            }
        }

        int snapMatchingState = -1;
        int snapMatchingErr = -1;
        int snapMatchingRetries = -1;
        if (snapJlPtr && IsReadableRange(reinterpret_cast<const void*>(snapJlPtr + 0x20), sizeof(uintptr_t))) {
            uintptr_t joinLobby = *reinterpret_cast<const uintptr_t*>(snapJlPtr + 0x20);
            if (joinLobby && IsReadableRange(reinterpret_cast<const void*>(joinLobby + 0x1D0), sizeof(uintptr_t))) {
                uintptr_t matchingImpl = *reinterpret_cast<const uintptr_t*>(joinLobby + 0x1D0);
                if (matchingImpl && IsReadableRange(reinterpret_cast<const void*>(matchingImpl + 0x2C), sizeof(int32_t))) {
                    snapMatchingErr = static_cast<int>(*reinterpret_cast<const int32_t*>(matchingImpl + 0x28));
                }
                if (matchingImpl && IsReadableRange(reinterpret_cast<const void*>(matchingImpl + 0x20), sizeof(uintptr_t))) {
                    uintptr_t mCtrl = *reinterpret_cast<const uintptr_t*>(matchingImpl + 0x20);
                    if (mCtrl && IsReadableRange(reinterpret_cast<const void*>(mCtrl + 0x0C), sizeof(int32_t))) {
                        snapMatchingState = static_cast<int>(*reinterpret_cast<const int32_t*>(mCtrl + 0x0C));
                    }
                }
                if (matchingImpl && IsReadableRange(reinterpret_cast<const void*>(matchingImpl + 0xB0), sizeof(uint32_t))) {
                    snapMatchingRetries = static_cast<int>(*reinterpret_cast<const uint32_t*>(matchingImpl + 0xB0));
                }
            }
        }

        int32_t snapPinPhase = g_pinPhase.load(std::memory_order_acquire);
        char qmPinHead[1024];
        std::snprintf(qmPinHead, sizeof(qmPinHead),
                      ",\"qm_pin\":{\"active\":%s,\"joined_lobby\":%s,\"watch_cleanup\":false,"
                      "\"has_real_qm_entry\":%s,\"ui_flow_open\":%s,\"hud_state\":%d,"
                      "\"match_type_1beb8\":%d,\"qm_result_6c80c\":%d,\"req_check_a38\":%d,"
                      "\"pin_phase\":\"%s\",\"key17_held\":%s,"
                      "\"fsm_result\":%d,\"lobby_err\":%d,\"quest_id\":%lu,"
                      "\"run_cb_ticks\":%llu,\"scene\":%d,\"net_mode\":%d,\"last_state\":%d,\"last_substate\":%d,"
                      "\"gm\":%d,\"nc\":%d,\"jl\":%d,\"pf\":%d,"
                      "\"fsm_slot\":%d,\"flag_6c824\":%d,\"flag_6cd49\":%d,\"ready_slot0\":%d,\"accepted_quest\":%lu,"
                      "\"matching_state\":%d,\"matching_err\":%d,\"matching_retries\":%d,"
                      "\"search_hits\":%lu,\"get_res_hits\":%lu,\"pin_join_hits\":%lu,\"diag\":",
                      g_pinActive.load(std::memory_order_acquire) ? "true" : "false",
                      g_pinJoinedLobby.load(std::memory_order_acquire) ? "true" : "false",
                      g_hasRealQmEntry.load(std::memory_order_acquire) ? "true" : "false",
                      g_snapUiFlowOpen.load(std::memory_order_acquire) ? "true" : "false",
                      static_cast<int>(g_snapHudState.load(std::memory_order_acquire)),
                      snapMatchType1beb8,
                      snapQmResult6c80c,
                      snapReqCheckA38,
                      PinPhaseName(snapPinPhase),
                      g_key17Held.load(std::memory_order_acquire) ? "true" : "false",
                      static_cast<int>(g_pinFinalRes.load(std::memory_order_acquire)),
                      static_cast<int>(g_pinLastErr.load(std::memory_order_acquire)),
                      static_cast<unsigned long>(g_pinQuestId.load(std::memory_order_acquire)),
                      static_cast<unsigned long long>(g_runCbTicks.load(std::memory_order_acquire)),
                      snapScene,
                      snapNetMode,
                      static_cast<int>(g_pinLastState.load(std::memory_order_acquire)),
                      static_cast<int>(g_pinLastSubstate.load(std::memory_order_acquire)),
                      snapGm,
                      snapNc,
                      snapJl,
                      snapPf,
                      snapFsmSlot,
                      snapFlag6c824,
                      snapFlag6cd49,
                      snapReadySlot0,
                      snapAcceptedQuest,
                      snapMatchingState,
                      snapMatchingErr,
                      snapMatchingRetries,
                      static_cast<unsigned long>(g_pinSearchHits.load(std::memory_order_acquire)),
                      static_cast<unsigned long>(g_pinGetResHits.load(std::memory_order_acquire)),
                      static_cast<unsigned long>(g_pinJoinHits.load(std::memory_order_acquire)));
        std::string qmPinJson(qmPinHead);
        AppendJsonString(qmPinJson, diagReason.c_str());
        qmPinJson.push_back('}');

        std::string json = std::string("{\"ok\":true,\"ready\":") + (ready ? "true" : "false") +
                           ",\"cb_id\":" + std::to_string(kJoinCallbackID) +
                           ",\"has_hook\":" + (g_hasHook.load() ? "true" : "false") +
                           ",\"has_quest_hook\":" + (g_hasQuestHook.load() ? "true" : "false") +
                           ",\"has_qm_hooks\":" + (g_hasQuestMatchHooks.load() ? "true" : "false") +
                           ",\"build\":\"" + kBridgeBuild + "\"" +
                           ",\"quest_join\":" + diagJson +
                           ",\"last_join_request\":" + lastReqJson;
        if (isLite) {
            json.append(qmPinJson);
            json.push_back('}');
        } else {
            json.append(",\"lp_trace\":");
            json.append(traceJson);
            json.append(qmPinJson);
            json.append(BuildProbeJson());
            json.append(",\"lobby_members\":");
            json.append(BuildLobbyMembersJson());
            json.append(",\"ready_table\":");
            json.append(BuildReadyTableJson());
            json.push_back('}');
        }
        SendHTTP(client, 200, "OK", json);
        return;
    }

    if (reqLine.rfind("GET /ready", 0) == 0) {
        // GET /ready?flags=13[,12,...]  (default 13)   GET /ready?flags=13&clear=1
        int mask = 0;
        int wantClear = 0;
        size_t q = reqLine.find("flags=");
        if (q != std::string::npos) {
            size_t pos = q + 6;
            while (pos < reqLine.size()) {
                size_t comma = reqLine.find_first_of(",& ", pos);
                std::string token = reqLine.substr(pos, comma == std::string::npos ? std::string::npos : comma - pos);
                int value = std::atoi(token.c_str());
                if (value >= 0 && value < 32) {
                    mask |= (1 << value);
                }
                if (comma == std::string::npos) {
                    break;
                }
                pos = comma + 1;
            }
        }
        if (mask == 0) {
            mask = 1 << 13;
        }
        if (reqLine.find("clear=1") != std::string::npos) {
            wantClear = 1;
        }
        int wantAll = (reqLine.find("all=1") != std::string::npos) ? 1 : 0;
        if (g_readyRequest.load(std::memory_order_acquire) == 1) {
            SendHTTP(client, 200, "OK", "{\"ok\":true,\"state\":\"pending\"}");
            return;
        }
        g_readyFlagMask.store(mask, std::memory_order_release);
        g_readyClear.store(wantClear, std::memory_order_release);
        g_readyAll.store(wantAll, std::memory_order_release);
        g_readyResult.store(-1, std::memory_order_release);
        g_readyRequest.store(1, std::memory_order_release);
        char reply[96];
        std::snprintf(reply, sizeof(reply), "{\"ok\":true,\"state\":\"queued\",\"mask\":%d,\"clear\":%d}", mask, wantClear);
        SendHTTP(client, 202, "Accepted", reply);
        return;
    }

    if (reqLine.rfind("GET /party", 0) == 0) {
        if (!g_hasPartyHook.load(std::memory_order_acquire)) {
            TryInstallPartyIATHook();
        }
        if (!g_hasLobbyProbe.load(std::memory_order_acquire)) {
            TryInstallLobbyProbe();
        }
        if (!g_hasPartyHook.load(std::memory_order_acquire)) {
            SendHTTP(client, 200, "OK", BuildSimplePartyJson(false, "plugin_unready"));
            return;
        }
        ULONGLONG now = GetTickCount64();
        g_partyPollUntilMs.store(now + 3500, std::memory_order_release);

        ULONGLONG lastCall = g_lastPartyCallMs.load(std::memory_order_acquire);
        ULONGLONG lastSample = g_lastPartySampleMs.load(std::memory_order_acquire);
        std::string snapshot;
        EnterCriticalSection(&g_partyLock);
        snapshot = g_cachedPartyJson;
        LeaveCriticalSection(&g_partyLock);

        bool needImmediateSample = snapshot.empty() || lastSample == 0 ||
                                   (now >= lastSample && now - lastSample > 1500);
        if (needImmediateSample) {
            g_lastPartySampleMs.store(0, std::memory_order_release);
            // If Party pump is active right now, wait briefly (~45ms max) for the next frame's
            // fresh snapshot so opening the overlay after idle doesn't flicker "not_in_room".
            if (lastCall != 0 && (now < lastCall || now - lastCall <= kPartyStaleTimeoutMs)) {
                for (int waitIter = 0; waitIter < 3; ++waitIter) {
                    Sleep(15);
                    if (g_lastPartySampleMs.load(std::memory_order_acquire) != 0) {
                        EnterCriticalSection(&g_partyLock);
                        snapshot = g_cachedPartyJson;
                        LeaveCriticalSection(&g_partyLock);
                        lastCall = g_lastPartyCallMs.load(std::memory_order_acquire);
                        now = GetTickCount64();
                        break;
                    }
                }
            }
        }

        if (lastCall == 0 || (now >= lastCall && now - lastCall > kPartyStaleTimeoutMs) || snapshot.empty()) {
            SendHTTP(client, 200, "OK", BuildSimplePartyJson(true, "not_in_room"));
            return;
        }
        SendHTTP(client, 200, "OK", snapshot);
        return;
    }

    if (reqLine.rfind("GET /ghost", 0) == 0) {
        if (!g_hasGhostHook.load(std::memory_order_acquire) ||
            !g_hasGhostServerExclHook.load(std::memory_order_acquire) ||
            !g_hasGhostQuestRankHook.load(std::memory_order_acquire)) {
            TryInstallGhostHooks();
        }
        SendHTTP(client, 200, "OK", BuildGhostStatusJson());
        return;
    }

    if (reqLine.rfind("POST /ghost/config", 0) == 0) {
        if (!g_hasGhostHook.load(std::memory_order_acquire) ||
            !g_hasGhostServerExclHook.load(std::memory_order_acquire) ||
            !g_hasGhostQuestRankHook.load(std::memory_order_acquire)) {
            TryInstallGhostHooks();
        }
        std::string body = (req.size() >= headerEnd + 4) ? req.substr(headerEnd + 4, contentLen) : "";
        bool enabled = ExtractJsonBoolField(body, "enabled");

        std::vector<std::string> charaStrs, traitStrs, sigilStrs;
        bool hasCharas = ExtractJsonStringArray(body, "exclude_charas", charaStrs);
        bool hasTraits = ExtractJsonStringArray(body, "exclude_traits", traitStrs);
        bool hasSigils = ExtractJsonStringArray(body, "exclude_sigils", sigilStrs);
        uint32_t minMastery = 0;
        bool hasMinMastery = ExtractJsonUIntField(body, "min_mastery_level", minMastery);
        if (minMastery > kGhostMaxMasteryLevel) minMastery = kGhostMaxMasteryLevel;
        uint32_t minPower = 0;
        bool hasMinPower = ExtractJsonUIntField(body, "min_power", minPower);
        if (minPower > kGhostMaxMinPower) minPower = kGhostMaxMinPower;
        uint32_t qRankOverride = 0;
        bool hasQRankOverride = ExtractJsonUIntField(body, "quest_rank_override", qRankOverride);
        if (qRankOverride > 15u) qRankOverride = 15u;

        EnterCriticalSection(&g_ghostLock);
        g_ghostFilterEnabled.store(enabled, std::memory_order_release);
        if (hasCharas) {
            g_ghostExcludeCharas.clear();
            g_ghostExcludeCharasVec.clear();
            for (const std::string& s : charaStrs) {
                uint32_t h = 0;
                if (ParseHexU32Str(s, h) && h != 0 && h != kGhostEmptyHash && g_ghostExcludeCharas.insert(h).second) {
                    g_ghostExcludeCharasVec.push_back(h);
                }
            }
        }
        if (hasTraits) {
            g_ghostExcludeTraits.clear();
            for (const std::string& s : traitStrs) {
                uint32_t h = 0;
                if (ParseHexU32Str(s, h) && h != 0 && h != kGhostEmptyHash) {
                    g_ghostExcludeTraits.insert(h);
                }
            }
        }
        if (hasSigils) {
            g_ghostExcludeSigils.clear();
            for (const std::string& s : sigilStrs) {
                uint32_t h = 0;
                if (ParseHexU32Str(s, h) && h != 0 && h != kGhostEmptyHash) {
                    g_ghostExcludeSigils.insert(h);
                }
            }
        }
        if (hasMinMastery) {
            g_ghostMinMasteryLevel.store(minMastery, std::memory_order_release);
        }
        if (hasMinPower) {
            g_ghostMinPower.store(minPower, std::memory_order_release);
        }
        if (hasQRankOverride) {
            g_ghostQuestRankOverride.store(qRankOverride, std::memory_order_release);
        }
        LeaveCriticalSection(&g_ghostLock);
        SendHTTP(client, 200, "OK", BuildGhostStatusJson());
        return;
    }

    if (reqLine.rfind("POST /ghost/custom", 0) == 0) {
        if (!g_hasGhostHook.load(std::memory_order_acquire)) {
            TryInstallGhostHooks();
        }
        std::string body = (req.size() >= headerEnd + 4) ? req.substr(headerEnd + 4, contentLen) : "";
        std::vector<std::string> b64List;
        if (!ExtractJsonStringArray(body, "builds", b64List)) {
            SendHTTP(client, 400, "Bad Request", "{\"ok\":false,\"error\":\"missing_builds\"}");
            return;
        }
        if (b64List.size() > 3) {
            SendHTTP(client, 400, "Bad Request", "{\"ok\":false,\"error\":\"too_many_builds\"}");
            return;
        }
        std::vector<std::vector<uint8_t>> decoded;
        decoded.reserve(b64List.size());
        for (const std::string& b64 : b64List) {
            std::vector<uint8_t> raw;
            if (!DecodeBase64(b64, raw) || raw.size() != kGhostEntrySize) {
                SendHTTP(client, 400, "Bad Request", "{\"ok\":false,\"error\":\"invalid_build_size\"}");
                return;
            }
            decoded.push_back(std::move(raw));
        }
        EnterCriticalSection(&g_ghostLock);
        g_ghostCustomBuilds.swap(decoded);
        LeaveCriticalSection(&g_ghostLock);
        SendHTTP(client, 200, "OK", BuildGhostStatusJson());
        return;
    }

    if (reqLine.rfind("POST /join", 0) == 0) {
        if (!g_hasHook.load(std::memory_order_acquire)) {
            TryInstallIATHook();
        }
        if (!g_hasQuestHook.load(std::memory_order_acquire)) {
            TryInstallQuestJoinHook();
        }
        if (!g_hasQuestMatchHooks.load(std::memory_order_acquire)) {
            TryInstallQuestMatchHooks();
        }

        std::string body = req.substr(headerEnd + 4, contentLen);
        bool isQuestMatch = ExtractJsonBoolField(body, "is_quest_match");
        std::string sid;
        if (!ExtractJsonStringField(body, "session_id", sid)) {
            sid.clear();
        }
        std::string connStr;
        if (!ExtractJsonStringField(body, "connection_string", connStr)) {
            connStr.clear();
        }
        std::string lobbyID;
        if (!ExtractJsonStringField(body, "lobby_id", lobbyID)) {
            lobbyID.clear();
        }
        uint32_t questID = 0;
        if (!ExtractJsonUIntField(body, "quest_id", questID)) {
            questID = 0;
        }

        if (isQuestMatch) {
            if (lobbyID.empty() || connStr.empty() ||
                lobbyID.size() >= sizeof(g_fakeLobbyIdBuf) ||
                connStr.size() >= sizeof(g_fakeConnStrBuf)) {
                EnterCriticalSection(&g_lock);
                g_diagLastReqSession = sid;
                g_diagLastReqLobbyID = lobbyID;
                g_diagLastReqQuestID = questID;
                g_diagLastReqIsQuest = true;
                g_diagLastReqOK = false;
                g_diagLastReqError = "missing_target";
                LeaveCriticalSection(&g_lock);
                SendHTTP(client, 400, "Bad Request", "{\"ok\":false,\"error\":\"missing_target\"}");
                return;
            }

            int httpCode = 500;
            std::string respBody;
            std::string errCode;
            DispatchQuestMatchJoin(lobbyID, connStr, questID, httpCode, respBody, errCode);

            EnterCriticalSection(&g_lock);
            g_diagLastReqSession = sid;
            g_diagLastReqLobbyID = lobbyID;
            g_diagLastReqQuestID = questID;
            g_diagLastReqIsQuest = true;
            g_diagLastReqOK = (httpCode == 200);
            g_diagLastReqError = errCode;
            LeaveCriticalSection(&g_lock);

            SendHTTP(client, httpCode, HttpStatusText(httpCode), respBody);
            return;
        }

        if (!IsValidSessionID(sid.c_str())) {
            SendHTTP(client, 400, "Bad Request", "{\"ok\":false,\"error\":\"invalid session_id\"}");
            return;
        }

        if (g_pinActive.load(std::memory_order_acquire) ||
            g_pinPhase.load(std::memory_order_acquire) != static_cast<int32_t>(PinPhase::Idle) ||
            IsQuickMatchFsmActive()) {
            EnterCriticalSection(&g_lock);
            g_diagLastReqSession = sid;
            g_diagLastReqLobbyID = lobbyID;
            g_diagLastReqQuestID = questID;
            g_diagLastReqIsQuest = false;
            g_diagLastReqOK = false;
            g_diagLastReqError = "quest_match_active";
            LeaveCriticalSection(&g_lock);
            SendHTTP(client, 409, "Conflict",
                     "{\"ok\":false,\"error\":\"quest_match_active\",\"detail\":\"qm_fsm_busy\"}");
            return;
        }

        uintptr_t obj = 0, fn = 0;
        if (!g_hasHook.load(std::memory_order_acquire) || !ValidateCallbackObj(obj, fn)) {
            EnterCriticalSection(&g_lock);
            g_diagLastReqSession = sid;
            g_diagLastReqLobbyID = lobbyID;
            g_diagLastReqQuestID = questID;
            g_diagLastReqIsQuest = false;
            g_diagLastReqOK = false;
            g_diagLastReqError = "game callback not ready";
            LeaveCriticalSection(&g_lock);
            SendHTTP(client, 503, "Service Unavailable", "{\"ok\":false,\"error\":\"game callback not ready\"}");
            return;
        }

        bool dispatched = DispatchSessionJoinOnMainThread(sid);
        EnterCriticalSection(&g_lock);
        g_diagLastReqSession = sid;
        g_diagLastReqLobbyID = lobbyID;
        g_diagLastReqQuestID = questID;
        g_diagLastReqIsQuest = false;
        g_diagLastReqOK = dispatched;
        g_diagLastReqError = dispatched ? "" : "dispatch timeout or callback unready";
        LeaveCriticalSection(&g_lock);
        if (!dispatched) {
            SendHTTP(client, 503, "Service Unavailable", "{\"ok\":false,\"error\":\"main thread dispatch timed out or callback unready\"}");
            return;
        }
        SendHTTP(client, 200, "OK", std::string("{\"ok\":true,\"session_id\":\"") + sid + "\"}");
        return;
    }

    SendHTTP(client, 404, "Not Found", "{\"ok\":false,\"error\":\"not found\"}");
}

DWORD WINAPI WorkerThreadProc(LPVOID) {
    // Poll safely outside DllMain loader lock until IAT is populated, then install hooks.
    for (int i = 0; i < 300 && !g_stopping.load(std::memory_order_acquire); ++i) {
        bool steamOK = TryInstallIATHook();
        TryInstallPartyIATHook();
        TryInstallLobbyProbe();
        ResolvePlayerNameTargets();
        bool questJoinOK = TryInstallQuestJoinHook();
        bool qmHooksOK = TryInstallQuestMatchHooks();
        bool ghostHooksOK = TryInstallGhostHooks();
        if (steamOK && questJoinOK && qmHooksOK && ghostHooksOK) {
            break;
        }
        Sleep(200);
    }

    WSADATA wsa{};
    if (WSAStartup(MAKEWORD(2, 2), &wsa) != 0) {
        return 1;
    }

    SOCKET s = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
    if (s == INVALID_SOCKET) {
        WSACleanup();
        return 1;
    }
    int opt = 1;
    setsockopt(s, SOL_SOCKET, SO_REUSEADDR, reinterpret_cast<const char*>(&opt), sizeof(opt));

    sockaddr_in addr{};
    addr.sin_family = AF_INET;
    addr.sin_port = htons(kBridgePort);
    inet_pton(AF_INET, "127.0.0.1", &addr.sin_addr);

    if (bind(s, reinterpret_cast<const sockaddr*>(&addr), sizeof(addr)) == SOCKET_ERROR ||
        listen(s, 8) == SOCKET_ERROR) {
        closesocket(s);
        WSACleanup();
        return 1;
    }
    g_listenSock = s;

    while (!g_stopping.load(std::memory_order_acquire)) {
        SOCKET client = accept(s, nullptr, nullptr);
        if (client == INVALID_SOCKET) {
            if (g_stopping.load(std::memory_order_acquire)) break;
            Sleep(20);
            continue;
        }
        HandleClient(client);
        closesocket(client);
    }

    closesocket(s);
    g_listenSock = INVALID_SOCKET;
    WSACleanup();
    return 0;
}

}  // namespace

extern "C" {

DWORD WINAPI XInputGetState(DWORD dwUserIndex, void* pState) {
    EnsureRealXInput();
    if (g_realGetState) {
        return g_realGetState(dwUserIndex, pState);
    }
    return kErrDeviceNotConnected;
}

DWORD WINAPI XInputSetState(DWORD dwUserIndex, void* pVibration) {
    EnsureRealXInput();
    if (g_realSetState) {
        return g_realSetState(dwUserIndex, pVibration);
    }
    return kErrDeviceNotConnected;
}

DWORD WINAPI XInputGetCapabilities(DWORD dwUserIndex, DWORD dwFlags, void* pCapabilities) {
    EnsureRealXInput();
    if (g_realGetCapabilities) {
        return g_realGetCapabilities(dwUserIndex, dwFlags, pCapabilities);
    }
    return kErrDeviceNotConnected;
}

DWORD WINAPI XInputGetDSoundAudioDeviceGuids(DWORD dwUserIndex, void* pDSoundRenderGuid, void* pDSoundCaptureGuid) {
    EnsureRealXInput();
    if (g_realGetDSoundGuids) {
        return g_realGetDSoundGuids(dwUserIndex, pDSoundRenderGuid, pDSoundCaptureGuid);
    }
    return kErrDeviceNotConnected;
}

bool GbfrJoinSession(const char* sessionId) {
    if (!IsValidSessionID(sessionId)) {
        return false;
    }
    if (!g_hasHook.load(std::memory_order_acquire) && !TryInstallIATHook()) {
        return false;
    }
    uintptr_t obj = 0, fn = 0;
    if (!ValidateCallbackObj(obj, fn)) {
        return false;
    }
    return DispatchSessionJoinOnMainThread(sessionId);
}

}  // extern "C"

BOOL APIENTRY DllMain(HMODULE hModule, DWORD reason, LPVOID lpvReserved) {
    if (reason == DLL_PROCESS_ATTACH) {
        DisableThreadLibraryCalls(hModule);
        InitExeImageBounds();
        InitializeCriticalSection(&g_lock);
        g_lockInit = true;
        InitializeCriticalSection(&g_partyLock);
        g_partyLockInit = true;
        InitializeCriticalSection(&g_probeLock);
        g_probeLockInit = true;
        InitializeCriticalSection(&g_peerMetaLock);
        g_peerMetaLockInit = true;
        InitializeCriticalSection(&g_ghostLock);
        g_ghostLockInit = true;
        g_doneEvent = CreateEventW(nullptr, TRUE, FALSE, nullptr);
        g_pinEnterEvent = CreateEventW(nullptr, TRUE, FALSE, nullptr);
        g_pinDoneEvent = CreateEventW(nullptr, TRUE, FALSE, nullptr);
        g_workerThread = CreateThread(nullptr, 0, WorkerThreadProc, nullptr, 0, nullptr);
    } else if (reason == DLL_PROCESS_DETACH) {
        g_stopping.store(true, std::memory_order_release);
        if (g_listenSock != INVALID_SOCKET) {
            closesocket(g_listenSock);
            g_listenSock = INVALID_SOCKET;
        }
        if (lpvReserved == nullptr) {
            if (g_workerThread) {
                WaitForSingleObject(g_workerThread, 1000);
                CloseHandle(g_workerThread);
                g_workerThread = nullptr;
            }
            RemoveIATHook();
            if (g_realXInput) {
                FreeLibrary(g_realXInput);
                g_realXInput = nullptr;
            }
            if (g_pinDoneEvent) {
                CloseHandle(g_pinDoneEvent);
                g_pinDoneEvent = nullptr;
            }
            if (g_pinEnterEvent) {
                CloseHandle(g_pinEnterEvent);
                g_pinEnterEvent = nullptr;
            }
            if (g_doneEvent) {
                CloseHandle(g_doneEvent);
                g_doneEvent = nullptr;
            }
            if (g_ghostLockInit) {
                DeleteCriticalSection(&g_ghostLock);
                g_ghostLockInit = false;
            }
            if (g_peerMetaLockInit) {
                DeleteCriticalSection(&g_peerMetaLock);
                g_peerMetaLockInit = false;
            }
            if (g_probeLockInit) {
                DeleteCriticalSection(&g_probeLock);
                g_probeLockInit = false;
            }
            if (g_partyLockInit) {
                DeleteCriticalSection(&g_partyLock);
                g_partyLockInit = false;
            }
            if (g_lockInit) {
                DeleteCriticalSection(&g_lock);
                g_lockInit = false;
            }
        }
    }
    return TRUE;
}
















