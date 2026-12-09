//go:build windows

package gamejoin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"gbfr-lobby-browser/internal/steam"
)

var (
	kernel32Boot           = windows.NewLazySystemDLL("kernel32.dll")
	procVirtualAllocEx     = kernel32Boot.NewProc("VirtualAllocEx")
	procVirtualFreeEx      = kernel32Boot.NewProc("VirtualFreeEx")
	procCreateRemoteThread = kernel32Boot.NewProc("CreateRemoteThread")
	procLoadLibraryW       = kernel32Boot.NewProc("LoadLibraryW")
)

// PredeployBridgeDLL locates the installed GBFR directory and ensures xinput9_1_0.dll
// is deployed/updated so future game launches automatically load the companion bridge.
func (c *Client) PredeployBridgeDLL() {
	if len(c.embeddedDLL) == 0 {
		return
	}
	gameDir, err := steam.FindGameDir()
	if err != nil || gameDir == "" {
		return
	}
	_ = DeployProxyDLL(gameDir, c.embeddedDLL)
}

func inspectGameModules(pid uint32) (hasSteamAPI bool, hasOurBridge bool, mainExePath string, err error) {
	var snap windows.Handle
	for attempt := 0; attempt < 3; attempt++ {
		snap, err = windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPMODULE|windows.TH32CS_SNAPMODULE32, pid)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_BAD_LENGTH) {
			return false, false, "", err
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err != nil {
		return false, false, "", err
	}
	defer windows.CloseHandle(snap)

	var me windows.ModuleEntry32
	me.Size = uint32(unsafe.Sizeof(me))
	if err := windows.Module32First(snap, &me); err != nil {
		return false, false, "", err
	}
	for {
		modName := strings.ToLower(windows.UTF16ToString(me.Module[:]))
		modPath := windows.UTF16ToString(me.ExePath[:])
		switch {
		case modName == steam.GameExeName:
			mainExePath = modPath
		case modName == "steam_api64.dll":
			hasSteamAPI = true
		case strings.HasPrefix(modName, "gbfr_join_bridge"):
			hasOurBridge = true
		case modName == "xinput9_1_0.dll":
			if !isSystemXInputPath(modPath) {
				hasOurBridge = true
			}
		}
		if err := windows.Module32Next(snap, &me); err != nil {
			break
		}
	}
	return hasSteamAPI, hasOurBridge, mainExePath, nil
}

func injectDLLLoadLibraryW(pid uint32, dllPath string) error {
	if pid == 0 || strings.TrimSpace(dllPath) == "" {
		return errors.New("invalid injection target")
	}
	absPath, err := filepath.Abs(dllPath)
	if err != nil {
		return err
	}
	u16, err := windows.UTF16FromString(absPath)
	if err != nil {
		return err
	}

	access := uint32(windows.PROCESS_CREATE_THREAD |
		windows.PROCESS_QUERY_INFORMATION |
		windows.PROCESS_VM_OPERATION |
		windows.PROCESS_VM_WRITE |
		windows.PROCESS_VM_READ)
	hProc, err := windows.OpenProcess(access, false, pid)
	if err != nil {
		return fmt.Errorf("OpenProcess(%d): %w", pid, err)
	}
	defer windows.CloseHandle(hProc)

	var isWow64 bool
	if err := windows.IsWow64Process(hProc, &isWow64); err == nil && isWow64 {
		return errors.New("refusing to inject 64-bit bridge into 32-bit process")
	}

	sizeBytes := uintptr(len(u16) * 2)
	remoteBuf, _, allocErr := procVirtualAllocEx.Call(
		uintptr(hProc),
		0,
		sizeBytes,
		windows.MEM_COMMIT|windows.MEM_RESERVE,
		windows.PAGE_READWRITE,
	)
	if remoteBuf == 0 {
		return fmt.Errorf("VirtualAllocEx: %w", allocErr)
	}

	var written uintptr
	if err := windows.WriteProcessMemory(hProc, remoteBuf, (*byte)(unsafe.Pointer(&u16[0])), sizeBytes, &written); err != nil {
		_, _, _ = procVirtualFreeEx.Call(uintptr(hProc), remoteBuf, 0, windows.MEM_RELEASE)
		return fmt.Errorf("WriteProcessMemory: %w", err)
	}

	loadLibAddr := procLoadLibraryW.Addr()
	if loadLibAddr == 0 {
		_, _, _ = procVirtualFreeEx.Call(uintptr(hProc), remoteBuf, 0, windows.MEM_RELEASE)
		return errors.New("LoadLibraryW not resolved")
	}

	hThread, _, threadErr := procCreateRemoteThread.Call(
		uintptr(hProc),
		0,
		0,
		loadLibAddr,
		remoteBuf,
		0,
		0,
	)
	if hThread == 0 {
		_, _, _ = procVirtualFreeEx.Call(uintptr(hProc), remoteBuf, 0, windows.MEM_RELEASE)
		return fmt.Errorf("CreateRemoteThread: %w", threadErr)
	}
	defer windows.CloseHandle(windows.Handle(hThread))

	// Only free remoteBuf after LoadLibraryW finishes reading the path string.
	if waitRes, _ := windows.WaitForSingleObject(windows.Handle(hThread), 5000); waitRes == windows.WAIT_OBJECT_0 {
		_, _, _ = procVirtualFreeEx.Call(uintptr(hProc), remoteBuf, 0, windows.MEM_RELEASE)
	}
	return nil
}

