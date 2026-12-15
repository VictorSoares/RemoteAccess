//go:build linux

package input

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"image"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"
)

var (
	x11Mu          sync.Mutex
	xConn          *xgb.Conn
	xRoot          xproto.Window
	xMinKeycode    xproto.Keycode
	xMaxKeycode    xproto.Keycode
	xKeysymsPerKC  int
	xKeysymToCode  map[xproto.Keysym]keyMapping
	activeBounds   image.Rectangle
	activeBoundsMu sync.RWMutex

	clipCacheMu   sync.Mutex
	clipLastCheck time.Time
	clipLastSeq   uint32
)

type keyMapping struct {
	keycode xproto.Keycode
	shift   bool
}

func ensureX11() (*xgb.Conn, xproto.Window, error) {
	x11Mu.Lock()
	defer x11Mu.Unlock()

	if xConn != nil {
		return xConn, xRoot, nil
	}

	conn, err := xgb.NewConn()
	if err != nil {
		return nil, 0, err
	}
	if err := xtest.Init(conn); err != nil {
		conn.Close()
		return nil, 0, err
	}

	setup := xproto.Setup(conn)
	root := setup.DefaultScreen(conn).Root

	xConn = conn
	xRoot = root
	xMinKeycode = setup.MinKeycode
	xMaxKeycode = setup.MaxKeycode
	loadKeymapLocked()

	return xConn, xRoot, nil
}

func loadKeymapLocked() {
	count := byte(xMaxKeycode - xMinKeycode + 1)
	reply, err := xproto.GetKeyboardMapping(xConn, xMinKeycode, count).Reply()
	if err != nil || reply == nil {
		return
	}
	perKC := int(reply.KeysymsPerKeycode)
	xKeysymsPerKC = perKC
	xKeysymToCode = make(map[xproto.Keysym]keyMapping, int(count)*2)

	for i := 0; i < int(count); i++ {
		kc := xproto.Keycode(int(xMinKeycode) + i)
		base := i * perKC
		if base >= len(reply.Keysyms) {
			break
		}
		// Column 0: unshifted, Column 1: shifted
		if ks0 := reply.Keysyms[base]; ks0 != 0 {
			if _, exists := xKeysymToCode[ks0]; !exists {
				xKeysymToCode[ks0] = keyMapping{keycode: kc, shift: false}
			}
		}
		if perKC > 1 && base+1 < len(reply.Keysyms) {
			if ks1 := reply.Keysyms[base+1]; ks1 != 0 {
				if _, exists := xKeysymToCode[ks1]; !exists {
					xKeysymToCode[ks1] = keyMapping{keycode: kc, shift: true}
				}
			}
		}
	}
}

func SetActiveMonitorBounds(b image.Rectangle) {
	activeBoundsMu.Lock()
	activeBounds = b
	activeBoundsMu.Unlock()
}

func MoveMouse(x, y float64) error {
	return MoveMouseAbsolute(x, y)
}

func MoveMouseAbsolute(ratioX, ratioY float64) error {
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

	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		w, h = 1920, 1080
	}
	targetX := b.Min.X + int(ratioX*float64(w))
	targetY := b.Min.Y + int(ratioY*float64(h))

	conn, root, err := ensureX11()
	if err != nil {
		return err
	}
	x11Mu.Lock()
	defer x11Mu.Unlock()
	return xtest.FakeInputChecked(conn, xproto.MotionNotify, 0, xproto.TimeCurrentTime, root, int16(targetX), int16(targetY), 0).Check()
}

func mapMouseButton(button int) byte {
	switch button {
	case 0:
		return 1 // Left
	case 1:
		return 2 // Middle
	case 2:
		return 3 // Right
	default:
		return 0
	}
}

func MouseDown(button int) error {
	btn := mapMouseButton(button)
	if btn == 0 {
		return nil
	}
	conn, root, err := ensureX11()
	if err != nil {
		return err
	}
	x11Mu.Lock()
	defer x11Mu.Unlock()
	return xtest.FakeInputChecked(conn, xproto.ButtonPress, btn, xproto.TimeCurrentTime, root, 0, 0, 0).Check()
}

