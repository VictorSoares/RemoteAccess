package signaling

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSignalingRateLimiting(t *testing.T) {
	srv := NewServer()
	clientIP := "192.168.1.50"
	targetID := "654321"

	// 1. First 4 attempts should NOT be rate limited
	for i := 1; i <= 4; i++ {
		if srv.isRateLimited(clientIP, targetID) {
			t.Errorf("Attempt %d should not be rate-limited yet", i)
		}
		srv.recordFailedAttempt(clientIP, targetID)
	}

	// 2. 5th failure should trigger lockout
	srv.recordFailedAttempt(clientIP, targetID)
	if !srv.isRateLimited(clientIP, targetID) {
		t.Errorf("Expected 5th failure to trigger lockout")
	}

	// 3. Reset should clear lockout
	srv.resetFailedAttempts(clientIP, targetID)
	if srv.isRateLimited(clientIP, targetID) {
		t.Errorf("Reset should clear lockout")
	}
}

func TestStatsOmitPlaintextPasswords(t *testing.T) {
	srv := NewServer()

	// Register a host peer with a password
	srv.mu.Lock()
	srv.peers["111222"] = &Peer{
		ID:          "111222",
		Alias:       "HostWithSecret",
		IsHost:      true,
		Password:    "SuperSecretPassword",
		ConnectedAt: time.Now(),
	}
	srv.mu.Unlock()

	req := httptest.NewRequest("GET", "/api/stats", nil)
	req.Header.Set("X-Admin-Key", srv.adminKey)
	w := httptest.NewRecorder()
	srv.HandleStats(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200 OK, got %d", w.Code)
	}

	var data map[string]interface{}
	if err := json.NewDecoder(w.Body).Decode(&data); err != nil {
		t.Fatalf("Failed to decode stats response: %v", err)
	}

	peers, ok := data["peers"].([]interface{})
	if !ok || len(peers) == 0 {
		t.Fatalf("Expected peers list in response")
	}

	peerData, ok := peers[0].(map[string]interface{})
	if !ok {
		t.Fatalf("Expected peer to be a JSON object")
	}

	// VERIFY: 'password' field must NOT exist in the response
	if _, exists := peerData["password"]; exists {
		t.Errorf("CRITICAL SECURITY FLAW: 'password' field was exposed in /api/stats: %v", peerData["password"])
	}
	if hasPwd, exists := peerData["has_password"]; !exists || hasPwd != true {
		t.Errorf("Expected 'has_password' to be true, got %v", hasPwd)
	}
}

