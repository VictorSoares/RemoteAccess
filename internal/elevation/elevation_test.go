package elevation

import (
	"testing"
	"time"
)

func TestAllowlistRejectsArbitraryCommands(t *testing.T) {
	allowed := []string{ActionPing, ActionReboot, ActionShutdown, ActionSuspend, ActionRevoke}
	for _, act := range allowed {
		if !IsAllowedAction(act) {
			t.Errorf("expected %q to be allowed", act)
		}
		if err := ValidateActionError(act); err != nil {
			t.Errorf("expected ValidateActionError(%q) == nil, got %v", act, err)
		}
	}

	disallowed := []string{
		"",
		"sh -c id",
		"bash",
		"rm -rf /",
		"reboot; id",
		"sudo su",
		"exec",
	}
	for _, act := range disallowed {
		if IsAllowedAction(act) {
			t.Errorf("expected %q to be REJECTED by allowlist", act)
		}
		if err := ValidateActionError(act); err == nil {
			t.Errorf("expected ValidateActionError(%q) to return error", act)
		}
	}
}

func TestNormalizeTTL(t *testing.T) {
	if got := NormalizeTTL(0); got != DefaultLeaseTTL {
		t.Errorf("expected default TTL %v, got %v", DefaultLeaseTTL, got)
	}
	if got := NormalizeTTL(-5 * time.Second); got != DefaultLeaseTTL {
		t.Errorf("expected default TTL for negative input, got %v", got)
	}
	if got := NormalizeTTL(2 * time.Hour); got != MaxLeaseTTL {
		t.Errorf("expected clamped max TTL %v, got %v", MaxLeaseTTL, got)
	}
	if got := NormalizeTTL(3 * time.Minute); got != 3*time.Minute {
		t.Errorf("expected 3m, got %v", got)
	}
}