func MouseUp(button int) error {
	btn := mapMouseButton(button)
	if btn == 0 {
		return nil
	}
	conn, root, err := ensureX11()
	if err != nil {
		return err
	}
	x11Mu.Lock()
	defer x11Mu.Unlock()
	return xtest.FakeInputChecked(conn, xproto.ButtonRelease, btn, xproto.TimeCurrentTime, root, 0, 0, 0).Check()
}

func MouseWheel(deltaY int) error {
	var btn byte
	if deltaY > 0 {
		btn = 4 // Scroll Up
	} else if deltaY < 0 {
		btn = 5 // Scroll Down
	} else {
		return nil
	}
	conn, root, err := ensureX11()
	if err != nil {
		return err
	}
	x11Mu.Lock()
	defer x11Mu.Unlock()
	_ = xtest.FakeInputChecked(conn, xproto.ButtonPress, btn, xproto.TimeCurrentTime, root, 0, 0, 0).Check()
	return xtest.FakeInputChecked(conn, xproto.ButtonRelease, btn, xproto.TimeCurrentTime, root, 0, 0, 0).Check()
}

func fakeKey(kc xproto.Keycode, press bool) error {
	conn, root, err := ensureX11()
	if err != nil {
		return err
	}
	evType := byte(xproto.KeyRelease)
	if press {
		evType = xproto.KeyPress
	}
	x11Mu.Lock()
	defer x11Mu.Unlock()
	return xtest.FakeInputChecked(conn, evType, byte(kc), xproto.TimeCurrentTime, root, 0, 0, 0).Check()
}

func KeyDown(key, code string, keyCode int) error {
	return KeyDownEx(key, code, keyCode, false, false, false, false)
}

func KeyUp(key, code string, keyCode int) error {
	return KeyUpEx(key, code, keyCode, false, false, false, false)
}

func KeyDownEx(key, code string, keyCode int, alt, ctrl, shift, meta bool) error {
	km, ok := resolveX11Key(key, code, keyCode)
	if !ok {
		return nil
	}
	return fakeKey(km.keycode, true)
}

func KeyUpEx(key, code string, keyCode int, alt, ctrl, shift, meta bool) error {
	km, ok := resolveX11Key(key, code, keyCode)
	if !ok {
		return nil
	}
	return fakeKey(km.keycode, false)
}

func SyncModifiers(alt, ctrl, shift, meta bool) {}

func AutoUnstickModifiers(alt, ctrl, shift, meta bool) {}

func ReleaseAllModifierKeys() {
	modSyms := []xproto.Keysym{
		0xFFE1, // Shift_L
		0xFFE2, // Shift_R
		0xFFE3, // Control_L
		0xFFE4, // Control_R
		0xFFE9, // Alt_L
		0xFFEA, // Alt_R
		0xFFEB, // Super_L
		0xFFEC, // Super_R
		0xFE03, // ISO_Level3_Shift
	}
	if _, _, err := ensureX11(); err != nil {
		return
	}
	x11Mu.Lock()
	var kcs []xproto.Keycode
	for _, sym := range modSyms {
		if km, ok := xKeysymToCode[sym]; ok {
			kcs = append(kcs, km.keycode)
		}
	}
	x11Mu.Unlock()
	for _, kc := range kcs {
		_ = fakeKey(kc, false)
	}
}

func tapKeySyms(syms ...xproto.Keysym) {
	if _, _, err := ensureX11(); err != nil {
		return
	}
	x11Mu.Lock()
	var kcs []xproto.Keycode
	for _, sym := range syms {
		if km, ok := xKeysymToCode[sym]; ok {
			kcs = append(kcs, km.keycode)
		}
	}
	x11Mu.Unlock()
	if len(kcs) != len(syms) {
		return
	}
	for _, kc := range kcs {
		_ = fakeKey(kc, true)
	}
	for i := len(kcs) - 1; i >= 0; i-- {
		_ = fakeKey(kcs[i], false)
	}
}

func SendCtrlShortcut(vk uint16) {
	var sym xproto.Keysym
	switch vk {
	case 0x41: // 'A'
		sym = 'a'
	case 0x43: // 'C'
		sym = 'c'
	case 0x56: // 'V'
		sym = 'v'
	case 0x5A: // 'Z'
		sym = 'z'
	default:
		return
	}
	tapKeySyms(0xFFE3, sym) // Control_L + char
}

