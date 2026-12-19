//go:build windows

package input

import (
	"fmt"
	"image"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	shell32                      = syscall.NewLazyDLL("shell32.dll")
	sasDll                       = syscall.NewLazyDLL("sas.dll")
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	powrprof                     = syscall.NewLazyDLL("powrprof.dll")
	gdi32                        = syscall.NewLazyDLL("gdi32.dll")
	procSetCursorPos             = user32.NewProc("SetCursorPos")
	procMouseEvent               = user32.NewProc("mouse_event")
	procKeybdEvent               = user32.NewProc("keybd_event")
	procGetAsyncKeyState          = user32.NewProc("GetAsyncKeyState")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procBlockInput               = user32.NewProc("BlockInput")
	procLockWorkStation          = user32.NewProc("LockWorkStation")
	procSetProcessDpiAwarenessCtx = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware       = user32.NewProc("SetProcessDPIAware")
	procSendSAS                  = sasDll.NewProc("SendSAS")
	procShellExecute             = shell32.NewProc("ShellExecuteW")
	procSetSuspendState          = powrprof.NewProc("SetSuspendState")
	procSetWindowsHookExW        = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx      = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx           = user32.NewProc("CallNextHookEx")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procPostThreadMessageW       = user32.NewProc("PostThreadMessageW")
	procGetCurrentThreadId       = kernel32.NewProc("GetCurrentThreadId")
	procFlashWindowEx            = user32.NewProc("FlashWindowEx")
	procFindWindowW              = user32.NewProc("FindWindowW")
	procMessageBeep              = user32.NewProc("MessageBeep")
	procShowWindow               = user32.NewProc("ShowWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procSendInput                = user32.NewProc("SendInput")
	procOpenClipboard            = user32.NewProc("OpenClipboard")
	procCloseClipboard           = user32.NewProc("CloseClipboard")
	procEmptyClipboard           = user32.NewProc("EmptyClipboard")
	procGetClipboardData         = user32.NewProc("GetClipboardData")
	procSetClipboardData         = user32.NewProc("SetClipboardData")
	procIsClipboardFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	procGetClipboardSequenceNumber = user32.NewProc("GetClipboardSequenceNumber")
	procGlobalAlloc              = kernel32.NewProc("GlobalAlloc")
	procGlobalLock               = kernel32.NewProc("GlobalLock")
	procGlobalUnlock             = kernel32.NewProc("GlobalUnlock")
	procRtlMoveMemory            = kernel32.NewProc("RtlMoveMemory")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procSetWindowDisplayAffinity = user32.NewProc("SetWindowDisplayAffinity")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procBeginPaint               = user32.NewProc("BeginPaint")
	procEndPaint                 = user32.NewProc("EndPaint")
	procDrawTextW                = user32.NewProc("DrawTextW")
	procGetClientRect            = user32.NewProc("GetClientRect")
	procGetStockObject           = gdi32.NewProc("GetStockObject")
	procSetTextColor             = gdi32.NewProc("SetTextColor")
	procSetBkMode                = gdi32.NewProc("SetBkMode")

	procOpenInputDesktop         = user32.NewProc("OpenInputDesktop")
	procSetThreadDesktop         = user32.NewProc("SetThreadDesktop")
	procCloseDesktop             = user32.NewProc("CloseDesktop")

	activeBoundsMu sync.RWMutex
	activeBounds   image.Rectangle

	hookMu         sync.Mutex
	isHooked       bool
	kbdHook        uintptr
	mouseHook      uintptr
	hookThreadId   uint32
	hookDoneChan   chan struct{}
	hookCbOnce     sync.Once
	cbKbdPtr       uintptr
	cbMousePtr     uintptr
)

const (
	whKeyboardLL                = 13
	whMouseLL                   = 14
	wmQuit                      = 0x0012
	llkhfInjected               = 0x00000010 // Bit 4 is LLKHF_INJECTED for Keyboard
	llmhfInjected               = 0x00000001 // Bit 0 is LLMHF_INJECTED for Mouse
	remoteAccessMagicExtraInfo  = 0x52414343 // "RACC" magic tag to distinguish RemoteAccess inputs
	flashwAll                   = 0x00000003
	flashwTimerNoFg             = 0x0000000C
	cfUnicodeText               = 13
	gmemMoveable                = 0x0002
)

type kbdLLHookStruct struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type msLLHookStruct struct {
	Pt          struct{ X, Y int32 }
	MouseData   uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

func keyboardHookCallback(nCode int, wParam uintptr, lParam uintptr) uintptr {
	if nCode >= 0 {
		kbd := (*kbdLLHookStruct)(unsafe.Pointer(lParam))
		// If event is injected (synthesized by remote controller) or tagged with magic extra info, ALLOW IT!
		if (kbd.Flags&llkhfInjected != 0) || kbd.DwExtraInfo == remoteAccessMagicExtraInfo {
			ret, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
			return ret
		}
		// Block local physical keyboard press
		return 1
	}
	ret, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
	return ret
}

func mouseHookCallback(nCode int, wParam uintptr, lParam uintptr) uintptr {
	if nCode >= 0 {
		ms := (*msLLHookStruct)(unsafe.Pointer(lParam))
		// If event is injected (synthesized by remote controller) or tagged with magic extra info, ALLOW IT!
		if (ms.Flags&llmhfInjected != 0) || ms.DwExtraInfo == remoteAccessMagicExtraInfo {
			ret, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
			return ret
		}
		// Block local physical mouse event
		return 1
	}
	ret, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
	return ret
}

func init() {
	// Enable Per-Monitor DPI Awareness V2 (-4) so Windows gives us exact physical pixel coordinates
	if procSetProcessDpiAwarenessCtx.Find() == nil {
		_, _, _ = procSetProcessDpiAwarenessCtx.Call(uintptr(^uintptr(3))) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
	} else if procSetProcessDPIAware.Find() == nil {
		_, _, _ = procSetProcessDPIAware.Call()
	}
}

const (
	mouseeventfMove       = 0x0001
	mouseeventfLeftdown   = 0x0002
	mouseeventfLeftup     = 0x0004
	mouseeventfRightdown  = 0x0008
	mouseeventfRightup    = 0x0010
	mouseeventfMiddledown = 0x0020
	mouseeventfMiddleup   = 0x0040
	mouseeventfWheel       = 0x0800
	mouseeventfVirtualDesk = 0x4000
	mouseeventfAbsolute    = 0x8000

	keyeventfExtendedkey = 0x0001
	keyeventfKeyup       = 0x0002
	keyeventfUnicode     = 0x0004
)

// SetActiveMonitorBounds updates the active monitor's bounding box for multi-monitor cursor placement
func SetActiveMonitorBounds(b image.Rectangle) {
	activeBoundsMu.Lock()
	activeBounds = b
	activeBoundsMu.Unlock()
}

// BlockLocalInput blocks or unblocks physical mouse and keyboard inputs on the local machine
func BlockLocalInput(block bool) error {
	hookMu.Lock()
	defer hookMu.Unlock()

	// Install/Uninstall user-mode Low-Level Hooks that selectively filter physical inputs while allowing injected ones
	if block && !isHooked {
		hookCbOnce.Do(func() {
			cbKbdPtr = syscall.NewCallback(keyboardHookCallback)
			cbMousePtr = syscall.NewCallback(mouseHookCallback)
		})

		startedChan := make(chan error, 1)
		doneChan := make(chan struct{})
		hookDoneChan = doneChan

		go func() {
			// Low-level Windows hooks and GetMessageW MUST stay pinned to the same OS thread.
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			defer close(doneChan)

			tid, _, _ := procGetCurrentThreadId.Call()
			hookThreadId = uint32(tid)

			hKbd, _, kbdErr := procSetWindowsHookExW.Call(whKeyboardLL, cbKbdPtr, 0, 0)
			hMouse, _, mouseErr := procSetWindowsHookExW.Call(whMouseLL, cbMousePtr, 0, 0)
			if hKbd == 0 && hMouse == 0 {
				hookThreadId = 0
				startedChan <- fmt.Errorf("SetWindowsHookExW failed: kbd=%v mouse=%v", kbdErr, mouseErr)
				return
			}
			kbdHook = hKbd
			mouseHook = hMouse
			startedChan <- nil

			var msg struct {
				Hwnd    uintptr
				Message uint32
				WParam  uintptr
				LParam  uintptr
				Time    uint32
				Pt      struct{ X, Y int32 }
			}
			for {
				ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
				if int32(ret) <= 0 || msg.Message == wmQuit {
					break
				}
			}

			if kbdHook != 0 {
				procUnhookWindowsHookEx.Call(kbdHook)
				kbdHook = 0
			}
			if mouseHook != 0 {
				procUnhookWindowsHookEx.Call(mouseHook)
				mouseHook = 0
			}
			hookThreadId = 0
		}()

		if err := <-startedChan; err != nil {
			hookDoneChan = nil
			return err
		}
		isHooked = true
	} else if !block && isHooked {
		isHooked = false
		tid := hookThreadId
		doneChan := hookDoneChan
		if tid != 0 {
			procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
		}
		if doneChan != nil {
			select {
			case <-doneChan:
			case <-time.After(500 * time.Millisecond):
				if kbdHook != 0 {
					procUnhookWindowsHookEx.Call(kbdHook)
					kbdHook = 0
				}
				if mouseHook != 0 {
					procUnhookWindowsHookEx.Call(mouseHook)
					mouseHook = 0
				}
			}
			hookDoneChan = nil
		}
	}

	return nil
}

// LockWorkstation immediately locks the Windows desktop
func LockWorkstation() {
	procLockWorkStation.Call()
}

// RebootMachine reboots the computer gracefully with a short 5-second countdown
func RebootMachine() error {
	cmd := exec.Command("shutdown.exe", "/r", "/t", "5", "/f", "/c", "Reiniciando via RemoteAccess...")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
	return cmd.Run()
}

// ShutdownMachine powers off the computer gracefully with a short 5-second countdown
func ShutdownMachine() error {
	cmd := exec.Command("shutdown.exe", "/s", "/t", "5", "/f", "/c", "Desligando via RemoteAccess...")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
	return cmd.Run()
}

// SuspendMachine places the computer into sleep/suspend mode instantly
func SuspendMachine() {
	if procSetSuspendState.Find() == nil {
		procSetSuspendState.Call(0, 0, 0)
		return
	}
	cmd := exec.Command("rundll32.exe", "powrprof.dll,SetSuspendState", "0,1,0")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000,
	}
	_ = cmd.Run()
}

// FlashAppWindow flashes the application window on the taskbar to alert the user of new messages
func FlashAppWindow() {
	type flashwInfo struct {
		CbSize    uint32
		Hwnd      uintptr
		DwFlags   uint32
		UCount    uint32
		DwTimeout uint32
	}

	cb := syscall.NewCallback(func(hwnd uintptr, lParam uintptr) uintptr {
		var buf [256]uint16
		procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 256)
		title := syscall.UTF16ToString(buf[:])
		if title != "" && strings.Contains(title, "RemoteAccess") && !strings.Contains(title, "Tray") {
			var fi flashwInfo
			fi.CbSize = uint32(unsafe.Sizeof(fi))
			fi.Hwnd = hwnd
			fi.DwFlags = flashwAll | flashwTimerNoFg
			fi.UCount = 5
			fi.DwTimeout = 0
			procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
}

// BringAppToFront brings the application window to the foreground on the Windows desktop
func BringAppToFront() {
	cb := syscall.NewCallback(func(hwnd uintptr, lParam uintptr) uintptr {
		var buf [256]uint16
		procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 256)
		title := syscall.UTF16ToString(buf[:])
		if title != "" && strings.Contains(title, "RemoteAccess") && !strings.Contains(title, "Tray") {
			procShowWindow.Call(hwnd, 9) // SW_RESTORE = 9
			procSetForegroundWindow.Call(hwnd)
			return 0 // stop enumeration
		}
		return 1 // continue
	})
	procEnumWindows.Call(cb, 0)
}

// PlayNotificationSound plays the native Windows notification chime
func PlayNotificationSound() {
	if procMessageBeep.Find() == nil {
		procMessageBeep.Call(0x00000040) // MB_ICONASTERISK (Windows Notification / Asterisk sound)
	}
}

// OpenTaskManager launches Windows Task Manager directly without any console flashes
func OpenTaskManager() {
	// 1. Synthesize Ctrl + Shift + Esc (the native Windows shortcut for Task Manager)
	procKeybdEvent.Call(0x11, 0, 0, remoteAccessMagicExtraInfo) // Ctrl down
	procKeybdEvent.Call(0x10, 0, 0, remoteAccessMagicExtraInfo) // Shift down
	procKeybdEvent.Call(0x1B, 0, 0, remoteAccessMagicExtraInfo) // Esc down
	time.Sleep(35 * time.Millisecond)
	procKeybdEvent.Call(0x1B, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Esc up
	procKeybdEvent.Call(0x10, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Shift up
	procKeybdEvent.Call(0x11, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Ctrl up

	// 2. Also invoke ShellExecute for taskmgr.exe
	verb, _ := syscall.UTF16PtrFromString("open")
	file, _ := syscall.UTF16PtrFromString("taskmgr.exe")
	procShellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), 0, 0, 1)
}

// attachThreadToInputDesktop ensures the calling OS thread is attached to the active
// interactive input desktop (handling elevated screens, Task Manager, UAC, and lock screens).
func attachThreadToInputDesktop() bool {
	hDesk, _, _ := procOpenInputDesktop.Call(0, 0, 0x02000000) // MAXIMUM_ALLOWED
	if hDesk == 0 {
		hDesk, _, _ = procOpenInputDesktop.Call(0, 0, 0x0141) // DESKTOP_READOBJECTS | DESKTOP_WRITEOBJECTS | DESKTOP_SWITCHDESKTOP
	}
	if hDesk != 0 {
		ret, _, _ := procSetThreadDesktop.Call(hDesk)
		procCloseDesktop.Call(hDesk)
		return ret != 0
	}
	return false
}

type inputTask struct {
	fn   func()
	done chan struct{}
}

var (
	inputThreadOnce sync.Once
	inputTaskCh     chan inputTask
)

// runOnCleanInputThread executes Win32 input injection on a dedicated OS thread
// with no windows or hooks, ensuring SetThreadDesktop can switch to Winlogon (UAC).
func runOnCleanInputThread(fn func()) {
	inputThreadOnce.Do(func() {
		inputTaskCh = make(chan inputTask, 64)
		go func() {
			runtime.LockOSThread()
			for task := range inputTaskCh {
				attachThreadToInputDesktop()
				task.fn()
				close(task.done)
			}
		}()
	})

	done := make(chan struct{})
	inputTaskCh <- inputTask{fn: fn, done: done}
	<-done
}

// SendCtrlAltDel sends the Secure Attention Sequence (SAS) or launches Task Manager / Security options
func SendCtrlAltDel() {
	attachThreadToInputDesktop()
	// 1. Attempt software SAS
	if procSendSAS.Find() == nil {
		ret, _, _ := procSendSAS.Call(0)
		if ret != 0 {
			return
		}
	}
	// 2. Synthesize Ctrl + Alt + Del keystrokes
	procKeybdEvent.Call(0x11, 0, 0, remoteAccessMagicExtraInfo) // Ctrl down
	procKeybdEvent.Call(0x12, 0, 0, remoteAccessMagicExtraInfo) // Alt down
	procKeybdEvent.Call(0x2E, 0, 0, remoteAccessMagicExtraInfo) // Del down
	time.Sleep(50 * time.Millisecond)
	procKeybdEvent.Call(0x2E, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Del up
	procKeybdEvent.Call(0x12, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Alt up
	procKeybdEvent.Call(0x11, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Ctrl up

	// 3. Fallback when not running as a system service: open Task Manager directly
	OpenTaskManager()
}

// ShowDesktop minimizes or restores all windows cleanly (Win+D)
func ShowDesktop() {
	attachThreadToInputDesktop()
	procKeybdEvent.Call(0x5B, 0, keyeventfExtendedkey, remoteAccessMagicExtraInfo)
	procKeybdEvent.Call(0x44, 0, 0, remoteAccessMagicExtraInfo) // 'D'
	time.Sleep(35 * time.Millisecond)
	procKeybdEvent.Call(0x44, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
	procKeybdEvent.Call(0x5B, 0, keyeventfExtendedkey|keyeventfKeyup, remoteAccessMagicExtraInfo)
}

// OpenStartMenu toggles the Windows Start menu (Win key)
func OpenStartMenu() {
	attachThreadToInputDesktop()
	procKeybdEvent.Call(0x5B, 0, keyeventfExtendedkey, remoteAccessMagicExtraInfo)
	time.Sleep(35 * time.Millisecond)
	procKeybdEvent.Call(0x5B, 0, keyeventfExtendedkey|keyeventfKeyup, remoteAccessMagicExtraInfo)
}

// OpenFileExplorer opens Windows File Explorer (Win+E)
func OpenFileExplorer() {
	attachThreadToInputDesktop()
	procKeybdEvent.Call(0x5B, 0, keyeventfExtendedkey, remoteAccessMagicExtraInfo)
	procKeybdEvent.Call(0x45, 0, 0, remoteAccessMagicExtraInfo) // 'E'
	time.Sleep(35 * time.Millisecond)
	procKeybdEvent.Call(0x45, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
	procKeybdEvent.Call(0x5B, 0, keyeventfExtendedkey|keyeventfKeyup, remoteAccessMagicExtraInfo)
}

// OpenRunDialog opens the Windows Run dialog (Win+R)
func OpenRunDialog() {
	attachThreadToInputDesktop()
	procKeybdEvent.Call(0x5B, 0, keyeventfExtendedkey, remoteAccessMagicExtraInfo)
	procKeybdEvent.Call(0x52, 0, 0, remoteAccessMagicExtraInfo) // 'R'
	time.Sleep(35 * time.Millisecond)
	procKeybdEvent.Call(0x52, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
	procKeybdEvent.Call(0x5B, 0, keyeventfExtendedkey|keyeventfKeyup, remoteAccessMagicExtraInfo)
}

// SendCtrlShortcut synthesizes Ctrl + specified Virtual Key combo cleanly
func SendCtrlShortcut(vk uint16) {
	attachThreadToInputDesktop()
	procKeybdEvent.Call(0x11, 0, 0, remoteAccessMagicExtraInfo) // Ctrl down
	procKeybdEvent.Call(uintptr(vk), 0, 0, remoteAccessMagicExtraInfo)
	time.Sleep(35 * time.Millisecond)
	procKeybdEvent.Call(uintptr(vk), 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
	procKeybdEvent.Call(0x11, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Ctrl up
}

// CloseActiveWindow synthesizes Alt+F4 to gracefully close the active foreground window
func CloseActiveWindow() {
	attachThreadToInputDesktop()
	procKeybdEvent.Call(0x12, 0, 0, remoteAccessMagicExtraInfo) // Alt down
	procKeybdEvent.Call(0x73, 0, 0, remoteAccessMagicExtraInfo) // F4 down
	time.Sleep(40 * time.Millisecond)
	procKeybdEvent.Call(0x73, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // F4 up
	procKeybdEvent.Call(0x12, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Alt up
}

// SwitchWindowAltTab synthesizes Alt+Tab to cycle windows cleanly
func SwitchWindowAltTab() {
	attachThreadToInputDesktop()
	procKeybdEvent.Call(0x12, 0, 0, remoteAccessMagicExtraInfo) // Alt down
	procKeybdEvent.Call(0x09, 0, 0, remoteAccessMagicExtraInfo) // Tab down
	time.Sleep(50 * time.Millisecond)
	procKeybdEvent.Call(0x09, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Tab up
	time.Sleep(30 * time.Millisecond)
	procKeybdEvent.Call(0x12, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Alt up
}

// MoveMouseAbsolute sets the cursor to an absolute ratio [0.0, 1.0] across the active screen monitor
func MoveMouseAbsolute(ratioX, ratioY float64) error {
	runOnCleanInputThread(func() {
		if ratioX < 0 {
			ratioX = 0
		} else if ratioX > 1 {
			ratioX = 1
		}
		if ratioY < 0 {
			ratioY = 0
		} else if ratioY > 1 {
			ratioY = 1
		}

		activeBoundsMu.RLock()
		b := activeBounds
		activeBoundsMu.RUnlock()

		var originX, originY, w, h int32
		if b.Dx() > 0 && b.Dy() > 0 {
			originX = int32(b.Min.X)
			originY = int32(b.Min.Y)
			w = int32(b.Dx())
			h = int32(b.Dy())
		} else {
			sw, _, _ := procGetSystemMetrics.Call(0) // SM_CXSCREEN
			sh, _, _ := procGetSystemMetrics.Call(1) // SM_CYSCREEN
			w = int32(sw)
			h = int32(sh)
			if w == 0 {
				w = 1920
			}
			if h == 0 {
				h = 1080
			}
		}

		targetX := originX + int32(ratioX*float64(w))
		targetY := originY + int32(ratioY*float64(h))

		// Physical placement
		procSetCursorPos.Call(uintptr(targetX), uintptr(targetY))

		// Calculate absolute normalized virtual coordinates [0..65535] across virtual desktop
		vw, _, _ := procGetSystemMetrics.Call(78) // SM_CXVIRTUALSCREEN
		vh, _, _ := procGetSystemMetrics.Call(79) // SM_CYVIRTUALSCREEN
		vl, _, _ := procGetSystemMetrics.Call(76) // SM_XVIRTUALSCREEN
		vt, _, _ := procGetSystemMetrics.Call(77) // SM_YVIRTUALSCREEN
		if vw == 0 {
			vw = uintptr(w)
		}
		if vh == 0 {
			vh = uintptr(h)
		}

		normX := int32(((float64(targetX - int32(vl))) * 65535.0) / float64(vw))
		normY := int32(((float64(targetY - int32(vt))) * 65535.0) / float64(vh))

		// Synthesize hardware mouse move event with absolute virtual desk flags to trigger Windows DWM taskbar previews and hover states
		procMouseEvent.Call(
			uintptr(mouseeventfMove|mouseeventfAbsolute|mouseeventfVirtualDesk),
			uintptr(normX),
			uintptr(normY),
			0,
			remoteAccessMagicExtraInfo,
		)
	})
	return nil
}

// MouseDown triggers a mouse press (0: left, 1: middle, 2: right)
func MouseDown(button int) error {
	var flag uintptr
	switch button {
	case 0:
		flag = mouseeventfLeftdown
	case 1:
		flag = mouseeventfMiddledown
	case 2:
		flag = mouseeventfRightdown
	default:
		return nil
	}
	runOnCleanInputThread(func() {
		procMouseEvent.Call(flag, 0, 0, 0, remoteAccessMagicExtraInfo)
	})
	return nil
}

// MouseUp triggers a mouse release (0: left, 1: middle, 2: right)
func MouseUp(button int) error {
	var flag uintptr
	switch button {
	case 0:
		flag = mouseeventfLeftup
	case 1:
		flag = mouseeventfMiddleup
	case 2:
		flag = mouseeventfRightup
	default:
		return nil
	}
	runOnCleanInputThread(func() {
		procMouseEvent.Call(flag, 0, 0, 0, remoteAccessMagicExtraInfo)
	})
	return nil
}

// MouseWheel triggers a vertical scroll wheel action
func MouseWheel(deltaY int) error {
	var delta int32
	if deltaY > 0 {
		delta = 120
	} else if deltaY < 0 {
		delta = -120
	}
	runOnCleanInputThread(func() {
		procMouseEvent.Call(mouseeventfWheel, 0, 0, uintptr(uint32(delta)), remoteAccessMagicExtraInfo)
	})
	return nil
}

// SendUnicodeChar injects a Unicode character directly using keybd_event with KEYEVENTF_UNICODE
func SendUnicodeChar(r rune) error {
	procKeybdEvent.Call(0, uintptr(r), uintptr(keyeventfUnicode), remoteAccessMagicExtraInfo)
	procKeybdEvent.Call(0, uintptr(r), uintptr(keyeventfUnicode|keyeventfKeyup), remoteAccessMagicExtraInfo)
	return nil
}

// IsKeyDownAsync checks whether a virtual key is currently held down in the OS
func IsKeyDownAsync(vk uint16) bool {
	if procGetAsyncKeyState.Find() != nil {
		return false
	}
	ret, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return (ret & 0x8000) != 0
}

var (
	modifierStateMu sync.Mutex
	stateCtrl       bool
	stateAlt        bool
	stateShift      bool
	stateMeta       bool
)

// ReleaseAllModifierKeys forcefully releases all modifier keys (Ctrl, Alt, Shift, Win)
func ReleaseAllModifierKeys() {
	modifierStateMu.Lock()
	stateCtrl = false
	stateAlt = false
	stateShift = false
	stateMeta = false
	modifierStateMu.Unlock()

	modifiers := []struct {
		vk       uint16
		extended bool
	}{
		{0x10, false}, // VK_SHIFT
		{0xA0, false}, // VK_LSHIFT
		{0xA1, false}, // VK_RSHIFT
		{0x11, false}, // VK_CONTROL
		{0xA2, false}, // VK_LCONTROL
		{0xA3, true},  // VK_RCONTROL
		{0x12, false}, // VK_MENU (Alt)
		{0xA4, false}, // VK_LMENU (Left Alt)
		{0xA5, true},  // VK_RMENU (Right Alt / AltGr)
		{0x5B, true},  // VK_LWIN
		{0x5C, true},  // VK_RWIN
	}

	for _, m := range modifiers {
		flags := uintptr(keyeventfKeyup)
		if m.extended {
			flags |= keyeventfExtendedkey
		}
		procKeybdEvent.Call(uintptr(m.vk), 0, flags, remoteAccessMagicExtraInfo)
	}
}

// SyncModifiers synchronizes the virtual modifier keys with the event's modifier states
func SyncModifiers(alt, ctrl, shift, meta bool) {
	modifierStateMu.Lock()
	defer modifierStateMu.Unlock()

	// 1. Synchronize Ctrl
	if ctrl && !stateCtrl {
		procKeybdEvent.Call(0x11, 0, 0, remoteAccessMagicExtraInfo) // VK_CONTROL down
		stateCtrl = true
	} else if !ctrl && stateCtrl {
		procKeybdEvent.Call(0x11, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA2, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA3, 0, keyeventfKeyup|keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		stateCtrl = false
	}

	// 2. Synchronize Alt
	if alt && !stateAlt {
		procKeybdEvent.Call(0x12, 0, 0, remoteAccessMagicExtraInfo) // VK_MENU down
		stateAlt = true
	} else if !alt && stateAlt {
		procKeybdEvent.Call(0x12, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA4, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA5, 0, keyeventfKeyup|keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		stateAlt = false
	}

	// 3. Synchronize Shift
	if shift && !stateShift {
		procKeybdEvent.Call(0x10, 0, 0, remoteAccessMagicExtraInfo) // VK_SHIFT down
		stateShift = true
	} else if !shift && stateShift {
		procKeybdEvent.Call(0x10, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA0, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA1, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		stateShift = false
	}

	// 4. Synchronize Meta (Win)
	if meta && !stateMeta {
		procKeybdEvent.Call(0x5B, 0, keyeventfExtendedkey, remoteAccessMagicExtraInfo) // VK_LWIN down
		stateMeta = true
	} else if !meta && stateMeta {
		procKeybdEvent.Call(0x5B, 0, keyeventfKeyup|keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0x5C, 0, keyeventfKeyup|keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		stateMeta = false
	}
}

// AutoUnstickModifiers ensures ghost modifier keys are released before typing
func AutoUnstickModifiers(alt, ctrl, shift, meta bool) {
	SyncModifiers(alt, ctrl, shift, meta)
}

func isMetaKey(key, code string) bool {
	return key == "Meta" || key == "OS" || code == "MetaLeft" || code == "MetaRight" || code == "OSLeft" || code == "OSRight" || code == "Meta"
}

// KeyDownEx simulates key press with bidirectional modifier synchronization
func KeyDownEx(key, code string, keyCode int, alt, ctrl, shift, meta bool) error {
	var err error
	runOnCleanInputThread(func() {
		err = keyDownExInternal(key, code, keyCode, alt, ctrl, shift, meta)
	})
	return err
}

func keyDownExInternal(key, code string, keyCode int, alt, ctrl, shift, meta bool) error {
	// 1. Direct handling of standalone modifier keys
	if isMetaKey(key, code) {
		modifierStateMu.Lock()
		stateMeta = true
		modifierStateMu.Unlock()
		vk := resolveVK(key, code, keyCode)
		if vk == 0 {
			vk = 0x5B
		}
		procKeybdEvent.Call(uintptr(vk), 0, keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		return nil
	}

	switch code {
	case "ShiftLeft", "ShiftRight":
		modifierStateMu.Lock()
		stateShift = true
		modifierStateMu.Unlock()
		vk := resolveVK(key, code, keyCode)
		procKeybdEvent.Call(uintptr(vk), 0, 0, remoteAccessMagicExtraInfo)
		return nil
	case "ControlLeft", "ControlRight":
		modifierStateMu.Lock()
		stateCtrl = true
		modifierStateMu.Unlock()
		vk := resolveVK(key, code, keyCode)
		flags := uintptr(0)
		if isExtendedKey(vk) {
			flags |= keyeventfExtendedkey
		}
		procKeybdEvent.Call(uintptr(vk), 0, flags, remoteAccessMagicExtraInfo)
		return nil
	case "AltLeft", "AltRight", "AltGraph":
		modifierStateMu.Lock()
		stateAlt = true
		modifierStateMu.Unlock()
		vk := resolveVK(key, code, keyCode)
		flags := uintptr(0)
		if isExtendedKey(vk) {
			flags |= keyeventfExtendedkey
		}
		procKeybdEvent.Call(uintptr(vk), 0, flags, remoteAccessMagicExtraInfo)
		return nil
	}

	if key == "Shift" {
		modifierStateMu.Lock()
		stateShift = true
		modifierStateMu.Unlock()
		procKeybdEvent.Call(0x10, 0, 0, remoteAccessMagicExtraInfo)
		return nil
	}
	if key == "Control" {
		modifierStateMu.Lock()
		stateCtrl = true
		modifierStateMu.Unlock()
		procKeybdEvent.Call(0x11, 0, 0, remoteAccessMagicExtraInfo)
		return nil
	}
	if key == "Alt" || key == "AltGraph" {
		modifierStateMu.Lock()
		stateAlt = true
		modifierStateMu.Unlock()
		procKeybdEvent.Call(0x12, 0, 0, remoteAccessMagicExtraInfo)
		return nil
	}

	// 2. Synchronize modifiers for any standard non-modifier key
	SyncModifiers(alt, ctrl, shift, meta)

	// 3. Printable characters (symbols, accents, non-ASCII Unicode):
	// When no Control/Alt/Meta modifier is active, any character that is non-alphanumeric
	// (e.g. @, #, $, %, &, *, ?, /, \, |, ~, ^, `, etc.) or accented Unicode (ç, ã, é, etc.)
	// is injected directly via SendUnicodeChar. This guarantees 100% typing accuracy
	// regardless of layout mismatches between remote client and host.
	runes := []rune(key)
	if len(runes) == 1 && !ctrl && !alt && !meta {
		r := runes[0]
		isPlainAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == ' '
		if !isPlainAlphaNum {
			return SendUnicodeChar(r)
		}
	}

	// 4. Standard key injection via Virtual Key
	vk := resolveVK(key, code, keyCode)
	if vk != 0 {
		flags := uintptr(0)
		if isExtendedKey(vk) {
			flags |= keyeventfExtendedkey
		}
		procKeybdEvent.Call(uintptr(vk), 0, flags, remoteAccessMagicExtraInfo)
		return nil
	}
	return nil
}

// KeyDown simulates key press
func KeyDown(key, code string, keyCode int) error {
	return KeyDownEx(key, code, keyCode, false, false, false, false)
}

// KeyUpEx simulates key release with modifier synchronization
func KeyUpEx(key, code string, keyCode int, alt, ctrl, shift, meta bool) error {
	var err error
	runOnCleanInputThread(func() {
		err = keyUpExInternal(key, code, keyCode, alt, ctrl, shift, meta)
	})
	return err
}

func keyUpExInternal(key, code string, keyCode int, alt, ctrl, shift, meta bool) error {
	// 1. Direct release of standalone modifier keys
	if isMetaKey(key, code) {
		modifierStateMu.Lock()
		stateMeta = false
		modifierStateMu.Unlock()
		procKeybdEvent.Call(0x5B, 0, keyeventfKeyup|keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0x5C, 0, keyeventfKeyup|keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		return nil
	}

	switch code {
	case "ShiftLeft", "ShiftRight":
		modifierStateMu.Lock()
		stateShift = false
		modifierStateMu.Unlock()
		procKeybdEvent.Call(0x10, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA0, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA1, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		return nil
	case "ControlLeft", "ControlRight":
		modifierStateMu.Lock()
		stateCtrl = false
		modifierStateMu.Unlock()
		procKeybdEvent.Call(0x11, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA2, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA3, 0, keyeventfKeyup|keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		return nil
	case "AltLeft", "AltRight", "AltGraph":
		modifierStateMu.Lock()
		stateAlt = false
		modifierStateMu.Unlock()
		procKeybdEvent.Call(0x12, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA4, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA5, 0, keyeventfKeyup|keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		return nil
	}

	if key == "Shift" {
		modifierStateMu.Lock()
		stateShift = false
		modifierStateMu.Unlock()
		procKeybdEvent.Call(0x10, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA0, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA1, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		return nil
	}
	if key == "Control" {
		modifierStateMu.Lock()
		stateCtrl = false
		modifierStateMu.Unlock()
		procKeybdEvent.Call(0x11, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA2, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA3, 0, keyeventfKeyup|keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		return nil
	}
	if key == "Alt" || key == "AltGraph" {
		modifierStateMu.Lock()
		stateAlt = false
		modifierStateMu.Unlock()
		procKeybdEvent.Call(0x12, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA4, 0, keyeventfKeyup, remoteAccessMagicExtraInfo)
		procKeybdEvent.Call(0xA5, 0, keyeventfKeyup|keyeventfExtendedkey, remoteAccessMagicExtraInfo)
		return nil
	}

	// 2. Printable symbols / non-ASCII unicode were already injected atomically in KeyDownEx
	runes := []rune(key)
	if len(runes) == 1 && !ctrl && !alt && !meta {
		r := runes[0]
		isPlainAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == ' '
		if !isPlainAlphaNum {
			return nil
		}
	}

	// 3. Virtual Key release
	vk := resolveVK(key, code, keyCode)
	if vk != 0 {
		flags := uintptr(keyeventfKeyup)
		if isExtendedKey(vk) {
			flags |= keyeventfExtendedkey
		}
		procKeybdEvent.Call(uintptr(vk), 0, flags, remoteAccessMagicExtraInfo)
	}

	// 4. Ensure modifier states stay synchronized
	SyncModifiers(alt, ctrl, shift, meta)
	return nil
}

// KeyUp simulates key release
func KeyUp(key, code string, keyCode int) error {
	return KeyUpEx(key, code, keyCode, false, false, false, false)
}

func isExtendedKey(vk uint16) bool {
	switch vk {
	case 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x2D, 0x2E, 0x5B, 0x5C, 0x5D, 0xA3, 0xA5, 0x6F:
		return true
	default:
		return false
	}
}

// Virtual Key Codes mapping
var jsKeyToVK = map[string]uint16{
	"Backspace":    0x08,
	"Tab":          0x09,
	"Enter":        0x0D,
	"Shift":        0x10,
	"ShiftLeft":    0xA0,
	"ShiftRight":   0xA1,
	"Control":      0x11,
	"ControlLeft":  0xA2,
	"ControlRight": 0xA3,
	"Alt":          0x12,
	"AltLeft":      0xA4,
	"AltRight":     0xA5,
	"AltGraph":     0xA5,
	"Pause":        0x13,
	"CapsLock":     0x14,
	"Escape":       0x1B,
	"Space":        0x20,
	"PageUp":       0x21,
	"PageDown":     0x22,
	"End":          0x23,
	"Home":         0x24,
	"ArrowLeft":    0x25,
	"ArrowUp":      0x26,
	"ArrowRight":   0x27,
	"ArrowDown":    0x28,
	"PrintScreen":  0x2C,
	"Insert":       0x2D,
	"Delete":       0x2E,
	"Meta":         0x5B,
	"MetaLeft":     0x5B,
	"MetaRight":    0x5C,
	"OS":           0x5B,
	"OSLeft":       0x5B,
	"OSRight":      0x5C,
	"ContextMenu":  0x5D,
	"Numpad0":      0x60,
	"Numpad1":      0x61,
	"Numpad2":      0x62,
	"Numpad3":      0x63,
	"Numpad4":      0x64,
	"Numpad5":      0x65,
	"Numpad6":      0x66,
	"Numpad7":      0x67,
	"Numpad8":      0x68,
	"Numpad9":      0x69,
	"NumpadMultiply": 0x6A,
	"NumpadAdd":      0x6B,
	"NumpadSubtract": 0x6D,
	"NumpadDecimal":  0x6E,
	"NumpadDivide":   0x6F,
	"F1":           0x70,
	"F2":           0x71,
	"F3":           0x72,
	"F4":           0x73,
	"F5":           0x74,
	"F6":           0x75,
	"F7":           0x76,
	"F8":           0x77,
	"F9":           0x78,
	"F10":          0x79,
	"F11":          0x7A,
	"F12":          0x7B,
	"NumLock":      0x90,
	"ScrollLock":   0x91,
	"Semicolon":    0xBA,
	"Equal":        0xBB,
	"Comma":        0xBC,
	"Minus":        0xBD,
	"Period":       0xBE,
	"Slash":        0xBF,
	"Backquote":    0xC0,
	"BracketLeft":  0xDB,
	"Backslash":    0xDC,
	"BracketRight": 0xDD,
	"Quote":        0xDE,
	"IntlRo":        0xC1, // ABNT2 ? / ° key (VK_OEM_102 / VK_ABNT_C1)
	"IntlBackslash": 0xE2, // ABNT2 \ | key (VK_OEM_102)
	"NumpadComma":   0x6C, // Keypad separator
}

func resolveVK(key, code string, keyCode int) uint16 {
	if vk, ok := jsKeyToVK[code]; ok {
		return vk
	}
	if vk, ok := jsKeyToVK[key]; ok {
		return vk
	}
	if strings.HasPrefix(code, "Key") && len(code) == 4 {
		return uint16(code[3])
	}
	if strings.HasPrefix(code, "Digit") && len(code) == 6 {
		return uint16(code[5])
	}
	if keyCode >= 32 && keyCode <= 126 {
		return uint16(keyCode)
	}
	if len(key) == 1 {
		ch := key[0]
		if ch >= 'a' && ch <= 'z' {
			return uint16(ch - 32)
		}
		if ch >= 'A' && ch <= 'Z' {
			return uint16(ch)
		}
		if ch >= '0' && ch <= '9' {
			return uint16(ch)
		}
	}
	return 0
}

// SetClipboardText writes Unicode text directly to the Windows clipboard via Win32 API in <1ms (no PowerShell)
func SetClipboardText(text string) error {
	if text == "" {
		return nil
	}
	var opened bool
	for i := 0; i < 5; i++ {
		r, _, _ := procOpenClipboard.Call(0)
		if r != 0 {
			opened = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !opened {
		return fmt.Errorf("failed to open Windows clipboard")
	}
	defer procCloseClipboard.Call()

	procEmptyClipboard.Call()

	utf16Chars, err := syscall.UTF16FromString(text)
	if err != nil {
		return err
	}
	byteLen := uintptr(len(utf16Chars) * 2)

	hMem, _, _ := procGlobalAlloc.Call(uintptr(gmemMoveable), byteLen)
	if hMem == 0 {
		return fmt.Errorf("GlobalAlloc failed")
	}

	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return fmt.Errorf("GlobalLock failed")
	}

	procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&utf16Chars[0])), byteLen)
	procGlobalUnlock.Call(hMem)

	r, _, _ := procSetClipboardData.Call(uintptr(cfUnicodeText), hMem)
	if r == 0 {
		return fmt.Errorf("SetClipboardData failed")
	}
	return nil
}

// GetClipboardText reads Unicode text currently present in the Windows clipboard
func GetClipboardText() (string, error) {
	r, _, _ := procIsClipboardFormatAvailable.Call(uintptr(cfUnicodeText))
	if r == 0 {
		return "", nil
	}
	var opened bool
	for i := 0; i < 5; i++ {
		r, _, _ = procOpenClipboard.Call(0)
		if r != 0 {
			opened = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !opened {
		return "", fmt.Errorf("failed to open Windows clipboard")
	}
	defer procCloseClipboard.Call()

	hMem, _, _ := procGetClipboardData.Call(uintptr(cfUnicodeText))
	if hMem == 0 {
		return "", nil
	}

	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return "", fmt.Errorf("GlobalLock failed")
	}
	defer procGlobalUnlock.Call(hMem)

	var u16 []uint16
	p := (*uint16)(unsafe.Pointer(ptr))
	for *p != 0 {
		u16 = append(u16, *p)
		p = (*uint16)(unsafe.Pointer(uintptr(unsafe.Pointer(p)) + 2))
	}
	return syscall.UTF16ToString(u16), nil
}

// GetClipboardSequence returns the current clipboard sequence number for change detection
func GetClipboardSequence() uint32 {
	seq, _, _ := procGetClipboardSequenceNumber.Call()
	return uint32(seq)
}

// SetClipboardTextAndPaste writes text into Windows clipboard natively in <1ms and synthesizes Ctrl+V
func SetClipboardTextAndPaste(text string) error {
	if text == "" {
		return nil
	}
	go func() {
		_ = SetClipboardText(text)
		time.Sleep(20 * time.Millisecond)
		procKeybdEvent.Call(0x11, 0, 0, remoteAccessMagicExtraInfo) // Ctrl down
		procKeybdEvent.Call(0x56, 0, 0, remoteAccessMagicExtraInfo) // 'V' down
		time.Sleep(20 * time.Millisecond)
		procKeybdEvent.Call(0x56, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // 'V' up
		procKeybdEvent.Call(0x11, 0, keyeventfKeyup, remoteAccessMagicExtraInfo) // Ctrl up
	}()
	return nil
}

var (
	privacyMu       sync.Mutex
	privacyHwnd     uintptr
	privacyThreadId uint32
)

// EnablePrivacyScreen toggles the driverless black privacy screen on the physical monitors.
// Uses SetWindowDisplayAffinity(hwnd, 0x00000011) (WDA_EXCLUDEFROMCAPTURE) so the local physical monitor
// is blacked out while DXGI desktop duplication continues capturing the underlying desktop cleanly.
func EnablePrivacyScreen(enable bool) error {
	privacyMu.Lock()
	defer privacyMu.Unlock()

	if enable {
		if privacyHwnd != 0 {
			return nil
		}
		readyCh := make(chan uintptr)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()

			threadId, _, _ := procGetCurrentThreadId.Call()
			privacyThreadId = uint32(threadId)

			className, _ := syscall.UTF16PtrFromString("RemoteAccess_Privacy_Curtain")
			hBlackBrush, _, _ := procGetStockObject.Call(4) // BLACK_BRUSH

			type wndClassExW struct {
				cbSize        uint32
				style         uint32
				lpfnWndProc   uintptr
				cbClsExtra    int32
				cbWndExtra    int32
				hInstance     uintptr
				hIcon         uintptr
				hCursor       uintptr
				hbrBackground uintptr
				lpszMenuName  *uint16
				lpszClassName *uint16
				hIconSm       uintptr
			}

			wndProcCallback := syscall.NewCallback(func(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
				switch msg {
				case 0x000F: // WM_PAINT
					var ps struct {
						hdc         uintptr
						fErase      int32
						rcPaint     struct{ Left, Top, Right, Bottom int32 }
						fRestore    int32
						fIncUpdate  int32
						rgbReserved [32]byte
					}
					hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
					if hdc != 0 {
						procSetTextColor.Call(hdc, 0x00AAAAAA) // Soft light gray
						procSetBkMode.Call(hdc, 1)            // TRANSPARENT
						var rc struct{ Left, Top, Right, Bottom int32 }
						procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
						txt, _ := syscall.UTF16FromString("🔒 Sessão de Suporte Remoto em Andamento\nTela física ocultada por privacidade")
						procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&txt[0])), uintptr(len(txt)-1), uintptr(unsafe.Pointer(&rc)), 0x01|0x04|0x10)
						procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
					}
					return 0
				case 0x0002: // WM_DESTROY
					procPostQuitMessage.Call(0)
					return 0
				}
				ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
				return ret
			})

			var wc wndClassExW
			wc.cbSize = uint32(unsafe.Sizeof(wc))
			wc.lpfnWndProc = wndProcCallback
			wc.lpszClassName = className
			wc.hbrBackground = hBlackBrush
			procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

			vx, _, _ := procGetSystemMetrics.Call(76) // SM_XVIRTUALSCREEN
			vy, _, _ := procGetSystemMetrics.Call(77) // SM_YVIRTUALSCREEN
			vw, _, _ := procGetSystemMetrics.Call(78) // SM_CXVIRTUALSCREEN
			vh, _, _ := procGetSystemMetrics.Call(79) // SM_CYVIRTUALSCREEN

			title, _ := syscall.UTF16PtrFromString("RemoteAccess Privacy Screen")
			hwnd, _, _ := procCreateWindowExW.Call(
				0x00000008|0x00000080, // WS_EX_TOPMOST | WS_EX_TOOLWINDOW
				uintptr(unsafe.Pointer(className)),
				uintptr(unsafe.Pointer(title)),
				0x80000000|0x10000000, // WS_POPUP | WS_VISIBLE
				vx, vy, vw, vh,
				0, 0, 0, 0,
			)

			if hwnd == 0 {
				readyCh <- 0
				return
			}

			// Apply WDA_EXCLUDEFROMCAPTURE (0x00000011) so DWM renders window to physical display,
			// but DXGI desktop duplication excludes it and captures the actual desktop behind it!
			procSetWindowDisplayAffinity.Call(hwnd, 0x00000011)

			readyCh <- hwnd

			var msg struct {
				hwnd    uintptr
				message uint32
				wParam  uintptr
				lParam  uintptr
				time    uint32
				pt      struct{ x, y int32 }
			}

			for {
				ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
				if int32(ret) <= 0 {
					break
				}
				procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
				procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
			}
		}()

		hwnd := <-readyCh
		if hwnd == 0 {
			return fmt.Errorf("failed to create privacy screen window")
		}
		privacyHwnd = hwnd
		return nil
	}

	if privacyHwnd == 0 {
		return nil
	}
	procPostMessageW.Call(privacyHwnd, 0x0010, 0, 0) // WM_CLOSE
	if privacyThreadId != 0 {
		procPostThreadMessageW.Call(uintptr(privacyThreadId), 0x0012, 0, 0) // WM_QUIT
	}
	privacyHwnd = 0
	privacyThreadId = 0
	return nil
}

// IsPrivacyScreenEnabled returns whether the physical privacy curtain is currently active
func IsPrivacyScreenEnabled() bool {
	privacyMu.Lock()
	defer privacyMu.Unlock()
	return privacyHwnd != 0
}
