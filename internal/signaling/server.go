package signaling

import (
	_ "embed"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"remoteaccess/internal/protocol"
	"remoteaccess/internal/wol"
)

//go:embed web/dashboard.html
var dashboardHTML []byte

//go:embed web/icon_32.png
var icon32PNG []byte

//go:embed web/icon.png
var iconPNG []byte

//go:embed web/favicon.ico
var faviconICO []byte

var (
	dashboardGzOnce sync.Once
	dashboardHTMLGz []byte
)

func getDashboardGzip() []byte {
	dashboardGzOnce.Do(func() {
		var buf bytes.Buffer
		gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err == nil {
			_, _ = gz.Write(dashboardHTML)
			_ = gz.Close()
			dashboardHTMLGz = buf.Bytes()
		}
	})
	return dashboardHTMLGz
}

func writeJSON(w http.ResponseWriter, r *http.Request, statusCode int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	if r != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Vary", "Accept-Encoding")
		w.WriteHeader(statusCode)
		gz := gzip.NewWriter(w)
		defer gz.Close()
		_ = json.NewEncoder(gz).Encode(data)
		return
	}
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(data)
}

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true // native desktop client
		}
		u, err := url.Parse(origin)
		if err != nil {
			return false
		}
		h := strings.ToLower(u.Hostname())
		return h == "remoteaccess-ltwx.onrender.com" ||
			h == "localhost" ||
			h == "127.0.0.1" ||
			strings.HasSuffix(h, ".onrender.com")
	},
}

type Peer struct {
	ID             string          `json:"id"`
	Alias          string          `json:"alias"`
	Monitors       int             `json:"monitors"`
	MAC            string          `json:"mac,omitempty"`
	IsHost            bool            `json:"is_host"`
	IsAdmin           bool            `json:"is_admin,omitempty"`
	Version           string          `json:"version,omitempty"`
	OS                string          `json:"os,omitempty"`
	PasswordlessUntil time.Time       `json:"-"`
	InputBlocked      bool            `json:"input_blocked,omitempty"`
	Password          string          `json:"password,omitempty"`
	RemoteAddr     string          `json:"remote_addr"`
	ConnectedAt    time.Time       `json:"connected_at"`
	ActiveTargetID string          `json:"active_target_id"`
	Blocked        bool            `json:"blocked"`
	Conn           *websocket.Conn `json:"-"`
	mu             sync.Mutex
}

type SessionRecord struct {
	ID          string    `json:"id"`
	StartedAt   time.Time `json:"started_at"`
	EndedAt     time.Time `json:"ended_at,omitempty"`
	DurationSec int       `json:"duration_sec"`
	HostID      string    `json:"host_id"`
	HostAlias   string    `json:"host_alias"`
	ClientID    string    `json:"client_id"`
	ClientAlias string    `json:"client_alias"`
	Status      string    `json:"status"` // "completed", "active", "rejected"
}

type loginAttempt struct {
	count     int
	lastFail  time.Time
	lockUntil time.Time
}

type PendingRequest struct {
	ClientID    string
	ClientAlias string
	ClientIP    string
	TargetID    string
	ClientConn  *websocket.Conn
	RequestedAt time.Time
	OriginalMsg protocol.SignalingMessage
}

type LogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	TimeStr   string    `json:"time"`
	Message   string    `json:"message"`
}

type Server struct {
	mu              sync.RWMutex
	peers           map[string]*Peer
	startTime       time.Time
	totalPackets    uint64
	logsMu          sync.RWMutex
	logs            []LogEntry
	legacyLogs      []string
	historyMu       sync.RWMutex
	history         []SessionRecord
	adminKey        string
	rateMu          sync.Mutex
	failedLogins    map[string]*loginAttempt
	pendingMu       sync.Mutex
	pendingRequests map[string]*PendingRequest
	logFilePath     string
	wsConnMu        sync.Mutex
	ipWsConns       map[string]int
	maxWsPerIP      int
	stopCleanup     chan struct{}
}

func (s *Server) isRateLimited(clientIP, targetID string) bool {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()

	now := time.Now()

	// 1. Bloqueio global por IP (mitiga ataques distribuidos ou spray contra multiplos alvos/portal)
	ipKey := fmt.Sprintf("ip:%s", clientIP)
	if attempt, exists := s.failedLogins[ipKey]; exists && now.Before(attempt.lockUntil) {
		return true
	}

	// 2. Bloqueio especifico para o TargetID
	if targetID != "" {
		targetKey := fmt.Sprintf("%s:%s", clientIP, cleanID(targetID))
		if attempt, exists := s.failedLogins[targetKey]; exists && now.Before(attempt.lockUntil) {
			return true
		}
	}

	return false
}

func (s *Server) recordAttemptLocked(key string, now time.Time, threshold int) {
	attempt, exists := s.failedLogins[key]
	if !exists || now.Sub(attempt.lastFail) > 24*time.Hour {
		s.failedLogins[key] = &loginAttempt{
			count:    1,
			lastFail: now,
		}
		return
	}

	attempt.count++
	attempt.lastFail = now

	// Backoff progressivo:
	// >= threshold + 10: 24 horas (IP ban temporario)
	// >= threshold + 5: 30 minutos
	// >= threshold: 5 minutos
	if attempt.count >= threshold+10 {
		attempt.lockUntil = now.Add(24 * time.Hour)
	} else if attempt.count >= threshold+5 {
		attempt.lockUntil = now.Add(30 * time.Minute)
	} else if attempt.count >= threshold {
		attempt.lockUntil = now.Add(5 * time.Minute)
	}
}

func (s *Server) recordFailedAttempt(clientIP, targetID string) {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()

	now := time.Now()

	if targetID != "" {
		targetKey := fmt.Sprintf("%s:%s", clientIP, cleanID(targetID))
		s.recordAttemptLocked(targetKey, now, 5)
	}

	ipKey := fmt.Sprintf("ip:%s", clientIP)
	s.recordAttemptLocked(ipKey, now, 10)
}

func (s *Server) resetFailedAttempts(clientIP, targetID string) {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()

	if targetID != "" {
		delete(s.failedLogins, fmt.Sprintf("%s:%s", clientIP, cleanID(targetID)))
	}
	delete(s.failedLogins, fmt.Sprintf("ip:%s", clientIP))
}

func (s *Server) rateLimitRemaining(clientIP, targetID string) time.Duration {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()

	now := time.Now()
	var maxLock time.Time

	ipKey := fmt.Sprintf("ip:%s", clientIP)
	if attempt, exists := s.failedLogins[ipKey]; exists && now.Before(attempt.lockUntil) {
		if attempt.lockUntil.After(maxLock) {
			maxLock = attempt.lockUntil
		}
	}

	if targetID != "" {
		targetKey := fmt.Sprintf("%s:%s", clientIP, cleanID(targetID))
		if attempt, exists := s.failedLogins[targetKey]; exists && now.Before(attempt.lockUntil) {
			if attempt.lockUntil.After(maxLock) {
				maxLock = attempt.lockUntil
			}
		}
	}

	if maxLock.After(now) {
		return time.Until(maxLock)
	}
	return 0
}

func formatDuration(d time.Duration) string {
	if d <= time.Minute {
		return fmt.Sprintf("%d segundos", int(d.Seconds()))
	}
	if d <= time.Hour {
		mins := int(d.Minutes()) + 1
		return fmt.Sprintf("%d minutos", mins)
	}
	hours := int(d.Hours()) + 1
	return fmt.Sprintf("%d horas", hours)
}

func extractIPFromAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "127.0.0.1"
	}
	host, _, err := net.SplitHostPort(addr)
	if err == nil && host != "" {
		return host
	}
	return addr
}

func getClientIP(r *http.Request) string {
	if r == nil {
		return "127.0.0.1"
	}
	if cfIP := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cfIP != "" {
		return cfIP
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		parts := strings.Split(xff, ",")
		if len(parts) > 0 {
			clientPart := strings.TrimSpace(parts[0])
			if clientPart != "" {
				return clientPart
			}
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	return extractIPFromAddr(r.RemoteAddr)
}

func (s *Server) acquireWSConnection(ip string) bool {
	s.wsConnMu.Lock()
	defer s.wsConnMu.Unlock()
	current := s.ipWsConns[ip]
	limit := s.maxWsPerIP
	if limit <= 0 {
		limit = 25
	}
	if current >= limit {
		return false
	}
	s.ipWsConns[ip] = current + 1
	return true
}

func (s *Server) releaseWSConnection(ip string) {
	s.wsConnMu.Lock()
	defer s.wsConnMu.Unlock()
	if current := s.ipWsConns[ip]; current > 1 {
		s.ipWsConns[ip] = current - 1
	} else {
		delete(s.ipWsConns, ip)
	}
}

func (s *Server) cleanupExpiredRateLimits() {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()

	now := time.Now()
	for k, v := range s.failedLogins {
		if now.After(v.lockUntil) && now.Sub(v.lastFail) > 2*time.Hour {
			delete(s.failedLogins, k)
		}
	}

	if len(s.failedLogins) > 5000 {
		for k := range s.failedLogins {
			delete(s.failedLogins, k)
			if len(s.failedLogins) <= 2500 {
				break
			}
		}
	}
}

func NewServer() *Server {
	secret := strings.TrimSpace(os.Getenv("ADMIN_SECRET"))
	if secret == "" {
		secret = "remote2026"
		log.Printf("[SECURITY WARNING] ADMIN_SECRET não configurado no ambiente. Utilizando chave padrão: %s. Em produção, defina a variável ADMIN_SECRET com uma senha forte!", secret)
	} else if secret == "remote2026" {
		log.Printf("[SECURITY WARNING] ADMIN_SECRET configurado com a chave padrão fraca 'remote2026'. Altere para uma senha forte!")
	}

	logDir := os.Getenv("SIGNALING_DATA_DIR")
	if logDir == "" {
		progData := os.Getenv("ProgramData")
		if progData != "" {
			logDir = filepath.Join(progData, "RemoteAccess")
		} else {
			logDir = "."
		}
	}
	_ = os.MkdirAll(logDir, 0755)
	logFilePath := filepath.Join(logDir, "signaling_events.jsonl")

	maxWs := 25
	if envMax := os.Getenv("MAX_WS_PER_IP"); envMax != "" {
		if m, err := strconv.Atoi(envMax); err == nil && m > 0 {
			maxWs = m
		}
	}

	s := &Server{
		peers:           make(map[string]*Peer),
		startTime:       time.Now(),
		logs:            make([]LogEntry, 0, 500),
		legacyLogs:      make([]string, 0, 200),
		history:         make([]SessionRecord, 0, 500),
		adminKey:        secret,
		failedLogins:    make(map[string]*loginAttempt),
		pendingRequests: make(map[string]*PendingRequest),
		logFilePath:     logFilePath,
		ipWsConns:       make(map[string]int),
		maxWsPerIP:      maxWs,
		stopCleanup:     make(chan struct{}),
	}

	// Carrega histórico de logs dos últimos 7 dias gravados em disco
	s.loadPersistedLogs()

	// Goroutine de purga automática de logs com mais de 7 dias
	go s.startRetentionCleaner()

	// Goroutine periódica de limpeza contra vazamento e DoS de memória
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.cleanupExpiredRateLimits()
			case <-s.stopCleanup:
				return
			}
		}
	}()

	s.addLog("Servidor Cloud Relay inicializado com sucesso. Chave Admin configurada.")
	return s
}

func (s *Server) Close() {
	select {
	case <-s.stopCleanup:
	default:
		close(s.stopCleanup)
	}
}

func (s *Server) loadPersistedLogs() {
	if s.logFilePath == "" {
		return
	}
	file, err := os.Open(s.logFilePath)
	if err != nil {
		return
	}
	defer file.Close()

	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var entry LogEntry
		if err := json.Unmarshal(line, &entry); err == nil {
			if !entry.Timestamp.Before(cutoff) {
				s.logs = append(s.logs, entry)
				legacyStr := fmt.Sprintf("[%s] %s", entry.Timestamp.Format("15:04:05"), entry.Message)
				s.legacyLogs = append(s.legacyLogs, legacyStr)
				if len(s.legacyLogs) > 200 {
					s.legacyLogs = s.legacyLogs[len(s.legacyLogs)-200:]
				}
			}
		}
	}
}

func (s *Server) startRetentionCleaner() {
	ticker := time.NewTicker(1 * time.Hour)
	for range ticker.C {
		s.purgeExpiredLogs()
	}
}

func (s *Server) purgeExpiredLogs() {
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	s.logsMu.Lock()
	defer s.logsMu.Unlock()

	idx := 0
	for idx < len(s.logs) && s.logs[idx].Timestamp.Before(cutoff) {
		idx++
	}
	if idx > 0 {
		s.logs = s.logs[idx:]
		if s.logFilePath != "" {
			tmpPath := s.logFilePath + ".tmp"
			f, err := os.Create(tmpPath)
			if err == nil {
				w := bufio.NewWriter(f)
				for _, entry := range s.logs {
					if b, err := json.Marshal(entry); err == nil {
						_, _ = w.Write(b)
						_ = w.WriteByte('\n')
					}
				}
				_ = w.Flush()
				_ = f.Close()
				_ = os.Rename(tmpPath, s.logFilePath)
			}
		}
	}
}

func (s *Server) addHistory(rec SessionRecord) {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	s.history = append([]SessionRecord{rec}, s.history...)
	if len(s.history) > 500 {
		s.history = s.history[:500]
	}
}

func (s *Server) endHistorySession(hostID, clientID string) {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	cleanHost := cleanID(hostID)
	cleanClient := cleanID(clientID)
	now := time.Now()
	for i := range s.history {
		if s.history[i].Status == "active" {
			hID := cleanID(s.history[i].HostID)
			cID := cleanID(s.history[i].ClientID)
			if hID == cleanHost || cID == cleanHost || hID == cleanClient || cID == cleanClient {
				s.history[i].Status = "completed"
				s.history[i].EndedAt = now
				s.history[i].DurationSec = int(now.Sub(s.history[i].StartedAt).Seconds())
			}
		}
	}
}

func (s *Server) checkAdminAuth(r *http.Request) bool {
	var key string
	// 1. Check Header X-Admin-Key
	if h := r.Header.Get("X-Admin-Key"); h != "" {
		key = h
	} else if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		key = strings.TrimPrefix(auth, "Bearer ")
	} else if cookie, err := r.Cookie("admin_key"); err == nil && cookie.Value != "" {
		key = cookie.Value
	} else if cookie, err := r.Cookie("ra_admin_key"); err == nil && cookie.Value != "" {
		key = cookie.Value
	}
	if key == "" || s.adminKey == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(key), []byte(s.adminKey)) == 1
}

