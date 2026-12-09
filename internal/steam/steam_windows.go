//go:build windows

package steam

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// AppID is Granblue Fantasy: Relink's Steam Application ID.
const AppID = 881020

// GameExeName is the GBFR Windows executable filename.
const GameExeName = "granblue_fantasy_relink.exe"

var (
	libPathRe       = regexp.MustCompile(`"path"\s*"([^"]+)"`)
	appInstallDirRe = regexp.MustCompile(`"installdir"\s*"([^"]+)"`)
)

func fileExists(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// RunningGameProcess locates a running granblue_fantasy_relink.exe process and
// resolves its full executable path when accessible.
func RunningGameProcess() (uint32, string) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, ""
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return 0, ""
	}
	for {
		name := windows.UTF16ToString(pe.ExeFile[:])
		if strings.EqualFold(name, GameExeName) {
			pid := pe.ProcessID
			var exePath string
			if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil {
				buf := make([]uint16, 1024)
				size := uint32(len(buf))
				if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err == nil && size > 0 {
					exePath = filepath.Clean(windows.UTF16ToString(buf[:size]))
				}
				_ = windows.CloseHandle(h)
			}
			return pid, exePath
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return 0, ""
}

func steamLibraryRoots() []string {
	var roots []string
	addRoot := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		clean := filepath.Clean(strings.ReplaceAll(raw, `\\`, `\`))
		roots = append(roots, clean)
		vdf := filepath.Join(clean, "steamapps", "libraryfolders.vdf")
		if rawVdf, err := os.ReadFile(vdf); err == nil {
			for _, m := range libPathRe.FindAllStringSubmatch(string(rawVdf), -1) {
				p := strings.ReplaceAll(m[1], `\\`, `\`)
				roots = append(roots, filepath.Clean(p))
			}
		}
	}

	regQueries := []struct {
		root registry.Key
		path string
		val  string
	}{
		{registry.CURRENT_USER, `Software\Valve\Steam`, "SteamPath"},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Valve\Steam`, "InstallPath"},
		{registry.LOCAL_MACHINE, `SOFTWARE\Valve\Steam`, "InstallPath"},
	}
	for _, q := range regQueries {
		if k, err := registry.OpenKey(q.root, q.path, registry.QUERY_VALUE); err == nil {
			if p, _, err := k.GetStringValue(q.val); err == nil && p != "" {
				addRoot(p)
			}
			_ = k.Close()
		}
	}

	seen := make(map[string]struct{}, len(roots))
	dedup := roots[:0]
	for _, r := range roots {
		lc := strings.ToLower(r)
		if _, ok := seen[lc]; ok {
			continue
		}
		seen[lc] = struct{}{}
		dedup = append(dedup, r)
	}
	return dedup
}

func candidateGameDirs() []string {
	var dirs []string
	addDir := func(d string) {
		d = strings.TrimSpace(d)
		if d != "" {
			dirs = append(dirs, filepath.Clean(d))
		}
	}

	if _, exePath := RunningGameProcess(); exePath != "" {
		addDir(filepath.Dir(exePath))
	}
	if override := strings.TrimSpace(os.Getenv("GBFR_GAME_DIR")); override != "" {
		addDir(override)
	}
	if override := strings.TrimSpace(os.Getenv("GBFR_STEAM_API")); override != "" {
		addDir(filepath.Dir(override))
	}
	if exe, err := os.Executable(); err == nil {
		addDir(filepath.Dir(exe))
	}

	for _, lib := range steamLibraryRoots() {
		manifest := filepath.Join(lib, "steamapps", fmt.Sprintf("appmanifest_%d.acf", AppID))
		if raw, err := os.ReadFile(manifest); err == nil {
			if m := appInstallDirRe.FindStringSubmatch(string(raw)); len(m) > 1 && strings.TrimSpace(m[1]) != "" {
				addDir(filepath.Join(lib, "steamapps", "common", strings.TrimSpace(m[1])))
			}
		}
		addDir(filepath.Join(lib, "steamapps", "common", "Granblue Fantasy Relink"))
	}

	for drv := byte('C'); drv <= byte('Z'); drv++ {
		d := string(drv)
		addDir(fmt.Sprintf(`%s:\Steam\steamapps\common\Granblue Fantasy Relink`, d))
		addDir(fmt.Sprintf(`%s:\SteamLibrary\steamapps\common\Granblue Fantasy Relink`, d))
		addDir(fmt.Sprintf(`%s:\Program Files (x86)\Steam\steamapps\common\Granblue Fantasy Relink`, d))
		addDir(fmt.Sprintf(`%s:\Games\Granblue Fantasy Relink`, d))
	}

	seen := make(map[string]struct{}, len(dirs))
	out := dirs[:0]
	for _, d := range dirs {
		lc := strings.ToLower(d)
		if _, ok := seen[lc]; ok {
			continue
		}
		seen[lc] = struct{}{}
		out = append(out, d)
	}
	return out
}

// FindGameDir locates the installed Granblue Fantasy: Relink directory verified
// by the presence of granblue_fantasy_relink.exe.
func FindGameDir() (string, error) {
	for _, dir := range candidateGameDirs() {
		if fileExists(filepath.Join(dir, GameExeName)) {
			return dir, nil
		}
	}
	return "", errors.New("未找到《碧蓝幻想 Relink》游戏安装目录")
}

// FindSteamAPI locates steam_api64.dll from GBFR_STEAM_API, next to the current
// executable, the detected game directory, Steam libraries, or common drive paths.
func FindSteamAPI() (string, error) {
	if override := strings.TrimSpace(os.Getenv("GBFR_STEAM_API")); override != "" {
		if fileExists(override) {
			return override, nil
		}
	}

	var candidates []string
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "steam_api64.dll"))
	}
	if gameDir, err := FindGameDir(); err == nil {
		candidates = append(candidates, filepath.Join(gameDir, "steam_api64.dll"))
	}
	for _, dir := range candidateGameDirs() {
		candidates = append(candidates, filepath.Join(dir, "steam_api64.dll"))
	}

	seen := make(map[string]struct{}, len(candidates))
	for _, c := range candidates {
		lc := strings.ToLower(c)
		if _, ok := seen[lc]; ok {
			continue
		}
		seen[lc] = struct{}{}
		if fileExists(c) {
			return c, nil
		}
	}
	return "", errors.New("未找到 steam_api64.dll：请确认已安装《碧蓝幻想 Relink》，或设置环境变量 GBFR_STEAM_API 指向该 DLL")
}

