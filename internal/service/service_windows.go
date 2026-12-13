//go:build windows

package service

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	ServiceName        = "RemoteAccessService"
	ServiceDisplayName = "RemoteAccess Remote Desktop Service"
	ServiceDescription = "Serviço de segundo plano do RemoteAccess para acesso não supervisionado (Unattended Access), persistência de inicialização e controle nativo de telas elevadas e UAC."
)

// RemoteAccessService implementa a interface svc.Handler para o Windows Service Control Manager.
type RemoteAccessService struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// Execute é o callback principal chamado pelo Windows SCM.
func (s *RemoteAccessService) Execute(args []string, r <-chan svc.ChangeRequest, changesReq chan<- svc.Status) (ssec bool, errno uint32) {
	const cmdsAccepted = svc.AcceptStop | svc.AcceptShutdown | svc.AcceptSessionChange
	changesReq <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel

	// Reaplica a política de reinício automático (idempotente; roda como SYSTEM; falha não é fatal)
	go func() {
		if err := EnsureRecovery(); err != nil {
			log.Printf("[Serviço] Aviso: EnsureRecovery falhou: %v", err)
		}
	}()

	// Inicia a orquestração de workers de sessão
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runSessionOrchestrator(ctx)
	}()

	changesReq <- svc.Status{State: svc.Running, Accepts: cmdsAccepted}
	log.Printf("[Serviço] %s iniciado com sucesso (PID %d).", ServiceName, os.Getpid())

	for change := range r {
		switch change.Cmd {
		case svc.Interrogate:
			changesReq <- change.CurrentStatus
		case svc.Stop, svc.Shutdown:
			log.Printf("[Serviço] Sinal de encerramento recebido (cmd=%d). Parando workers...", change.Cmd)
			changesReq <- svc.Status{State: svc.StopPending}
			cancel()
			s.wg.Wait()
			changesReq <- svc.Status{State: svc.Stopped}
			return false, 0
		case svc.SessionChange:
			// Trata notificações de sessão (logon, logoff, console connect/disconnect, lock/unlock)
			notification := change.EventType
			log.Printf("[Serviço] Mudança de sessão do Windows detectada (EventType: 0x%x)", notification)
			// Notifica orquestrador para reavaliar a sessão de console ativa
			TriggerSessionCheck()
		default:
			log.Printf("[Serviço] Comando SCM não reconhecido: %d", change.Cmd)
		}
	}

	return false, 0
}

// IsWindowsService verifica se o processo atual foi disparado pelo SCM do Windows.
func IsWindowsService() bool {
	isSvc, err := svc.IsWindowsService()
	if err != nil {
		return false
	}
	return isSvc
}

// RunService executa o serviço no loop do SCM.
func RunService() error {
	return svc.Run(ServiceName, &RemoteAccessService{})
}

// InstallService registra o RemoteAccess como serviço no Windows SCM.
func InstallService(exePath string) error {
	if exePath == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			return fmt.Errorf("não foi possível obter o caminho do executável: %w", err)
		}
	}
	exePath, err := filepath.Abs(exePath)
	if err != nil {
		return fmt.Errorf("caminho absoluto inválido: %w", err)
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("falha ao conectar ao Gerenciador de Serviços (SCM): %w", err)
	}
	defer m.Disconnect()

	// Verifica se já existe
	s, err := m.OpenService(ServiceName)
	if err == nil {
		s.Close()
		return fmt.Errorf("o serviço %s já está instalado", ServiceName)
	}

	// Cria o serviço com inicialização automática e recuperação
	s, err = m.CreateService(
		ServiceName,
		exePath,
		mgr.Config{
			ServiceType:      windows.SERVICE_WIN32_OWN_PROCESS,
			StartType:        mgr.StartAutomatic,
			ErrorControl:    mgr.ErrorNormal,
			DisplayName:     ServiceDisplayName,
			Description:     ServiceDescription,
			DelayedAutoStart: false,
		},
		"-service",
	)
	if err != nil {
		return fmt.Errorf("falha ao criar serviço no SCM: %w", err)
	}
	defer s.Close()

	// Configura ações de recuperação: reiniciar o serviço após falha (5 segundos)
	applyRecovery(s)

	log.Printf("[Serviço] %s instalado com sucesso no Windows SCM.", ServiceName)
	return nil
}

