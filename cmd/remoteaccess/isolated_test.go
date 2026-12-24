package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsolatedFlagDisablesTakeover(t *testing.T) {
	if shouldPerformTakeover(true) {
		t.Fatalf("expected shouldPerformTakeover(true) to be false")
	}
	if !shouldPerformTakeover(false) {
		t.Fatalf("expected shouldPerformTakeover(false) to be true")
	}
}

func findFreeLoopbackPort(t *testing.T, start, end int) int {
	t.Helper()
	for p := start; p <= end; p++ {
		if isLoopbackPortAvailable(p) {
			return p
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to allocate ephemeral port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func buildTestBinary(t *testing.T) string {
	t.Helper()
	binName := "remoteaccess-test"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("failed to build test binary: %v\n%s", err, string(out))
	}
	return binPath
}

func waitForHostInfo(t *testing.T, port int, timeout time.Duration) map[string]interface{} {
	t.Helper()
	client := &http.Client{Timeout: 300 * time.Millisecond}
	deadline := time.Now().Add(timeout)
	url := fmt.Sprintf("http://127.0.0.1:%d/api/host-info", port)
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			var data map[string]interface{}
			decErr := json.NewDecoder(resp.Body).Decode(&data)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && decErr == nil {
				return data
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", url)
	return nil
}

func TestIsolatedModeRequiresConfigDir(t *testing.T) {
	binPath := buildTestBinary(t)
	port := findFreeLoopbackPort(t, 18100, 18199)

	cmd := exec.Command(binPath, "-isolated", "-port", fmt.Sprintf("%d", port), "-no-browser")
	cmd.Env = append(os.Environ(), "REMOTEACCESS_CONFIG_DIR=")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected -isolated without config-dir to fail, output:\n%s", string(out))
	}
}

func TestTwoSimultaneousInstancesDoNotTakeover(t *testing.T) {
	binPath := buildTestBinary(t)

	// 1. Allocate a primary port inside the 8080-8089 takeover scan range if free,
	//    and also verify a guard listener on 8080-8089 never receives /api/app-terminate.
	guardPort := findFreeLoopbackPort(t, 8080, 8089)
	var terminateCalled int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/app-terminate", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&terminateCalled, 1)
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/host-info", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"000001"}`))
	})
	guardLn, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", guardPort))
	if err != nil {
		t.Fatalf("failed to listen on guard port %d: %v", guardPort, err)
	}
	guardSrv := &http.Server{Handler: mux}
	go func() { _ = guardSrv.Serve(guardLn) }()
	defer func() { _ = guardSrv.Close() }()

	// 2. Start two real RemoteAccess processes simultaneously:
	//    - primary instance with its own config dir and port
	//    - isolated test instance with -isolated, its own config dir and port
	primaryDir := filepath.Join(t.TempDir(), "primary-cfg")
	isolatedDir := filepath.Join(t.TempDir(), "isolated-cfg")
	primaryPort := findFreeLoopbackPort(t, 18200, 18299)
	isolatedPort := findFreeLoopbackPort(t, 18300, 18399)

	var primaryOut bytes.Buffer
	primaryCmd := exec.Command(binPath,
		"-isolated",
		"-config-dir", primaryDir,
		"-port", fmt.Sprintf("%d", primaryPort),
		"-no-browser",
	)
	primaryCmd.Stdout = &primaryOut
	primaryCmd.Stderr = &primaryOut
	if err := primaryCmd.Start(); err != nil {
		t.Fatalf("failed to start primary instance: %v", err)
	}
	defer func() {
		if primaryCmd.Process != nil {
			_ = primaryCmd.Process.Kill()
			_, _ = primaryCmd.Process.Wait()
		}
		if t.Failed() {
			t.Logf("primary output:\n%s", primaryOut.String())
		}
	}()

	primaryInfo := waitForHostInfo(t, primaryPort, 10*time.Second)

	isolatedCmd := exec.Command(binPath,
		"-isolated",
		"-config-dir", isolatedDir,
		"-port", fmt.Sprintf("%d", isolatedPort),
		"-no-browser",
	)
	if err := isolatedCmd.Start(); err != nil {
		t.Fatalf("failed to start isolated instance: %v", err)
	}
	defer func() {
		if isolatedCmd.Process != nil {
			_ = isolatedCmd.Process.Kill()
			_, _ = isolatedCmd.Process.Wait()
		}
	}()

	isolatedInfo := waitForHostInfo(t, isolatedPort, 10*time.Second)

	// 3. Verify the guard in 8080..8089 was NEVER sent /api/app-terminate
	if count := atomic.LoadInt32(&terminateCalled); count != 0 {
		t.Fatalf("expected 0 takeover calls to port %d, got %d", guardPort, count)
	}

	// 4. Verify separate Host IDs and config files
	if primaryInfo["id"] == "" || isolatedInfo["id"] == "" {
		t.Fatalf("expected non-empty host IDs, got primary=%v isolated=%v", primaryInfo["id"], isolatedInfo["id"])
	}
	if primaryInfo["id"] == isolatedInfo["id"] {
		t.Fatalf("expected distinct host IDs, both got %v", primaryInfo["id"])
	}
	if _, err := os.Stat(filepath.Join(primaryDir, "config.json")); err != nil {
		t.Fatalf("expected primary config.json to exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(isolatedDir, "config.json")); err != nil {
		t.Fatalf("expected isolated config.json to exist: %v", err)
	}

	// 5. Stop the isolated instance and verify the primary instance stays healthy
	if err := isolatedCmd.Process.Kill(); err != nil {
		t.Fatalf("failed to stop isolated instance: %v", err)
	}
	_, _ = isolatedCmd.Process.Wait()
	// Already reaped: on Windows a second Wait blocks forever on the released handle.
	isolatedCmd.Process = nil

	afterInfo := waitForHostInfo(t, primaryPort, 5*time.Second)
	if afterInfo["id"] != primaryInfo["id"] {
		t.Fatalf("primary instance changed or restarted after isolated stop: %v vs %v", afterInfo["id"], primaryInfo["id"])
	}
}
