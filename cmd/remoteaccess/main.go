package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"remoteaccess/internal/config"
	"remoteaccess/internal/elevation"
	"remoteaccess/internal/logger"
	"remoteaccess/internal/protocol"
	"remoteaccess/internal/server"
	"remoteaccess/internal/service"
	"remoteaccess/internal/tray"
	"remoteaccess/internal/updater"
	"remoteaccess/internal/vdisplay"
)

const version = protocol.AppVersion

var shutdownMu sync.Mutex

func runUserTrayCompanion(port int, openWindow bool) {
	cfg := config.LoadConfig()
	url := fmt.Sprintf("http://127.0.0.1:%d", port)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	var trayMgr *tray.TrayManager
	trayMgr = tray.StartTray(cfg.Data.ID, true, func() {
		runNativeAppWindow(url)
	}, nil, func() {
		killActiveAppWindow()
		if trayMgr != nil {
			trayMgr.Remove()
		}
		releaseUserTrayLock()
		os.Exit(0)
	})
	defer func() {
		if trayMgr != nil {
			trayMgr.Remove()
		}
		releaseUserTrayLock()
	}()

	if openWindow {
		runNativeAppWindow(url)
	}

	<-stop
}

func findRunningLocalPort() int {
	for port := 8080; port < 8095; port++ {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 80*time.Millisecond)
		if err == nil {
			conn.Close()
			return port
		}
	}
	return 8080
}

func waitForRunningLocalPort(timeout time.Duration) int {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 120 * time.Millisecond}
	for time.Now().Before(deadline) {
		for port := 8080; port < 8095; port++ {
			resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/host-info", port))
			if err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return port
				}
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return findRunningLocalPort()
}

// terminateAppSession performs complete, graceful and guaranteed process termination.
func terminateAppSession(srv *server.LocalServer) {
	log.Println("[RemoteAccess] Encerrando instância e liberando recursos...")
	elevation.RevokeElevation()
	killActiveAppWindow()
	releaseSingleInstanceLock()

	if srv != nil {
		done := make(chan struct{})
		go func() {
			srv.Shutdown()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(350 * time.Millisecond):
			log.Println("[RemoteAccess] Shutdown finalizado por timeout de segurança.")
		}
	}
	os.Exit(0)
}

func findAvailablePort(startPort int) int {
	for port := startPort; port < startPort+100; port++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			_ = ln.Close()
			return port
		}
	}
	return startPort
}

