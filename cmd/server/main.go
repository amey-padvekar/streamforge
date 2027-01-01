package main

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"streamforge/internal/server/auth"
	"streamforge/internal/server/metrics"
	"streamforge/internal/server/router"
	"streamforge/internal/server/rtc"
	"streamforge/internal/server/session"
	"streamforge/internal/server/transport"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	apiKey := strings.TrimSpace(os.Getenv("API_KEY"))
	addr := resolveServerAddr(apiKey)
	certFile, keyFile := os.Getenv("TLS_CERT_FILE"), os.Getenv("TLS_KEY_FILE")
	if (certFile == "") != (keyFile == "") {
		logger.Error("set both TLS_CERT_FILE and TLS_KEY_FILE, or neither")
		os.Exit(1)
	}
	if apiKey == "" && !strings.HasPrefix(addr, "127.0.0.1:") && !strings.HasPrefix(addr, "localhost:") {
		logger.Warn("API_KEY is not set: anyone who can reach this server can create sessions", "addr", addr)
	}

	registry := session.NewRegistry()
	prometheusMetrics := metrics.NewPrometheus()
	metrics.SetDefault(prometheusMetrics)
	sessionHandler := router.NewSessionHandler(registry)
	wsHandler := transport.NewWSHandler(registry)
	udpPort := 0
	if raw := strings.TrimSpace(os.Getenv("RTC_UDP_PORT")); raw != "" {
		port, err := strconv.ParseUint(raw, 10, 16)
		if err != nil {
			logger.Error("RTC_UDP_PORT is not a port number", "value", raw)
			os.Exit(1)
		}
		udpPort = int(port)
	}
	hub, err := rtc.NewHub(rtc.Config{UDPPort: udpPort, PublicIP: strings.TrimSpace(os.Getenv("RTC_PUBLIC_IP"))})
	if err != nil {
		logger.Error("starting WebRTC failed", "error", err)
		os.Exit(1)
	}
	wsHandler.RTC = hub

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte("ok"))
	})
	mux.Handle("/api/sessions", auth.RequireAPIKey(apiKey, http.HandlerFunc(sessionHandler.HandleSessions)))
	mux.Handle("/api/sessions/", auth.RequireAPIKey(apiKey, http.HandlerFunc(sessionHandler.HandleSessionMetrics)))
	mux.HandleFunc("/ws/session/", wsHandler.HandleSessionWS)
	mux.Handle("/metrics", auth.RequireAPIKey(apiKey, prometheusMetrics.Handler()))

	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadTimeout:       10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startSessionTelemetryLogger(ctx, registry, logger)
	registry.StartCleanupLoop(ctx, session.DefaultCleanupInterval, session.DefaultIdleTTL, logger)

	errCh := make(chan error, 1)
	go func() {
		logger.Info("streamforge server starting", "addr", addr, "tls", certFile != "")
		listen := server.ListenAndServe
		if certFile != "" {
			listen = func() error { return server.ListenAndServeTLS(certFile, keyFile) }
		}
		if err := listen(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}

		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received", "signal", "interrupt")

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
			os.Exit(1)
		}

		if err := <-errCh; err != nil {
			logger.Error("server stopped with error", "error", err)
			os.Exit(1)
		}

		logger.Info("server stopped gracefully")
	case err := <-errCh:
		if err != nil {
			logger.Error("server stopped", "error", err)
			os.Exit(1)
		}

		logger.Info("server stopped")
	}
}

type sessionFPSState struct {
	framesReceived uint64
	lastAt         time.Time
}

func startSessionTelemetryLogger(ctx context.Context, registry *session.Registry, logger *slog.Logger) {
	if registry == nil || logger == nil {
		return
	}

	const interval = 5 * time.Second
	ticker := time.NewTicker(interval)
	states := make(map[string]sessionFPSState)

	go func() {
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				sessions := registry.List()
				alive := make(map[string]struct{}, len(sessions))

				for _, s := range sessions {
					snapshot := s.MetricsSnapshot()
					alive[snapshot.SessionID] = struct{}{}
					metrics.SetViewersConnected(snapshot.SessionID, snapshot.ViewerCount)

					prev, ok := states[snapshot.SessionID]
					if !ok {
						metrics.SetSessionFPS(snapshot.SessionID, 0)
						states[snapshot.SessionID] = sessionFPSState{framesReceived: snapshot.FramesReceived, lastAt: now}
						continue
					}

					elapsed := now.Sub(prev.lastAt).Seconds()
					fps := 0.0
					if elapsed > 0 && snapshot.FramesReceived >= prev.framesReceived {
						fps = float64(snapshot.FramesReceived-prev.framesReceived) / elapsed
					}
					metrics.SetSessionFPS(snapshot.SessionID, fps)

					logger.Info(
						"session telemetry",
						"sessionId", snapshot.SessionID,
						"fps", math.Round(fps*100)/100,
						"framesReceived", snapshot.FramesReceived,
						"framesForwarded", snapshot.FramesForwarded,
						"framesDropped", snapshot.FramesDropped,
						"viewerCount", snapshot.ViewerCount,
					)

					states[snapshot.SessionID] = sessionFPSState{framesReceived: snapshot.FramesReceived, lastAt: now}
				}

				for sessionID := range states {
					if _, ok := alive[sessionID]; !ok {
						metrics.SetSessionFPS(sessionID, 0)
						metrics.SetViewersConnected(sessionID, 0)
						delete(states, sessionID)
					}
				}
			}
		}
	}()
}

// resolveServerAddr picks the listen address. Without an API key it defaults to
// this computer only; an explicit SERVER_ADDR is always respected.
func resolveServerAddr(apiKey string) string {
	host := ""
	if apiKey == "" {
		host = "127.0.0.1"
	}

	if addr := strings.TrimSpace(os.Getenv("SERVER_ADDR")); addr != "" {
		if strings.HasPrefix(addr, ":") || strings.Contains(addr, ":") {
			return addr
		}

		return ":" + addr
	}

	if port := strings.TrimSpace(os.Getenv("PORT")); port != "" {
		return host + ":" + strings.TrimPrefix(port, ":")
	}

	return host + ":8080"
}
