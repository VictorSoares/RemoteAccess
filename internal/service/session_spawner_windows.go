//go:build windows

package service

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                      = syscall.NewLazyDLL("kernel32.dll")
	advapi32                      = syscall.NewLazyDLL("advapi32.dll")
	userenv                       = syscall.NewLazyDLL("userenv.dll")
	wtsapi32                      = syscall.NewLazyDLL("wtsapi32.dll")
	procWTSGetActiveConsoleSessionId = kernel32.NewProc("WTSGetActiveConsoleSessionId")
	procWTSQueryUserToken         = wtsapi32.NewProc("WTSQueryUserToken")
	procDuplicateTokenEx          = advapi32.NewProc("DuplicateTokenEx")
	procCreateProcessAsUserW      = advapi32.NewProc("CreateProcessAsUserW")
	procCreateEnvironmentBlock    = userenv.NewProc("CreateEnvironmentBlock")
	procDestroyEnvironmentBlock   = userenv.NewProc("DestroyEnvironmentBlock")

	sessionTriggerChan = make(chan struct{}, 1)
)

// TriggerSessionCheck aciona uma reavaliação imediata da sessão de console ativa.
func TriggerSessionCheck() {
	select {
	case sessionTriggerChan <- struct{}{}:
	default:
	}
}

// GetActiveConsoleSessionID obtém o ID da sessão ativa no console físico do Windows.
func GetActiveConsoleSessionID() uint32 {
	ret, _, _ := procWTSGetActiveConsoleSessionId.Call()
	return uint32(ret)
}

type workerHandle struct {
	pid      uint32
	handle   windows.Handle
	done     chan struct{}
	exitCode uint32
}

func (w *workerHandle) isAlive() bool {
	if w == nil {
		return false
	}
	select {
	case <-w.done:
		return false
	default:
		return true
	}
}

// runSessionOrchestrator gerencia o ciclo de vida do worker na sessão interativa do usuário.
func (s *RemoteAccessService) runSessionOrchestrator(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	var (
		currentSessionID uint32 = 0xFFFFFFFF
		activeWorker     *workerHandle
		activeTray       *workerHandle
		lastTrayAttempt  time.Time
		workerMu         sync.Mutex
	)

	stopWorker := func() {
		workerMu.Lock()
		w := activeWorker
		activeWorker = nil
		t := activeTray
		activeTray = nil
		workerMu.Unlock()
		if t != nil && t.isAlive() {
			if proc, err := os.FindProcess(int(t.pid)); err == nil {
				_ = proc.Kill()
			}
			select {
			case <-t.done:
			case <-time.After(1 * time.Second):
			}
		}
		if w != nil && w.isAlive() {
			log.Printf("[Orquestrador] Encerrando worker de sessão anterior (PID %d)...", w.pid)
			if proc, err := os.FindProcess(int(w.pid)); err == nil {
				_ = proc.Kill()
			}
			select {
			case <-w.done:
			case <-time.After(2 * time.Second):
			}
		}
	}

	defer stopWorker()

	for {
		select {
		case <-ctx.Done():
			stopWorker()
			return
		case <-sessionTriggerChan:
			// Notificação assíncrona recebida do SCM
		case <-ticker.C:
			// Verificação periódica de saúde do worker
		}

		sessionID := GetActiveConsoleSessionID()
		if sessionID == 0xFFFFFFFF {
			// Nenhuma sessão de console ativa no momento
			continue
		}

		workerMu.Lock()
		workerAlive := activeWorker.isAlive()
		trayAlive := activeTray.isAlive()
		workerMu.Unlock()

		// Se a sessão mudou (troca de usuário ou console reconectado) ou worker morreu, inicia na sessão ativa
		if sessionID != currentSessionID || !workerAlive {
			if sessionID != currentSessionID {
				log.Printf("[Orquestrador] Sessão de console alterada: %d ➔ %d. Ajustando worker...", currentSessionID, sessionID)
				stopWorker()
				currentSessionID = sessionID
			}

			w, err := spawnSessionWorker(sessionID)
			if err != nil {
				log.Printf("[Orquestrador] Tentativa de iniciar worker na sessão %d falhou: %v. Tentando novamente...", sessionID, err)
				time.Sleep(2 * time.Second)
				continue
			}

			workerMu.Lock()
			activeWorker = w
			workerMu.Unlock()

			// Aguarda a varredura inicial de instâncias do worker antes de subir a bandeja do usuário
			go func(sID uint32) {
				time.Sleep(1500 * time.Millisecond)
				t := spawnUserTrayCompanion(sID)
				if t != nil {
					workerMu.Lock()
					activeTray = t
					lastTrayAttempt = time.Now()
					workerMu.Unlock()
				}
			}(sessionID)
		} else if !trayAlive && time.Since(lastTrayAttempt) >= 10*time.Second {
			workerMu.Lock()
			lastTrayAttempt = time.Now()
			workerMu.Unlock()
			if t := spawnUserTrayCompanion(sessionID); t != nil {
				workerMu.Lock()
				activeTray = t
				workerMu.Unlock()
			}
		}
	}
}

