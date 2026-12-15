package config

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type AppConfig struct {
	ID           string `json:"id"`
	Alias        string `json:"alias"`
	Password     string `json:"password"`
	Quality      int    `json:"quality"`
	FPS          int    `json:"fps"`
	AutoStart    bool   `json:"auto_start"`
	SignalingURL string `json:"signaling_url"`
	SaveLogFile  bool   `json:"save_log_file"`
	// SessionTimeoutMinutes: inatividade (sem entrada do controlador) após a qual a sessão remota
	// expira e a senha é exigida novamente. 0 = padrão (15 min); valor negativo = desativado.
	SessionTimeoutMinutes int `json:"session_timeout_minutes"`
}

type ConfigManager struct {
	mu         sync.RWMutex
	filePath   string
	Data       AppConfig
	executable string
}

func getConfigPath() string {
	// Priority 0: Explicit override (useful for isolated Linux instances/services)
	if envDir := strings.TrimSpace(os.Getenv("REMOTEACCESS_CONFIG_DIR")); envDir != "" {
		_ = os.MkdirAll(envDir, 0700)
		return filepath.Join(envDir, "config.json")
	}

	// Non-Windows: prefer APPDATA (when explicitly set) or ~/.config/RemoteAccess/config.json with 0700
	if runtime.GOOS != "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			dir := filepath.Join(appData, "RemoteAccess")
			_ = os.MkdirAll(dir, 0700)
			return filepath.Join(dir, "config.json")
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dir := filepath.Join(home, ".config", "RemoteAccess")
			_ = os.MkdirAll(dir, 0700)
			return filepath.Join(dir, "config.json")
		}
		return "config.json"
	}

	// Priority 1: ProgramData (C:\ProgramData\RemoteAccess\config.json) - Machine-wide, shared seamlessly between Standard User and Admin
	progData := os.Getenv("ProgramData")
	if progData == "" {
		progData = `C:\ProgramData`
	}
	sharedDir := filepath.Join(progData, "RemoteAccess")
	sharedFile := filepath.Join(sharedDir, "config.json")

	// Priority 2: User AppData (%APPDATA%\RemoteAccess\config.json)
	appData := os.Getenv("APPDATA")
	var userFile string
	if appData != "" {
		userFile = filepath.Join(appData, "RemoteAccess", "config.json")
	}

	// If shared config already exists in ProgramData, use it!
	if _, err := os.Stat(sharedFile); err == nil {
		return sharedFile
	}

	// If user config exists in AppData, migrate it to ProgramData so Admin also sees it!
	if userFile != "" {
		if data, err := os.ReadFile(userFile); err == nil && len(data) > 0 {
			if err := os.MkdirAll(sharedDir, 0777); err == nil {
				if err := os.WriteFile(sharedFile, data, 0666); err == nil {
					return sharedFile
				}
			}
			return userFile
		}
	}

	// Priority 2b: Search other user profiles if running under elevated secondary admin account
	if runtime.GOOS == "windows" {
		if matches, err := filepath.Glob(`C:\Users\*\AppData\Roaming\RemoteAccess\config.json`); err == nil {
			for _, m := range matches {
				if data, err := os.ReadFile(m); err == nil && len(data) > 0 {
					if err := os.MkdirAll(sharedDir, 0777); err == nil {
						if err := os.WriteFile(sharedFile, data, 0666); err == nil {
							return sharedFile
						}
					}
					return m
				}
			}
		}
	}

	// Create in ProgramData if possible
	if err := os.MkdirAll(sharedDir, 0777); err == nil {
		return sharedFile
	}

	// Fallback to AppData
	if appData != "" {
		dir := filepath.Join(appData, "RemoteAccess")
		_ = os.MkdirAll(dir, 0755)
		return filepath.Join(dir, "config.json")
	}

	return "config.json"
}

func generateRandomID() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(900000))
	return fmt.Sprintf("%06d", n.Int64()+100000)
}

func generateRandomPassword() string {
	const charset = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 8)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(charset))))
		b[i] = charset[n.Int64()]
	}
	return string(b)
}

const DefaultSignalingURL = "https://remoteaccess-ltwx.onrender.com"

