//go:build windows

package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutex                = kernel32.NewProc("CreateMutexW")
	procCloseHandle                = kernel32.NewProc("CloseHandle")
	procCreateToolhelp32Snapshot   = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW            = kernel32.NewProc("Process32FirstW")
	procProcess32NextW             = kernel32.NewProc("Process32NextW")
	procOpenProcess                = kernel32.NewProc("OpenProcess")
	procTerminateProcess           = kernel32.NewProc("TerminateProcess")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	procProcessIdToSessionId       = kernel32.NewProc("ProcessIdToSessionId")

	user32                       = syscall.NewLazyDLL("user32.dll")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procShowWindow               = user32.NewProc("ShowWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procIsWindow                 = user32.NewProc("IsWindow")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsIconic                 = user32.NewProc("IsIconic")
	procIsZoomed                 = user32.NewProc("IsZoomed")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")

	advapi32                                                 = syscall.NewLazyDLL("advapi32.dll")
	procConvertStringSecurityDescriptorToSecurityDescriptorW = advapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	procLocalFree                                            = kernel32.NewProc("LocalFree")

	shell32                                     = syscall.NewLazyDLL("shell32.dll")
	procExtractIconExW                          = shell32.NewProc("ExtractIconExW")
	procSetCurrentProcessExplicitAppUserModelID = shell32.NewProc("SetCurrentProcessExplicitAppUserModelID")
	procSendMessageW                            = user32.NewProc("SendMessageW")

	appMutex      uintptr
	userTrayMutex uintptr

	windowSizeGuardOnce sync.Once
	appWindowCmd        *exec.Cmd
	appWindowCmdMu      sync.Mutex
)

const (
	wmSetIcon = 0x0080
	iconSmall = 0
	iconBig   = 1
)

type securityAttributes struct {
	nLength              uint32
	lpSecurityDescriptor uintptr
	bInheritHandle       int32
}

func setWindowsAppUserModelID() {
	if procSetCurrentProcessExplicitAppUserModelID.Find() == nil {
		appID, _ := syscall.UTF16PtrFromString("RemoteAccess.Portable")
		procSetCurrentProcessExplicitAppUserModelID.Call(uintptr(unsafe.Pointer(appID)))
	}
}

func getEveryoneSecurityAttributes() (*securityAttributes, uintptr) {
	// "D:(A;;GA;;;WD)" = DACL with Generic All granted to Everyone (World)
	// Ensures mutex can be accessed across both Medium and High integrity (UAC) processes
	sddl, _ := syscall.UTF16PtrFromString("D:(A;;GA;;;WD)")
	var pSD uintptr
	ret, _, _ := procConvertStringSecurityDescriptorToSecurityDescriptorW.Call(
		uintptr(unsafe.Pointer(sddl)),
		1, // SDDL_REVISION_1
		uintptr(unsafe.Pointer(&pSD)),
		0,
	)
	if ret != 0 && pSD != 0 {
		sa := &securityAttributes{
			nLength:              uint32(unsafe.Sizeof(securityAttributes{})),
			lpSecurityDescriptor: pSD,
			bInheritHandle:       0,
		}
		return sa, pSD
	}
	return nil, 0
}

type processEntry32W struct {
	dwSize              uint32
	cntUsage            uint32
	th32ProcessID       uint32
	th32DefaultHeapID   uintptr
	th32ModuleID        uint32
	cntThreads          uint32
	th32ParentProcessID uint32
	pcPriClassBase      int32
	dwFlags             uint32
	szExeFile           [260]uint16
}

