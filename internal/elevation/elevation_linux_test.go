//go:build linux

package elevation

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLinuxHelperServerPermissionsAndLifecycle(t *testing.T) {
	tmpBase, err := os.MkdirTemp("", "ra_elev_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpBase)

	// 1. Reject insecure directory permissions (0755 instead of 0700)
	insecureDir := filepath.Join(tmpBase, "insecure")
	if err := os.MkdirAll(insecureDir, 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	_ = os.Chmod(insecureDir, 0755)
	err = runHelperServerWithConfig(helperServerConfig{
		socketPath:  filepath.Join(insecureDir, "admin.sock"),
		allowedUID:  os.Getuid(),
		ttl:         5 * time.Second,
		requireRoot: false,
	})
	if err == nil {
		t.Fatalf("expected helper server to reject directory with 0755 permissions")
	}

	// 2. Start helper server in strict 0700 directory
	secureDir := filepath.Join(tmpBase, "secure")
	if err := os.MkdirAll(secureDir, 0700); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	_ = os.Chmod(secureDir, 0700)
	sockPath := filepath.Join(secureDir, "admin.sock")

	var executed []string
	errCh := make(chan error, 1)
	go func() {
		errCh <- runHelperServerWithConfig(helperServerConfig{
			socketPath:  sockPath,
			allowedUID:  os.Getuid(),
			ttl:         5 * time.Second,
			requireRoot: false,
			execAction: func(action string) error {
				executed = append(executed, action)
				return nil
			},
		})
	}()

	// Wait for socket to be ready
	var pingResp HelperResponse
	for i := 0; i < 30; i++ {
		pingResp, err = sendSocketRequest(sockPath, ActionPing, 200*time.Millisecond)
		if err == nil && pingResp.OK {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil || !pingResp.OK {
		t.Fatalf("helper failed to respond to ping: err=%v resp=%+v", err, pingResp)
	}

	// Verify socket permissions are 0600
	info, statErr := os.Stat(sockPath)
	if statErr != nil {
		t.Fatalf("failed to stat socket: %v", statErr)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("expected socket permissions 0600, got %o", perm)
	}

	// Reject disallowed command over socket
	badResp, err := sendSocketRequest(sockPath, "sh -c id", 500*time.Millisecond)
	if err != nil {
		t.Fatalf("socket request failed: %v", err)
	}
	if badResp.OK {
		t.Errorf("expected disallowed action to be rejected, got OK")
	}

	// Execute allowlisted action
	suspResp, err := sendSocketRequest(sockPath, ActionSuspend, 500*time.Millisecond)
	if err != nil || !suspResp.OK {
		t.Fatalf("expected suspend action to succeed, err=%v resp=%+v", err, suspResp)
	}
	if len(executed) != 1 || executed[0] != ActionSuspend {
		t.Errorf("expected executed=[suspend], got %v", executed)
	}

	// Revoke cleanly shuts down helper and removes socket
	revResp, err := sendSocketRequest(sockPath, ActionRevoke, 500*time.Millisecond)
	if err != nil || !revResp.OK {
		t.Fatalf("expected revoke to succeed, err=%v resp=%+v", err, revResp)
	}

	select {
	case srvErr := <-errCh:
		if srvErr != nil {
			t.Errorf("expected clean exit on revoke, got %v", srvErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("helper server did not exit after revoke")
	}
}
