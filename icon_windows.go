//go:build windows

package main

import (
	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

var (
	kernel32IconDLL      = windows.NewLazySystemDLL("kernel32.dll")
	user32IconDLL        = windows.NewLazySystemDLL("user32.dll")
	procGetModuleHandleW = kernel32IconDLL.NewProc("GetModuleHandleW")
	procGetSystemMetrics = user32IconDLL.NewProc("GetSystemMetrics")
	procLoadImageW       = user32IconDLL.NewProc("LoadImageW")
	procSendMessageW     = user32IconDLL.NewProc("SendMessageW")
)

const (
	appIconResourceID = 1
	imageIcon         = 1
	lrDefaultColor    = 0x0000
	lrShared          = 0x8000

	smCxIcon   = 11
	smCyIcon   = 12
	smCxSmIcon = 49
	smCySmIcon = 50

	wmSetIcon = 0x0080
	iconSmall = 0
	iconBig   = 1
)

// applyWindowIcon binds DPI-exact small (titlebar) and big (taskbar/Alt-Tab)
// HICON handles from embedded resource ID 1 onto the Win32 window HWND.
func applyWindowIcon(win *mygo.Window) {
	if win == nil {
		return
	}
	hwnd := win.NativeHandle()
	if hwnd == 0 {
		return
	}
	hInst, _, _ := procGetModuleHandleW.Call(0)
	if hInst == 0 {
		return
	}

	cxBig, _, _ := procGetSystemMetrics.Call(smCxIcon)
	cyBig, _, _ := procGetSystemMetrics.Call(smCyIcon)
	if hBig, _, _ := procLoadImageW.Call(hInst, appIconResourceID, imageIcon, cxBig, cyBig, lrDefaultColor|lrShared); hBig != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hBig)
	}

	cxSm, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	cySm, _, _ := procGetSystemMetrics.Call(smCySmIcon)
	if hSm, _, _ := procLoadImageW.Call(hInst, appIconResourceID, imageIcon, cxSm, cySm, lrDefaultColor|lrShared); hSm != 0 {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hSm)
	}
}
