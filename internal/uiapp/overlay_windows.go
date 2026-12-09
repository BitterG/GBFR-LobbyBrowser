//go:build windows

package uiapp

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	dwmapi                    = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")

	user32Overlay       = windows.NewLazySystemDLL("user32.dll")
	procGetCursorPos    = user32Overlay.NewProc("GetCursorPos")
	procGetWindowRect   = user32Overlay.NewProc("GetWindowRect")
	procGetDpiForWindow = user32Overlay.NewProc("GetDpiForWindow")
	procSetWindowPos    = user32Overlay.NewProc("SetWindowPos")
)

const (
	dwmwaNCRenderingPolicy      = 2
	dwmwaWindowCornerPreference = 33
	dwmwaBorderColor            = 34
	dwmwaCaptionColor           = 35

	dwmncrpDisabled  = 1
	dwmwcpDoNotRound = 1
	dwmColorNone     = 0xFFFFFFFE

	swpNoMove     = 0x0002
	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010
)

type winPoint struct {
	X, Y int32
}

type winRect struct {
	Left, Top, Right, Bottom int32
}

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

func overlayCaptureNativeAnchor(hwnd uintptr) overlayNativeAnchor {
	if hwnd == 0 {
		return overlayNativeAnchor{}
	}
	var pt winPoint
	r1, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if r1 == 0 {
		return overlayNativeAnchor{}
	}
	var rc winRect
	r2, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	if r2 == 0 || rc.Right <= rc.Left || rc.Bottom <= rc.Top {
		return overlayNativeAnchor{}
	}
	dpi := uint32(96)
	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(hwnd); d >= 96 {
			dpi = uint32(d)
		}
	}
	return overlayNativeAnchor{
		valid:   true,
		cursorX: pt.X,
		cursorY: pt.Y,
		left:    rc.Left,
		top:     rc.Top,
		right:   rc.Right,
		bottom:  rc.Bottom,
		scale:   float64(dpi) / 96.0,
	}
}

func overlaySampleNativeCursor() (int32, int32, bool) {
	var pt winPoint
	r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if r == 0 {
		return 0, 0, false
	}
	return pt.X, pt.Y, true
}

func overlayApplyNativeRect(hwnd uintptr, x, y, w, h int32, moveOrigin bool) {
	if hwnd == 0 || w <= 0 || h <= 0 {
		return
	}
	flags := uintptr(swpNoZOrder | swpNoActivate)
	if !moveOrigin {
		flags |= swpNoMove
	}
	_, _, _ = procSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), flags)
}