// applyRecovery configura reinício automático do serviço (sempre reinicia, inclusive quando o
// processo sai com código de erro sem crashar) para nunca perder o acesso remoto.
func applyRecovery(s *mgr.Service) {
	recoveryActions := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 10 * time.Second},
	}
	if err := s.SetRecoveryActions(recoveryActions, 86400); err != nil { // Reset period 24h
		log.Printf("[Serviço] Aviso: falha ao configurar ações de recuperação: %v", err)
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		log.Printf("[Serviço] Aviso: falha ao habilitar recuperação em saída com erro: %v", err)
	}
}

// EnsureRecovery reaplica a política de reinício automático em um serviço já instalado
// (instalações anteriores não tinham o flag de falha sem crash). Idempotente; requer admin.
func EnsureRecovery() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("falha ao conectar ao SCM: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		return fmt.Errorf("serviço %s não encontrado: %w", ServiceName, err)
	}
	defer s.Close()

	applyRecovery(s)
	return nil
}

// UninstallService interrompe e remove o serviço do Windows SCM.
func UninstallService() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("falha ao conectar ao SCM: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		return fmt.Errorf("serviço %s não encontrado para desinstalação: %w", ServiceName, err)
	}
	defer s.Close()

	// Se estiver rodando, para primeiro
	status, err := s.Query()
	if err == nil && status.State != svc.Stopped {
		_, _ = s.Control(svc.Stop)
		// Aguarda até 5 segundos para parar
		for i := 0; i < 10; i++ {
			time.Sleep(500 * time.Millisecond)
			st, err := s.Query()
			if err == nil && st.State == svc.Stopped {
				break
			}
		}
	}

	if err := s.Delete(); err != nil {
		return fmt.Errorf("falha ao excluir serviço: %w", err)
	}

	log.Printf("[Serviço] %s desinstalado com sucesso do Windows SCM.", ServiceName)
	return nil
}

// StartService inicia o serviço via SCM.
func StartService() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("falha ao conectar ao SCM: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		return fmt.Errorf("serviço %s não encontrado: %w", ServiceName, err)
	}
	defer s.Close()

	if err := s.Start(); err != nil {
		return fmt.Errorf("falha ao iniciar o serviço: %w", err)
	}
	return nil
}

// StopService para o serviço via SCM.
func StopService() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("falha ao conectar ao SCM: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(ServiceName)
	if err != nil {
		return fmt.Errorf("serviço %s não encontrado: %w", ServiceName, err)
	}
	defer s.Close()

	status, err := s.Control(svc.Stop)
	if err != nil {
		return fmt.Errorf("falha ao enviar comando de parada: %w", err)
	}
	log.Printf("[Serviço] Comando stop enviado. Estado atual: %d", status.State)
	return nil
}

// QueryStatus retorna o estado atual do serviço ("Running", "Stopped", "Not Installed", etc.)
// utilizando acesso somente leitura (SC_MANAGER_CONNECT / SERVICE_QUERY_STATUS), funcionando
// também quando chamado por usuários padrão sem elevação UAC.
func QueryStatus() (string, error) {
	hSCM, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "Unknown", err
	}
	defer windows.CloseServiceHandle(hSCM)

	svcNamePtr, err := windows.UTF16PtrFromString(ServiceName)
	if err != nil {
		return "Error", err
	}

	hSvc, err := windows.OpenService(hSCM, svcNamePtr, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return "Not Installed", nil
	}
	defer windows.CloseServiceHandle(hSvc)

	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(hSvc, &st); err != nil {
		return "Error", err
	}

	switch st.CurrentState {
	case windows.SERVICE_STOPPED:
		return "Stopped", nil
	case windows.SERVICE_START_PENDING:
		return "StartPending", nil
	case windows.SERVICE_STOP_PENDING:
		return "StopPending", nil
	case windows.SERVICE_RUNNING:
		return "Running", nil
	case windows.SERVICE_CONTINUE_PENDING:
		return "ContinuePending", nil
	case windows.SERVICE_PAUSE_PENDING:
		return "PausePending", nil
	case windows.SERVICE_PAUSED:
		return "Paused", nil
	default:
		return fmt.Sprintf("State_%d", st.CurrentState), nil
	}
}
