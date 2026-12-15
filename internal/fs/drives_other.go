//go:build !windows

package fs

// ListDrives returns the root filesystem path on Unix-like systems.
func ListDrives() []string {
	return []string{"/"}
}
