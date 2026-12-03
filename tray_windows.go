//go:build windows

package main

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/pkg/browser"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

const (
	wmAppTray       = 0x8000 + 1
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmCommand       = 0x0111
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString   = 0x00000000
	mfSeparator = 0x00000800
	mfChecked  = 0x00000008
	mfGrayed   = 0x00000001
	mfDisabled = 0x00000002

	tpmRightAlign  = 0x0008
	tpmBottomAlign = 0x0020

	cmdTrayStatus  = 1001
	cmdTrayShow    = 1002
	cmdTrayWebUI   = 1003
	cmdTrayPrivacy = 1004
	cmdTrayProbe   = 1005
	cmdTrayQuit    = 1006
)

var (
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW  = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW   = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow     = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW    = modUser32.NewProc("DefWindowProcW")
	procGetMessageW       = modUser32.NewProc("GetMessageW")
	procTranslateMessage  = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW  = modUser32.NewProc("DispatchMessageW")
	procPostMessageW      = modUser32.NewProc("PostMessageW")
	procPostQuitMessage   = modUser32.NewProc("PostQuitMessage")
	procLoadIconW         = modUser32.NewProc("LoadIconW")
	procCreatePopupMenu   = modUser32.NewProc("CreatePopupMenu")
	procDestroyMenu       = modUser32.NewProc("DestroyMenu")
	procAppendMenuW       = modUser32.NewProc("AppendMenuW")
	procGetCursorPos      = modUser32.NewProc("GetCursorPos")
	procSetForegroundWin  = modUser32.NewProc("SetForegroundWindow")
	procTrackPopupMenu    = modUser32.NewProc("TrackPopupMenu")
	procShellNotifyIconW  = modShell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW  = modKernel32.NewProc("GetModuleHandleW")
)

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     windows.Handle
	HIcon         windows.Handle
	HCursor       windows.Handle
	HbrBackground windows.Handle
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       windows.Handle
}

type winPoint struct {
	X int32
	Y int32
}

type winMsg struct {
	HWnd    windows.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             windows.Handle
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            windows.Handle
	SzTip            [128]uint16
}

var (
	trayMu   sync.Mutex
	trayHWND windows.Handle
	trayApp  *App
)

func (a *App) startTray() {
	if a == nil || a.ctx == nil {
		return
	}
	trayMu.Lock()
	if trayHWND != 0 {
		trayMu.Unlock()
		return
	}
	trayApp = a
	trayMu.Unlock()

	go runWin32Tray(a)
}

func (a *App) stopTray() {
	trayMu.Lock()
	hwnd := trayHWND
	trayMu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
	}
}

func runWin32Tray(a *App) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	className, _ := windows.UTF16PtrFromString("RelayTrayWindowClass")
	winTitle, _ := windows.UTF16PtrFromString("RelayTray")
	hInstRaw, _, _ := procGetModuleHandleW.Call(0)
	hInst := windows.Handle(hInstRaw)
	hIconRaw, _, _ := procLoadIconW.Call(0, 32512) // IDI_APPLICATION

	cb := syscall.NewCallback(func(hwnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
		switch msg {
		case wmAppTray:
			switch uint32(lParam) {
			case wmLButtonUp, wmLButtonDblClk:
				if a.ctx != nil {
					wailsruntime.WindowUnminimise(a.ctx)
					a.ShowWindow()
				}
			case wmRButtonUp:
				showWin32TrayMenu(hwnd, a)
			}
			return 0
		case wmCommand:
			handleTrayCommand(uint16(wParam&0xffff), a)
			return 0
		case wmClose:
			nid := notifyIconDataW{CbSize: uint32(unsafe.Sizeof(notifyIconDataW{})), HWnd: hwnd, UID: 1}
			_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
			_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
			return 0
		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
		ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
		return ret
	})

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   cb,
		HInstance:     hInst,
		HIcon:         windows.Handle(hIconRaw),
		LpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwndRaw, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(winTitle)),
		0, 0, 0, 0, 0, 0, 0,
		uintptr(hInst), 0,
	)
	if hwndRaw == 0 {
		return
	}
	hwnd := windows.Handle(hwndRaw)
	trayMu.Lock()
	trayHWND = hwnd
	trayMu.Unlock()

	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmAppTray
	nid.HIcon = windows.Handle(hIconRaw)
	tip, _ := windows.UTF16FromString("Relay — AI 网关与智能体治理台")
	copy(nid.SzTip[:], tip)
	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	trayMu.Lock()
	trayHWND = 0
	trayMu.Unlock()
}

func showWin32TrayMenu(hwnd windows.Handle, a *App) {
	menuRaw, _, _ := procCreatePopupMenu.Call()
	if menuRaw == 0 {
		return
	}
	defer procDestroyMenu.Call(menuRaw)

	port := 8790
	privOn := false
	rate := 7.2
	a.mu.Lock()
	if a.cfg != nil {
		port = a.cfg.Port
		privOn = a.cfg.Privacy.Enabled
		rate = a.cfg.RateUSDCNY
	}
	st := a.store
	a.mu.Unlock()

	var costUSD float64
	if st != nil {
		_, costUSD = st.TodayUsageSummary("*")
	}

	appendItem := func(flags uintptr, id uintptr, text string) {
		p, _ := windows.UTF16PtrFromString(text)
		_, _, _ = procAppendMenuW.Call(menuRaw, flags, id, uintptr(unsafe.Pointer(p)))
	}

	appendItem(mfString|mfDisabled|mfGrayed, cmdTrayStatus, fmt.Sprintf("Relay 网关 :%d · 今日 ¥%.2f", port, costUSD*rate))
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdTrayShow, "显示主窗口")
	appendItem(mfString, cmdTrayWebUI, fmt.Sprintf("打开 Web 控制台 (:%d)", port))
	privFlags := uintptr(mfString)
	if privOn {
		privFlags |= mfChecked
	}
	appendItem(privFlags, cmdTrayPrivacy, "Privacy Shield 脱敏护盾")
	appendItem(mfString, cmdTrayProbe, "立即探测所有账号额度")
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdTrayQuit, "退出 Relay")

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWin.Call(uintptr(hwnd))
	_, _, _ = procTrackPopupMenu.Call(menuRaw, tpmRightAlign|tpmBottomAlign, uintptr(pt.X), uintptr(pt.Y), 0, uintptr(hwnd), 0)
	_, _, _ = procPostMessageW.Call(uintptr(hwnd), 0, 0, 0)
}

func handleTrayCommand(cmd uint16, a *App) {
	if a == nil {
		return
	}
	switch cmd {
	case cmdTrayShow:
		if a.ctx != nil {
			wailsruntime.WindowUnminimise(a.ctx)
			a.ShowWindow()
		}
	case cmdTrayWebUI:
		port := 8790
		a.mu.Lock()
		if a.cfg != nil {
			port = a.cfg.Port
		}
		a.mu.Unlock()
		go func() { _ = browser.OpenURL(fmt.Sprintf("http://127.0.0.1:%d/", port)) }()
	case cmdTrayPrivacy:
		a.mu.Lock()
		if a.cfg != nil {
			next := a.cfg.clone()
			next.Privacy.Enabled = !next.Privacy.Enabled
			_ = next.save()
			a.cfg = next
		}
		a.mu.Unlock()
	case cmdTrayProbe:
		go func() { _ = a.ProbeGatewayAccounts("") }()
	case cmdTrayQuit:
		a.stopTray()
		if a.ctx != nil {
			wailsruntime.Quit(a.ctx)
		}
	}
}
