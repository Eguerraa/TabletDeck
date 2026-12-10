//go:build windows

package main

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
)

// WebView2 and the window messages all live on the thread that created them.
func init() { runtime.LockOSThread() }

func newView(title string, width, height int) view {
	// The browser profile goes in the user's local app data: the install folder under
	// Program Files isn't writable.
	base, _ := os.UserCacheDir() // %LOCALAPPDATA%
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:  filepath.Join(base, "TabletDeck", "WebView2"),
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title: title, Width: uint(width), Height: uint(height), IconId: 1, Center: true,
		},
	})
	if w == nil {
		messageBox("TabletDeck needs the Microsoft Edge WebView2 Runtime, which comes with Windows 11 and most Windows 10 PCs. "+
			"Install it from Microsoft's website (search for \"WebView2 Runtime\"), then open TabletDeck again.", "TabletDeck")
		os.Exit(1)
	}
	return w
}

func messageBox(text, caption string) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(caption)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x30) // MB_ICONWARNING
}