func LoadConfig() *ConfigManager {
	configPath := getConfigPath()
	exePath, _ := os.Executable()
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "Meu PC"
	}

	cm := &ConfigManager{
		filePath:   configPath,
		executable: exePath,
		Data: AppConfig{
			Alias:        hostname,
			Quality:      65,
			FPS:          30,
			SignalingURL: DefaultSignalingURL,
		},
	}

	data, err := os.ReadFile(configPath)
	if err == nil {
		if err := json.Unmarshal(data, &cm.Data); err == nil && cm.Data.ID != "" {
			if cm.Data.Alias == "" {
				cm.Data.Alias = hostname
			}
			if strings.TrimSpace(cm.Data.SignalingURL) == "" {
				cm.Data.SignalingURL = DefaultSignalingURL
			}
			_ = cm.Save()
			return cm
		}
	}

	// Generate new fixed ID and initial Password
	cm.Data.ID = generateRandomID()
	cm.Data.Alias = hostname
	cm.Data.Password = generateRandomPassword()
	cm.Data.SignalingURL = DefaultSignalingURL
	_ = cm.Save()
	return cm
}

// NewTestConfigManager creates an in-memory or custom path ConfigManager for testing
func NewTestConfigManager(filePath string, data AppConfig) *ConfigManager {
	return &ConfigManager{
		filePath: filePath,
		Data:     data,
	}
}

func (cm *ConfigManager) Save() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	data, err := json.MarshalIndent(cm.Data, "", "  ")
	if err != nil {
		return err
	}

	filePerm := os.FileMode(0666)
	if runtime.GOOS != "windows" {
		filePerm = 0600
	}
	primaryErr := os.WriteFile(cm.filePath, data, filePerm)

	// Dual-persistence: Always keep ProgramData and APPDATA in sync (only for Windows production config paths)
	if runtime.GOOS != "windows" {
		return primaryErr
	}
	progData := os.Getenv("ProgramData")
	if progData == "" {
		progData = `C:\ProgramData`
	}
	sharedFile := filepath.Join(progData, "RemoteAccess", "config.json")

	appData := os.Getenv("APPDATA")
	var userFile string
	if appData != "" {
		userFile = filepath.Join(appData, "RemoteAccess", "config.json")
	}

	isProdConfig := strings.EqualFold(filepath.Clean(cm.filePath), filepath.Clean(sharedFile)) ||
		(userFile != "" && strings.EqualFold(filepath.Clean(cm.filePath), filepath.Clean(userFile)))

	if isProdConfig {
		if sharedFile != "" && !strings.EqualFold(filepath.Clean(sharedFile), filepath.Clean(cm.filePath)) {
			_ = os.MkdirAll(filepath.Dir(sharedFile), 0777)
			_ = os.WriteFile(sharedFile, data, 0666)
		}

		if userFile != "" && !strings.EqualFold(filepath.Clean(userFile), filepath.Clean(cm.filePath)) {
			_ = os.MkdirAll(filepath.Dir(userFile), 0755)
			_ = os.WriteFile(userFile, data, 0666)
		}
	}

	return primaryErr
}

func (cm *ConfigManager) SetPassword(newPwd string) error {
	newPwd = strings.TrimSpace(newPwd)
	if len(newPwd) < 3 {
		return fmt.Errorf("senha muito curta: mínimo de 3 caracteres")
	}
	cm.mu.Lock()
	cm.Data.Password = newPwd
	cm.mu.Unlock()
	return cm.Save()
}

func (cm *ConfigManager) SetAlias(alias string) error {
	cm.mu.Lock()
	cm.Data.Alias = alias
	cm.mu.Unlock()
	return cm.Save()
}

func (cm *ConfigManager) SetSignalingURL(url string) error {
	cm.mu.Lock()
	cm.Data.SignalingURL = url
	cm.mu.Unlock()
	return cm.Save()
}

func (cm *ConfigManager) SetConfig(quality, fps int) error {
	cm.mu.Lock()
	if quality > 0 {
		cm.Data.Quality = quality
	}
	if fps > 0 {
		cm.Data.FPS = fps
	}
	cm.mu.Unlock()
	return cm.Save()
}

func (cm *ConfigManager) SetSaveLogFile(enable bool) error {
	cm.mu.Lock()
	cm.Data.SaveLogFile = enable
	cm.mu.Unlock()
	return cm.Save()
}

