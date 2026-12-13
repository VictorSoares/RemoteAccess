//go:build !windows

package vdisplay

// Detect: plataformas não-Windows não usam display virtual.
func Detect() Status {
	return Status{ActiveDisplays: 1, Width: 1920, Height: 1080}
}
