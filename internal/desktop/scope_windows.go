//go:build windows

package desktop

import (
	"context"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The approval dialog on Windows is a window of this process, not a message
// box: a message box always has a default button and answers to Enter,
// Space, Escape and Alt+letter. This one
//   - has three buttons (two when "always" is not offered) and no default;
//   - takes no keyboard input at all: its message loop drops every key
//     message, and it has no dialog manager, so Enter, Space, Escape, Tab
//     and mnemonics do nothing;
//   - stays on top without taking the focus from what the user is typing
//     in (WS_EX_NOACTIVATE, shown with SW_SHOWNOACTIVATE), and flashes its
//     taskbar button until answered;
//   - ignores clicks in its first half second on screen.
// Closing it with its close box is a refusal.

var (
	user32                    = windows.NewLazySystemDLL("user32.dll")
	gdi32                     = windows.NewLazySystemDLL("gdi32.dll")
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	procRegisterClassEx       = user32.NewProc("RegisterClassExW")
	procCreateWindowEx        = user32.NewProc("CreateWindowExW")
	procDefWindowProc         = user32.NewProc("DefWindowProcW")
	procDestroyWindow         = user32.NewProc("DestroyWindow")
	procShowWindow            = user32.NewProc("ShowWindow")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
	procGetMessage            = user32.NewProc("GetMessageW")
	procDispatchMessage       = user32.NewProc("DispatchMessageW")
	procPostMessage           = user32.NewProc("PostMessageW")
	procPostQuitMessage       = user32.NewProc("PostQuitMessage")
	procSendMessage           = user32.NewProc("SendMessageW")
	procFlashWindowEx         = user32.NewProc("FlashWindowEx")
	procSystemParametersInfo  = user32.NewProc("SystemParametersInfoW")
	procLoadCursor            = user32.NewProc("LoadCursorW")
	procAdjustWindowRectEx    = user32.NewProc("AdjustWindowRectEx")
	procGetDpiForSystem       = user32.NewProc("GetDpiForSystem")
	procSetThreadDpiAwareness = user32.NewProc("SetThreadDpiAwarenessContext")
	procGetSysColorBrush      = user32.NewProc("GetSysColorBrush")
	procCreateFontIndirect    = gdi32.NewProc("CreateFontIndirectW")
	procDeleteObject          = gdi32.NewProc("DeleteObject")
	procGetModuleHandle       = kernel32.NewProc("GetModuleHandleW")
)

const (
	wsOverlapped     = 0x00000000
	wsCaption        = 0x00C00000
	wsSysMenu        = 0x00080000
	wsChild          = 0x40000000
	wsVisible        = 0x10000000
	wsVScroll        = 0x00200000
	wsBorder         = 0x00800000
	wsExTopmost      = 0x00000008
	wsExNoActivate   = 0x08000000
	wsExAppWindow    = 0x00040000
	wsExDlgModal     = 0x00000001
	esMultiline      = 0x0004
	esReadOnly       = 0x0800
	esAutoVScroll    = 0x0040
	bsPushButton     = 0x00000000
	swShowNoActivate = 4
	swpNoActivate    = 0x0010
	swpNoMove        = 0x0002
	swpNoSize        = 0x0001
	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmSetFont        = 0x0030
	wmCommand        = 0x0111
	wmKeyFirst       = 0x0100
	wmKeyLast        = 0x0109
	wmSysKeyDown     = 0x0104
	wmMouseActivate  = 0x0021
	maNoActivate     = 3
	bnClicked        = 0
	flashwAll        = 0x00000003
	flashwTimer      = 0x00000004
	flashwStop       = 0
	spiGetNCMetrics  = 0x0029
	spiGetWorkArea   = 0x0030
	colorBtnFace     = 15
	idcArrow         = 32512
	buttonIDBase     = 100
	wmAppClose       = 0x8000 + 1
	emSetSel         = 0x00B1
)

type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   windows.Handle
	icon       windows.Handle
	cursor     windows.Handle
	background windows.Handle
	menuName   *uint16
	className  *uint16
	iconSm     windows.Handle
}

type winMsg struct {
	hwnd    windows.HWND
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
	private uint32
}

type winRect struct{ left, top, right, bottom int32 }

