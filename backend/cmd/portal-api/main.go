package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"

	"example.com/multicell/internal/openings"
	"example.com/multicell/internal/platform"
)

func main() {
	platform.RunHealthcheckIfRequested("8081")
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "portal-api")
	config, err := platform.Load("portal-api", "8081")
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	database, err := platform.OpenDatabase(context.Background(), config.DatabaseURL, config.ServiceName, config.CellID)
	if err != nil {
		logger.Error("database unavailable", "error", err)
		os.Exit(1)
	}
	defer database.Close()

	metrics := &platform.Metrics{}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", platform.Method(http.MethodGet, func(w http.ResponseWriter, _ *http.Request) {
		platform.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}))
	mux.HandleFunc("/readyz", platform.Method(http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), config.ReadinessTimeout)
		defer cancel()
		if err := database.Ping(ctx); err != nil {
			platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		platform.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}))
	mux.Handle("/metrics", metrics.Handler(config.ServiceName))
	service := openings.New(database, config, logger)
	service.RegisterPortal(mux)
	recoveryContext, cancelRecovery := context.WithCancel(context.Background())
	defer cancelRecovery()
	service.StartPendingRecovery(recoveryContext)

	if err := platform.Run(context.Background(), config, logger, platform.Middleware(logger, metrics, mux)); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}
