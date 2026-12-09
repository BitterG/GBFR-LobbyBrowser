//go:build windows

package main

import (
	"io"
	"log"
	"os"
	"sync"

	"golang.org/x/sys/windows"
)

var (
	kernel32Console   = windows.NewLazySystemDLL("kernel32.dll")
	procAttachConsole = kernel32Console.NewProc("AttachConsole")
	consoleAttachOnce sync.Once
)

func stdHandleValid(stdHandle uint32) bool {
	h, err := windows.GetStdHandle(stdHandle)
	if err != nil || h == 0 || h == windows.InvalidHandle {
		return false
	}
	ft, err := windows.GetFileType(h)
	return err == nil && ft != windows.FILE_TYPE_UNKNOWN
}

// attachParentConsole attaches to the parent terminal when a -H=windowsgui binary
// is launched with CLI diagnostic flags (-probe, -bridge-check, -help).
func attachParentConsole() {
	consoleAttachOnce.Do(func() {
		if stdHandleValid(windows.STD_OUTPUT_HANDLE) && stdHandleValid(windows.STD_ERROR_HANDLE) {
			return
		}
		const attachParentProcess = ^uintptr(0) // (DWORD)-1
		r1, _, _ := procAttachConsole.Call(attachParentProcess)
		if r1 == 0 {
			return
		}
		conOut, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
		if err != nil {
			return
		}
		if !stdHandleValid(windows.STD_OUTPUT_HANDLE) {
			os.Stdout = conOut
		}
		if !stdHandleValid(windows.STD_ERROR_HANDLE) {
			os.Stderr = conOut
			log.SetOutput(conOut)
		}
	})
}

// silenceInvalidStdStreams routes log output to io.Discard when running as a
// GUI-subsystem binary without an attached console.
func silenceInvalidStdStreams() {
	if !stdHandleValid(windows.STD_ERROR_HANDLE) {
		log.SetOutput(io.Discard)
	}
}
