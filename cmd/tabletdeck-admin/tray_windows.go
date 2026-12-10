//go:build windows

package main

import (
	"sync"
	"syscall"
	"unsafe"
)

// The notification area (tray) icon: a left click opens the window, a right click shows the
// menu. Closing the window hides it; Quit in the menu ends the app (the hub keeps running).

const (
	tagOpen  = 1
	tagPair  = 2
	tagStart = 3
	tagStop  = 4
	tagLog   = 5
	tagRole  = 6
	tagQuit  = 9
)

const hasTray = true

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procMessageBoxW            = user32.NewProc("MessageBoxW")
	procRegisterClassExW       = user32.NewProc("RegisterClassExW")
	procCreateWindowExW        = user32.NewProc("CreateWindowExW")
	procDefWindowProcW         = user32.NewProc("DefWindowProcW")
	procCallWindowProcW        = user32.NewProc("CallWindowProcW")
	procSetWindowLongPtrW      = user32.NewProc("SetWindowLongPtrW")
	procShowWindow             = user32.NewProc("ShowWindow")
	procSetForegroundWindow    = user32.NewProc("SetForegroundWindow")
	procCreatePopupMenu        = user32.NewProc("CreatePopupMenu")
	procAppendMenuW            = user32.NewProc("AppendMenuW")
	procTrackPopupMenu         = user32.NewProc("TrackPopupMenu")
	procDestroyMenu            = user32.NewProc("DestroyMenu")
	procGetCursorPos           = user32.NewProc("GetCursorPos")
	procPostMessageW           = user32.NewProc("PostMessageW")
	procLoadImageW             = user32.NewProc("LoadImageW")
	procLoadIconW              = user32.NewProc("LoadIconW")
	procGetSystemMetrics       = user32.NewProc("GetSystemMetrics")
	procRegisterWindowMessageW = user32.NewProc("RegisterWindowMessageW")
	procIsWindowVisible        = user32.NewProc("IsWindowVisible")
	procShellNotifyIconW       = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW       = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmClose       = 0x0010
	wmNull        = 0x0000
	wmLButtonUp   = 0x0202
	wmRButtonUp   = 0x0205
	wmContextMenu = 0x007B
	wmTrayIcon    = 0x8001 // WM_APP+1; go-webview2 uses WM_APP itself
	nimAdd        = 0
	nimModify     = 1
	nimDelete     = 2
	nifMessage    = 1
	nifIcon       = 2
	nifTip        = 4
	mfString      = 0x0
	mfGrayed      = 0x1
	mfSeparator   = 0x800
	tpmReturnCmd  = 0x100
	tpmRightBtn   = 0x2
	swHide        = 0
	swShow        = 5
	swRestore     = 9
)

type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

var tray struct {
	mu         sync.Mutex
	appWnd     uintptr // the webview window
	msgWnd     uintptr // hidden window that receives the icon's clicks
	oldProc    uintptr
	nid        notifyIconData
	status     string
	running    bool
	agent      bool
	handler    func(tag int)
	taskbarMsg uintptr // "TaskbarCreated": Explorer restarted, add the icon again
	trayProc   uintptr
	appWndProc uintptr
}

func utf16(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }

func setTip(s string) {
	u, _ := syscall.UTF16FromString(s)
	if len(u) > len(tray.nid.SzTip) {
		u = append(u[:len(tray.nid.SzTip)-1], 0)
	}
	tray.nid.SzTip = [128]uint16{}
	copy(tray.nid.SzTip[:], u)
}

