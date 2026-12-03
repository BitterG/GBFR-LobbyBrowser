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

struct GameRichPresenceJoinRequested_t {
    uint64_t steamIDFriend;
    char connect[256];
};

using JoinCallbackFn = void(__fastcall*)(void*, const GameRichPresenceJoinRequested_t*);

constexpr uint32_t kJoinCallbackID = 0x151;
constexpr uint16_t kBridgePort = 28810;
constexpr DWORD kErrDeviceNotConnected = 1167;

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

CRITICAL_SECTION g_lock;
bool g_lockInit = false;
std::atomic<bool> g_hasHook{false};
std::atomic<bool> g_hasPending{false};
std::atomic<bool> g_stopping{false};

std::string g_pendingSession;
HANDLE g_doneEvent = nullptr;
bool g_lastDispatchOK = false;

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

bool ResolveTargets() {
    uintptr_t base = reinterpret_cast<uintptr_t>(GetModuleHandleW(nullptr));
    if (!base) return false;

    const auto* dos = reinterpret_cast<const IMAGE_DOS_HEADER*>(base);
    if (dos->e_magic != IMAGE_DOS_SIGNATURE) return false;
    const auto* nt = reinterpret_cast<const IMAGE_NT_HEADERS64*>(base + dos->e_lfanew);
    if (nt->Signature != IMAGE_NT_SIGNATURE) return false;

    const auto& impDir = nt->OptionalHeader.DataDirectory[IMAGE_DIRECTORY_ENTRY_IMPORT];
    if (impDir.VirtualAddress == 0) return false;

    void** iatSlot = nullptr;
    const auto* desc = reinterpret_cast<const IMAGE_IMPORT_DESCRIPTOR*>(base + impDir.VirtualAddress);
    while (desc->Name != 0) {
        uintptr_t origFirst = desc->OriginalFirstThunk ? desc->OriginalFirstThunk : desc->FirstThunk;
        const auto* thunk = reinterpret_cast<const IMAGE_THUNK_DATA64*>(base + origFirst);
        auto* iat = reinterpret_cast<void**>(base + desc->FirstThunk);
        for (size_t i = 0; thunk[i].u1.AddressOfData != 0; ++i) {
            if ((thunk[i].u1.Ordinal & IMAGE_ORDINAL_FLAG64) == 0) {
                const auto* ibn = reinterpret_cast<const IMAGE_IMPORT_BY_NAME*>(base + thunk[i].u1.AddressOfData);
                if (std::strcmp(reinterpret_cast<const char*>(ibn->Name), "SteamAPI_RunCallbacks") == 0) {
                    iatSlot = &iat[i];
                    break;
                }
            }
        }
        if (iatSlot) break;
        ++desc;
    }
    if (!iatSlot) return false;

    const IMAGE_SECTION_HEADER* sec = IMAGE_FIRST_SECTION(nt);
    const IMAGE_SECTION_HEADER* textSec = nullptr;
    for (WORD i = 0; i < nt->FileHeader.NumberOfSections; ++i) {
        if (std::strncmp(reinterpret_cast<const char*>(sec[i].Name), ".text", 5) == 0) {
            textSec = &sec[i];
            break;
        }
    }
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
    if (!IsReadableRange(g_iatRunCallbacks, sizeof(void*)) || *g_iatRunCallbacks == nullptr) {
        return false;
    }
    if (*g_iatRunCallbacks == reinterpret_cast<void*>(&HookedRunCallbacks)) {
        g_hasHook.store(true, std::memory_order_release);
        return true;
    }
    DWORD oldProt = 0;
    if (!VirtualProtect(g_iatRunCallbacks, sizeof(void*), PAGE_READWRITE, &oldProt)) {
        return false;
    }
    g_origRunCallbacks = reinterpret_cast<RunCallbacksFn>(*g_iatRunCallbacks);
    *g_iatRunCallbacks = reinterpret_cast<void*>(&HookedRunCallbacks);
    DWORD unused = 0;
    VirtualProtect(g_iatRunCallbacks, sizeof(void*), oldProt, &unused);
    g_hasHook.store(true, std::memory_order_release);
    return true;
}

