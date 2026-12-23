package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

// ReleaseInfo matches the JSON payload returned by /api/version on the signaling server.
type ReleaseInfo struct {
	Available   bool   `json:"available"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	DownloadURL string `json:"download_url"`
}

var updateInProgress int32

// BaseHTTPURLFromSignaling converts a signaling WebSocket URL (ws/wss) into its base HTTP/HTTPS URL.
func BaseHTTPURLFromSignaling(wsURL string) string {
	trimmed := strings.TrimSpace(wsURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "wss":
		u.Scheme = "https"
	case "ws":
		u.Scheme = "http"
	case "https", "http":
	default:
		return ""
	}
	u.Path = ""
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/")
}

// CleanupOldBinary removes any leftover .old executable from a previous self-update.
func CleanupOldBinary() {
	exePath, err := os.Executable()
	if err != nil || exePath == "" {
		return
	}
	oldPath := exePath + ".old"
	if _, err := os.Stat(oldPath); err == nil {
		_ = os.Remove(oldPath)
	}
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FilesHaveSameSHA256 returns true when both files exist and have identical SHA-256 digests.
func FilesHaveSameSHA256(pathA, pathB string) bool {
	ha, errA := fileSHA256(pathA)
	if errA != nil {
		return false
	}
	hb, errB := fileSHA256(pathB)
	if errB != nil {
		return false
	}
	return strings.EqualFold(ha, hb)
}

// CheckAndApply checks /api/version on the signaling server and, if a newer RemoteAccess.exe is available,
// downloads, verifies SHA-256, replaces the running binary safely, and restarts silently.
func CheckAndApply(signalingWSURL string, isBusy func() bool, onBeforeExit func()) (bool, error) {
	if runtime.GOOS != "windows" {
		return false, nil
	}
	if !atomic.CompareAndSwapInt32(&updateInProgress, 0, 1) {
		return false, nil
	}
	defer atomic.StoreInt32(&updateInProgress, 0)

	baseURL := BaseHTTPURLFromSignaling(signalingWSURL)
	if baseURL == "" {
		return false, fmt.Errorf("URL de sinalizacao invalida: %q", signalingWSURL)
	}

	currentExe, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("falha ao obter caminho do executavel: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(currentExe); err == nil {
		currentExe = resolved
	}

	localHash, err := fileSHA256(currentExe)
	if err != nil {
		return false, fmt.Errorf("falha ao calcular hash local: %w", err)
	}

	httpClient := &http.Client{Timeout: 15 * time.Second}
	resp, err := httpClient.Get(baseURL + "/api/version")
	if err != nil {
		return false, fmt.Errorf("falha ao consultar /api/version: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("/api/version retornou status %d", resp.StatusCode)
	}

	var info ReleaseInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return false, fmt.Errorf("falha ao decodificar /api/version: %w", err)
	}
	if !info.Available || info.SHA256 == "" {
		return false, nil
	}
	if strings.EqualFold(info.SHA256, localHash) {
		return false, nil
	}

	if isBusy != nil && isBusy() {
		return false, fmt.Errorf("sessao remota ativa; atualizacao sera aplicada apos encerramento")
	}

	dlURL := info.DownloadURL
	if strings.HasPrefix(dlURL, "/") {
		dlURL = baseURL + dlURL
	} else if dlURL == "" {
		dlURL = baseURL + "/download/RemoteAccess.exe"
	}

	dlClient := &http.Client{Timeout: 3 * time.Minute}
	dlResp, err := dlClient.Get(dlURL)
	if err != nil {
		return false, fmt.Errorf("falha ao baixar atualizacao: %w", err)
	}
	defer dlResp.Body.Close()

	if dlResp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("download retornou status %d", dlResp.StatusCode)
	}

	tmpPath := filepath.Join(os.TempDir(), fmt.Sprintf("RemoteAccess_update_%d.exe", os.Getpid()))
	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return false, fmt.Errorf("falha ao criar arquivo temporario: %w", err)
	}

	h := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, h), dlResp.Body)
	closeErr := tmpFile.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return false, fmt.Errorf("falha ao gravar atualizacao: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return false, fmt.Errorf("falha ao fechar arquivo temporario: %w", closeErr)
	}
	if written < 1024 {
		_ = os.Remove(tmpPath)
		return false, fmt.Errorf("binario baixado invalido (%d bytes)", written)
	}

	downloadedHash := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(downloadedHash, info.SHA256) {
		_ = os.Remove(tmpPath)
		return false, fmt.Errorf("hash SHA-256 divergente (esperado %s, obtido %s)", info.SHA256, downloadedHash)
	}

	if err := applySelfReplace(currentExe, tmpPath, onBeforeExit); err != nil {
		_ = os.Remove(tmpPath)
		return false, err
	}

	return true, nil
}
