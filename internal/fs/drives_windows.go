//go:build windows

package fs

import (
	"fmt"
	"syscall"
)

// ListDrives returns the available storage drive letters on Windows (e.g. ["C:\\", "D:\\"])
func ListDrives() []string {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	getLogicalDrives := kernel32.NewProc("GetLogicalDrives")

	bitmask, _, _ := getLogicalDrives.Call()
	if bitmask == 0 {
		return []string{"C:\\"}
	}

	var drives []string
	for i := 0; i < 26; i++ {
		if (bitmask & (1 << i)) != 0 {
			driveLetter := fmt.Sprintf("%c:\\", 'A'+i)
			drives = append(drives, driveLetter)
		}
	}

	if len(drives) == 0 {
		return []string{"C:\\"}
	}
	return drives
}