func sweepExistingInstances(currentPID int, forceTakeover bool) {
	// TH32CS_SNAPPROCESS = 0x00000002
	hSnap, _, _ := procCreateToolhelp32Snapshot.Call(2, 0)
	if hSnap == 0 || hSnap == uintptr(syscall.InvalidHandle) {
		return
	}
	defer procCloseHandle.Call(hSnap)

	currentExe, _ := os.Executable()
	currentBase := filepath.Base(currentExe)

	var entry processEntry32W
	entry.dwSize = uint32(unsafe.Sizeof(entry))

	ret, _, _ := procProcess32FirstW.Call(hSnap, uintptr(unsafe.Pointer(&entry)))
	var targetPIDs []uint32
	parentPID := os.Getppid()

	for ret != 0 {
		pid := entry.th32ProcessID
		if int(pid) != currentPID && int(pid) != parentPID && pid > 4 {
			exeName := syscall.UTF16ToString(entry.szExeFile[:])
			isMatch := strings.EqualFold(exeName, "RemoteAccess.exe") ||
				(currentBase != "" && strings.EqualFold(exeName, currentBase)) ||
				(strings.HasSuffix(strings.ToLower(exeName), ".exe") && strings.Contains(strings.ToLower(exeName), "remoteaccess"))
			if isMatch {
				// Nunca encerrar o serviço Windows rodando na Sessão 0
				var sessID uint32
				rSess, _, _ := procProcessIdToSessionId.Call(uintptr(pid), uintptr(unsafe.Pointer(&sessID)))
				if rSess != 0 && sessID == 0 {
					ret, _, _ = procProcess32NextW.Call(hSnap, uintptr(unsafe.Pointer(&entry)))
					continue
				}
				targetPIDs = append(targetPIDs, pid)
			}
		}
		ret, _, _ = procProcess32NextW.Call(hSnap, uintptr(unsafe.Pointer(&entry)))
	}

	if len(targetPIDs) == 0 {
		return
	}

	log.Printf("[Instâncias] Detectadas %d instâncias anteriores de RemoteAccess (PIDs: %v)", len(targetPIDs), targetPIDs)

	if forceTakeover {
		client := &http.Client{Timeout: 300 * time.Millisecond}
		for port := 8080; port < 8090; port++ {
			resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/app-terminate", port))
			if err == nil && resp != nil {
				_ = resp.Body.Close()
			}
		}
		time.Sleep(300 * time.Millisecond)

		for _, pid := range targetPIDs {
			hProc, _, _ := procOpenProcess.Call(0x0001, 0, uintptr(pid))
			if hProc != 0 {
				procTerminateProcess.Call(hProc, 0)
				procCloseHandle.Call(hProc)
				log.Printf("[Instâncias] Processo anterior PID %d finalizado para takeover.", pid)
			}
		}
		time.Sleep(200 * time.Millisecond)

		profileDir := filepath.Join(os.TempDir(), "RemoteAccess_WebProfile")
		cleanupStaleEdgeProfile(profileDir)
	}
}

func syncProgramFilesExe() {
	progFiles := os.Getenv("ProgramFiles")
	if progFiles == "" {
		progFiles = `C:\Program Files`
	}
	targetDir := filepath.Join(progFiles, "RemoteAccess")
	targetExe := filepath.Join(targetDir, "RemoteAccess.exe")
	currentExe, err := os.Executable()
	if err != nil {
		return
	}
	if strings.EqualFold(filepath.Clean(currentExe), filepath.Clean(targetExe)) {
		return
	}
	if _, err := os.Stat(targetDir); err == nil {
		data, err := os.ReadFile(currentExe)
		if err == nil && len(data) > 0 {
			_ = os.WriteFile(targetExe, data, 0755)
			log.Printf("[Instalação] Executável em %s sincronizado automaticamente.", targetExe)
		}
	}
}

