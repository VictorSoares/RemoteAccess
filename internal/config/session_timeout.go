package config

import "time"

// DefaultSessionTimeout é a inatividade máxima de uma sessão remota antes de exigir a senha de novo.
const DefaultSessionTimeout = 15 * time.Minute

// SessionTimeoutFor converte SessionTimeoutMinutes em duração: 0 usa o padrão, negativo desativa (retorna 0).
func SessionTimeoutFor(minutes int) time.Duration {
	switch {
	case minutes < 0:
		return 0
	case minutes == 0:
		return DefaultSessionTimeout
	default:
		return time.Duration(minutes) * time.Minute
	}
}

// SessionTimeout retorna o timeout de sessão configurado (0 = desativado).
func (cm *ConfigManager) SessionTimeout() time.Duration {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return SessionTimeoutFor(cm.Data.SessionTimeoutMinutes)
}