func (s *Server) addLog(format string, a ...interface{}) {
	now := time.Now()
	msg := fmt.Sprintf(format, a...)
	entry := LogEntry{
		Timestamp: now,
		TimeStr:   now.Format("02/01 15:04:05"),
		Message:   msg,
	}
	legacyEntry := fmt.Sprintf("[%s] %s", now.Format("15:04:05"), msg)
	log.Println("[Signaling]", legacyEntry)

	s.logsMu.Lock()
	s.logs = append(s.logs, entry)
	s.legacyLogs = append(s.legacyLogs, legacyEntry)
	if len(s.legacyLogs) > 200 {
		s.legacyLogs = s.legacyLogs[len(s.legacyLogs)-200:]
	}
	filePath := s.logFilePath
	s.logsMu.Unlock()

	if filePath != "" {
		go func(e LogEntry, path string) {
			b, err := json.Marshal(e)
			if err == nil {
				f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
				if err == nil {
					_, _ = f.Write(append(b, '\n'))
					_ = f.Close()
				}
			}
		}(entry, filePath)
	}
}

func generatePeerID() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(900000))
	return fmt.Sprintf("c_%06d", n.Int64()+100000)
}

func (s *Server) HandleWS(w http.ResponseWriter, r *http.Request) {
	clientIP := getClientIP(r)

	// Proteção contra IP bloqueado por brute force ou ataque prévio
	if s.isRateLimited(clientIP, "") {
		rem := s.rateLimitRemaining(clientIP, "")
		s.addLog("Conexão WebSocket recusada: IP %s bloqueado por rate-limit (resta %v)", clientIP, rem)
		http.Error(w, fmt.Sprintf("Muitas tentativas incorretas. Aguarde %s.", formatDuration(rem)), http.StatusTooManyRequests)
		return
	}

	// Limite de conexões WebSocket simultâneas ativas por IP contra DoS
	if !s.acquireWSConnection(clientIP) {
		s.addLog("Conexão WebSocket recusada: limite de conexões simultâneas atingido para IP %s", clientIP)
		http.Error(w, "Muitas conexões simultâneas a partir deste IP", http.StatusTooManyRequests)
		return
	}
	defer s.releaseWSConnection(clientIP)

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.addLog("Erro no upgrade de WebSocket: %v", err)
		return
	}
	defer conn.Close()

	// Proteção contra estouro de buffer JSON: limite de 64 KB por mensagem
	conn.SetReadLimit(64 * 1024)

	peerID := generatePeerID()
	peer := &Peer{
		ID:          peerID,
		IsHost:      false,
		RemoteAddr:  clientIP,
		ConnectedAt: time.Now(),
		Conn:        conn,
	}

	s.mu.Lock()
	s.peers[peerID] = peer
	s.mu.Unlock()

	_ = conn.WriteJSON(protocol.SignalingMessage{
		Action:  protocol.ActionStatus,
		Status:  "connected",
		Message: "Conectado ao servidor de sinalização",
		ID:      peerID,
	})

	defer func() {
		s.mu.Lock()
		activeTarget := peer.ActiveTargetID
		peerAlias := peer.Alias
		if peerAlias == "" {
			peerAlias = "Dispositivo"
		}
		isHost := peer.IsHost
		// Apenas remove de s.peers se o peer registrado ainda for esta exata conexão
		if currentPeer, ok := s.peers[peer.ID]; ok && currentPeer == peer {
			delete(s.peers, peer.ID)
		}
		if peer.ID != peerID {
			if currentPeer, ok := s.peers[peerID]; ok && currentPeer == peer {
				delete(s.peers, peerID)
			}
		}
		if activeTarget != "" {
			if targetPeer, ok := s.peers[activeTarget]; ok {
				targetPeer.ActiveTargetID = ""
				// Não envia ActionClose: conexões WebRTC P2P diretas continuam ativas mesmo se o WebSocket de sinalização oscilar
			}
		}
		s.mu.Unlock()
		if activeTarget != "" {
			s.endHistorySession(peer.ID, activeTarget)
			s.addLog("Sessão encerrada por desconexão de %s (%s) com %s", peerAlias, peer.ID, activeTarget)
		}
		s.pendingMu.Lock()
		delete(s.pendingRequests, peer.ID)
		for cid, req := range s.pendingRequests {
			if req.TargetID == peer.ID {
				delete(s.pendingRequests, cid)
				_ = req.ClientConn.WriteJSON(protocol.SignalingMessage{
					Action:  protocol.ActionError,
					Message: "Host desconectou-se do servidor de sinalização.",
				})
			}
		}
		s.pendingMu.Unlock()
		if isHost {
			s.addLog("Host desconectado: %s (%s)", peerAlias, peer.ID)
		} else {
			s.addLog("Controlador/Cliente desconectado: %s (%s)", peerAlias, peer.ID)
		}
	}()

	for {
		_, message, err := conn.ReadMessage()
		if err != nil {
			break
		}

		atomic.AddUint64(&s.totalPackets, 1)

		var msg protocol.SignalingMessage
		if err := json.Unmarshal(message, &msg); err != nil {
			continue
		}

		if msg.ID != "" && msg.ID != peer.ID {
			s.mu.Lock()
			delete(s.peers, peer.ID)
			peer.ID = msg.ID
			s.peers[msg.ID] = peer
			s.mu.Unlock()
		}

		switch msg.Action {
		case protocol.ActionRegister:
			s.mu.Lock()
			// Se já existe uma conexão anterior registrada sob este ID, fecha a conexão antiga
			if oldPeer, exists := s.peers[msg.ID]; exists && oldPeer != peer {
				if oldPeer.Conn != nil {
					_ = oldPeer.Conn.Close()
				}
			}
			if currentPeer, ok := s.peers[peer.ID]; ok && currentPeer == peer {
				delete(s.peers, peer.ID)
			}
			peer.ID = msg.ID
			if msg.Alias != "" {
				peer.Alias = msg.Alias
			}
			if msg.Monitors > 0 {
				peer.Monitors = msg.Monitors
			}
			if msg.MAC != "" {
				peer.MAC = msg.MAC
			}
			peer.IsHost = true
			peer.IsAdmin = msg.IsAdmin
			if msg.Version != "" {
				peer.Version = msg.Version
			}
			if msg.OS != "" {
				peer.OS = msg.OS
			}
			if msg.Passwordless {
				peer.PasswordlessUntil = time.Now().Add(65 * time.Second)
			} else {
				peer.PasswordlessUntil = time.Time{}
			}
			peer.Password = msg.Password
			s.peers[msg.ID] = peer
			s.mu.Unlock()

			adminTag := ""
			if msg.IsAdmin {
				adminTag = " [🛡️ Modo Admin]"
			}
			s.addLog("Host registrado: %s [Nome: %s, Monitores: %d, MAC: %s]%s (Pronto para conexões)", msg.ID, peer.Alias, peer.Monitors, peer.MAC, adminTag)
			_ = conn.WriteJSON(protocol.SignalingMessage{
				Action:   protocol.ActionStatus,
				Status:   "registered",
				Message:  "Host registrado com sucesso no Relay",
				ID:       msg.ID,
				Alias:    peer.Alias,
				Monitors: peer.Monitors,
				MAC:      peer.MAC,
				IsAdmin:  peer.IsAdmin,
			})

		case protocol.ActionUnregister:
			s.mu.Lock()
			activeTarget := peer.ActiveTargetID
			if currentPeer, ok := s.peers[peer.ID]; ok && currentPeer == peer {
				delete(s.peers, peer.ID)
			}
			if currentPeer, ok := s.peers[msg.ID]; ok && currentPeer == peer {
				delete(s.peers, msg.ID)
			}
			if activeTarget != "" {
				if targetPeer, ok := s.peers[activeTarget]; ok {
					targetPeer.ActiveTargetID = ""
					targetPeer.mu.Lock()
					_ = targetPeer.Conn.WriteJSON(protocol.SignalingMessage{
						Action:  protocol.ActionClose,
						Message: "Host encerrou o aplicativo.",
					})
					targetPeer.mu.Unlock()
				}
			}
			s.mu.Unlock()
			if activeTarget != "" {
				s.endHistorySession(peer.ID, activeTarget)
			}
			s.addLog("Host %s enviou aviso de desligamento (Desconectado)", msg.ID)
			return

		case protocol.ActionConnect:
			if (msg.TargetID != "" && msg.TargetID == peer.ID) || (msg.HostID != "" && msg.HostID == msg.TargetID) {
				s.addLog("Conexão recusada: Tentativa de auto-conexão (HostID == TargetID: %s)", msg.TargetID)
				_ = conn.WriteJSON(protocol.SignalingMessage{
					Action:  protocol.ActionError,
					Message: "Auto-conexão não permitida: Você não pode controlar seu próprio computador remotamente na mesma sessão.",
				})
				continue
			}

			s.mu.RLock()
			targetPeer, exists := s.peers[msg.TargetID]
			s.mu.RUnlock()

			if !exists {
				s.addLog("Tentativa de conexão falhou: ID %s offline ou inexistente", msg.TargetID)
				_ = conn.WriteJSON(protocol.SignalingMessage{
					Action:  protocol.ActionError,
					Message: "ID não encontrado ou máquina remota está offline.",
				})
				continue
			}

			if targetPeer.Blocked {
				s.addLog("Conexão recusada: Host %s está temporariamente bloqueado pelo administrador", msg.TargetID)
				_ = conn.WriteJSON(protocol.SignalingMessage{
					Action:  protocol.ActionError,
					Message: "Este computador está temporariamente bloqueado para novas conexões remotas.",
				})
				continue
			}

			clientIP := peer.RemoteAddr
			if s.isRateLimited(clientIP, msg.TargetID) {
				rem := s.rateLimitRemaining(clientIP, msg.TargetID)
				s.addLog("Conexão recusada: Rate-limit de tentativas excedido para ID %s (IP %s, resta %v)", msg.TargetID, clientIP, rem)
				_ = conn.WriteJSON(protocol.SignalingMessage{
					Action:  protocol.ActionError,
					Message: fmt.Sprintf("Muitas tentativas com senha incorreta. Aguarde %s para tentar novamente.", formatDuration(rem)),
				})
				continue
			}

			isPasswordless := !targetPeer.PasswordlessUntil.IsZero() && time.Now().Before(targetPeer.PasswordlessUntil)
			if isPasswordless || (targetPeer.Password != "" && msg.Password != "") {
				if isPasswordless || subtle.ConstantTimeCompare([]byte(targetPeer.Password), []byte(msg.Password)) == 1 {
					s.resetFailedAttempts(clientIP, msg.TargetID)

					if msg.ID == "" {
						msg.ID = peer.ID
					}
					if msg.Alias != "" {
						peer.Alias = msg.Alias
					}
					peer.IsHost = false

					peer.ActiveTargetID = msg.TargetID
					targetPeer.ActiveTargetID = peer.ID

					s.addLog("Sessão iniciada (acesso direto com senha): %s (%s) está controlando o Host %s (%s)", peer.Alias, peer.ID, targetPeer.Alias, msg.TargetID)

					// Record in session history
					s.addHistory(SessionRecord{
						ID:          fmt.Sprintf("sess_%d", time.Now().UnixNano()),
						StartedAt:   time.Now(),
						HostID:      targetPeer.ID,
						HostAlias:   targetPeer.Alias,
						ClientID:    peer.ID,
						ClientAlias: peer.Alias,
						Status:      "active",
					})

					targetPeer.mu.Lock()
					_ = targetPeer.Conn.WriteJSON(msg)
					targetPeer.mu.Unlock()

					_ = conn.WriteJSON(protocol.SignalingMessage{
						Action:  protocol.ActionStatus,
						Status:  "auth_ok",
						Message: "Autenticado com sucesso! Conectando à tela remota...",
						ID:      msg.TargetID,
						Alias:   targetPeer.Alias,
					})
					continue
				} else {
					// Senha informada mas incorreta: Rejeição imediata e registro de rate-limit
					s.recordFailedAttempt(clientIP, msg.TargetID)
					s.addLog("Tentativa de acesso não autorizada: senha incorreta de %s (%s) para Host %s", peer.Alias, peer.ID, targetPeer.ID)
					errMsg := "Senha incorreta. Acesso negado ao computador remoto."
					if s.isRateLimited(clientIP, msg.TargetID) {
						rem := s.rateLimitRemaining(clientIP, msg.TargetID)
						errMsg = fmt.Sprintf("Senha incorreta. Muitas tentativas incorretas; aguarde %s para tentar novamente.", formatDuration(rem))
					}
					_ = conn.WriteJSON(protocol.SignalingMessage{
						Action:  protocol.ActionError,
						Message: errMsg,
						ID:      msg.TargetID,
					})
					continue
				}
			}

			// Attended Access: Sem senha informada -> Requer aprovação explícita na tela do Host
			if msg.ID == "" {
				msg.ID = peer.ID
			}
			if msg.Alias != "" {
				peer.Alias = msg.Alias
			}
			peer.IsHost = false

			s.pendingMu.Lock()
			s.pendingRequests[peer.ID] = &PendingRequest{
				ClientID:    peer.ID,
				ClientAlias: peer.Alias,
				ClientIP:    clientIP,
				TargetID:    msg.TargetID,
				ClientConn:  conn,
				RequestedAt: time.Now(),
				OriginalMsg: msg,
			}
			s.pendingMu.Unlock()

				s.addLog("Solicitação de autorização pendente: %s (%s) pediu para acessar o Host %s (%s)", peer.Alias, peer.ID, targetPeer.Alias, msg.TargetID)

				// 1. Notifica o Operador
				_ = conn.WriteJSON(protocol.SignalingMessage{
					Action:  protocol.ActionStatus,
					Status:  "pending_approval",
					Message: "Aguardando autorização no computador remoto...",
					ID:      msg.TargetID,
					Alias:   targetPeer.Alias,
				})

				// 2. Notifica o Host
				clientDisplayName := peer.Alias
				if clientDisplayName == "" {
					clientDisplayName = msg.Alias
				}
				if clientDisplayName == "" {
					clientDisplayName = "Operador Remoto"
				}

				targetPeer.mu.Lock()
				_ = targetPeer.Conn.WriteJSON(protocol.SignalingMessage{
					Action:   protocol.ActionIncomingRequest,
					ID:       peer.ID,
					Alias:    clientDisplayName,
					ClientIP: clientIP,
					Message:  fmt.Sprintf("%s deseja controlar o seu computador.", clientDisplayName),
				})
				targetPeer.mu.Unlock()

				// 3. Timeout automático de 45 segundos
				go func(clientID, targetID string) {
					time.Sleep(45 * time.Second)
					s.pendingMu.Lock()
					req, ok := s.pendingRequests[clientID]
					if ok && req.TargetID == targetID {
						delete(s.pendingRequests, clientID)
						s.pendingMu.Unlock()

						_ = req.ClientConn.WriteJSON(protocol.SignalingMessage{
							Action:  protocol.ActionError,
							Message: "Tempo limite esgotado. Ninguém autorizou o acesso no computador remoto.",
						})
					} else {
						s.pendingMu.Unlock()
					}
				}(peer.ID, msg.TargetID)

		case protocol.ActionAccept:
			s.pendingMu.Lock()
			pending, exists := s.pendingRequests[msg.TargetID]
			if exists && pending.TargetID == peer.ID {
				delete(s.pendingRequests, msg.TargetID)
			} else {
				pending = nil
			}
			s.pendingMu.Unlock()

			if pending == nil {
				s.addLog("Aceite ignorado ou expirado para Cliente %s pelo Host %s", msg.TargetID, peer.ID)
				continue
			}

			s.mu.RLock()
			clientPeer, cExists := s.peers[msg.TargetID]
			s.mu.RUnlock()

			if !cExists {
				s.addLog("Aceite falhou: Cliente %s já desconectado", msg.TargetID)
				continue
			}

			clientPeer.IsHost = false
			clientPeer.ActiveTargetID = peer.ID
			peer.ActiveTargetID = clientPeer.ID

			s.addLog("Sessão autorizada na tela: %s (%s) está controlando o Host %s (%s)", clientPeer.Alias, clientPeer.ID, peer.Alias, peer.ID)

			s.addHistory(SessionRecord{
				ID:          fmt.Sprintf("sess_%d", time.Now().UnixNano()),
				StartedAt:   time.Now(),
				HostID:      peer.ID,
				HostAlias:   peer.Alias,
				ClientID:    clientPeer.ID,
				ClientAlias: clientPeer.Alias,
				Status:      "active",
			})

			// 1. Notifica o Cliente com auth_ok e permissões
			clientPeer.mu.Lock()
			_ = clientPeer.Conn.WriteJSON(protocol.SignalingMessage{
				Action:      protocol.ActionStatus,
				Status:      "auth_ok",
				Message:     "Conexão aceita pelo usuário remoto! Conectando à tela remota...",
				ID:          peer.ID,
				Alias:       peer.Alias,
				Permissions: msg.Permissions,
			})
			clientPeer.mu.Unlock()

			// 2. Repassa a mensagem original (ActionConnect) com as permissões ao Host para iniciar a sessão
			peer.mu.Lock()
			origMsg := pending.OriginalMsg
			origMsg.Permissions = msg.Permissions
			_ = peer.Conn.WriteJSON(origMsg)
			peer.mu.Unlock()

		case protocol.ActionReject:
			s.pendingMu.Lock()
			pending, exists := s.pendingRequests[msg.TargetID]
			if exists && pending.TargetID == peer.ID {
				delete(s.pendingRequests, msg.TargetID)
			} else {
				pending = nil
			}
			s.pendingMu.Unlock()

			if pending != nil {
				s.mu.RLock()
				clientPeer, cExists := s.peers[msg.TargetID]
				s.mu.RUnlock()
				if cExists {
					clientPeer.mu.Lock()
					_ = clientPeer.Conn.WriteJSON(protocol.SignalingMessage{
						Action:  protocol.ActionError,
						Message: "Conexão recusada pelo usuário remoto.",
					})
					clientPeer.mu.Unlock()
				}
				s.addLog("Conexão recusada pelo usuário remoto: Host %s rejeitou Cliente %s", peer.ID, msg.TargetID)
			}

		case protocol.ActionOffer, protocol.ActionAnswer, protocol.ActionCandidate, protocol.ActionData, protocol.ActionClose:
			// Guard: Drop any large payload packets (video relay blocked - pure P2P only to save server bandwidth)
			if msg.Action == protocol.ActionData && len(msg.Payload) > 8192 {
				continue
			}

			s.mu.RLock()
			targetPeer, exists := s.peers[msg.TargetID]
			if !exists {
				// Try matching by cleaned ID
				for _, p := range s.peers {
					if cleanID(p.ID) == cleanID(msg.TargetID) {
						targetPeer = p
						exists = true
						break
					}
				}
			}
			if !exists && peer.ActiveTargetID != "" {
				if tp, ok := s.peers[peer.ActiveTargetID]; ok {
					targetPeer = tp
					exists = true
				}
			}
			s.mu.RUnlock()

			if exists {
				// Validação estrita de autorização: Oferta, Resposta, ICE Candidates e Dados
				// só podem trafegar entre peers com sessão ativa e validada bilateralmente.
				if msg.Action != protocol.ActionClose {
					isAuthorized := (peer.ActiveTargetID == targetPeer.ID && targetPeer.ActiveTargetID == peer.ID)
					if !isAuthorized {
						s.addLog("Pacote %s bloqueado: Tentativa de comunicação sem autorização ativa entre %s e %s", msg.Action, peer.ID, targetPeer.ID)
						_ = conn.WriteJSON(protocol.SignalingMessage{
							Action:  protocol.ActionError,
							Message: "Sessão não autorizada ou expirada.",
							ID:      targetPeer.ID,
						})
						continue
					}
				}
				if msg.ID == "" {
					msg.ID = peer.ID
				}
				if msg.Action == protocol.ActionClose {
					pAlias := peer.Alias
					if pAlias == "" {
						pAlias = peer.ID
					}
					tAlias := targetPeer.Alias
					if tAlias == "" {
						tAlias = targetPeer.ID
					}
					s.addLog("Sessão finalizada: %s (%s) encerrou a conexão com %s (%s)", pAlias, peer.ID, tAlias, targetPeer.ID)
					s.mu.Lock()
					peer.ActiveTargetID = ""
					targetPeer.ActiveTargetID = ""
					s.mu.Unlock()
					s.endHistorySession(peer.ID, targetPeer.ID)
				}
				targetPeer.mu.Lock()
				_ = targetPeer.Conn.WriteJSON(msg)
				targetPeer.mu.Unlock()
			}
		}
	}
}