func acquireSingleInstanceLock(maxWait time.Duration) bool {
	name, _ := syscall.UTF16PtrFromString("Local\\RemoteAccess_SingleInstance_Mutex")
	deadline := time.Now().Add(maxWait)

	sa, pSD := getEveryoneSecurityAttributes()
	if pSD != 0 {
		defer procLocalFree.Call(pSD)
	}

	var saPtr uintptr
	if sa != nil {
		saPtr = uintptr(unsafe.Pointer(sa))
	}

	for {
		hMutex, _, err := procCreateMutex.Call(saPtr, 1, uintptr(unsafe.Pointer(name)))
		if hMutex != 0 {
			if err == syscall.ERROR_ALREADY_EXISTS {
				procCloseHandle.Call(hMutex)
			} else {
				appMutex = hMutex
				return true
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func releaseSingleInstanceLock() {
	if appMutex != 0 {
		procCloseHandle.Call(appMutex)
		appMutex = 0
	}
}

func acquireUserTrayLock() bool {
	name, _ := syscall.UTF16PtrFromString("Local\\RemoteAccess_UserTray_Mutex")
	sa, pSD := getEveryoneSecurityAttributes()
	if pSD != 0 {
		defer procLocalFree.Call(pSD)
	}
	var saPtr uintptr
	if sa != nil {
		saPtr = uintptr(unsafe.Pointer(sa))
	}
	hMutex, _, err := procCreateMutex.Call(saPtr, 1, uintptr(unsafe.Pointer(name)))
	if hMutex == 0 {
		return false
	}
	if err == syscall.ERROR_ALREADY_EXISTS {
		procCloseHandle.Call(hMutex)
		return false
	}
	userTrayMutex = hMutex
	return true
}

func releaseUserTrayLock() {
	if userTrayMutex != 0 {
		procCloseHandle.Call(userTrayMutex)
		userTrayMutex = 0
	}
}

func isRemoteAccessAppWindow(hwnd uintptr) bool {
	r, _, _ := procIsWindow.Call(hwnd)
	if r == 0 {
		return false
	}

	var clsBuf [256]uint16
	procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&clsBuf[0])), 256)
	cls := syscall.UTF16ToString(clsBuf[:])
	if cls != "Chrome_WidgetWin_1" {
		return false
	}

	var buf [256]uint16
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), 256)
	title := syscall.UTF16ToString(buf[:])
	titleLower := strings.ToLower(title)

	for _, forbidden := range []string{
		"antigravity", "visual studio", "code", "cursor", "obsidian",
		"bate-papo", "chat", "discord", "slack", "teams",
	} {
		if strings.Contains(titleLower, forbidden) {
			return false
		}
	}

	if !strings.EqualFold(title, "RemoteAccess") && !strings.HasPrefix(title, "RemoteAccess - http") && !strings.Contains(title, "127.0.0.1") {
		return false
	}
	if strings.Contains(titleLower, "google chrome") || strings.Contains(titleLower, "microsoft edge") {
		return false
	}

	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return false
	}

	hProc, _, _ := procOpenProcess.Call(0x1000, 0, uintptr(pid))
	if hProc != 0 {
		defer procCloseHandle.Call(hProc)
		var imgBuf [512]uint16
		size := uint32(len(imgBuf))
		rImg, _, _ := procQueryFullProcessImageNameW.Call(hProc, 0, uintptr(unsafe.Pointer(&imgBuf[0])), uintptr(unsafe.Pointer(&size)))
		if rImg != 0 {
			exePath := syscall.UTF16ToString(imgBuf[:size])
			exeName := strings.ToLower(filepath.Base(exePath))
			if exeName != "msedge.exe" {
				return false
			}
		}
	}

	return true
}

func bringWindowToFront() bool {
	var targetHWND uintptr
	cb := syscall.NewCallback(func(hwnd uintptr, lParam uintptr) uintptr {
		vis, _, _ := procIsWindowVisible.Call(hwnd)
		min, _, _ := procIsIconic.Call(hwnd)
		if vis == 0 && min == 0 {
			return 1
		}

		if isRemoteAccessAppWindow(hwnd) {
			targetHWND = hwnd
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)

	if targetHWND != 0 {
		procShowWindow.Call(targetHWND, 9)
		procSetForegroundWindow.Call(targetHWND)
		log.Println("[Janela] Janela ativa encontrada e restaurada para primeiro plano.")
		return true
	}
	return false
}

func cleanupStaleEdgeProfile(profileDir string) {
	psCmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command",
		`Get-CimInstance Win32_Process | Where-Object { $_.Name -eq 'msedge.exe' -and $_.CommandLine -like '*RemoteAccess_WebProfile*' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`,
	)
	psCmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000,
	}
	_ = psCmd.Run()

	lockFiles := []string{
		filepath.Join(profileDir, "SingletonLock"),
		filepath.Join(profileDir, "SingletonCookie"),
		filepath.Join(profileDir, "SingletonSocket"),
		filepath.Join(profileDir, "lockfile"),
	}
	for _, f := range lockFiles {
		_ = os.Remove(f)
	}
}

func killActiveAppWindow() {
	appWindowCmdMu.Lock()
	if appWindowCmd != nil && appWindowCmd.Process != nil {
		pid := appWindowCmd.Process.Pid
		_ = exec.Command("taskkill", "/F", "/T", "/PID", fmt.Sprintf("%d", pid)).Run()
		appWindowCmd = nil
	}
	appWindowCmdMu.Unlock()

	profileDir := filepath.Join(os.TempDir(), "RemoteAccess_WebProfile")
	cleanupStaleEdgeProfile(profileDir)
}