func (c *Client) pollBridgeReady(attempts int, interval time.Duration) bool {
	for i := 0; i < attempts; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		st, err := c.checkHealthOnce(ctx)
		cancel()
		if err == nil && st != nil && st.OK {
			return true
		}
		if i+1 < attempts {
			time.Sleep(interval)
		}
	}
	return false
}

// defaultEnsureLiveBridge ensures xinput9_1_0.dll is deployed to the game directory and,
// if granblue_fantasy_relink.exe is already running without our bridge loaded, dynamically
// loads the embedded companion DLL via LoadLibraryW so direct join & overlay work immediately.
func (c *Client) defaultEnsureLiveBridge() bool {
	c.bootMu.Lock()
	defer c.bootMu.Unlock()

	// Fast re-check in case another goroutine finished bootstrapping just before we acquired bootMu.
	quickCtx, quickCancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	st, err := c.checkHealthOnce(quickCtx)
	quickCancel()
	if err == nil && st != nil && st.OK {
		return true
	}

	if len(c.embeddedDLL) == 0 {
		return false
	}

	pid, exePath := steam.RunningGameProcess()
	if pid == 0 {
		c.PredeployBridgeDLL()
		return false
	}

	if exePath != "" {
		_ = DeployProxyDLL(filepath.Dir(exePath), c.embeddedDLL)
	}

	hasSteamAPI, hasOurBridge, modExePath, modErr := inspectGameModules(pid)
	if exePath == "" && modExePath != "" {
		_ = DeployProxyDLL(filepath.Dir(modExePath), c.embeddedDLL)
	}
	if modErr != nil || !hasSteamAPI {
		// Game process is still in early loader startup; do not mark attemptedPID so a subsequent poll retries.
		return false
	}
	if hasOurBridge {
		// Bridge module is already loaded in the process; wait briefly for its worker thread to bind port 28810.
		return c.pollBridgeReady(10, 120*time.Millisecond)
	}
	if c.attemptedPID == pid {
		return false
	}
	c.attemptedPID = pid

	cacheRoot := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if cacheRoot == "" {
		cacheRoot = os.TempDir()
	}
	dllPath, err := StageRuntimeBridgeDLL(cacheRoot, c.embeddedDLL, c.embeddedBuild)
	if err != nil {
		return false
	}
	if err := injectDLLLoadLibraryW(pid, dllPath); err != nil {
		return false
	}
	return c.pollBridgeReady(20, 120*time.Millisecond)
}
