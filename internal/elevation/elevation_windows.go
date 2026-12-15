//go:build windows

package elevation

import (
	"time"

	"remoteaccess/internal/config"
	"remoteaccess/internal/input"
)

// GetStatus returns the Windows privilege status (UAC / SYSTEM service).
func GetStatus() Status {
	if config.IsAdmin() {
		return Status{
			Supported: true,
			Elevated:  true,
			Mode:      "uac_or_system",
			Reason:    "Processo Windows em execução com privilégios elevados.",
		}
	}
	return Status{
		Supported: true,
		Elevated:  false,
		Mode:      "unprivileged",
		Reason:    "Usuário padrão; use UAC para elevar.",
	}
}

// RequestElevation triggers Windows UAC self-elevation.
func RequestElevation(ttl time.Duration) error {
	return config.ElevateSelf("")
}

// RevokeElevation is a no-op on Windows where elevation is process-bound.
func RevokeElevation() {}

// ExecutePowerAction delegates power commands to the native Windows input/power helpers.
func ExecutePowerAction(action string) error {
	if err := ValidateActionError(action); err != nil {
		return err
	}
	switch action {
	case ActionReboot:
		return input.RebootMachine()
	case ActionShutdown:
		return input.ShutdownMachine()
	case ActionSuspend:
		input.SuspendMachine()
		return nil
	default:
		return nil
	}
}

// RunHelperServer is not used on Windows.
func RunHelperServer(socketPath string, allowedUID int, ttl time.Duration) error {
	return nil
}