func SendUnicodeChar(r rune) error {
	if _, _, err := ensureX11(); err != nil {
		return err
	}
	var sym xproto.Keysym
	if r >= 0x20 && r <= 0xFF {
		sym = xproto.Keysym(r)
	} else {
		sym = xproto.Keysym(0x01000000 | uint32(r))
	}
	x11Mu.Lock()
	km, ok := xKeysymToCode[sym]
	shiftKM, hasShift := xKeysymToCode[0xFFE1]
	x11Mu.Unlock()
	if !ok {
		return nil
	}
	if km.shift && hasShift {
		_ = fakeKey(shiftKM.keycode, true)
	}
	_ = fakeKey(km.keycode, true)
	_ = fakeKey(km.keycode, false)
	if km.shift && hasShift {
		_ = fakeKey(shiftKM.keycode, false)
	}
	return nil
}

func OpenStartMenu()     { tapKeySyms(0xFFEB) }
func OpenFileExplorer()  { _ = exec.Command("xdg-open", ".").Start() }
func OpenRunDialog()     { tapKeySyms(0xFFE9, 0xFFC0) } // Alt+F2
func SendCtrlAltDel()    { tapKeySyms(0xFFE3, 0xFFE9, 0xFFFF) }
func SendSAS_CAD() error { SendCtrlAltDel(); return nil }
func OpenTaskManager() error {
	tapKeySyms(0xFFE3, 0xFFE1, 0xFF1B) // Ctrl+Shift+Esc
	return nil
}
func LockWorkStation() error {
	if err := exec.Command("loginctl", "lock-session").Run(); err != nil {
		_ = exec.Command("xdg-screensaver", "lock").Start()
	}
	return nil
}
func LockWorkstation()                  { _ = LockWorkStation() }
func SetSuspendState() error            { return exec.Command("systemctl", "suspend").Start() }
func SuspendMachine()                   { _ = SetSuspendState() }
func SystemReboot() error               { return exec.Command("systemctl", "reboot").Start() }
func RebootMachine() error              { return SystemReboot() }
func SystemShutdown() error             { return exec.Command("systemctl", "poweroff").Start() }
func ShutdownMachine() error            { return SystemShutdown() }
func SetBlockInput(block bool) error    { return nil }
func BlockLocalInput(block bool) error  { return nil }
func ShowDesktop()                      { tapKeySyms(0xFFEB, 'd') }
func CloseActiveWindow()                { tapKeySyms(0xFFE9, 0xFFC1) } // Alt+F4
func SwitchWindowAltTab()               { tapKeySyms(0xFFE9, 0xFF09) } // Alt+Tab
func BringAppToFront()                  {}
func FlashAppWindow()                   {}
func PlayNotificationSound()            {}
func InstallHooks()                     {}
func UninstallHooks()                   {}
func EnablePrivacyScreen(e bool) error  { return nil }
func IsPrivacyScreenEnabled() bool      { return false }

func SetClipboardText(text string) error {
	if _, err := exec.LookPath("xclip"); err == nil {
		cmd := exec.Command("xclip", "-selection", "clipboard")
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	}
	if _, err := exec.LookPath("xsel"); err == nil {
		cmd := exec.Command("xsel", "--clipboard", "--input")
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	}
	return fmt.Errorf("clipboard tool not found (install xclip or xsel)")
}

func GetClipboardText() (string, error) {
	var out bytes.Buffer
	if _, err := exec.LookPath("xclip"); err == nil {
		cmd := exec.Command("xclip", "-selection", "clipboard", "-o")
		cmd.Stdout = &out
		if err := cmd.Run(); err == nil {
			return out.String(), nil
		}
	}
	if _, err := exec.LookPath("xsel"); err == nil {
		cmd := exec.Command("xsel", "--clipboard", "--output")
		cmd.Stdout = &out
		if err := cmd.Run(); err == nil {
			return out.String(), nil
		}
	}
	return "", nil
}

