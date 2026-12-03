#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif

#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>

#include <atomic>
#include <cctype>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <string>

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

struct GameRichPresenceJoinRequested_t {
    uint64_t steamIDFriend;
    char connect[256];
};

using JoinCallbackFn = void(__fastcall*)(void*, const GameRichPresenceJoinRequested_t*);

constexpr uint32_t kJoinCallbackID = 0x151;
constexpr uint16_t kBridgePort = 28810;
constexpr DWORD kErrDeviceNotConnected = 1167;
constexpr ULONGLONG kPartySampleIntervalMs = 500;
constexpr ULONGLONG kPartyStaleTimeoutMs = 2500;
constexpr ULONGLONG kQuestMatchPendingTtlMs = 15000;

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

void** g_vtableQuestJoinSlot = nullptr;
FnJoinLobbyMethod g_origJoinLobbyMethod = nullptr;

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
std::atomic<bool> g_hasPending{false};
std::atomic<bool> g_stopping{false};
std::atomic<PartyHandle> g_partyHandle{nullptr};

std::string g_pendingSession;
bool g_pendingIsQuestMatch = false;
std::string g_pendingConnStr;
ULONGLONG g_pendingQuestExpiresMs = 0;
HANDLE g_doneEvent = nullptr;
bool g_lastDispatchOK = false;

std::string g_cachedPartyJson;
ULONGLONG g_lastPartyCallMs = 0;
ULONGLONG g_lastPartySampleMs = 0;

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
    MEMORY_BASIC_INFORMATION mbi{};
    if (VirtualQuery(ptr, &mbi, sizeof(mbi)) == 0) return false;
    if (mbi.State != MEM_COMMIT) return false;
    if (mbi.Protect & (PAGE_NOACCESS | PAGE_GUARD)) return false;
    uintptr_t start = reinterpret_cast<uintptr_t>(ptr);
    uintptr_t regionEnd = reinterpret_cast<uintptr_t>(mbi.BaseAddress) + mbi.RegionSize;
    return start + size <= regionEnd;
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
    if (joinReq && IsReadableRange(joinReq, 0x68) && joinReq[0x61] == 0) {
        EnterCriticalSection(&g_lock);
        ULONGLONG now = GetTickCount64();
        if (g_pendingIsQuestMatch) {
            if (now <= g_pendingQuestExpiresMs) {
                bool match = true;
                if (!g_pendingConnStr.empty()) {
                    std::string connStr = ReadMsvcStdString(joinReq + 0x20);
                    match = (connStr == g_pendingConnStr);
                }
                if (match) {
                    joinReq[0x61] = 1;
                    *reinterpret_cast<uint32_t*>(joinReq + 0x64) = 0;
                    g_pendingIsQuestMatch = false;
                    g_pendingConnStr.clear();
                    g_pendingQuestExpiresMs = 0;
                }
            } else {
                g_pendingIsQuestMatch = false;
                g_pendingConnStr.clear();
                g_pendingQuestExpiresMs = 0;
            }
        }
        LeaveCriticalSection(&g_lock);
    }
    return g_origJoinLobbyMethod ? g_origJoinLobbyMethod(lobbySubObj, joinReq) : 0;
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