func TestSignalingCheckOrigin(t *testing.T) {
	// 1. Native desktop app (no Origin) -> Allowed
	req := httptest.NewRequest("GET", "/ws", nil)
	if !upgrader.CheckOrigin(req) {
		t.Errorf("Expected native client without Origin to be allowed")
	}

	// 2. Render cloud domain -> Allowed
	req = httptest.NewRequest("GET", "/ws", nil)
	req.Header.Set("Origin", "https://remoteaccess-ltwx.onrender.com")
	if !upgrader.CheckOrigin(req) {
		t.Errorf("Expected remoteaccess-ltwx.onrender.com to be allowed")
	}

	// 3. Localhost -> Allowed
	req = httptest.NewRequest("GET", "/ws", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	if !upgrader.CheckOrigin(req) {
		t.Errorf("Expected localhost to be allowed")
	}

	// 4. Malicious third-party origin -> REJECTED (CSWSH)
	req = httptest.NewRequest("GET", "/ws", nil)
	req.Header.Set("Origin", "https://hacker-malicious-site.com")
	if upgrader.CheckOrigin(req) {
		t.Errorf("Expected hacker-malicious-site.com to be REJECTED")
	}
}

func TestHandleAuthBruteForceRateLimiting(t *testing.T) {
	srv := NewServer()
	defer srv.Close()

	clientIP := "203.0.113.10"

	// 1. First 4 incorrect login attempts should return 401 Unauthorized
	for i := 1; i <= 4; i++ {
		reqBody := `{"key": "wrong_password"}`
		req := httptest.NewRequest("POST", "/api/auth", strings.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("CF-Connecting-IP", clientIP)
		w := httptest.NewRecorder()

		srv.HandleAuth(w, req)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("Attempt %d: expected 401 Unauthorized, got %d", i, w.Code)
		}
	}

	// 2. 5th incorrect attempt should trigger lockout and return 401 with warning
	{
		reqBody := `{"key": "wrong_password"}`
		req := httptest.NewRequest("POST", "/api/auth", strings.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("CF-Connecting-IP", clientIP)
		w := httptest.NewRecorder()

		srv.HandleAuth(w, req)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("5th attempt: expected 401 Unauthorized, got %d", w.Code)
		}
	}

	// 3. 6th attempt should be blocked IMMEDIATELY with 429 Too Many Requests
	{
		reqBody := `{"key": "wrong_password"}`
		req := httptest.NewRequest("POST", "/api/auth", strings.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("CF-Connecting-IP", clientIP)
		w := httptest.NewRecorder()

		srv.HandleAuth(w, req)

		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("Expected 429 Too Many Requests after lockout, got %d", w.Code)
		}

		var resp map[string]interface{}
		_ = json.NewDecoder(w.Body).Decode(&resp)
		if resp["status"] != "rate_limited" {
			t.Errorf("Expected status rate_limited, got %v", resp["status"])
		}
	}

	// 4. Reset lockout and verify correct password succeeds with 200 OK and HttpOnly cookie
	srv.resetFailedAttempts(clientIP, "__cluster_admin__")
	{
		reqBody := fmt.Sprintf(`{"key": "%s"}`, srv.adminKey)
		req := httptest.NewRequest("POST", "/api/auth", strings.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("CF-Connecting-IP", clientIP)
		w := httptest.NewRecorder()

		srv.HandleAuth(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("Expected 200 OK with correct password, got %d", w.Code)
		}

		cookies := w.Result().Cookies()
		var adminCookie *http.Cookie
		for _, c := range cookies {
			if c.Name == "admin_key" {
				adminCookie = c
				break
			}
		}
		if adminCookie == nil {
			t.Fatalf("Expected admin_key cookie to be set")
		}
		if !adminCookie.HttpOnly {
			t.Errorf("Expected admin_key cookie to have HttpOnly: true")
		}
	}
}

func TestProgressiveBackoffAndIPSpray(t *testing.T) {
	srv := NewServer()
	defer srv.Close()

	clientIP := "198.51.100.99"

	// Test progressive backoff escalation
	for i := 1; i <= 5; i++ {
		srv.recordFailedAttempt(clientIP, "target_A")
	}
	rem5 := srv.rateLimitRemaining(clientIP, "target_A")
	if rem5 <= 4*time.Minute || rem5 > 6*time.Minute {
		t.Errorf("Expected ~5 min lockout after 5 fails, got %v", rem5)
	}

	for i := 6; i <= 10; i++ {
		srv.recordFailedAttempt(clientIP, "target_A")
	}
	rem10 := srv.rateLimitRemaining(clientIP, "target_A")
	if rem10 <= 25*time.Minute || rem10 > 35*time.Minute {
		t.Errorf("Expected ~30 min lockout after 10 fails, got %v", rem10)
	}

	for i := 11; i <= 15; i++ {
		srv.recordFailedAttempt(clientIP, "target_A")
	}
	rem15 := srv.rateLimitRemaining(clientIP, "target_A")
	if rem15 <= 23*time.Hour {
		t.Errorf("Expected ~24 hour lockout after 15 fails, got %v", rem15)
	}

	// Test IP spray protection: fails across multiple targets trigger global IP lock
	sprayIP := "198.51.100.200"
	for i := 1; i <= 9; i++ {
		srv.recordFailedAttempt(sprayIP, fmt.Sprintf("target_%d", i))
	}
	// Before 10, global IP should not be locked
	if srv.isRateLimited(sprayIP, "") {
		t.Errorf("Expected sprayIP not to be locked at 9 total attempts")
	}
	// 10th attempt across different targets triggers global IP lockout
	srv.recordFailedAttempt(sprayIP, "target_10")
	if !srv.isRateLimited(sprayIP, "") {
		t.Errorf("Expected sprayIP to be locked out globally after 10 total attempts across targets")
	}
}

func TestGetClientIPHeadersAndIPv6(t *testing.T) {
	// 1. CF-Connecting-IP takes precedence
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("CF-Connecting-IP", "1.2.3.4")
	req.Header.Set("X-Forwarded-For", "5.6.7.8, 9.10.11.12")
	req.RemoteAddr = "127.0.0.1:5555"
	if ip := getClientIP(req); ip != "1.2.3.4" {
		t.Errorf("Expected 1.2.3.4 from CF-Connecting-IP, got %s", ip)
	}

	// 2. X-Forwarded-For first hop
	req = httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Forwarded-For", "5.6.7.8, 9.10.11.12")
	req.RemoteAddr = "127.0.0.1:5555"
	if ip := getClientIP(req); ip != "5.6.7.8" {
		t.Errorf("Expected 5.6.7.8 from X-Forwarded-For, got %s", ip)
	}

	// 3. IPv6 handling with port
	req = httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "[2001:db8::1]:8080"
	if ip := getClientIP(req); ip != "2001:db8::1" {
		t.Errorf("Expected 2001:db8::1 from RemoteAddr IPv6, got %s", ip)
	}
}

func TestWebSocketConcurrentLimits(t *testing.T) {
	srv := NewServer()
	defer srv.Close()

	ip := "10.0.0.1"
	limit := srv.maxWsPerIP

	for i := 0; i < limit; i++ {
		if !srv.acquireWSConnection(ip) {
			t.Fatalf("Connection %d should have been acquired", i+1)
		}
	}

	// Next connection should be rejected
	if srv.acquireWSConnection(ip) {
		t.Fatalf("Connection over limit (%d) should be rejected", limit+1)
	}

	// Release one connection
	srv.releaseWSConnection(ip)

	// Now one connection can be acquired again
	if !srv.acquireWSConnection(ip) {
		t.Fatalf("Should be able to acquire connection after release")
	}
}

func TestExpiredRateLimitCleanup(t *testing.T) {
	srv := NewServer()
	defer srv.Close()

	// Add an expired attempt
	expiredKey := "expired_ip:target"
	srv.rateMu.Lock()
	srv.failedLogins[expiredKey] = &loginAttempt{
		count:     5,
		lastFail:  time.Now().Add(-3 * time.Hour),
		lockUntil: time.Now().Add(-2 * time.Hour),
	}
	// Add an active attempt
	activeKey := "active_ip:target"
	srv.failedLogins[activeKey] = &loginAttempt{
		count:     2,
		lastFail:  time.Now(),
		lockUntil: time.Now().Add(5 * time.Minute),
	}
	srv.rateMu.Unlock()

	srv.cleanupExpiredRateLimits()

	srv.rateMu.Lock()
	if _, exists := srv.failedLogins[expiredKey]; exists {
		t.Errorf("Expected expired attempt to be pruned")
	}
	if _, exists := srv.failedLogins[activeKey]; !exists {
		t.Errorf("Expected active attempt to be retained")
	}
	srv.rateMu.Unlock()
}
