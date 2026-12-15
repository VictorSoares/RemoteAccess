//go:build !windows

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// IsAdmin returns true if running as root (UID 0).
func IsAdmin() bool {
	return os.Geteuid() == 0
}

// IsInstalled returns true if running from a system binary directory.
func IsInstalled() bool {
	exePath, err := os.Executable()
	if err != nil {
		return false
	}
	return strings.HasPrefix(exePath, "/usr/local/bin/") ||
		strings.HasPrefix(exePath, "/usr/bin/") ||
		strings.HasPrefix(exePath, "/opt/remoteaccess/")
}

// ElevateSelf is a no-op on non-Windows systems (use sudo or systemd).
func ElevateSelf(args string) error {
	return fmt.Errorf("elevação UAC disponível apenas no Windows; execute com sudo ou systemd no Linux")
}

// InstallAsAdmin installs the binary into /usr/local/bin/remoteaccess when running as root.
func (cm *ConfigManager) InstallAsAdmin() error {
	if !IsAdmin() {
		return fmt.Errorf("execute com sudo para instalar em /usr/local/bin")
	}
	targetExe := "/usr/local/bin/remoteaccess"
	currentExe, err := os.Executable()
	if err != nil {
		return err
	}
	if filepath.Clean(currentExe) != targetExe {
		data, err := os.ReadFile(currentExe)
		if err != nil {
			return err
		}
		if err := os.WriteFile(targetExe, data, 0755); err != nil {
			return err
		}
	}
	cm.executable = targetExe
	return cm.SetAutoStart(true)
}

// SetAutoStart manages XDG autostart (~/.config/autostart/remoteaccess.desktop) on Linux.
func (cm *ConfigManager) SetAutoStart(enable bool) error {
	cm.mu.Lock()
	cm.Data.AutoStart = enable
	cm.mu.Unlock()
	_ = cm.Save()

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	autostartDir := filepath.Join(home, ".config", "autostart")
	desktopPath := filepath.Join(autostartDir, "remoteaccess.desktop")

	if !enable {
		_ = os.Remove(desktopPath)
		return nil
	}

	if err := os.MkdirAll(autostartDir, 0755); err != nil {
		return err
	}
	desktopEntry := fmt.Sprintf("[Desktop Entry]\nType=Application\nName=RemoteAccess\nExec=%q -no-browser\nX-GNOME-Autostart-enabled=true\nTerminal=false\n", cm.executable)
	return os.WriteFile(desktopPath, []byte(desktopEntry), 0644)
}