func isLoopbackPortAvailable(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func resolveConfigDirOverride(flagDir string) string {
	if d := strings.TrimSpace(flagDir); d != "" {
		return d
	}
	return strings.TrimSpace(os.Getenv("REMOTEACCESS_CONFIG_DIR"))
}

func shouldPerformTakeover(isolated bool) bool {
	return !isolated
}

func main() {
	updater.CleanupOldBinary()

	portFlag := flag.Int("port", 8080, "Porta local para o painel de controle")
	noBrowser := flag.Bool("no-browser", false, "Modo silencioso de segundo plano (para inicializacao com Windows)")
	autostart := flag.Bool("autostart", false, "Ativar inicialização automática com o Windows")
	installFlag := flag.Bool("install", false, "Instalar no Program Files com privilégios de Administrador")
	uninstallFlag := flag.Bool("uninstall", false, "Desinstalar o RemoteAccess do sistema")
	uninstallStage2Flag := flag.Bool("uninstall-stage2", false, "Estágio 2 interno da desinstalação")
	silentFlag := flag.Bool("silent", false, "Modo silencioso (sem caixas de diálogo)")
	elevateFlag := flag.Bool("elevate", false, "Reiniciar como Administrador")
	defaultPwd := flag.String("password", "", "Definir senha padrao")
	serviceFlag := flag.Bool("service", false, "Executar no modo Windows Service (gerenciado pelo SCM)")
	serviceInstallFlag := flag.Bool("service-install", false, "Instalar o RemoteAccessService no Windows SCM")
	serviceUninstallFlag := flag.Bool("service-uninstall", false, "Desinstalar o RemoteAccessService do Windows SCM")
	serviceStartFlag := flag.Bool("service-start", false, "Iniciar o RemoteAccessService")
	serviceStopFlag := flag.Bool("service-stop", false, "Parar o RemoteAccessService")
	serviceStatusFlag := flag.Bool("service-status", false, "Consultar status do RemoteAccessService")
	sessionWorkerFlag := flag.Bool("session-worker", false, "Executar como worker de sessão interativa lançado pelo serviço")
	sessionIDFlag := flag.Int("session-id", -1, "ID da sessão do Windows atendida pelo worker")
	trayOnlyFlag := flag.Bool("tray-only", false, "Executar apenas o ícone da bandeja no contexto do usuário")
	adminHelperFlag := flag.Bool("admin-helper", false, "Executar como helper administrativo temporário (uso interno via pkexec)")
	adminSocketFlag := flag.String("socket", "", "Caminho do socket Unix para o helper administrativo")
	adminPeerUIDFlag := flag.Int("peer-uid", -1, "UID autorizado a se conectar ao helper administrativo")
	adminTTLFlag := flag.Duration("ttl", elevation.DefaultLeaseTTL, "Tempo máximo de vida do helper administrativo")
	isolatedFlag := flag.Bool("isolated", false, "Executar instância isolada (não encerra outras instâncias e exige diretório de configuração próprio)")
	configDirFlag := flag.String("config-dir", "", "Diretório explícito de configuração e logs (equivalente a REMOTEACCESS_CONFIG_DIR)")
	flag.Parse()

	if *configDirFlag != "" {
		_ = os.Setenv("REMOTEACCESS_CONFIG_DIR", *configDirFlag)
	}

	if *isolatedFlag {
		if resolveConfigDirOverride(*configDirFlag) == "" {
			log.Fatalf("[Isolamento] Modo -isolated exige -config-dir ou REMOTEACCESS_CONFIG_DIR para não compartilhar config/ID com a instância ativa.")
		}
		if *installFlag || *uninstallFlag || *autostart || *serviceInstallFlag || *serviceUninstallFlag || *serviceStartFlag || *serviceStopFlag {
			log.Fatalf("[Isolamento] Modo -isolated não permite alterar instalação, autostart ou serviços do sistema.")
		}
	}

	if *adminHelperFlag {
		if err := elevation.RunHelperServer(*adminSocketFlag, *adminPeerUIDFlag, *adminTTLFlag); err != nil {
			log.Fatalf("[AdminHelper] Falha ao executar helper administrativo: %v", err)
		}
		os.Exit(0)
	}

	setWindowsAppUserModelID()

	// -1a. Modo Serviço Windows (iniciado pelo SCM)
	if *serviceFlag || service.IsWindowsService() {
		if err := service.RunService(); err != nil {
			log.Fatalf("[Serviço] Falha crítica ao executar serviço: %v", err)
		}
		os.Exit(0)
	}

	// -1b. Comandos de Gerenciamento do Serviço Windows via CLI
	if *serviceInstallFlag {
		if !config.IsAdmin() {
			if err := config.ElevateSelf("-service-install"); err != nil {
				log.Fatalf("[Serviço] Falha ao solicitar elevação para instalar serviço: %v", err)
			}
			os.Exit(0)
		}
		exePath, _ := os.Executable()
		if err := service.InstallService(exePath); err != nil {
			log.Fatalf("[Serviço] Erro ao instalar serviço: %v", err)
		}
		_ = service.StartService()
		log.Println("[Serviço] RemoteAccessService instalado e iniciado com sucesso no Windows!")
		os.Exit(0)
	}

	if *serviceUninstallFlag {
		if !config.IsAdmin() {
			if err := config.ElevateSelf("-service-uninstall"); err != nil {
				log.Fatalf("[Serviço] Falha ao solicitar elevação para desinstalar serviço: %v", err)
			}
			os.Exit(0)
		}
		if err := service.UninstallService(); err != nil {
			log.Fatalf("[Serviço] Erro ao desinstalar serviço: %v", err)
		}
		log.Println("[Serviço] RemoteAccessService desinstalado com sucesso do Windows!")
		os.Exit(0)
	}

	if *serviceStartFlag {
		if !config.IsAdmin() {
			if err := config.ElevateSelf("-service-start"); err != nil {
				log.Fatalf("[Serviço] Falha ao solicitar elevação: %v", err)
			}
			os.Exit(0)
		}
		if err := service.StartService(); err != nil {
			log.Fatalf("[Serviço] Erro ao iniciar serviço: %v", err)
		}
		log.Println("[Serviço] RemoteAccessService iniciado com sucesso!")
		os.Exit(0)
	}

	if *serviceStopFlag {
		if !config.IsAdmin() {
			if err := config.ElevateSelf("-service-stop"); err != nil {
				log.Fatalf("[Serviço] Falha ao solicitar elevação: %v", err)
			}
			os.Exit(0)
		}
		if err := service.StopService(); err != nil {
			log.Fatalf("[Serviço] Erro ao parar serviço: %v", err)
		}
		log.Println("[Serviço] RemoteAccessService parado com sucesso!")
		os.Exit(0)
	}

	if *serviceStatusFlag {
		st, err := service.QueryStatus()
		if err != nil {
			log.Fatalf("[Serviço] Erro ao consultar status do serviço: %v", err)
		}
		log.Printf("[Serviço] Status do %s: %s", service.ServiceName, st)
		os.Exit(0)
	}

	// 0a. Estágio 2 interno da desinstalação
	if *uninstallStage2Flag {
		if err := config.UninstallStage2(*silentFlag); err != nil {
			log.Fatalf("[Desinstalação] Erro no estágio 2: %v", err)
		}
		os.Exit(0)
	}

	// 0b. Desinstalação (disparada pelo Windows / appwiz.cpl ou CLI)
	if *uninstallFlag {
		if err := config.Uninstall(*silentFlag); err != nil {
			log.Fatalf("[Desinstalação] Erro ao desinstalar: %v", err)
		}
		os.Exit(0)
	}

	// 1. If running as installer
	if *installFlag {
		if !config.IsAdmin() {
			if err := config.ElevateSelf("-install"); err != nil {
				log.Fatalf("[Instalação] Erro ao solicitar elevação: %v", err)
			}
			os.Exit(0)
		}
		cfg := config.LoadConfig()
		if err := cfg.InstallAsAdmin(); err != nil {
			log.Fatalf("[Instalação] Erro ao instalar: %v", err)
		}
		progFiles := os.Getenv("ProgramFiles")
		if progFiles == "" {
			progFiles = `C:\Program Files`
		}
		targetExe := filepath.Join(progFiles, "RemoteAccess", "RemoteAccess.exe")
		if err := service.InstallService(targetExe); err != nil {
			log.Printf("[Instalação] Aviso ao registrar serviço (pode já existir): %v", err)
		}
		if err := service.StartService(); err != nil {
			log.Printf("[Instalação] Aviso ao iniciar serviço: %v", err)
		}
		log.Println("[Instalação] RemoteAccess instalado com sucesso em Program Files com Serviço SYSTEM!")
		if !*silentFlag && !*noBrowser {
			config.ShowNativeMessageBox(
				"RemoteAccess Atualizado",
				"O RemoteAccess foi instalado e atualizado com sucesso em Program Files.\n\nO serviço já está ativo e pronto para conexões.",
				0x00000040, // MB_ICONINFORMATION
			)
		}
		if !*noBrowser {
			activePort := waitForRunningLocalPort(5 * time.Second)
			runNativeAppWindow(fmt.Sprintf("http://127.0.0.1:%d", activePort))
		}
		os.Exit(0)
	}

	// 2. If running as elevate request
	if *elevateFlag {
		if !config.IsAdmin() {
			_ = config.ElevateSelf("")
			os.Exit(0)
		}
	}

	// 2a. Modo bandeja leve no contexto do usuário (acompanha o serviço SYSTEM)
	if *trayOnlyFlag && runtime.GOOS == "windows" {
		if !acquireUserTrayLock() {
			os.Exit(0)
		}
		activePort := waitForRunningLocalPort(5 * time.Second)
		runUserTrayCompanion(activePort, !*noBrowser)
		os.Exit(0)
	}

	// 2b. Se o Serviço Windows já estiver rodando:
	// - Se o usuário abriu um RemoteAccess.exe mais novo de outra pasta, atualiza Program Files automaticamente.
	// - Caso contrário, abre a UI conectada ao worker SYSTEM e garante a bandeja do usuário.
	if !*isolatedFlag && !*sessionWorkerFlag && runtime.GOOS == "windows" {
		if st, err := service.QueryStatus(); err == nil && st == "Running" {
			progFiles := os.Getenv("ProgramFiles")
			if progFiles == "" {
				progFiles = `C:\Program Files`
			}
			installedExe := filepath.Join(progFiles, "RemoteAccess", "RemoteAccess.exe")
			currentExe, curErr := os.Executable()
			if curErr == nil && !strings.EqualFold(currentExe, installedExe) && !updater.FilesHaveSameSHA256(currentExe, installedExe) {
				log.Println("[Atualização] Nova versão detectada fora de Program Files. Solicitando confirmação do usuário...")
				shouldUpgrade := *silentFlag || *noBrowser
				if !shouldUpgrade {
					const mbYesNoQuestion = 0x00000004 | 0x00000020 // MB_YESNO | MB_ICONQUESTION
					const idYes = 6
					ans := config.ShowNativeMessageBox(
						"Atualização do RemoteAccess",
						"Uma versão mais nova do RemoteAccess foi detectada.\n\nDeseja substituir a versão instalada em Program Files agora?\n(Será solicitada permissão de Administrador para reiniciar o serviço.)",
						mbYesNoQuestion,
					)
					shouldUpgrade = (ans == idYes)
				}
				if shouldUpgrade {
					if err := config.ElevateSelf("-install"); err == nil {
						os.Exit(0)
					} else {
						log.Printf("[Atualização] Elevação não concedida (%v). Mantendo serviço atual.", err)
					}
				}
			}

			log.Println("[Serviço] RemoteAccessService já está ativo em modo SYSTEM. Conectando UI ao worker...")
			activePort := waitForRunningLocalPort(3 * time.Second)
			if acquireUserTrayLock() {
				runUserTrayCompanion(activePort, !*noBrowser)
			} else if !*noBrowser {
				runNativeAppWindow(fmt.Sprintf("http://127.0.0.1:%d", activePort))
			}
			os.Exit(0)
		}
	}

	// 3. Varredura ativa e takeover de instâncias anteriores (desativado em modo -isolated):
	// Em execução normal, encerra instâncias anteriores para assumir o controle limpo.
	isElevated := config.IsAdmin()
	if shouldPerformTakeover(*isolatedFlag) {
		sweepExistingInstances(os.Getpid(), true)

		// Acquire single-instance lock with retry
		maxWait := 1500 * time.Millisecond
		if *elevateFlag || isElevated {
			maxWait = 3 * time.Second
		}

		if !acquireSingleInstanceLock(maxWait) {
			sweepExistingInstances(os.Getpid(), true)
			if !acquireSingleInstanceLock(1 * time.Second) {
				log.Println("[Instâncias] Assumindo execução como instância primária do sistema.")
			}
		}
	} else {
		log.Printf("[Isolamento] Instância isolada iniciada (takeover desativado; config: %s).", resolveConfigDirOverride(*configDirFlag))
	}

	if isElevated {
		syncProgramFilesExe()
	}

	cfg := config.LoadConfig()

	// Initialize in-memory (and optional file) logging
	logger.InitLogger(cfg.Data.SaveLogFile)

	if *defaultPwd != "" {
		_ = cfg.SetPassword(*defaultPwd)
	}

	if *autostart {
		_ = cfg.SetAutoStart(true)
	}

	var port int
	if *isolatedFlag {
		if !isLoopbackPortAvailable(*portFlag) {
			log.Fatalf("[Isolamento] Porta 127.0.0.1:%d já está em uso; informe outra porta com -port.", *portFlag)
		}
		port = *portFlag
	} else {
		port = findAvailablePort(*portFlag)
	}
	srv := server.NewLocalServer(cfg)

	url := fmt.Sprintf("http://127.0.0.1:%d", port)

	adminStatus := "Usuário Padrão (Portátil)"
	if *sessionWorkerFlag {
		adminStatus = fmt.Sprintf("Serviço SYSTEM (Worker Sessão %d - Acesso Total UAC)", *sessionIDFlag)
	} else if config.IsAdmin() {
		adminStatus = "Administrador (Acesso Total a Telas UAC)"
	}

	log.Printf("[Início] RemoteAccess v%s iniciado na porta :%d", version, port)
	log.Printf("[Início] Seu ID: %s | Privilégio: %s | AutoStart: %v", cfg.Data.ID, adminStatus, cfg.Data.AutoStart)
	if st := vdisplay.Detect(); st.Headless {
		log.Printf("[Display] Sem monitor físico utilizável (modo fallback): %s", st)
	} else {
		log.Printf("[Display] %s", st)
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	// Start local server in background
	go func() {
		if err := srv.Start(port); err != nil {
			log.Fatalf("Erro ao iniciar servidor: %v", err)
		}
	}()

	// Wait until HTTP server is actively answering HTTP requests
	httpClient := &http.Client{Timeout: 80 * time.Millisecond}
	for i := 0; i < 100; i++ {
		resp, err := httpClient.Get(fmt.Sprintf("http://127.0.0.1:%d/api/host-info", port))
		if err == nil && resp.StatusCode == http.StatusOK {
			_ = resp.Body.Close()
			break
		}
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Initialize Windows System Tray Icon with native context menu (skip in SYSTEM worker; handled by user tray companion)
	var trayMgr *tray.TrayManager
	if !*sessionWorkerFlag {
		trayMgr = tray.StartTray(cfg.Data.ID, config.IsAdmin(), func() {
			runNativeAppWindow(url)
		}, func() {
			go func() {
				log.Println("[Bandeja] Solicitando elevação de privilégios UAC...")
				releaseSingleInstanceLock()
				err := config.ElevateSelf("")
				if err != nil {
					log.Printf("[Bandeja] Elevação cancelada ou falhou: %v. Mantendo serviço ativo.", err)
					_ = acquireSingleInstanceLock(500 * time.Millisecond)
					return
				}
				log.Println("[Bandeja] Processo elevado iniciado com sucesso! Transferindo controle...")
				time.Sleep(300 * time.Millisecond)
				terminateAppSession(srv)
			}()
		}, func() {
			terminateAppSession(srv)
		})
		defer trayMgr.Remove()
	}

	srv.OnBeforeUpdateExit = func() {
		elevation.RevokeElevation()
		killActiveAppWindow()
		if trayMgr != nil {
			trayMgr.Remove()
		}
		releaseSingleInstanceLock()
	}

	// Launch as Standalone Desktop Window (unless in silent autostart background mode)
	if !*noBrowser {
		runNativeAppWindow(url)
	}

	<-stop
	if trayMgr != nil {
		trayMgr.Remove()
	}
	terminateAppSession(srv)
}