func startWindowSizeGuard() {
	windowSizeGuardOnce.Do(func() {
		type rect struct {
			left, top, right, bottom int32
		}

		go func() {
			ticker := time.NewTicker(40 * time.Millisecond)
			defer ticker.Stop()

			isVis := func(h uintptr) bool {
				r, _, _ := procIsWindowVisible.Call(h)
				return r != 0
			}

			var targetHWND uintptr
			var iconApplied bool
			var maximizedOnce bool
			findCb := syscall.NewCallback(func(hwnd uintptr, lParam uintptr) uintptr {
				if !isVis(hwnd) {
					return 1
				}
				if isRemoteAccessAppWindow(hwnd) {
					targetHWND = hwnd
					return 0
				}
				return 1
			})

			for range ticker.C {
				if targetHWND == 0 || !isVis(targetHWND) {
					targetHWND = 0
					iconApplied = false
					maximizedOnce = false
					procEnumWindows.Call(findCb, 0)
				}

				if targetHWND != 0 {
					if !iconApplied {
						iconApplied = true
						go func(h uintptr) {
							exePath, err := os.Executable()
							if err == nil {
								exeUtf16, _ := syscall.UTF16PtrFromString(exePath)
								var hLarge, hSmall uintptr
								procExtractIconExW.Call(uintptr(unsafe.Pointer(exeUtf16)), 0, uintptr(unsafe.Pointer(&hLarge)), uintptr(unsafe.Pointer(&hSmall)), 1)
								if hLarge != 0 {
									procSendMessageW.Call(h, wmSetIcon, iconBig, hLarge)
								}
								if hSmall != 0 {
									procSendMessageW.Call(h, wmSetIcon, iconSmall, hSmall)
								}
							}
						}(targetHWND)
					}

					isMin, _, _ := procIsIconic.Call(targetHWND)
					if isMin != 0 {
						continue
					}
					if !maximizedOnce {
						maximizedOnce = true
						isMaxInit, _, _ := procIsZoomed.Call(targetHWND)
						if isMaxInit == 0 {
							procShowWindow.Call(targetHWND, 3) // SW_MAXIMIZE
							continue
						}
					}
					isMax, _, _ := procIsZoomed.Call(targetHWND)
					if isMax != 0 {
						continue
					}

					var r rect
					ret, _, _ := procGetWindowRect.Call(targetHWND, uintptr(unsafe.Pointer(&r)))
					if ret != 0 {
						w := r.right - r.left
						h := r.bottom - r.top
						if w < 540 || h < 580 {
							newW := w
							newH := h
							if newW < 540 {
								newW = 540
							}
							if newH < 580 {
								newH = 580
							}
							procSetWindowPos.Call(targetHWND, 0, 0, 0, uintptr(newW), uintptr(newH), 0x0002|0x0004|0x0010)
						}
					}
				}
			}
		}()
	})
}

func runNativeAppWindow(url string) {
	if bringWindowToFront() {
		return
	}

	edgePaths := []string{
		os.Getenv("ProgramFiles(x86)") + `\Microsoft\Edge\Application\msedge.exe`,
		os.Getenv("ProgramFiles") + `\Microsoft\Edge\Application\msedge.exe`,
		os.Getenv("LocalAppData") + `\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	}

	profileDir := filepath.Join(os.TempDir(), "RemoteAccess_WebProfile")
	_ = os.MkdirAll(profileDir, 0755)
	cleanupStaleEdgeProfile(profileDir)

	for _, edgePath := range edgePaths {
		if _, err := os.Stat(edgePath); err == nil {
			edgeArgs := []string{
				fmt.Sprintf("--app=%s", url),
				fmt.Sprintf("--user-data-dir=%s", profileDir),
				"--app-id=RemoteAccess.Portable",
				"--start-maximized",
				"--window-size=1280,820",
				"--new-window",
				"--no-first-run",
				"--no-default-browser-check",
				"--disable-background-mode",
				"--disable-background-networking",
				"--disable-component-update",
				"--disable-sync",
			}
			if strings.EqualFold(os.Getenv("USERNAME"), "SYSTEM") || strings.Contains(strings.ToLower(os.Getenv("USERPROFILE")), "systemprofile") {
				edgeArgs = append(edgeArgs, "--no-sandbox")
			}
			cmd := exec.Command(edgePath, edgeArgs...)
			if err := cmd.Start(); err == nil {
				appWindowCmdMu.Lock()
				appWindowCmd = cmd
				appWindowCmdMu.Unlock()
				log.Printf("[Janela] Janela desktop nativa iniciada via Edge (%s)", edgePath)
				startWindowSizeGuard()
				return
			}
		}
	}

	log.Println("[Janela] Edge não encontrado diretamente, abrindo navegador padrão...")
	shell32 := syscall.NewLazyDLL("shell32.dll")
	procShellExecute := shell32.NewProc("ShellExecuteW")
	verb, _ := syscall.UTF16PtrFromString("open")
	targetURL, _ := syscall.UTF16PtrFromString(url)
	procShellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(targetURL)), 0, 0, 1)
	startWindowSizeGuard()
}