type flashInfo struct {
	size    uint32
	hwnd    windows.HWND
	flags   uint32
	count   uint32
	timeout uint32
}

type logFont struct {
	height, width, escapement, orientation, weight int32
	italic, underline, strikeOut, charSet          byte
	outPrecision, clipPrecision, quality, pitch    byte
	faceName                                       [32]uint16
}

type nonClientMetrics struct {
	size                              uint32
	borderWidth, scrollWidth          int32
	scrollHeight, captionWidth        int32
	captionHeight                     int32
	captionFont                       logFont
	smCaptionWidth, smCaptionHeight   int32
	smCaptionFont                     logFont
	menuWidth, menuHeight             int32
	menuFont, statusFont, messageFont logFont
	paddedBorderWidth                 int32
}

// dialogState is one open dialog, found by its window from the shared
// window procedure.
type dialogState struct {
	buttons []dialogButton
	guard   clickGuard
	answer  Scope
	chosen  bool
}

var (
	dialogsMu    sync.Mutex
	dialogs      = map[windows.HWND]*dialogState{}
	classOnce    sync.Once
	classErr     error
	className, _ = windows.UTF16PtrFromString("CageApprovalDialog")
	wndProcPtr   = windows.NewCallback(dialogProc)
)

func dialogProc(hwnd windows.HWND, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmMouseActivate:
		// A click does not take the focus from the window the user types in.
		return maNoActivate
	case wmCommand:
		if wParam>>16&0xffff == bnClicked {
			dialogsMu.Lock()
			state := dialogs[hwnd]
			dialogsMu.Unlock()
			index := int(wParam&0xffff) - buttonIDBase
			if state != nil && index >= 0 && index < len(state.buttons) && state.guard.accept(time.Now()) {
				state.answer, state.chosen = state.buttons[index].scope, true
				procDestroyWindow.Call(uintptr(hwnd))
			}
			return 0
		}
	case wmAppClose, wmClose:
		procDestroyWindow.Call(uintptr(hwnd))
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProc.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return r
}

func registerDialogClass(instance windows.Handle) error {
	classOnce.Do(func() {
		cursor, _, _ := procLoadCursor.Call(0, idcArrow)
		brush, _, _ := procGetSysColorBrush.Call(colorBtnFace)
		class := wndClassEx{wndProc: wndProcPtr, instance: instance, cursor: windows.Handle(cursor), background: windows.Handle(brush), className: className}
		class.size = uint32(unsafe.Sizeof(class))
		if atom, _, err := procRegisterClassEx.Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
			classErr = err
		}
	})
	return classErr
}

// askWindows shows q until it is answered or ctx ends, calling shown once
// it is on screen.
func askWindows(ctx context.Context, q Question, shown func()) (Scope, bool) {
	type outcome struct {
		scope Scope
		ok    bool
	}
	done := make(chan outcome, 1)
	hwnds := make(chan windows.HWND, 1)
	go func() {
		// A window belongs to the thread that made it; its messages are
		// read on that thread.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		scope, ok := runDialog(q, shown, hwnds)
		done <- outcome{scope, ok}
	}()
	var hwnd windows.HWND
	ended := ctx.Done()
	cancelled := false
	for {
		select {
		case hwnd = <-hwnds:
			if hwnd == 0 {
				result := <-done
				return result.scope, result.ok
			}
			if cancelled {
				procPostMessage.Call(uintptr(hwnd), wmAppClose, 0, 0)
			}
		case result := <-done:
			if cancelled {
				return Deny, true
			}
			return result.scope, result.ok
		case <-ended:
			// The time is up or the caller is gone: close the dialog, now or
			// as soon as it exists, and refuse.
			ended, cancelled = nil, true
			if hwnd != 0 {
				procPostMessage.Call(uintptr(hwnd), wmAppClose, 0, 0)
			}
		}
	}
}

