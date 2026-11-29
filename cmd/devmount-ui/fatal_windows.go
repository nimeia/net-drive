//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32DLL       = windows.NewLazySystemDLL("user32.dll")
	messageBoxWProc = user32DLL.NewProc("MessageBoxW")
)

func showFatalError(err error) {
	message := fmt.Sprintf("Developer Mount 无法启动。\n\n%v\n\n诊断信息已写入本地日志。", err)
	writeStartupError(err)
	titlePtr, _ := windows.UTF16PtrFromString("Developer Mount")
	messagePtr, _ := windows.UTF16PtrFromString(message)
	const mbIconError = 0x00000010
	_, _, _ = messageBoxWProc.Call(
		0,
		uintptr(unsafe.Pointer(messagePtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		mbIconError,
	)
}

func writeStartupError(err error) {
	root, rootErr := os.UserConfigDir()
	if rootErr != nil || root == "" {
		return
	}
	path := filepath.Join(root, "DeveloperMount", "startup-errors.log")
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	file, fileErr := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if fileErr != nil {
		return
	}
	defer file.Close()
	_, _ = fmt.Fprintf(file, "%s %v\n", time.Now().Format(time.RFC3339), err)
}
