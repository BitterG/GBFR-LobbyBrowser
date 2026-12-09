//go:build windows

package uiapp

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	dwmapi                    = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	dwmwaNCRenderingPolicy      = 2
	dwmwaWindowCornerPreference = 33
	dwmwaBorderColor            = 34
	dwmwaCaptionColor           = 35

	dwmncrpDisabled  = 1
	dwmwcpDoNotRound = 1
	dwmColorNone     = 0xFFFFFFFE
)

// suppressNativeOverlayFrame disables any Windows 10/11 DWM non-client border,
// caption tint, or system rounded-frame outline around the frameless overlay HWND.
func suppressNativeOverlayFrame(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	if err := dwmapi.Load(); err != nil {
		return
	}
	ncDisabled := int32(dwmncrpDisabled)
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaNCRenderingPolicy, uintptr(unsafe.Pointer(&ncDisabled)), 4)

	doNotRound := int32(dwmwcpDoNotRound)
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&doNotRound)), 4)

	colorNone := uint32(dwmColorNone)
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaBorderColor, uintptr(unsafe.Pointer(&colorNone)), 4)
	_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaCaptionColor, uintptr(unsafe.Pointer(&colorNone)), 4)
}