func runDialog(q Question, shown func(), hwnds chan<- windows.HWND) (Scope, bool) {
	// Sized for the screen's DPI where Windows supports it.
	if procSetThreadDpiAwareness.Find() == nil {
		procSetThreadDpiAwareness.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
	}
	instance, _, _ := procGetModuleHandle.Call(0)
	if err := registerDialogClass(windows.Handle(instance)); err != nil {
		hwnds <- 0
		return Deny, false
	}
	scale := 1.0
	if procGetDpiForSystem.Find() == nil {
		if dpi, _, _ := procGetDpiForSystem.Call(); dpi > 0 {
			scale = float64(dpi) / 96
		}
	}
	buttons := dialogButtons(q)
	layout := layoutDialog(scale, len(buttons), q.Message)

	style := uintptr(wsOverlapped | wsCaption | wsSysMenu)
	exStyle := uintptr(wsExTopmost | wsExNoActivate | wsExAppWindow | wsExDlgModal)
	frame := winRect{right: int32(layout.width), bottom: int32(layout.height)}
	procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&frame)), style, 0, exStyle)
	width, height := frame.right-frame.left, frame.bottom-frame.top
	var work winRect
	procSystemParametersInfo.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&work)), 0)
	x := work.left + (work.right-work.left-width)/2
	y := work.top + (work.bottom-work.top-height)/3

	title, _ := windows.UTF16PtrFromString(q.Title)
	hwnd, _, _ := procCreateWindowEx.Call(exStyle, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(title)), style,
		uintptr(x), uintptr(y), uintptr(width), uintptr(height), 0, 0, instance, 0)
	if hwnd == 0 {
		hwnds <- 0
		return Deny, false
	}
	window := windows.HWND(hwnd)
	state := &dialogState{buttons: buttons}
	dialogsMu.Lock()
	dialogs[window] = state
	dialogsMu.Unlock()
	defer func() {
		dialogsMu.Lock()
		delete(dialogs, window)
		dialogsMu.Unlock()
	}()

	font := messageFont()
	if font != 0 {
		defer procDeleteObject.Call(font)
	}
	edit, _ := windows.UTF16PtrFromString("EDIT")
	text, _ := windows.UTF16PtrFromString(windowsText(q.Message))
	child, _, _ := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(edit)), uintptr(unsafe.Pointer(text)),
		wsChild|wsVisible|wsVScroll|wsBorder|esMultiline|esReadOnly|esAutoVScroll,
		uintptr(layout.textX), uintptr(layout.textY), uintptr(layout.textWidth), uintptr(layout.textHeight), hwnd, 0, instance, 0)
	if child != 0 && font != 0 {
		procSendMessage.Call(child, wmSetFont, font, 1)
	}
	button, _ := windows.UTF16PtrFromString("BUTTON")
	for i, b := range buttons {
		label, _ := windows.UTF16PtrFromString(b.label)
		h, _, _ := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(button)), uintptr(unsafe.Pointer(label)),
			wsChild|wsVisible|bsPushButton,
			uintptr(layout.buttonX[i]), uintptr(layout.buttonY), uintptr(layout.buttonWidth), uintptr(layout.buttonHeight),
			hwnd, uintptr(buttonIDBase+i), instance, 0)
		if h != 0 && font != 0 {
			procSendMessage.Call(h, wmSetFont, font, 1)
		}
	}

	procShowWindow.Call(hwnd, swShowNoActivate)
	procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0, swpNoActivate|swpNoMove|swpNoSize) // HWND_TOPMOST
	flash := flashInfo{hwnd: window, flags: flashwAll | flashwTimer}
	flash.size = uint32(unsafe.Sizeof(flash))
	procFlashWindowEx.Call(uintptr(unsafe.Pointer(&flash)))
	state.guard.shown(time.Now())
	hwnds <- window
	shown()

	var msg winMsg
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		// No key reaches the dialog or its buttons.
		if msg.message >= wmKeyFirst && msg.message <= wmKeyLast {
			continue
		}
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
	if !state.chosen {
		return Deny, true
	}
	return state.answer, true
}

// messageFont is the system's message font.
func messageFont() uintptr {
	var metrics nonClientMetrics
	metrics.size = uint32(unsafe.Sizeof(metrics))
	if r, _, _ := procSystemParametersInfo.Call(spiGetNCMetrics, uintptr(metrics.size), uintptr(unsafe.Pointer(&metrics)), 0); r == 0 {
		return 0
	}
	// For a DPI-aware thread the metrics are already at the system DPI.
	font := metrics.messageFont
	h, _, _ := procCreateFontIndirect.Call(uintptr(unsafe.Pointer(&font)))
	return h
}
