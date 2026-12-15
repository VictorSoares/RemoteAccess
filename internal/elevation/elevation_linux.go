//go:build linux

package elevation

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type activeLease struct {
	socketPath string
	runtimeDir string
	expiresAt  time.Time
	cmd        *exec.Cmd
}

var (
	leaseMu sync.Mutex
	current *activeLease
)

// GetStatus returns the current Linux privilege and on-demand helper lease status.
func GetStatus() Status {
	if os.Geteuid() == 0 {
		return Status{
			Supported: true,
			Elevated:  true,
			Mode:      "root",
			Reason:    "Processo em execução como root (não recomendado de forma permanente).",
		}
	}

	leaseMu.Lock()
	lease := current
	if lease != nil && time.Now().After(lease.expiresAt) {
		cleanupLeaseLocked(lease)
		current = nil
		lease = nil
	}
	leaseMu.Unlock()

	if lease != nil {
		if resp, err := sendSocketRequest(lease.socketPath, ActionPing, 500*time.Millisecond); err == nil && resp.OK {
			return Status{
				Supported: true,
				Elevated:  true,
				Mode:      "helper_lease",
				ExpiresAt: lease.expiresAt.UTC().Format(time.RFC3339),
				Reason:    "Helper administrativo pontual ativo (processo principal sem privilégios).",
			}
		}
		leaseMu.Lock()
		if current == lease {
			cleanupLeaseLocked(lease)
			current = nil
		}
		leaseMu.Unlock()
	}

	_, err := exec.LookPath("pkexec")
	if err != nil {
		return Status{
			Supported: false,
			Elevated:  false,
			Mode:      "unprivileged",
			Reason:    "pkexec (Polkit) não encontrado no PATH; elevação sob demanda indisponível.",
		}
	}
	if strings.TrimSpace(os.Getenv("DISPLAY")) == "" {
		return Status{
			Supported: false,
			Elevated:  false,
			Mode:      "unprivileged",
			Reason:    "Variável DISPLAY ausente; agente Polkit gráfico X11 indisponível.",
		}
	}

	return Status{
		Supported: true,
		Elevated:  false,
		Mode:      "unprivileged",
		Reason:    "Processo sem privilégios; elevação sob demanda disponível via Polkit (pkexec).",
	}
}

// RequestElevation starts a short-lived, privilege-separated root helper via pkexec.
func RequestElevation(ttl time.Duration) error {
	if os.Geteuid() == 0 {
		return nil
	}
	ttl = NormalizeTTL(ttl)

	leaseMu.Lock()
	if current != nil && time.Now().Before(current.expiresAt) {
		if resp, err := sendSocketRequest(current.socketPath, ActionPing, 500*time.Millisecond); err == nil && resp.OK {
			leaseMu.Unlock()
			return nil
		}
		cleanupLeaseLocked(current)
		current = nil
	}
	leaseMu.Unlock()

	pkexecPath, err := exec.LookPath("pkexec")
	if err != nil {
		return fmt.Errorf("pkexec não encontrado para elevação controlada: %w", err)
	}
	if strings.TrimSpace(os.Getenv("DISPLAY")) == "" {
		return fmt.Errorf("DISPLAY X11 não definido; impossível exibir prompt Polkit com segurança")
	}

	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("falha ao localizar executável atual: %w", err)
	}

	baseDir := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR"))
	if baseDir == "" {
		baseDir = os.TempDir()
	}
	runtimeDir, err := os.MkdirTemp(baseDir, "ra-admin-*")
	if err != nil {
		return fmt.Errorf("falha ao criar diretório seguro de runtime: %w", err)
	}
	if err := os.Chmod(runtimeDir, 0700); err != nil {
		_ = os.RemoveAll(runtimeDir)
		return fmt.Errorf("falha ao restringir permissões do diretório de runtime: %w", err)
	}

	sockPath := filepath.Join(runtimeDir, "admin.sock")
	uid := os.Getuid()

	cmd := exec.Command(
		pkexecPath,
		exePath,
		"-admin-helper",
		"-socket", sockPath,
		"-peer-uid", strconv.Itoa(uid),
		"-ttl", ttl.String(),
	)
	cmd.Env = filteredPolkitEnv()

	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(runtimeDir)
		return fmt.Errorf("falha ao iniciar helper via pkexec: %w", err)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case waitErr := <-waitDone:
			_ = os.RemoveAll(runtimeDir)
			if waitErr != nil {
				return fmt.Errorf("elevação cancelada ou rejeitada pelo Polkit: %w", waitErr)
			}
			return fmt.Errorf("helper administrativo encerrou antes de abrir o socket")
		default:
		}

		if resp, err := sendSocketRequest(sockPath, ActionPing, 250*time.Millisecond); err == nil && resp.OK {
			expiresAt := time.Now().Add(ttl)
			lease := &activeLease{
				socketPath: sockPath,
				runtimeDir: runtimeDir,
				expiresAt:  expiresAt,
				cmd:        cmd,
			}
			leaseMu.Lock()
			if current != nil {
				cleanupLeaseLocked(current)
			}
			current = lease
			leaseMu.Unlock()

			go func(l *activeLease) {
				timer := time.NewTimer(ttl)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-waitDone:
				}
				leaseMu.Lock()
				if current == l {
					cleanupLeaseLocked(l)
					current = nil
				}
				leaseMu.Unlock()
			}(lease)

			log.Printf("[Elevação] Helper administrativo pontual ativo até %s (processo principal permanece como UID %d)", expiresAt.Format(time.RFC3339), uid)
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}

	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	_ = os.RemoveAll(runtimeDir)
	return fmt.Errorf("tempo limite excedido aguardando autenticação Polkit")
}