func (s *Server) HandleAuth(w http.ResponseWriter, r *http.Request) {
	clientIP := getClientIP(r)

	// Rate limiting no endpoint de login do cluster contra Brute Force
	if s.isRateLimited(clientIP, "__cluster_admin__") {
		rem := s.rateLimitRemaining(clientIP, "__cluster_admin__")
		s.addLog("Login admin bloqueado por rate-limit para IP %s (resta %v)", clientIP, rem)
		writeJSON(w, r, http.StatusTooManyRequests, map[string]interface{}{
			"status":  "rate_limited",
			"message": fmt.Sprintf("Muitas tentativas incorretas. Aguarde %s para tentar novamente.", formatDuration(rem)),
		})
		return
	}

	var req struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Requisição inválida", http.StatusBadRequest)
		return
	}

	if subtle.ConstantTimeCompare([]byte(req.Key), []byte(s.adminKey)) == 1 {
		s.resetFailedAttempts(clientIP, "__cluster_admin__")

		isSecure := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
		http.SetCookie(w, &http.Cookie{
			Name:     "admin_key",
			Value:    s.adminKey,
			Path:     "/",
			HttpOnly: true,
			Secure:   isSecure,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   86400 * 30, // 30 days
		})
		writeJSON(w, r, http.StatusOK, map[string]interface{}{
			"status": "ok",
			"auth":   true,
		})
		return
	}

	s.recordFailedAttempt(clientIP, "__cluster_admin__")
	s.addLog("Tentativa de login admin falhou para IP %s", clientIP)

	errMsg := "Chave de acesso do cluster incorreta."
	if s.isRateLimited(clientIP, "__cluster_admin__") {
		rem := s.rateLimitRemaining(clientIP, "__cluster_admin__")
		errMsg = fmt.Sprintf("Chave incorreta. Muitas tentativas consecutivas; aguarde %s para tentar novamente.", formatDuration(rem))
	}

	writeJSON(w, r, http.StatusUnauthorized, map[string]interface{}{
		"status":  "error",
		"message": errMsg,
	})
}