// launchInSession duplica o token fornecido, vincula à sessão alvo e inicia o executável atual com os argumentos informados.
func launchInSession(baseToken windows.Token, sessionID uint32, args string, setSessionID bool) (windows.ProcessInformation, error) {
	var pi windows.ProcessInformation

	exePath, err := os.Executable()
	if err != nil {
		return pi, fmt.Errorf("falha ao resolver executável: %w", err)
	}
	exePath, _ = filepath.Abs(exePath)

	var hPrimaryToken windows.Token
	const (
		securityImpersonation = 2
		tokenPrimary          = 1
	)
	r1, _, errSys := procDuplicateTokenEx.Call(
		uintptr(baseToken),
		uintptr(windows.MAXIMUM_ALLOWED),
		0,
		uintptr(securityImpersonation),
		uintptr(tokenPrimary),
		uintptr(unsafe.Pointer(&hPrimaryToken)),
	)
	if r1 == 0 {
		return pi, fmt.Errorf("DuplicateTokenEx falhou: %v", errSys)
	}
	defer hPrimaryToken.Close()

	if setSessionID {
		sid := sessionID
		if err := windows.SetTokenInformation(
			hPrimaryToken,
			windows.TokenSessionId,
			(*byte)(unsafe.Pointer(&sid)),
			uint32(unsafe.Sizeof(sid)),
		); err != nil {
			return pi, fmt.Errorf("SetTokenInformation(TokenSessionId=%d) falhou: %w", sessionID, err)
		}
	}

	var envBlock uintptr
	r1, _, _ = procCreateEnvironmentBlock.Call(uintptr(unsafe.Pointer(&envBlock)), uintptr(hPrimaryToken), 0)
	if r1 != 0 {
		defer procDestroyEnvironmentBlock.Call(envBlock)
	}

	cmdLine := fmt.Sprintf("\"%s\" %s", exePath, args)
	cmdLineUtf16, err := syscall.UTF16PtrFromString(cmdLine)
	if err != nil {
		return pi, err
	}

	desktopName, _ := syscall.UTF16PtrFromString(`winsta0\default`)
	si := windows.StartupInfo{
		Desktop: desktopName,
		Flags:   windows.STARTF_USESHOWWINDOW,
	}
	si.Cb = uint32(unsafe.Sizeof(si))

	creationFlags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW)
	r1, _, errSys = procCreateProcessAsUserW.Call(
		uintptr(hPrimaryToken),
		0,
		uintptr(unsafe.Pointer(cmdLineUtf16)),
		0,
		0,
		0,
		uintptr(creationFlags),
		envBlock,
		0,
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	if r1 == 0 {
		return pi, fmt.Errorf("CreateProcessAsUser falhou: %v", errSys)
	}
	return pi, nil
}

// spawnUserTrayCompanion lança o ícone de bandeja leve no contexto do usuário logado na sessão.
func spawnUserTrayCompanion(sessionID uint32) *workerHandle {
	var hUserToken windows.Token
	r1, _, _ := procWTSQueryUserToken.Call(uintptr(sessionID), uintptr(unsafe.Pointer(&hUserToken)))
	if r1 == 0 {
		return nil
	}
	defer hUserToken.Close()

	pi, err := launchInSession(hUserToken, sessionID, "-tray-only -no-browser", false)
	if err != nil {
		log.Printf("[Orquestrador] Aviso ao iniciar bandeja do usuário na sessão %d: %v", sessionID, err)
		return nil
	}
	_ = windows.CloseHandle(pi.Thread)

	h := &workerHandle{
		pid:    pi.ProcessId,
		handle: pi.Process,
		done:   make(chan struct{}),
	}
	go func() {
		defer close(h.done)
		_, _ = windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		_ = windows.CloseHandle(pi.Process)
	}()
	return h
}

// spawnSessionWorker lança o RemoteAccess na sessão interativa (Sessão 1+) com privilégio SYSTEM
// duplicando o token do serviço e vinculando-o ao SessionId ativo.
// Isso garante acesso total ao Secure Desktop (UAC / Winlogon) e janelas elevadas (Task Manager).
func spawnSessionWorker(sessionID uint32) (*workerHandle, error) {
	var hSystemToken windows.Token
	err := windows.OpenProcessToken(
		windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_ADJUST_SESSIONID,
		&hSystemToken,
	)
	if err != nil {
		r1, _, errSys := procWTSQueryUserToken.Call(uintptr(sessionID), uintptr(unsafe.Pointer(&hSystemToken)))
		if r1 == 0 {
			return nil, fmt.Errorf("OpenProcessToken (%v) e WTSQueryUserToken(sessão %d) falharam: %v", err, sessionID, errSys)
		}
	}
	defer hSystemToken.Close()

	args := fmt.Sprintf("-session-worker -session-id=%d -no-browser", sessionID)
	pi, err := launchInSession(hSystemToken, sessionID, args, true)
	if err != nil {
		return nil, err
	}

	_ = windows.CloseHandle(pi.Thread)
	log.Printf("[Orquestrador] Worker iniciado com sucesso na sessão %d (PID %d).", sessionID, pi.ProcessId)

	w := &workerHandle{
		pid:    pi.ProcessId,
		handle: pi.Process,
		done:   make(chan struct{}),
	}

	// Monitora o término real do processo pelo handle Win32 e registra o código de saída
	go func(wh *workerHandle, sID uint32) {
		_, _ = windows.WaitForSingleObject(wh.handle, windows.INFINITE)
		var code uint32
		_ = windows.GetExitCodeProcess(wh.handle, &code)
		wh.exitCode = code
		_ = windows.CloseHandle(wh.handle)
		close(wh.done)
		log.Printf("[Orquestrador] Worker da sessão %d (PID %d) finalizou (ExitCode: 0x%x).", sID, wh.pid, code)
		TriggerSessionCheck()
	}(w, sessionID)

	return w, nil
}
