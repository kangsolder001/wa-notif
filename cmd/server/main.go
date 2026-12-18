package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"wa-notif/config"
	httpAdapter "wa-notif/internal/adapter/http"
	"wa-notif/internal/adapter/http/handler"
	"wa-notif/internal/adapter/http/middleware"
	"wa-notif/internal/adapter/storage"
	"wa-notif/internal/adapter/whatsapp"
	"wa-notif/internal/usecase"
	"wa-notif/pkg/logger"
)

func main() {
	// Subcommand healthcheck untuk HEALTHCHECK Docker (image distroless tidak punya curl/wget)
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(runHealthcheck())
	}

	// 1. Load Configuration
	cfg, err := config.LoadConfig("")
	if err != nil {
		slog.Error("Failed to load configuration", "error", err)
		os.Exit(1)
	}

	// 2. Initialize Logger
	log := logger.InitLogger(cfg.Log.Level)
	log.Info("Starting WhatsApp Notification Gateway",
		"port", cfg.Server.Port,
		"db_path", cfg.WhatsApp.SessionDBPath,
	)

	// 3. Open shared SQLite (sesi whatsmeow + tabel klien wn_*)
	db, err := storage.Open(cfg.WhatsApp.SessionDBPath)
	if err != nil {
		log.Error("Failed to open database", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	if err := storage.Migrate(context.Background(), db); err != nil {
		log.Error("Failed to migrate database", "error", err)
		os.Exit(1)
	}

	clientRepo := storage.NewClientRepo(db)
	tokenRepo := storage.NewTokenRepo(db)

	// 4. Session manager: satu sesi whatsmeow per klien
	sessions, err := whatsapp.NewSessionManager(db, cfg.WhatsApp.RateLimitSeconds, cfg.Log.Level)
	if err != nil {
		log.Error("Failed to initialize WhatsApp session manager", "error", err)
		os.Exit(1)
	}
	sessions.EnableImageSaving(cfg.WhatsApp.ImageSaveDir, cfg.WhatsApp.ImageAllowedSenders)
	firstDevice, err := sessions.FirstDeviceJID(context.Background())
	if err != nil {
		log.Error("Failed to read stored WhatsApp devices", "error", err)
		os.Exit(1)
	}

	// Migrasi instalasi satu sesi menjadi klien "default"
	bootstrapUC := usecase.NewBootstrapUseCase(clientRepo, tokenRepo)
	boot, err := bootstrapUC.EnsureDefaultClient(context.Background(), usecase.LegacyConfig{
		BearerToken:      cfg.Auth.BearerToken,
		DefaultRecipient: cfg.WhatsApp.DefaultRecipient,
		DeviceJID:        firstDevice,
	})
	if err != nil {
		log.Error("Failed to bootstrap default client", "error", err)
		os.Exit(1)
	}
	if boot.CreatedDefault {
		log.Info("Migrated single-session install to client \"default\"", "imported_bearer_token", boot.ImportedToken)
	}
	if boot.LegacyTokenIgnored {
		log.Warn("auth.bearer_token in config is not an active token and is ignored; tokens are managed in the database after the first migration")
	}
	if !boot.DefaultHasToken {
		log.Warn("Client \"default\" has no active API token: API requests for it are rejected with 401")
	}

	// Perintah WhatsApp (#help, #daftar, #token baru, …), token setelah
	// pairing, dan pengingat kedaluwarsa token
	commandUC := usecase.NewCommandUseCase(clientRepo, tokenRepo, sessions, usecase.CommandConfig{
		AdminPhones: cfg.Auth.AdminNumbers,
		TokenGrace:  24 * time.Hour,
	}, log)
	sessions.OnPaired(commandUC.HandlePaired)
	sessions.OnPairingExpired(commandUC.HandlePairingExpired)
	sessions.OnCommand(commandUC.HandleCommand)

	clients, err := clientRepo.List(context.Background())
	if err != nil {
		log.Error("Failed to load clients", "error", err)
		os.Exit(1)
	}
	sessionsCtx, stopSessions := context.WithCancel(context.Background())
	defer stopSessions()
	sessions.Start(sessionsCtx, clients)
	log.Info("WhatsApp sessions started", "clients", len(clients), "admin_numbers", len(cfg.Auth.AdminNumbers))

	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-sessionsCtx.Done():
				return
			case <-ticker.C:
				commandUC.SendReminders(sessionsCtx)
			}
		}
	}()

	// 5. Initialize Use Cases
	sendMsgUC := usecase.NewSendMessageUseCase(sessions)
	sessionUC := usecase.NewSessionUseCase(sessions)
	authUC := usecase.NewAuthUseCase(clientRepo, tokenRepo)

	// 6. Initialize HTTP Handlers & Middlewares
	msgHandler := handler.NewMessageHandler(sendMsgUC)
	sessionHandler := handler.NewSessionHandler(sessionUC)
	openapiHandler := handler.NewOpenAPIHandler()
	authMiddleware := middleware.NewAuthMiddleware(authUC)

	// 7. Initialize Router
	router := httpAdapter.NewRouter(httpAdapter.RouterConfig{
		MsgHandler:     msgHandler,
		SessionHandler: sessionHandler,
		OpenAPIHandler: openapiHandler,
		AuthMiddleware: authMiddleware,
	})

	serverAddr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	srv := &http.Server{
		Addr:         serverAddr,
		Handler:      router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// 8. Start HTTP Server in background
	go func() {
		log.Info("HTTP server running", "address", fmt.Sprintf("http://%s", serverAddr))
		log.Info("Open pairing Web UI in browser", "url", fmt.Sprintf("http://localhost:%d/login", cfg.Server.Port))
		log.Info("Interactive API documentation available", "docs_url", fmt.Sprintf("http://localhost:%d/docs", cfg.Server.Port))

		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("HTTP server failed", "error", err)
			os.Exit(1)
		}
	}()

	// 9. Graceful Shutdown on SIGINT / SIGTERM
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Info("Shutting down service gracefully...")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("HTTP server forced to shutdown", "error", err)
	}

	stopSessions()
	sessions.StopAll()
	log.Info("WhatsApp service stopped cleanly. Bye!")
}

// runHealthcheck memanggil /ready milik instance yang sedang berjalan.
// Exit 0 bila sesi WhatsApp tersambung, 1 bila tidak.
func runHealthcheck() int {
	cfg, err := config.LoadConfig("")
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck: load config:", err)
		return 1
	}

	host := cfg.Server.Host
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	url := fmt.Sprintf("http://%s/ready", net.JoinHostPort(host, fmt.Sprint(cfg.Server.Port)))

	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "healthcheck: /ready returned", resp.Status)
		return 1
	}
	return 0
}