// Client wraps pure-Go syscall bindings to steam_api64.dll for AppID 881020.
type Client struct {
	mu           sync.Mutex
	dll          *windows.DLL
	userPtr      uintptr
	ticketHandle uint32
	steamID      uint64
	dllPath      string
	inited       bool

	procInit               *windows.Proc
	procInitFlat           *windows.Proc
	procShutdown           *windows.Proc
	procSteamUser          *windows.Proc
	procGetSteamID         *windows.Proc
	procGetAuthTicket      *windows.Proc
	procCancelAuthTicket   *windows.Proc
}

// NewClient creates an uninitialized Steam client wrapper.
func NewClient() *Client {
	return &Client{}
}

// Init loads steam_api64.dll, initializes the Steamworks API for AppID 881020,
// and resolves the current user's ISteamUser interface and SteamID64.
func (c *Client) Init() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inited {
		return nil
	}

	dllPath, err := FindSteamAPI()
	if err != nil {
		return err
	}
	c.dllPath = dllPath

	_ = os.Setenv("SteamAppId", "881020")
	_ = os.Setenv("SteamGameId", "881020")
	_ = windows.SetDllDirectory(filepath.Dir(dllPath))

	dll, err := windows.LoadDLL(dllPath)
	if err != nil {
		return fmt.Errorf("加载 steam_api64.dll 失败: %w", err)
	}
	c.dll = dll

	c.procShutdown, err = dll.FindProc("SteamAPI_Shutdown")
	if err != nil {
		return fmt.Errorf("缺少 SteamAPI_Shutdown: %w", err)
	}
	c.procInit, _ = dll.FindProc("SteamAPI_Init")
	c.procInitFlat, _ = dll.FindProc("SteamAPI_InitFlat")

	for _, name := range []string{"SteamAPI_SteamUser_v023", "SteamAPI_SteamUser_v022", "SteamAPI_SteamUser_v021", "SteamAPI_SteamUser_v020"} {
		if p, ferr := dll.FindProc(name); ferr == nil {
			c.procSteamUser = p
			break
		}
	}
	if c.procSteamUser == nil {
		return errors.New("steam_api64.dll 中未找到 SteamAPI_SteamUser_v02x")
	}

	c.procGetSteamID, err = dll.FindProc("SteamAPI_ISteamUser_GetSteamID")
	if err != nil {
		return fmt.Errorf("缺少 SteamAPI_ISteamUser_GetSteamID: %w", err)
	}
	c.procGetAuthTicket, err = dll.FindProc("SteamAPI_ISteamUser_GetAuthSessionTicket")
	if err != nil {
		return fmt.Errorf("缺少 SteamAPI_ISteamUser_GetAuthSessionTicket: %w", err)
	}
	c.procCancelAuthTicket, _ = dll.FindProc("SteamAPI_ISteamUser_CancelAuthTicket")

	initOK := false
	if c.procInit != nil {
		r1, _, _ := c.procInit.Call()
		// SteamAPI_Init returns a C bool (1 byte in AL); check byte(r1) != 0.
		initOK = byte(r1) != 0
	} else if c.procInitFlat != nil {
		errBuf := make([]byte, 1024)
		r1, _, _ := c.procInitFlat.Call(uintptr(unsafe.Pointer(&errBuf[0])))
		if int32(r1) == 0 {
			initOK = true
		} else {
			msg := windows.BytePtrToString(&errBuf[0])
			return fmt.Errorf("SteamAPI_InitFlat 失败 (rc=%d: %s)，请确认 Steam 客户端已启动并登录", int32(r1), msg)
		}
	} else {
		return errors.New("steam_api64.dll 中未找到 SteamAPI_Init 或 SteamAPI_InitFlat")
	}

	if !initOK {
		return errors.New("SteamAPI_Init 失败：请确认 Steam 客户端已启动并登录，且账号拥有《碧蓝幻想 Relink》")
	}

	userPtr, _, _ := c.procSteamUser.Call()
	if userPtr == 0 {
		_, _, _ = c.procShutdown.Call()
		return errors.New("获取 ISteamUser 接口指针失败")
	}
	c.userPtr = userPtr

	sid, _, _ := c.procGetSteamID.Call(c.userPtr)
	c.steamID = uint64(sid)
	c.inited = true
	return nil
}

