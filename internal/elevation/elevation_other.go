//go:build !windows && !linux

package elevation

import (
	"fmt"
	"time"

	"remoteaccess/internal/config"
)

func GetStatus() Status {
	if config.IsAdmin() {
		return Status{Supported: false, Elevated: true, Mode: "root"}
	}
	return Status{
		Supported: false,
		Elevated:  false,
		Mode:      "unprivileged",
		Reason:    "Elevação sob demanda implementada apenas para Windows (UAC) e Linux (Polkit).",
	}
}

func RequestElevation(ttl time.Duration) error {
	return fmt.Errorf("elevação sob demanda não suportada nesta plataforma")
}

func RevokeElevation() {}

func ExecutePowerAction(action string) error {
	if err := ValidateActionError(action); err != nil {
		return err
	}
	return fmt.Errorf("ação %q requer plataforma suportada", action)
}

func RunHelperServer(socketPath string, allowedUID int, ttl time.Duration) error {
	return fmt.Errorf("helper administrativo não suportado nesta plataforma")
}
