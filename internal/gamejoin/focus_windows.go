//go:build windows

package gamejoin

import (
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const gameExeName = "granblue_fantasy_relink.exe"

var (
	user32                 = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows        = user32.NewProc("EnumWindows")
	procGetWindowThreadPID = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible    = user32.NewProc("IsWindowVisible")
	procIsIconic           = user32.NewProc("IsIconic")
	procShowWindow         = user32.NewProc("ShowWindow")
	procSetForegroundWin   = user32.NewProc("SetForegroundWindow")
)

type enumCtx struct {
	pid  uint32
	hwnd uintptr
}

var (
	enumMu     sync.Mutex
	enumTarget enumCtx
	enumCB     = syscall.NewCallback(func(hwnd uintptr, lparam uintptr) uintptr {
		var winPID uint32
		_, _, _ = procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&winPID)))
		if winPID != enumTarget.pid {
			return 1
		}
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		if vis == 0 {
			return 1
		}
		enumTarget.hwnd = hwnd
		return 0
	})
)

func findGamePID() uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return 0
	}
	for {
		name := windows.UTF16ToString(pe.ExeFile[:])
		if strings.EqualFold(name, gameExeName) {
			return pe.ProcessID
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return 0
}

// IsGameRunning reports whether granblue_fantasy_relink.exe is currently running.
func IsGameRunning() bool {
	return findGamePID() != 0
}

// FocusGameWindow finds the running GBFR window and brings it to the foreground.
// Returns true if the game process is running.
func FocusGameWindow() bool {
	pid := findGamePID()
	if pid == 0 {
		return false
	}

	enumMu.Lock()
	enumTarget = enumCtx{pid: pid}
	_, _, _ = procEnumWindows.Call(enumCB, 0)
	hwnd := enumTarget.hwnd
	enumMu.Unlock()

	if hwnd != 0 {
		iconic, _, _ := procIsIconic.Call(hwnd)
		if iconic != 0 {
			_, _, _ = procShowWindow.Call(hwnd, windows.SW_RESTORE)
		}
		_, _, _ = procSetForegroundWin.Call(hwnd)
	}
	return true
}