void RemoveIATHook() {
    if (!g_hasHook.load(std::memory_order_acquire) || !g_iatRunCallbacks || !g_origRunCallbacks) {
        return;
    }
    DWORD oldProt = 0;
    if (VirtualProtect(g_iatRunCallbacks, sizeof(void*), PAGE_READWRITE, &oldProt)) {
        *g_iatRunCallbacks = reinterpret_cast<void*>(g_origRunCallbacks);
        DWORD unused = 0;
        VirtualProtect(g_iatRunCallbacks, sizeof(void*), oldProt, &unused);
    }
    g_hasHook.store(false, std::memory_order_release);
}

bool ExtractSessionID(const std::string& body, std::string& out) {
    size_t keyPos = body.find("\"session_id\"");
    if (keyPos == std::string::npos) return false;
    size_t colonPos = body.find(':', keyPos + 12);
    if (colonPos == std::string::npos) return false;
    size_t q1 = body.find('"', colonPos + 1);
    if (q1 == std::string::npos) return false;
    size_t q2 = body.find('"', q1 + 1);
    if (q2 == std::string::npos || q2 <= q1 + 1) return false;
    out = body.substr(q1 + 1, q2 - q1 - 1);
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
        uintptr_t obj = 0, fn = 0;
        bool ready = ValidateCallbackObj(obj, fn);
        char json[128];
        std::snprintf(json, sizeof(json),
                      "{\"ok\":true,\"ready\":%s,\"cb_id\":%u,\"has_hook\":%s}",
                      ready ? "true" : "false",
                      kJoinCallbackID,
                      g_hasHook.load() ? "true" : "false");
        SendHTTP(client, 200, "OK", json);
        return;
    }

    if (reqLine.rfind("POST /join", 0) == 0) {
        if (!g_hasHook.load(std::memory_order_acquire)) {
            TryInstallIATHook();
        }
        std::string body = req.substr(headerEnd + 4, contentLen);
        std::string sid;
        if (!ExtractSessionID(body, sid)) {
            SendHTTP(client, 400, "Bad Request", "{\"ok\":false,\"error\":\"invalid session_id\"}");
            return;
        }
        uintptr_t obj = 0, fn = 0;
        if (!g_hasHook.load(std::memory_order_acquire) || !ValidateCallbackObj(obj, fn)) {
            SendHTTP(client, 503, "Service Unavailable", "{\"ok\":false,\"error\":\"game callback not ready\"}");
            return;
        }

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

        if (!ok) {
            SendHTTP(client, 503, "Service Unavailable", "{\"ok\":false,\"error\":\"main thread dispatch timed out or callback unready\"}");
            return;
        }
        SendHTTP(client, 200, "OK", std::string("{\"ok\":true,\"session_id\":\"") + sid + "\"}");
        return;
    }

    SendHTTP(client, 404, "Not Found", "{\"ok\":false,\"error\":\"not found\"}");
}

DWORD WINAPI WorkerThreadProc(LPVOID) {
    // Poll safely outside DllMain loader lock until IAT is populated, then install hook.
    for (int i = 0; i < 300 && !g_stopping.load(std::memory_order_acquire); ++i) {
        if (TryInstallIATHook()) {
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
    EnterCriticalSection(&g_lock);
    if (g_doneEvent) ResetEvent(g_doneEvent);
    g_lastDispatchOK = false;
    g_pendingSession = sessionId;
    g_hasPending.store(true, std::memory_order_release);
    LeaveCriticalSection(&g_lock);

    DWORD waitRes = g_doneEvent ? WaitForSingleObject(g_doneEvent, 600) : WAIT_TIMEOUT;
    if (waitRes != WAIT_OBJECT_0) return false;

    EnterCriticalSection(&g_lock);
    bool ok = g_lastDispatchOK;
    LeaveCriticalSection(&g_lock);
    return ok;
}

}  // extern "C"

BOOL APIENTRY DllMain(HMODULE hModule, DWORD reason, LPVOID lpvReserved) {
    if (reason == DLL_PROCESS_ATTACH) {
        DisableThreadLibraryCalls(hModule);
        InitializeCriticalSection(&g_lock);
        g_lockInit = true;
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
            if (g_lockInit) {
                DeleteCriticalSection(&g_lock);
                g_lockInit = false;
            }
        }
    }
    return TRUE;
}