// RevokeElevation immediately terminates any active elevated helper lease.
func RevokeElevation() {
	leaseMu.Lock()
	lease := current
	current = nil
	leaseMu.Unlock()

	if lease != nil {
		_, _ = sendSocketRequest(lease.socketPath, ActionRevoke, 500*time.Millisecond)
		cleanupLeaseLocked(lease)
		log.Println("[Elevação] Lease administrativo revogado.")
	}
}

// ExecutePowerAction runs an allowlisted power action via the active helper lease or Polkit.
func ExecutePowerAction(action string) error {
	if err := ValidateActionError(action); err != nil {
		return err
	}

	leaseMu.Lock()
	lease := current
	if lease != nil && time.Now().After(lease.expiresAt) {
		cleanupLeaseLocked(lease)
		current = nil
		lease = nil
	}
	leaseMu.Unlock()

	if lease != nil {
		resp, err := sendSocketRequest(lease.socketPath, action, 5*time.Second)
		if err == nil && resp.OK {
			return nil
		}
		if err == nil && !resp.OK {
			return fmt.Errorf("helper rejeitou ação %q: %s", action, resp.Message)
		}
	}

	sysArg, ok := systemctlArgForAction(action)
	if !ok {
		return nil
	}

	if os.Geteuid() == 0 {
		return exec.Command("systemctl", sysArg).Start()
	}

	if pkexecPath, err := exec.LookPath("pkexec"); err == nil && strings.TrimSpace(os.Getenv("DISPLAY")) != "" {
		cmd := exec.Command(pkexecPath, "/bin/systemctl", sysArg)
		cmd.Env = filteredPolkitEnv()
		return cmd.Start()
	}

	return fmt.Errorf("ação administrativa %q requer elevação ativa (solicite Modo Admin ou configure Polkit)", action)
}

