package main

import (
	"context"
	"fmt"
	"image"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"streamforge/internal/agent/capture"
	"streamforge/internal/agent/display"
	"streamforge/internal/agent/input"
	"streamforge/internal/agent/scheduler"
	agenttransport "streamforge/internal/agent/transport"
	"streamforge/internal/protocol"
)

const (
	defaultTargetFPS   = 20
	defaultJPEGQuality = 75
	defaultMaxRetries  = 5
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	serverURL := os.Getenv("SERVER_URL")
	sessionID := os.Getenv("SESSION_ID")
	agentToken := os.Getenv("AGENT_TOKEN")
	targetFPS := envInt("TARGET_FPS", defaultTargetFPS)
	jpegQuality := envInt("JPEG_QUALITY", defaultJPEGQuality)
	frameMode, ok := scheduler.ParseFrameMode(os.Getenv("FRAME_MODE"))
	if !ok {
		logger.Warn("unknown FRAME_MODE; using fallback", "value", os.Getenv("FRAME_MODE"), "fallback", frameMode)
	}

	if serverURL == "" || sessionID == "" || agentToken == "" {
		logger.Error("missing required environment variables", "required", "SERVER_URL, SESSION_ID, AGENT_TOKEN")
		os.Exit(1)
	}

	transport, err := agenttransport.NewWSTransport(serverURL, sessionID, agentToken, defaultMaxRetries, logger)
	if err != nil {
		logger.Error("failed to initialize websocket transport", "error", err)
		os.Exit(1)
	}

	displaysChanged := make(chan struct{}, 1)
	handleRemoteInput(transport, os.Getenv("ALLOW_INPUT") == "true", displaysChanged, logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	transport.OnSessionEnded = func() {
		logger.Info("the session has ended")
		stop()
	}

	// Perform the initial auth handshake up front before starting scheduler loop.
	if err := transport.Connect(); err != nil {
		logger.Error("failed to establish initial websocket connection", "error", err)
		os.Exit(1)
	}

	sch := scheduler.NewScheduler(targetFPS, jpegQuality, frameMode, transport)

	logger.Info("streamforge agent starting",
		"serverURL", serverURL,
		"sessionID", sessionID,
		"targetFPS", targetFPS,
		"jpegQuality", jpegQuality,
		"frameMode", frameMode,
	)

	reporter := display.Reporter{List: display.List, Connection: transport.ReconnectCount, Send: transport.SendIfConnected}
	go reporter.Run(ctx, displaysChanged)

	sch.Start(ctx)
	sch.Stop()

	logger.Info("streamforge agent stopped")
}

// handleRemoteInput lets viewers with control switch displays and, when allowed,
// use the mouse and keyboard of this computer.
func handleRemoteInput(transport *agenttransport.WSTransport, allowed bool, displaysChanged chan<- struct{}, logger *slog.Logger) {
	var controller *input.Controller
	if allowed {
		var err error
		controller, err = input.NewController(func() (image.Rectangle, error) {
			selected, err := capture.Selected()
			return selected.Bounds, err
		})
		if err != nil {
			logger.Error("remote input is off", "error", err)
		}
	}
	release := func() {
		if controller != nil {
			controller.ReleaseAll()
		}
	}
	logger.Info("remote input", "enabled", controller != nil)

	transport.OnDisconnect = release
	transport.OnPacket = func(packetType protocol.PacketType, payload []byte) {
		if packetType == protocol.PacketTypeControl {
			if message, err := protocol.DecodeControl(payload); err == nil && message.Type == protocol.ControlReleaseInput {
				release()
			}
			return
		}
		event, err := protocol.DecodeInput(payload)
		if err != nil {
			logger.Warn("input event rejected", "errorCategory", "protocol", "error", err)
			return
		}
		if event.EventType == protocol.InputEventMonitorSelect {
			if err := capture.Select(event.Display.TargetMonitorID); err != nil {
				logger.Warn("display not selected", "viewerId", event.ViewerID, "error", err)
				return
			}
			release()
			logger.Info("display selected", "viewerId", event.ViewerID, "displayId", event.Display.TargetMonitorID)
			select {
			case displaysChanged <- struct{}{}:
			default:
			}
			return
		}
		if controller != nil {
			controller.Handle(event)
		}
	}
}

func envInt(name string, fallback int) int {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}

	v, err := strconv.Atoi(raw)
	if err != nil {
		slog.Warn("invalid integer env var; using fallback", "name", name, "value", raw, "fallback", fallback, "error", fmt.Sprintf("%v", err))
		return fallback
	}

	return v
}