func (s *Server) HandleStats(w http.ResponseWriter, r *http.Request) {
	if !s.checkAdminAuth(r) {
		writeJSON(w, r, http.StatusUnauthorized, map[string]interface{}{
			"status":  "unauthorized",
			"message": "Acesso protegido. Informe a chave do cluster.",
		})
		return
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	type PeerInfo struct {
		ID             string `json:"id"`
		Alias          string `json:"alias"`
		Monitors       int    `json:"monitors"`
		MAC            string `json:"mac,omitempty"`
		IsHost          bool   `json:"is_host"`
		IsAdmin         bool   `json:"is_admin"`
		Version         string `json:"version,omitempty"`
		OS              string `json:"os,omitempty"`
		HasPassword     bool   `json:"has_password"`
		PasswordlessSec int    `json:"passwordless_sec,omitempty"`
		InputBlocked    bool   `json:"input_blocked,omitempty"`
		DurationSec    int    `json:"duration_sec"`
		RemoteAddr     string `json:"remote_addr"`
		ActiveTargetID string `json:"active_target_id"`
		Blocked        bool   `json:"blocked"`
		Status         string `json:"status"`
	}

	peerList := make([]PeerInfo, 0)
	hostCount := 0
	activeSessions := 0

	// 1. Index active clients controlling hosts
	// targetHostID -> clientPeer
	controllingClients := make(map[string]*Peer)
	// clientIP / clientAlias -> targetHostID
	clientControllerMap := make(map[string]string)

	for _, p := range s.peers {
		if !p.IsHost && p.ActiveTargetID != "" {
			controllingClients[cleanID(p.ActiveTargetID)] = p
			controllingClients[p.ActiveTargetID] = p
			if p.Alias != "" {
				clientControllerMap[p.Alias] = p.ActiveTargetID
			}
			hostIP := extractIPFromAddr(p.RemoteAddr)
			if hostIP != "" {
				clientControllerMap[hostIP] = p.ActiveTargetID
			}
		}
	}

	for _, p := range s.peers {
		// Only list registered host machines in the cluster
		if !p.IsHost {
			continue
		}

		hostCount++
		status := "Online / Livre"

		if p.Blocked {
			status = "Bloqueado (Admin)"
		} else if p.ActiveTargetID != "" || controllingClients[cleanID(p.ID)] != nil || controllingClients[p.ID] != nil {
			// This host is currently being controlled
			activeSessions++
			clientPeer := controllingClients[cleanID(p.ID)]
			if clientPeer == nil {
				clientPeer = controllingClients[p.ID]
			}
			callerName := "Controlador Remoto"
			if clientPeer != nil {
				if clientPeer.Alias != "" && clientPeer.Alias != "Não definido" {
					callerName = clientPeer.Alias
				} else {
					callerName = formatID(clientPeer.ID)
				}
			}
			status = fmt.Sprintf("Sendo controlado por %s", callerName)
		} else {
			// Check if this host is actively controlling another machine
			hostIP := extractIPFromAddr(p.RemoteAddr)
			targetID := ""
			if p.Alias != "" && clientControllerMap[p.Alias] != "" {
				targetID = clientControllerMap[p.Alias]
			} else if hostIP != "" && clientControllerMap[hostIP] != "" {
				targetID = clientControllerMap[hostIP]
			}

			if targetID != "" {
				targetLabel := formatID(targetID)
				for _, other := range s.peers {
					if other.ID == targetID || cleanID(other.ID) == cleanID(targetID) {
						if other.Alias != "" && other.Alias != "Não definido" {
							targetLabel = fmt.Sprintf("%s (%s)", other.Alias, formatID(other.ID))
						}
						break
					}
				}
				status = fmt.Sprintf("Controlando %s", targetLabel)
			}
		}

		mons := p.Monitors
		if mons <= 0 {
			mons = 1
		}

		pwlessSec := 0
		if !p.PasswordlessUntil.IsZero() {
			if rem := int(time.Until(p.PasswordlessUntil).Seconds()); rem > 0 {
				pwlessSec = rem
			}
		}

		peerList = append(peerList, PeerInfo{
			ID:              p.ID,
			Alias:           p.Alias,
			Monitors:        mons,
			MAC:             p.MAC,
			IsHost:          p.IsHost,
			IsAdmin:         p.IsAdmin,
			Version:         p.Version,
			OS:              p.OS,
			HasPassword:     p.Password != "" && pwlessSec == 0,
			PasswordlessSec: pwlessSec,
			InputBlocked:    p.InputBlocked,
			DurationSec:     int(time.Since(p.ConnectedAt).Seconds()),
			RemoteAddr:     p.RemoteAddr,
			ActiveTargetID: p.ActiveTargetID,
			Blocked:        p.Blocked,
			Status:         status,
		})
	}

	writeJSON(w, r, http.StatusOK, map[string]interface{}{
		"status":          "online",
		"latest_version":  protocol.AppVersion,
		"uptime_sec":      int(time.Since(s.startTime).Seconds()),
		"total_online":    hostCount,
		"host_count":      hostCount,
		"client_count":    len(controllingClients),
		"active_sessions": activeSessions,
		"total_packets":   atomic.LoadUint64(&s.totalPackets),
		"peers":           peerList,
	})
}

func (s *Server) HandleHistory(w http.ResponseWriter, r *http.Request) {
	if !s.checkAdminAuth(r) {
		writeJSON(w, r, http.StatusUnauthorized, map[string]interface{}{
			"status":  "unauthorized",
			"message": "Acesso protegido.",
		})
		return
	}

	s.historyMu.RLock()
	defer s.historyMu.RUnlock()

	writeJSON(w, r, http.StatusOK, map[string]interface{}{
		"history": s.history,
	})
}

func (s *Server) HandleBlockPeer(w http.ResponseWriter, r *http.Request) {
	if !s.checkAdminAuth(r) {
		writeJSON(w, r, http.StatusUnauthorized, map[string]interface{}{
			"status":  "unauthorized",
			"message": "Acesso protegido.",
		})
		return
	}

	var req struct {
		ID    string `json:"id"`
		Block bool   `json:"block"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
		http.Error(w, "ID inválido", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	peer, exists := s.peers[req.ID]
	if exists {
		peer.Blocked = req.Block
		if req.Block && peer.ActiveTargetID != "" {
			activeTarget := peer.ActiveTargetID
			// Terminate active session if blocked
			if targetPeer, ok := s.peers[activeTarget]; ok {
				targetPeer.ActiveTargetID = ""
				_ = targetPeer.Conn.WriteJSON(protocol.SignalingMessage{
					Action:  protocol.ActionClose,
					Message: "Sessão encerrada por bloqueio administrativo do Host.",
				})
			}
			peer.ActiveTargetID = ""
			s.endHistorySession(peer.ID, activeTarget)
		}
		s.addLog("Status de bloqueio do Host %s alterado para: %v", req.ID, req.Block)
	}
	s.mu.Unlock()

	writeJSON(w, r, http.StatusOK, map[string]interface{}{
		"status":  "ok",
		"id":      req.ID,
		"blocked": req.Block,
		"found":   exists,
	})
}

func (s *Server) HandleLogs(w http.ResponseWriter, r *http.Request) {
	if !s.checkAdminAuth(r) {
		writeJSON(w, r, http.StatusUnauthorized, map[string]interface{}{
			"status":  "unauthorized",
			"message": "Acesso protegido.",
		})
		return
	}

	pageQuery := r.URL.Query().Get("page")
	limitQuery := r.URL.Query().Get("limit")
	searchQuery := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))

	page := 1
	if p, err := strconv.Atoi(pageQuery); err == nil && p > 0 {
		page = p
	}
	limit := 50
	if l, err := strconv.Atoi(limitQuery); err == nil && l > 0 {
		limit = l
		if limit > 200 {
			limit = 200
		}
	}

	s.logsMu.RLock()
	defer s.logsMu.RUnlock()

	// Filtra por retenção de 7 dias e termo de busca
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	filtered := make([]LogEntry, 0, len(s.logs))

	// Mais recentes primeiro (ordem decrescente)
	for i := len(s.logs) - 1; i >= 0; i-- {
		e := s.logs[i]
		if e.Timestamp.Before(cutoff) {
			continue
		}
		if searchQuery != "" {
			if !strings.Contains(strings.ToLower(e.Message), searchQuery) &&
				!strings.Contains(strings.ToLower(e.TimeStr), searchQuery) {
				continue
			}
		}
		filtered = append(filtered, e)
	}

	totalCount := len(filtered)
	totalPages := 1
	if totalCount > 0 {
		totalPages = int(math.Ceil(float64(totalCount) / float64(limit)))
	}
	if page > totalPages && totalPages > 0 {
		page = totalPages
	}

	start := (page - 1) * limit
	if start > totalCount {
		start = totalCount
	}
	end := start + limit
	if end > totalCount {
		end = totalCount
	}

	pagedLogs := filtered[start:end]

	writeJSON(w, r, http.StatusOK, map[string]interface{}{
		"status":         "ok",
		"logs":           s.legacyLogs,
		"entries":        pagedLogs,
		"page":           page,
		"limit":          limit,
		"total_count":    totalCount,
		"total_pages":    totalPages,
		"retention_days": 7,
	})
}

func (s *Server) HandleKick(w http.ResponseWriter, r *http.Request) {
	if !s.checkAdminAuth(r) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
		http.Error(w, "ID inválido", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	peer, exists := s.peers[req.ID]
	if exists {
		// If peer was in an active session, notify the other peer and end session!
		if peer.ActiveTargetID != "" {
			activeTarget := peer.ActiveTargetID
			if targetPeer, ok := s.peers[activeTarget]; ok {
				targetPeer.ActiveTargetID = ""
				targetPeer.mu.Lock()
				_ = targetPeer.Conn.WriteJSON(protocol.SignalingMessage{
					Action:  protocol.ActionClose,
					Message: "A sessão foi encerrada pelo administrador do servidor.",
				})
				targetPeer.mu.Unlock()
			}
			peer.ActiveTargetID = ""
			s.endHistorySession(peer.ID, activeTarget)
		}

		_ = peer.Conn.WriteJSON(protocol.SignalingMessage{
			Action:  protocol.ActionClose,
			Message: "Conexão e sessão encerradas pelo administrador do servidor.",
		})
		_ = peer.Conn.Close()
		delete(s.peers, req.ID)
		s.addLog("Dispositivo %s teve sua conexão e sessão encerradas pelo painel administrativo", req.ID)
	}
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status": "ok",
		"kicked": exists,
	})
}

func (s *Server) HandleWoL(w http.ResponseWriter, r *http.Request) {
	if !s.checkAdminAuth(r) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	var req struct {
		MAC string `json:"mac"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.MAC) == "" {
		http.Error(w, "Endereço MAC inválido", http.StatusBadRequest)
		return
	}

	cleanMAC := strings.TrimSpace(req.MAC)
	err := wol.SendMagicPacket(cleanMAC)
	s.addLog("Pacote Wake-on-LAN disparado para o MAC: %s", cleanMAC)

	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status":  "error",
			"message": fmt.Sprintf("Erro ao enviar pacote WoL: %v", err),
		})
		return
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":  "ok",
		"message": fmt.Sprintf("Pacote Magic Packet Wake-on-LAN transmitido para %s", cleanMAC),
	})
}