func traySetup(window unsafe.Pointer, background bool, handler func(tag int)) {
	tray.appWnd = uintptr(window)
	tray.handler = handler
	hinst, _, _ := procGetModuleHandleW.Call(0)

	// Closing the window hides it; the app stays in the notification area.
	tray.appWndProc = syscall.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
		if msg == wmClose {
			procShowWindow.Call(hwnd, swHide)
			return 0
		}
		r, _, _ := procCallWindowProcW.Call(tray.oldProc, hwnd, msg, wp, lp)
		return r
	})
	gwlpWndProc := -4
	tray.oldProc, _, _ = procSetWindowLongPtrW.Call(tray.appWnd, uintptr(gwlpWndProc), tray.appWndProc)

	tray.taskbarMsg, _, _ = procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(utf16("TaskbarCreated"))))
	tray.trayProc = syscall.NewCallback(trayWndProc)
	cls := wndClassEx{LpfnWndProc: tray.trayProc, HInstance: hinst, LpszClassName: utf16("TabletDeckTray")}
	cls.CbSize = uint32(unsafe.Sizeof(cls))
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&cls)))
	// A hidden top-level window rather than a message-only one: message-only windows don't get
	// broadcasts, so "TaskbarCreated" (Explorer restarted) never arrived and the icon was gone
	// for good (#7). It's never shown, and WS_EX_TOOLWINDOW keeps it out of Alt+Tab.
	tray.msgWnd, _, _ = procCreateWindowExW.Call(0x80, uintptr(unsafe.Pointer(utf16("TabletDeckTray"))), 0, 0, 0, 0, 0, 0, 0, 0, hinst, 0)

	// The app icon from the .exe's resources (ID 1), at the small icon size; Windows' default otherwise.
	cx, _, _ := procGetSystemMetrics.Call(49) // SM_CXSMICON
	icon, _, _ := procLoadImageW.Call(hinst, 1, 1 /* IMAGE_ICON */, cx, cx, 0)
	if icon == 0 {
		icon, _, _ = procLoadIconW.Call(0, 32512) // IDI_APPLICATION
	}
	tray.nid = notifyIconData{HWnd: tray.msgWnd, UID: 1, UFlags: nifMessage | nifIcon | nifTip, UCallbackMessage: wmTrayIcon, HIcon: icon}
	tray.nid.CbSize = uint32(unsafe.Sizeof(tray.nid))
	tray.status = "TabletDeck"
	setTip(tray.status)
	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&tray.nid)))

	if background {
		procShowWindow.Call(tray.appWnd, swHide)
	}
}

func trayWndProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch {
	case msg == wmTrayIcon && (lp == wmLButtonUp):
		tray.handler(tagOpen)
		return 0
	case msg == wmTrayIcon && (lp == wmRButtonUp || lp == wmContextMenu):
		showMenu()
		return 0
	case msg == tray.taskbarMsg && msg != 0:
		tray.mu.Lock()
		procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&tray.nid)))
		tray.mu.Unlock()
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

func showMenu() {
	tray.mu.Lock()
	status, running, agent := tray.status, tray.running, tray.agent
	tray.mu.Unlock()
	what := "hub"
	if agent {
		what = "agent"
	}
	m, _, _ := procCreatePopupMenu.Call()
	add := func(flags uintptr, id int, text string) {
		procAppendMenuW.Call(m, flags, uintptr(id), uintptr(unsafe.Pointer(utf16(text))))
	}
	gray := func(off bool) uintptr {
		if off {
			return mfGrayed
		}
		return mfString
	}
	add(mfGrayed, 0, status)
	add(mfSeparator, 0, "")
	add(mfString, tagOpen, "Open TabletDeck")
	if !agent {
		add(mfString, tagPair, "Pair a device…")
	}
	add(mfSeparator, 0, "")
	add(gray(running), tagStart, "Start "+what)
	add(gray(!running), tagStop, "Stop "+what)
	add(mfString, tagLog, "Open "+what+" log")
	add(mfSeparator, 0, "")
	add(mfString, tagRole, "Hub or agent…")
	add(mfSeparator, 0, "")
	add(mfString, tagQuit, "Quit TabletDeck")

	var pt struct{ X, Y int32 }
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(tray.msgWnd) // so the menu closes when you click elsewhere
	cmd, _, _ := procTrackPopupMenu.Call(m, tpmReturnCmd|tpmRightBtn, uintptr(pt.X), uintptr(pt.Y), 0, tray.msgWnd, 0)
	procPostMessageW.Call(tray.msgWnd, wmNull, 0, 0)
	procDestroyMenu.Call(m)
	if cmd == tagQuit {
		procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&tray.nid)))
	}
	if cmd != 0 {
		tray.handler(int(cmd))
	}
}

func trayShowWindow() {
	if v, _, _ := procIsWindowVisible.Call(tray.appWnd); v == 0 {
		procShowWindow.Call(tray.appWnd, swShow)
	}
	procShowWindow.Call(tray.appWnd, swRestore)
	procSetForegroundWindow.Call(tray.appWnd)
}

func traySetStatus(text string, running bool) {
	tray.mu.Lock()
	defer tray.mu.Unlock()
	if tray.msgWnd == 0 || (text == tray.status && running == tray.running) {
		return
	}
	tray.status, tray.running = text, running
	setTip("TabletDeck · " + text)
	tray.nid.UFlags = nifTip
	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&tray.nid)))
	tray.nid.UFlags = nifMessage | nifIcon | nifTip
}

func traySetRole(agent bool) {
	tray.mu.Lock()
	tray.agent = agent
	tray.mu.Unlock()
}