// SteamID returns the logged-in user's 64-bit SteamID.
func (c *Client) SteamID() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.steamID
}

// DLLPath returns the resolved steam_api64.dll path.
func (c *Client) DLLPath() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dllPath
}

// GetAuthSessionTicket requests a Steam session ticket for PlayFab LoginWithSteam
// and returns it encoded as uppercase hex.
func (c *Client) GetAuthSessionTicket() (string, error) {
	if err := c.Init(); err != nil {
		return "", err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.ticketHandle != 0 && c.procCancelAuthTicket != nil {
		_, _, _ = c.procCancelAuthTicket.Call(c.userPtr, uintptr(c.ticketHandle))
		c.ticketHandle = 0
	}

	buf := make([]byte, 4096)
	var ticketLen uint32
	r1, _, _ := c.procGetAuthTicket.Call(
		c.userPtr,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&ticketLen)),
		0,
	)
	handle := uint32(r1)
	if handle == 0 || ticketLen == 0 || int(ticketLen) > len(buf) {
		return "", errors.New("获取 Steam AuthSessionTicket 失败，请确认 Steam 在线")
	}
	c.ticketHandle = handle
	return strings.ToUpper(hex.EncodeToString(buf[:ticketLen])), nil
}

// Shutdown cancels any active auth ticket and shuts down SteamAPI.
func (c *Client) Shutdown() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.inited {
		return
	}
	if c.ticketHandle != 0 && c.procCancelAuthTicket != nil {
		_, _, _ = c.procCancelAuthTicket.Call(c.userPtr, uintptr(c.ticketHandle))
		c.ticketHandle = 0
	}
	if c.procShutdown != nil {
		_, _, _ = c.procShutdown.Call()
	}
	c.inited = false
}

var (
	shell32           = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW = shell32.NewProc("ShellExecuteW")
)

// OpenURL launches a steam:// or https:// URL via Windows ShellExecuteW.
func OpenURL(rawURL string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(rawURL)
	if err != nil {
		return err
	}
	r1, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(target)),
		0,
		0,
		windows.SW_SHOWNORMAL,
	)
	if r1 <= 32 {
		return fmt.Errorf("ShellExecuteW 失败 (code=%d): %v", r1, callErr)
	}
	return nil
}
