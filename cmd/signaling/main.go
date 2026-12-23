package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"remoteaccess/internal/signaling"
)

func main() {
	defaultPort := 8080
	if portEnv := os.Getenv("PORT"); portEnv != "" {
		if p, err := strconv.Atoi(portEnv); err == nil {
			defaultPort = p
		}
	}

	port := flag.Int("port", defaultPort, "Porta do servidor de sinalizacao")
	flag.Parse()

	srv := signaling.NewServer()
	defer srv.Close()
	
	// WebSocket relay and signaling endpoint
	http.HandleFunc("/ws", srv.HandleWS)

	// API endpoints for cloud cluster management
	http.HandleFunc("/api/auth", srv.HandleAuth)
	http.HandleFunc("/api/stats", srv.HandleStats)
	http.HandleFunc("/api/history", srv.HandleHistory)
	http.HandleFunc("/api/block", srv.HandleBlockPeer)
	http.HandleFunc("/api/logs", srv.HandleLogs)
	http.HandleFunc("/api/kick", srv.HandleKick)
	http.HandleFunc("/api/wol", srv.HandleWoL)
	http.HandleFunc("/api/power", srv.HandlePower)
	http.HandleFunc("/api/block-input", srv.HandleBlockInput)
	http.HandleFunc("/api/version", srv.HandleVersion)
	http.HandleFunc("/api/update", srv.HandleUpdatePeers)

	// Health check endpoint for Render/Cloud monitoring
	http.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	})

	// Static favicon and logo icon endpoints
	http.HandleFunc("/favicon.ico", srv.HandleFavicon)
	http.HandleFunc("/icon.png", srv.HandleIcon)
	http.HandleFunc("/icon_32.png", srv.HandleIcon32)

	// Direct Windows client executable download endpoints
	http.HandleFunc("/download", srv.HandleDownloadExe)
	http.HandleFunc("/download/RemoteAccess.exe", srv.HandleDownloadExe)

	// Render modern Web Dashboard on root path
	http.HandleFunc("/", srv.HandleDashboard)

	fmt.Printf("[Signaling Server] Iniciado na porta :%d\n", *port)
	fmt.Printf("[Signaling Server] Dashboard: http://localhost:%d\n", *port)
	fmt.Printf("[Signaling Server] Endpoint WebSocket: /ws\n")

	// Servidor HTTP configurado com timeouts rigorosos para mitigacao de DDoS e ataques Slowloris
	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", *port),
		Handler:           nil, // usa http.DefaultServeMux
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB
	}

	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Erro no servidor de sinalizacao: %v", err)
	}
}