func (s *Server) HandleFavicon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/x-icon")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(faviconICO)
}

func (s *Server) HandleIcon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(iconPNG)
}

func (s *Server) HandleIcon32(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(icon32PNG)
}

func resolveDownloadExePath() string {
	candidates := []string{
		strings.TrimSpace(os.Getenv("REMOTEACCESS_EXE_PATH")),
		"/RemoteAccess.exe",
		"RemoteAccess.exe",
	}
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

// HandlePower sends a reboot or shutdown command directly to an online host after verifying its password.
func (s *Server) HandlePower(w http.ResponseWriter, r *http.Request) {
	if !s.checkAdminAuth(r) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		ID       string `json:"id"`
		Action   string `json:"action"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		http.Error(w, "Requisição inválida", http.StatusBadRequest)
		return
	}
	if req.Action != "reboot" && req.Action != "shutdown" {
		http.Error(w, "Ação inválida (permitido apenas reboot ou shutdown)", http.StatusBadRequest)
		return
	}

	clientIP := getClientIP(r)
	if s.isRateLimited(clientIP, req.ID) {
		rem := s.rateLimitRemaining(clientIP, req.ID)
		s.addLog("Comando de energia (%s) bloqueado por rate-limit para Host %s (IP %s, resta %v)", req.Action, req.ID, clientIP, rem)
		http.Error(w, fmt.Sprintf("Muitas tentativas com senha incorreta. Aguarde %s para tentar novamente.", formatDuration(rem)), http.StatusTooManyRequests)
		return
	}

	s.mu.RLock()
	peer, exists := s.peers[req.ID]
	s.mu.RUnlock()
	if !exists || !peer.IsHost {
		http.Error(w, "Dispositivo host não encontrado ou offline", http.StatusNotFound)
		return
	}

	isPasswordless := !peer.PasswordlessUntil.IsZero() && time.Now().Before(peer.PasswordlessUntil)
	if peer.Password != "" && !isPasswordless {
		if req.Password == "" || subtle.ConstantTimeCompare([]byte(peer.Password), []byte(req.Password)) != 1 {
			s.recordFailedAttempt(clientIP, req.ID)
			s.addLog("Tentativa de comando de energia (%s) rejeitada para Host %s: senha incorreta", req.Action, req.ID)
			errMsg := "Senha do computador incorreta"
			if s.isRateLimited(clientIP, req.ID) {
				rem := s.rateLimitRemaining(clientIP, req.ID)
				errMsg = fmt.Sprintf("Senha incorreta. Muitas tentativas incorretas; aguarde %s.", formatDuration(rem))
			}
			http.Error(w, errMsg, http.StatusForbidden)
			return
		}
		s.resetFailedAttempts(clientIP, req.ID)
	}

	peer.mu.Lock()
	err := peer.Conn.WriteJSON(protocol.SignalingMessage{
		Action:   protocol.ActionPower,
		Message:  req.Action,
		Password: req.Password,
	})
	peer.mu.Unlock()
	if err != nil {
		http.Error(w, "Falha ao enviar comando ao dispositivo", http.StatusBadGateway)
		return
	}

	s.addLog("Comando de energia (%s) enviado ao Host %s (%s) pelo painel web", req.Action, peer.Alias, req.ID)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status": "ok",
		"id":     req.ID,
		"action": req.Action,
	})
}

// HandleBlockInput locks or unlocks physical keyboard/mouse on a host directly from the HTML dashboard.
func (s *Server) HandleBlockInput(w http.ResponseWriter, r *http.Request) {
	if !s.checkAdminAuth(r) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		ID       string `json:"id"`
		Block    bool   `json:"block"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.ID) == "" {
		http.Error(w, "Requisição inválida", http.StatusBadRequest)
		return
	}

	clientIP := getClientIP(r)
	if s.isRateLimited(clientIP, req.ID) {
		rem := s.rateLimitRemaining(clientIP, req.ID)
		http.Error(w, fmt.Sprintf("Muitas tentativas com senha incorreta. Aguarde %s.", formatDuration(rem)), http.StatusTooManyRequests)
		return
	}

	s.mu.RLock()
	peer, exists := s.peers[req.ID]
	s.mu.RUnlock()
	if !exists || !peer.IsHost {
		http.Error(w, "Dispositivo host não encontrado ou offline", http.StatusNotFound)
		return
	}

	isPasswordless := !peer.PasswordlessUntil.IsZero() && time.Now().Before(peer.PasswordlessUntil)
	if peer.Password != "" && !isPasswordless {
		if req.Password == "" || subtle.ConstantTimeCompare([]byte(peer.Password), []byte(req.Password)) != 1 {
			s.recordFailedAttempt(clientIP, req.ID)
			http.Error(w, "Senha do computador incorreta", http.StatusForbidden)
			return
		}
		s.resetFailedAttempts(clientIP, req.ID)
	}

	peer.mu.Lock()
	err := peer.Conn.WriteJSON(protocol.SignalingMessage{
		Action:   protocol.ActionBlockInput,
		Blocked:  req.Block,
		Password: req.Password,
	})
	if err == nil {
		peer.InputBlocked = req.Block
	}
	peer.mu.Unlock()
	if err != nil {
		http.Error(w, "Falha ao enviar comando ao dispositivo", http.StatusBadGateway)
		return
	}

	stateLabel := "liberado"
	if req.Block {
		stateLabel = "travado"
	}
	s.addLog("Teclado e mouse físicos %s no Host %s (%s) pelo painel web", stateLabel, peer.Alias, req.ID)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":        "ok",
		"id":            req.ID,
		"input_blocked": req.Block,
	})
}