std::string BuildSimplePartyJson(bool hooked, const char* connState) {
    char buf[256];
    std::snprintf(buf, sizeof(buf),
                  "{\"ok\":true,\"party_hooked\":%s,\"in_network\":false,"
                  "\"connection_state\":\"%s\",\"region\":\"\","
                  "\"relay_rtt_ms\":-1,\"local_entity_id\":\"\",\"peers\":[]}",
                  hooked ? "true" : "false", connState);
    return std::string(buf);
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
    for (uint32_t i = 0; i < netCount; ++i) {
        if (!nets[i]) continue;
        uint32_t cnt = 0;
        PartyEndpointHandle* list = nullptr;
        if (g_partyProcs.getEndpoints(nets[i], &cnt, &list) == kPartyErrorSuccess && cnt > 0 && list) {
            net = nets[i];
            epCount = cnt;
            eps = list;
            break;
        }
        if (!net) {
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

    std::string peersJson;
    peersJson.reserve(512);
    peersJson.push_back('[');
    bool firstPeer = true;
    if (eps && epCount > 0) {
        for (uint32_t i = 0; i < epCount; ++i) {
            if (!eps[i]) continue;
            uint8_t isLocal = 0;
            if (g_partyProcs.endpointIsLocal(eps[i], &isLocal) != kPartyErrorSuccess || isLocal != 0) {
                continue;
            }

            std::string entityId;
            const char* eid = nullptr;
            if (g_partyProcs.endpointGetEntityId(eps[i], &eid) == kPartyErrorSuccess && eid) {
                entityId = eid;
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

            if (!firstPeer) {
                peersJson.push_back(',');
            }
            firstPeer = false;

            peersJson.append("{\"entity_id\":");
            AppendJsonString(peersJson, entityId.c_str());
            peersJson.append(",\"name\":\"\",");
            char numBuf[192];
            std::snprintf(numBuf, sizeof(numBuf),
                          "\"unique_id\":%u,\"rtt_ms\":%d,\"connection_state\":\"%s\","
                          "\"is_relay\":%s,\"connection_type\":\"%s\"}",
                          static_cast<unsigned>(uniqueId),
                          rttMs,
                          peerConnState,
                          isRelay ? "true" : "false",
                          connTypeStr);
            peersJson.append(numBuf);
        }
    }
    peersJson.push_back(']');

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
    if (handle) {
        g_partyHandle.store(handle, std::memory_order_release);
        ULONGLONG now = GetTickCount64();
        bool shouldSample = false;
        EnterCriticalSection(&g_partyLock);
        g_lastPartyCallMs = now;
        if (g_lastPartySampleMs == 0 || now - g_lastPartySampleMs >= kPartySampleIntervalMs) {
            g_lastPartySampleMs = now;
            shouldSample = true;
        }
        LeaveCriticalSection(&g_partyLock);

        if (shouldSample) {
            std::string snapshot = CollectPartySnapshotJson(handle);
            EnterCriticalSection(&g_partyLock);
            g_cachedPartyJson.swap(snapshot);
            LeaveCriticalSection(&g_partyLock);
        }
    }
    return err;
}

PartyError WINAPI HookedPartyCleanup(PartyHandle handle) {
    if (handle && g_partyHandle.load(std::memory_order_acquire) == handle) {
        g_partyHandle.store(nullptr, std::memory_order_release);
        EnterCriticalSection(&g_partyLock);
        g_lastPartyCallMs = 0;
        g_lastPartySampleMs = 0;
        g_cachedPartyJson = BuildSimplePartyJson(true, "not_in_room");
        LeaveCriticalSection(&g_partyLock);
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

void __cdecl HookedRunCallbacks() {
    if (g_origRunCallbacks) {
        g_origRunCallbacks();
    }
    if (!g_hasPending.load(std::memory_order_acquire)) {
        return;
    }

    std::string session;
    EnterCriticalSection(&g_lock);
    if (g_hasPending.load(std::memory_order_relaxed)) {
        session.swap(g_pendingSession);
        g_hasPending.store(false, std::memory_order_release);
    }
    LeaveCriticalSection(&g_lock);

    if (session.empty()) {
        return;
    }

    bool ok = false;
    uintptr_t obj = 0;
    uintptr_t funcPtr = 0;
    if (ValidateCallbackObj(obj, funcPtr)) {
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

void RemoveIATHook() {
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

bool ExtractSessionID(const std::string& body, std::string& out) {
    if (!ExtractJsonStringField(body, "session_id", out)) return false;
    return IsValidSessionID(out.c_str());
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
        send(client, header, hlen, 0);
    }
    if (!jsonBody.empty()) {
        send(client, jsonBody.data(), static_cast<int>(jsonBody.size()), 0);
    }
}

bool DispatchSessionJoinOnMainThread(const std::string& sid, bool isQuestMatch, const std::string& connStr) {
    EnterCriticalSection(&g_lock);
    if (g_doneEvent) ResetEvent(g_doneEvent);
    g_lastDispatchOK = false;
    g_pendingSession = sid;
    if (isQuestMatch) {
        g_pendingIsQuestMatch = true;
        g_pendingConnStr = connStr;
        g_pendingQuestExpiresMs = GetTickCount64() + kQuestMatchPendingTtlMs;
    } else {
        g_pendingIsQuestMatch = false;
        g_pendingConnStr.clear();
        g_pendingQuestExpiresMs = 0;
    }
    g_hasPending.store(true, std::memory_order_release);
    LeaveCriticalSection(&g_lock);

    DWORD waitRes = g_doneEvent ? WaitForSingleObject(g_doneEvent, 600) : WAIT_TIMEOUT;
    bool ok = false;
    if (waitRes == WAIT_OBJECT_0) {
        EnterCriticalSection(&g_lock);
        ok = g_lastDispatchOK;
        if (!ok) {
            g_pendingIsQuestMatch = false;
            g_pendingConnStr.clear();
            g_pendingQuestExpiresMs = 0;
        }
        LeaveCriticalSection(&g_lock);
    } else {
        EnterCriticalSection(&g_lock);
        g_hasPending.store(false, std::memory_order_release);
        g_pendingSession.clear();
        g_pendingIsQuestMatch = false;
        g_pendingConnStr.clear();
        g_pendingQuestExpiresMs = 0;
        LeaveCriticalSection(&g_lock);
    }
    return ok;
}

void HandleClient(SOCKET client) {
    DWORD tv = 1500;
    setsockopt(client, SOL_SOCKET, SO_RCVTIMEO, reinterpret_cast<const char*>(&tv), sizeof(tv));

    std::string req;
    req.reserve(2048);
    char buf[1024];
    size_t headerEnd = std::string::npos;
    size_t contentLen = 0;

    while (req.size() < 8192) {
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
                    if (contentLen > 4096) contentLen = 4096;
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

    if (reqLine.rfind("GET /health", 0) == 0) {
        if (!g_hasHook.load(std::memory_order_acquire)) {
            TryInstallIATHook();
        }
        if (!g_hasPartyHook.load(std::memory_order_acquire)) {
            TryInstallPartyIATHook();
        }
        if (!g_hasQuestHook.load(std::memory_order_acquire)) {
            TryInstallQuestJoinHook();
        }
        uintptr_t obj = 0, fn = 0;
        bool ready = ValidateCallbackObj(obj, fn);
        char json[192];
        std::snprintf(json, sizeof(json),
                      "{\"ok\":true,\"ready\":%s,\"cb_id\":%u,\"has_hook\":%s,\"has_quest_hook\":%s}",
                      ready ? "true" : "false",
                      kJoinCallbackID,
                      g_hasHook.load() ? "true" : "false",
                      g_hasQuestHook.load() ? "true" : "false");
        SendHTTP(client, 200, "OK", json);
        return;
    }

    if (reqLine.rfind("GET /party", 0) == 0) {
        if (!g_hasPartyHook.load(std::memory_order_acquire)) {
            TryInstallPartyIATHook();
        }
        if (!g_hasPartyHook.load(std::memory_order_acquire)) {
            SendHTTP(client, 200, "OK", BuildSimplePartyJson(false, "plugin_unready"));
            return;
        }
        std::string snapshot;
        ULONGLONG lastCall = 0;
        EnterCriticalSection(&g_partyLock);
        snapshot = g_cachedPartyJson;
        lastCall = g_lastPartyCallMs;
        LeaveCriticalSection(&g_partyLock);

        ULONGLONG now = GetTickCount64();
        if (lastCall == 0 || (now >= lastCall && now - lastCall > kPartyStaleTimeoutMs) || snapshot.empty()) {
            SendHTTP(client, 200, "OK", BuildSimplePartyJson(true, "not_in_room"));
            return;
        }
        SendHTTP(client, 200, "OK", snapshot);
        return;
    }

    if (reqLine.rfind("POST /join", 0) == 0) {
        if (!g_hasHook.load(std::memory_order_acquire)) {
            TryInstallIATHook();
        }
        if (!g_hasQuestHook.load(std::memory_order_acquire)) {
            TryInstallQuestJoinHook();
        }
        std::string body = req.substr(headerEnd + 4, contentLen);
        std::string sid;
        if (!ExtractSessionID(body, sid)) {
            SendHTTP(client, 400, "Bad Request", "{\"ok\":false,\"error\":\"invalid session_id\"}");
            return;
        }
        bool isQuestMatch = ExtractJsonBoolField(body, "is_quest_match");
        std::string connStr;
        if (!ExtractJsonStringField(body, "connection_string", connStr)) {
            connStr.clear();
        }

        uintptr_t obj = 0, fn = 0;
        if (!g_hasHook.load(std::memory_order_acquire) || !ValidateCallbackObj(obj, fn)) {
            SendHTTP(client, 503, "Service Unavailable", "{\"ok\":false,\"error\":\"game callback not ready\"}");
            return;
        }

        if (!DispatchSessionJoinOnMainThread(sid, isQuestMatch, connStr)) {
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
        TryInstallQuestJoinHook();
        if (steamOK) {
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
    return DispatchSessionJoinOnMainThread(sessionId, false, "");
}

}  // extern "C"

BOOL APIENTRY DllMain(HMODULE hModule, DWORD reason, LPVOID lpvReserved) {
    if (reason == DLL_PROCESS_ATTACH) {
        DisableThreadLibraryCalls(hModule);
        InitializeCriticalSection(&g_lock);
        g_lockInit = true;
        InitializeCriticalSection(&g_partyLock);
        g_partyLockInit = true;
        g_doneEvent = CreateEventW(nullptr, TRUE, FALSE, nullptr);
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
            if (g_doneEvent) {
                CloseHandle(g_doneEvent);
                g_doneEvent = nullptr;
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
