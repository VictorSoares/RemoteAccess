package webrtc

import (
	"encoding/json"
	"testing"

	"remoteaccess/internal/protocol"
)

func TestObserverModeBlocksPrivilegedSysCommands(t *testing.T) {
	sess, err := NewHostSession("client_obs", "Observer", 30, 60, nil)
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}
	defer sess.Close()

	// Disable remote input (View-Only / Observer mode)
	sess.SetAllowRemoteInput(false)
	if sess.IsRemoteInputAllowed() {
		t.Fatalf("Expected IsRemoteInputAllowed() to be false")
	}

	// 1. State-changing sys_cmd like autolock_on MUST be blocked when input is disallowed
	autoLockMsg, _ := json.Marshal(protocol.ControlMessage{
		Type:    protocol.TypeSysCommand,
		Command: "autolock_on",
	})
	sess.HandleControlData(autoLockMsg)

	sess.mu.Lock()
	locked := sess.autoLockOnClose
	sess.mu.Unlock()
	if locked {
		t.Errorf("Expected autolock_on to be blocked when remote input is disabled")
	}

	// 2. Enabling remote input allows autolock_on
	sess.SetAllowRemoteInput(true)
	sess.HandleControlData(autoLockMsg)

	sess.mu.Lock()
	locked = sess.autoLockOnClose
	sess.mu.Unlock()
	if !locked {
		t.Errorf("Expected autolock_on to succeed when remote input is enabled")
	}

	// 3. Disconnecting via sys_cmd "close" still works even when remote input is disabled
	sess.SetAllowRemoteInput(false)
	closeMsg, _ := json.Marshal(protocol.ControlMessage{
		Type:    protocol.TypeSysCommand,
		Command: "close",
	})
	sess.HandleControlData(closeMsg)
}