// ExeReleaseInfo describes the downloadable Windows client binary metadata.
type ExeReleaseInfo struct {
	Available   bool   `json:"available"`
	Version     string `json:"version"`
	SHA256      string `json:"sha256,omitempty"`
	Size        int64  `json:"size,omitempty"`
	DownloadURL string `json:"download_url"`
}

var (
	exeInfoMu      sync.Mutex
	cachedExePath  string
	cachedExeMod   time.Time
	cachedExeSize  int64
	cachedExeHash  string
)

func getExeReleaseInfo() ExeReleaseInfo {
	downloadURL := "/download/RemoteAccess.exe"
	if customURL := strings.TrimSpace(os.Getenv("REMOTEACCESS_DOWNLOAD_URL")); customURL != "" {
		downloadURL = customURL
	}
	exePath := resolveDownloadExePath()
	if exePath == "" {
		if customURL := strings.TrimSpace(os.Getenv("REMOTEACCESS_DOWNLOAD_URL")); customURL != "" {
			return ExeReleaseInfo{
				Available:   true,
				Version:     protocol.AppVersion,
				SHA256:      strings.TrimSpace(os.Getenv("REMOTEACCESS_EXE_SHA256")),
				DownloadURL: customURL,
			}
		}
		return ExeReleaseInfo{Available: false, DownloadURL: downloadURL}
	}
	info, err := os.Stat(exePath)
	if err != nil || info.IsDir() {
		return ExeReleaseInfo{Available: false, DownloadURL: downloadURL}
	}

	exeInfoMu.Lock()
	defer exeInfoMu.Unlock()

	if cachedExeHash != "" && cachedExePath == exePath && cachedExeMod.Equal(info.ModTime()) && cachedExeSize == info.Size() {
		return ExeReleaseInfo{
			Available:   true,
			Version:     protocol.AppVersion,
			SHA256:      cachedExeHash,
			Size:        cachedExeSize,
			DownloadURL: downloadURL,
		}
	}

	f, err := os.Open(exePath)
	if err != nil {
		return ExeReleaseInfo{Available: false, DownloadURL: downloadURL}
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ExeReleaseInfo{Available: false, DownloadURL: downloadURL}
	}

	cachedExePath = exePath
	cachedExeMod = info.ModTime()
	cachedExeSize = info.Size()
	cachedExeHash = hex.EncodeToString(h.Sum(nil))

	return ExeReleaseInfo{
		Available:   true,
		Version:     protocol.AppVersion,
		SHA256:      cachedExeHash,
		Size:        cachedExeSize,
		DownloadURL: downloadURL,
	}
}