func filteredPolkitEnv() []string {
	keys := []string{"DISPLAY", "XAUTHORITY", "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR", "LANG", "LC_ALL", "PATH"}
	var env []string
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func cleanupLeaseLocked(lease *activeLease) {
	if lease == nil {
		return
	}
	if lease.runtimeDir != "" {
		_ = os.RemoveAll(lease.runtimeDir)
	}
}

func sendSocketRequest(socketPath, action string, timeout time.Duration) (HelperResponse, error) {
	var resp HelperResponse
	conn, err := net.DialTimeout("unix", socketPath, timeout)
	if err != nil {
		return resp, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	if err := json.NewEncoder(conn).Encode(HelperRequest{Action: action}); err != nil {
		return resp, err
	}
	if err := json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&resp); err != nil {
		return resp, err
	}
	return resp, nil
}

func systemctlArgForAction(action string) (string, bool) {
	switch action {
	case ActionReboot:
		return "reboot", true
	case ActionShutdown:
		return "poweroff", true
	case ActionSuspend:
		return "suspend", true
	default:
		return "", false
	}
}

type helperServerConfig struct {
	socketPath  string
	allowedUID  int
	ttl         time.Duration
	requireRoot bool
	execAction  func(action string) error
}

// RunHelperServer runs the privilege-separated Linux admin helper over a restricted Unix socket.
func RunHelperServer(socketPath string, allowedUID int, ttl time.Duration) error {
	return runHelperServerWithConfig(helperServerConfig{
		socketPath:  socketPath,
		allowedUID:  allowedUID,
		ttl:         ttl,
		requireRoot: true,
		execAction: func(action string) error {
			arg, ok := systemctlArgForAction(action)
			if !ok {
				return fmt.Errorf("ação sem mapeamento systemctl: %s", action)
			}
			return exec.Command("/bin/systemctl", arg).Start()
		},
	})
}

func runHelperServerWithConfig(cfg helperServerConfig) error {
	if cfg.requireRoot && os.Geteuid() != 0 {
		return fmt.Errorf("helper administrativo deve ser executado como root via pkexec")
	}
	if cfg.allowedUID < 0 {
		return fmt.Errorf("UID autorizado inválido: %d", cfg.allowedUID)
	}
	if cfg.requireRoot && cfg.allowedUID == 0 {
		return fmt.Errorf("helper administrativo recusa peer UID 0 não delegado")
	}
	if strings.TrimSpace(cfg.socketPath) == "" {
		return fmt.Errorf("caminho do socket administrativo vazio")
	}

	ttl := NormalizeTTL(cfg.ttl)
	parentDir := filepath.Dir(cfg.socketPath)
	info, err := os.Lstat(parentDir)
	if err != nil {
		return fmt.Errorf("diretório do socket inválido: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("diretório do socket não pode ser symlink")
	}
	if info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("diretório do socket deve ter permissões restritas (0700), atual: %o", info.Mode().Perm())
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		if int(stat.Uid) != cfg.allowedUID {
			return fmt.Errorf("dono do diretório do socket (%d) diverge do UID autorizado (%d)", stat.Uid, cfg.allowedUID)
		}
	}

	_ = os.Remove(cfg.socketPath)
	ln, err := net.Listen("unix", cfg.socketPath)
	if err != nil {
		return fmt.Errorf("falha ao abrir socket unix: %w", err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(cfg.socketPath)
	}()

	if err := os.Chmod(cfg.socketPath, 0600); err != nil {
		return fmt.Errorf("falha ao aplicar chmod 0600 no socket: %w", err)
	}
	if os.Geteuid() == 0 {
		if err := os.Chown(cfg.socketPath, cfg.allowedUID, -1); err != nil {
			return fmt.Errorf("falha ao atribuir dono do socket ao UID %d: %w", cfg.allowedUID, err)
		}
	}

	expiresAt := time.Now().Add(ttl)
	stopCh := make(chan struct{})
	var stopOnce sync.Once
	triggerStop := func() {
		stopOnce.Do(func() {
			close(stopCh)
			_ = ln.Close()
		})
	}

	// Auto-expire when TTL elapses
	go func() {
		timer := time.NewTimer(ttl)
		defer timer.Stop()
		select {
		case <-timer.C:
			log.Println("[AdminHelper] TTL expirado; encerrando helper administrativo.")
			triggerStop()
		case <-stopCh:
		}
	}()

	// Auto-exit if parent process terminates
	initialPPID := os.Getppid()
	if initialPPID > 1 {
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-stopCh:
					return
				case <-ticker.C:
					if os.Getppid() != initialPPID {
						log.Println("[AdminHelper] Processo pai encerrado; encerrando helper administrativo.")
						triggerStop()
						return
					}
				}
			}
		}()
	}

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-stopCh:
				return nil
			default:
				if errors.Is(err, net.ErrClosed) {
					return nil
				}
				return err
			}
		}

		shouldStop := handleHelperConn(conn, cfg.allowedUID, expiresAt, cfg.execAction)
		if shouldStop {
			triggerStop()
			return nil
		}
	}
}

func handleHelperConn(conn net.Conn, allowedUID int, expiresAt time.Time, execAction func(string) error) bool {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	ucred, err := peerCred(conn)
	if err != nil || int(ucred.Uid) != allowedUID {
		_ = json.NewEncoder(conn).Encode(HelperResponse{
			OK:      false,
			Message: "peer não autorizado",
		})
		return false
	}

	var req HelperRequest
	if err := json.NewDecoder(io.LimitReader(conn, 1024)).Decode(&req); err != nil {
		_ = json.NewEncoder(conn).Encode(HelperResponse{
			OK:      false,
			Message: "requisição inválida",
		})
		return false
	}

	action := strings.TrimSpace(req.Action)
	if !IsAllowedAction(action) {
		_ = json.NewEncoder(conn).Encode(HelperResponse{
			OK:      false,
			Message: fmt.Sprintf("ação não permitida: %s", action),
		})
		return false
	}

	switch action {
	case ActionPing:
		_ = json.NewEncoder(conn).Encode(HelperResponse{
			OK:        true,
			Message:   "pong",
			ExpiresAt: expiresAt.UTC().Format(time.RFC3339),
		})
		return false
	case ActionRevoke:
		log.Printf("[AdminHelper] Revogação solicitada pelo UID %d.", allowedUID)
		_ = json.NewEncoder(conn).Encode(HelperResponse{
			OK:      true,
			Message: "revogado",
		})
		return true
	default:
		log.Printf("[AdminHelper] Executando ação allowlisted %q para UID %d.", action, allowedUID)
		if err := execAction(action); err != nil {
			_ = json.NewEncoder(conn).Encode(HelperResponse{
				OK:      false,
				Message: err.Error(),
			})
			return false
		}
		_ = json.NewEncoder(conn).Encode(HelperResponse{
			OK:      true,
			Message: "executado",
		})
		return false
	}
}

func peerCred(conn net.Conn) (*syscall.Ucred, error) {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, fmt.Errorf("conexão não é UnixConn")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *syscall.Ucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	if sockErr != nil {
		return nil, sockErr
	}
	return cred, nil
}