func GetClipboardSequence() uint32 {
	clipCacheMu.Lock()
	if time.Since(clipLastCheck) < 500*time.Millisecond {
		seq := clipLastSeq
		clipCacheMu.Unlock()
		return seq
	}
	clipLastCheck = time.Now()
	clipCacheMu.Unlock()

	txt, err := GetClipboardText()
	if err != nil || txt == "" {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(txt))
	seq := h.Sum32()

	clipCacheMu.Lock()
	clipLastSeq = seq
	clipCacheMu.Unlock()
	return seq
}

func SetClipboardTextAndPaste(text string) error {
	if err := SetClipboardText(text); err != nil {
		return err
	}
	time.Sleep(30 * time.Millisecond)
	SendCtrlShortcut(0x56) // Ctrl+V
	return nil
}

func resolveX11Key(key, code string, keyCode int) (keyMapping, bool) {
	if _, _, err := ensureX11(); err != nil {
		return keyMapping{}, false
	}

	sym := domToX11Keysym(key, code)
	if sym == 0 {
		return keyMapping{}, false
	}

	x11Mu.Lock()
	defer x11Mu.Unlock()
	km, ok := xKeysymToCode[sym]
	return km, ok
}

var domCodeToKeysym = map[string]xproto.Keysym{
	"Backspace":    0xFF08,
	"Tab":          0xFF09,
	"Enter":        0xFF0D,
	"NumpadEnter":  0xFF8D,
	"Pause":        0xFF13,
	"CapsLock":     0xFFE5,
	"Escape":       0xFF1B,
	"Space":        0x0020,
	"PageUp":       0xFF55,
	"PageDown":     0xFF56,
	"End":          0xFF57,
	"Home":         0xFF50,
	"ArrowLeft":    0xFF51,
	"ArrowUp":      0xFF52,
	"ArrowRight":   0xFF53,
	"ArrowDown":    0xFF54,
	"PrintScreen":  0xFF61,
	"Insert":       0xFF63,
	"Delete":       0xFFFF,
	"ShiftLeft":    0xFFE1,
	"ShiftRight":   0xFFE2,
	"ControlLeft":  0xFFE3,
	"ControlRight": 0xFFE4,
	"AltLeft":      0xFFE9,
	"AltRight":     0xFE03,
	"MetaLeft":     0xFFEB,
	"MetaRight":    0xFFEC,
	"ContextMenu":  0xFF67,
	"NumLock":      0xFF7F,
	"ScrollLock":   0xFF14,
	"F1":           0xFFBE,
	"F2":           0xFFBF,
	"F3":           0xFFC0,
	"F4":           0xFFC1,
	"F5":           0xFFC2,
	"F6":           0xFFC3,
	"F7":           0xFFC4,
	"F8":           0xFFC5,
	"F9":           0xFFC6,
	"F10":          0xFFC7,
	"F11":          0xFFC8,
	"F12":          0xFFC9,
	"Semicolon":    ';',
	"Equal":        '=',
	"Comma":        ',',
	"Minus":        '-',
	"Period":       '.',
	"Slash":        '/',
	"Backquote":    '`',
	"BracketLeft":  '[',
	"Backslash":    '\\',
	"BracketRight": ']',
	"Quote":        '\'',
}

func domToX11Keysym(key, code string) xproto.Keysym {
	if sym, ok := domCodeToKeysym[code]; ok {
		return sym
	}
	if len(code) == 4 && strings.HasPrefix(code, "Key") {
		ch := code[3]
		if ch >= 'A' && ch <= 'Z' {
			return xproto.Keysym(ch + 32) // lowercase Latin keysym
		}
	}
	if len(code) == 6 && strings.HasPrefix(code, "Digit") {
		ch := code[5]
		if ch >= '0' && ch <= '9' {
			return xproto.Keysym(ch)
		}
	}
	if len(code) == 7 && strings.HasPrefix(code, "Numpad") {
		ch := code[6]
		if ch >= '0' && ch <= '9' {
			return xproto.Keysym(0xFFB0 + uint32(ch-'0'))
		}
	}
	if utf8.RuneCountInString(key) == 1 {
		r, _ := utf8.DecodeRuneInString(key)
		if r >= 0x20 && r <= 0xFF {
			return xproto.Keysym(r)
		}
		if r > 0xFF {
			return xproto.Keysym(0x01000000 | uint32(r))
		}
	}
	return 0
}
