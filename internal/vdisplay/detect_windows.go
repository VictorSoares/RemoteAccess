//go:build windows

package vdisplay

import "syscall"

var (
	user32         = syscall.NewLazyDLL("user32.dll")
	procGetMetrics = user32.NewProc("GetSystemMetrics")
	smCXScreen     = 0
	smCYScreen     = 1
	smCMonitors    = 80
)

// Detect lê o estado atual dos displays (somente leitura).
func Detect() Status {
	w, _, _ := procGetMetrics.Call(uintptr(smCXScreen))
	h, _, _ := procGetMetrics.Call(uintptr(smCYScreen))
	n, _, _ := procGetMetrics.Call(uintptr(smCMonitors))
	return Classify(int(n), int(w), int(h))
}
