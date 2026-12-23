//go:build windows

package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Windows Registry Auto-start management (HKCU - No Admin Needed)
var (
	advapi32          = syscall.NewLazyDLL("advapi32.dll")
	shell32           = syscall.NewLazyDLL("shell32.dll")
	procRegOpenKeyEx  = advapi32.NewProc("RegOpenKeyExW")
	procRegSetValue   = advapi32.NewProc("RegSetValueExW")
	procRegDeleteVal  = advapi32.NewProc("RegDeleteValueW")
	procRegCloseKey   = advapi32.NewProc("RegCloseKey")
	procIsUserAnAdmin = shell32.NewProc("IsUserAnAdmin")
	procShellExecuteW = shell32.NewProc("ShellExecuteW")
)

const (
	hkeyCurrentUser  = 0x80000001
	hkeyLocalMachine = 0x80000002
	keyAllAccess     = 0xF003F
	regSz            = 1
)

// IsAdmin returns true if current process is running with elevated administrator privileges
func IsAdmin() bool {
	if procIsUserAnAdmin.Find() == nil {
		ret, _, _ := procIsUserAnAdmin.Call()
		return ret != 0
	}
	return false
}

// IsInstalled returns true if running from Program Files
func IsInstalled() bool {
	exePath, err := os.Executable()
	if err != nil {
		return false
	}
	progFiles := os.Getenv("ProgramFiles")
	if progFiles != "" && strings.HasPrefix(strings.ToLower(exePath), strings.ToLower(progFiles)) {
		return true
	}
	return false
}

// ElevateSelf triggers UAC prompt to restart current executable as Administrator
func ElevateSelf(args string) error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		trimmed = "-elevate"
	} else if !strings.Contains(trimmed, "-elevate") && !strings.Contains(trimmed, "-install") && !strings.Contains(trimmed, "-uninstall") {
		trimmed = "-elevate " + trimmed
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exePath)
	params, _ := syscall.UTF16PtrFromString(trimmed)
	dir := filepath.Dir(exePath)
	dirPtr, _ := syscall.UTF16PtrFromString(dir)

	ret, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		uintptr(unsafe.Pointer(dirPtr)),
		1, // SW_SHOWNORMAL
	)
	if ret <= 32 {
		return fmt.Errorf("solicitação de elevação cancelada ou falhou (código %d)", ret)
	}
	return nil
}

// InstallAsAdmin installs the application into Program Files and sets up elevated auto-start
func (cm *ConfigManager) InstallAsAdmin() error {
	if !IsAdmin() {
		return ElevateSelf("-install")
	}

	progFiles := os.Getenv("ProgramFiles")
	if progFiles == "" {
		progFiles = `C:\Program Files`
	}
	targetDir := filepath.Join(progFiles, "RemoteAccess")
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return fmt.Errorf("falha ao criar diretório em Program Files: %w", err)
	}

	targetExe := filepath.Join(targetDir, "RemoteAccess.exe")
	currentExe, err := os.Executable()
	if err != nil {
		return err
	}

	if strings.ToLower(currentExe) != strings.ToLower(targetExe) {
		inputData, err := os.ReadFile(currentExe)
		if err != nil {
			return fmt.Errorf("falha ao ler executável atual: %w", err)
		}
		// Stop Windows Service first so SCM does not respawn worker mid-copy
		stopSvc := exec.Command("sc.exe", "stop", "RemoteAccessService")
		stopSvc.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: 0x08000000,
		}
		_ = stopSvc.Run()
		time.Sleep(400 * time.Millisecond)

		// Safely terminate any older instance running in target directory (excluding current installer process)
		myPID := os.Getpid()
		killCmd := fmt.Sprintf("Get-Process -Name 'RemoteAccess' -ErrorAction SilentlyContinue | Where-Object { $_.Id -ne %d } | Stop-Process -Force", myPID)
		psCmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", killCmd)
		psCmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: 0x08000000,
		}
		_ = psCmd.Run()
		time.Sleep(350 * time.Millisecond)

		if err := os.WriteFile(targetExe, inputData, 0755); err != nil {
			return fmt.Errorf("falha ao copiar executável para %s: %w", targetExe, err)
		}
		// Grant Builtin\Users (S-1-5-32-545) Read+Execute so -tray-only works in user session
		aclCmd := exec.Command("icacls", targetExe, "/grant", "*S-1-5-32-545:(RX)")
		aclCmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: 0x08000000,
		}
		_ = aclCmd.Run()
	}

	// Register in Windows Programs & Features (appwiz.cpl)
	_ = RegisterInUninstall(targetExe, targetDir)

	// Create Start Menu shortcut
	_ = CreateStartMenuShortcut(targetExe, targetDir)

	// Update executable path
	cm.executable = targetExe
	_ = cm.SetAutoStart(true)

	return nil
}

func (cm *ConfigManager) SetAutoStart(enable bool) error {
	cm.mu.Lock()
	cm.Data.AutoStart = enable
	cm.mu.Unlock()
	_ = cm.Save()

	subKey, _ := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Run`)
	valueName, _ := syscall.UTF16PtrFromString("RemoteAccess")

	// If admin, we can also register in HKLM for all users
	rootKey := uintptr(hkeyCurrentUser)
	if IsAdmin() {
		rootKey = uintptr(hkeyLocalMachine)
	}

	var hKey uintptr
	ret, _, _ := procRegOpenKeyEx.Call(
		rootKey,
		uintptr(unsafe.Pointer(subKey)),
		0,
		uintptr(keyAllAccess),
		uintptr(unsafe.Pointer(&hKey)),
	)
	if ret != 0 {
		// Fallback to HKCU if HKLM fails
		rootKey = uintptr(hkeyCurrentUser)
		ret, _, _ = procRegOpenKeyEx.Call(
			rootKey,
			uintptr(unsafe.Pointer(subKey)),
			0,
			uintptr(keyAllAccess),
			uintptr(unsafe.Pointer(&hKey)),
		)
		if ret != 0 {
			return fmt.Errorf("failed to open registry key: code %d", ret)
		}
	}
	defer procRegCloseKey.Call(hKey)

	if enable {
		// Run in background without automatically launching browser
		cmdLine := fmt.Sprintf("\"%s\" -no-browser", cm.executable)
		valBytes, _ := syscall.UTF16FromString(cmdLine)

		ret, _, _ = procRegSetValue.Call(
			hKey,
			uintptr(unsafe.Pointer(valueName)),
			0,
			uintptr(regSz),
			uintptr(unsafe.Pointer(&valBytes[0])),
			uintptr(len(valBytes)*2),
		)
		if ret != 0 {
			return fmt.Errorf("failed to set registry value: code %d", ret)
		}
	} else {
		procRegDeleteVal.Call(hKey, uintptr(unsafe.Pointer(valueName)))
	}

	return nil
}
