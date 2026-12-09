//go:build !windows

package uiapp

func suppressNativeOverlayFrame(_ uintptr) {}

func overlayCaptureNativeAnchor(_ uintptr) overlayNativeAnchor { return overlayNativeAnchor{} }

func overlaySampleNativeCursor() (int32, int32, bool) { return 0, 0, false }

func overlayApplyNativeRect(_ uintptr, _, _, _, _ int32, _ bool) {}