// HandleVersion returns the latest downloadable RemoteAccess.exe SHA-256 and size.
func (s *Server) HandleVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(getExeReleaseInfo())
}

// HandleUpdatePeers notifies one or all connected peers to check and apply an auto-update.
func (s *Server) HandleUpdatePeers(w http.ResponseWriter, r *http.Request) {
	if !s.checkAdminAuth(r) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	rel := getExeReleaseInfo()
	if !rel.Available {
		http.Error(w, "RemoteAccess.exe indisponivel no servidor", http.StatusNotFound)
		return
	}

	s.mu.RLock()
	targets := make([]*Peer, 0, len(s.peers))
	if req.ID == "" || strings.EqualFold(req.ID, "all") {
		for _, p := range s.peers {
			targets = append(targets, p)
		}
	} else if p, ok := s.peers[req.ID]; ok {
		targets = append(targets, p)
	}
	s.mu.RUnlock()

	notified := 0
	for _, p := range targets {
		p.mu.Lock()
		err := p.Conn.WriteJSON(protocol.SignalingMessage{
			Action:  protocol.ActionUpdate,
			Message: rel.SHA256,
		})
		p.mu.Unlock()
		if err == nil {
			notified++
		}
	}

	s.addLog("Comando de atualização automática enviado para %d dispositivo(s)", notified)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":   "ok",
		"notified": notified,
		"sha256":   rel.SHA256,
	})
}

// HandleDownloadExe serves the Windows client binary (or redirects to REMOTEACCESS_DOWNLOAD_URL if configured).
func (s *Server) HandleDownloadExe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if customURL := strings.TrimSpace(os.Getenv("REMOTEACCESS_DOWNLOAD_URL")); customURL != "" {
		http.Redirect(w, r, customURL, http.StatusFound)
		return
	}

	exePath := resolveDownloadExePath()
	if exePath == "" {
		http.Error(w, "RemoteAccess.exe indisponivel no servidor", http.StatusNotFound)
		return
	}

	// Extend write deadline so large binary downloads do not time out on slow connections.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))

	w.Header().Set("Content-Disposition", `attachment; filename="RemoteAccess.exe"`)
	w.Header().Set("Content-Type", "application/vnd.microsoft.portable-executable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, exePath)
}

func (s *Server) HandleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/favicon.ico" {
		s.HandleFavicon(w, r)
		return
	}
	if r.URL.Path == "/icon.png" {
		s.HandleIcon(w, r)
		return
	}
	if r.URL.Path == "/icon_32.png" {
		s.HandleIcon32(w, r)
		return
	}
	if r.URL.Path == "/download" || r.URL.Path == "/download/RemoteAccess.exe" {
		s.HandleDownloadExe(w, r)
		return
	}
	if r.URL.Path != "/" && r.URL.Path != "/dashboard" {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r != nil && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		gzData := getDashboardGzip()
		if len(gzData) > 0 {
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Vary", "Accept-Encoding")
			w.Write(gzData)
			return
		}
	}

	w.Write(dashboardHTML)
}

func cleanID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func formatID(id string) string {
	if id == "" {
		return "--- ---"
	}
	clean := cleanID(id)
	if len(clean) == 6 {
		return clean[:3] + " " + clean[3:]
	}
	return id
}



