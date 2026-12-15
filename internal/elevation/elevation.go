package elevation

import (
	"fmt"
	"strings"
	"time"
)

const (
	// DefaultLeaseTTL bounds how long an on-demand elevated helper stays alive on Linux.
	DefaultLeaseTTL = 10 * time.Minute
	// MaxLeaseTTL caps any requested helper lifetime.
	MaxLeaseTTL = 30 * time.Minute
)

const (
	ActionPing     = "ping"
	ActionReboot   = "reboot"
	ActionShutdown = "shutdown"
	ActionSuspend  = "suspend"
	ActionRevoke   = "revoke"
)

// Status describes the current privilege and on-demand elevation state.
type Status struct {
	Supported bool   `json:"supported"`
	Elevated  bool   `json:"elevated"`
	Mode      string `json:"mode"`
	ExpiresAt string `json:"expires_at,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// HelperRequest is sent over the local Unix socket from the unprivileged host to the helper.
type HelperRequest struct {
	Action string `json:"action"`
}

// HelperResponse is returned by the privileged helper over the local Unix socket.
type HelperResponse struct {
	OK        bool   `json:"ok"`
	Message   string `json:"message,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// IsAllowedAction enforces a strict allowlist of privileged operations (never arbitrary shell commands).
func IsAllowedAction(action string) bool {
	switch strings.TrimSpace(action) {
	case ActionPing, ActionReboot, ActionShutdown, ActionSuspend, ActionRevoke:
		return true
	default:
		return false
	}
}

// NormalizeTTL clamps a requested lease duration within safe bounds.
func NormalizeTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return DefaultLeaseTTL
	}
	if ttl > MaxLeaseTTL {
		return MaxLeaseTTL
	}
	return ttl
}

// ValidateActionError returns a descriptive error when an action is outside the allowlist.
func ValidateActionError(action string) error {
	if !IsAllowedAction(action) {
		return fmt.Errorf("ação administrativa não permitida pela allowlist: %q", action)
	}
	return nil
}
