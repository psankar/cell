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
	platform.RunHealthcheckIfRequested("8082")
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", "mesh-api")
	config, err := platform.Load("mesh-api", "8082")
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
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		platform.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), config.ReadinessTimeout)
		defer cancel()
		if err := database.Ping(ctx); err != nil {
			platform.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		platform.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.Handle("/metrics", metrics.Handler(config.ServiceName))
	service := openings.New(database, config, logger)
	service.RegisterMesh(mux)
	deliveryContext, cancelDelivery := context.WithCancel(context.Background())
	defer cancelDelivery()
	service.StartOutboxDelivery(deliveryContext)

	if err := platform.Run(context.Background(), config, logger, platform.Middleware(logger, metrics, mux)); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}
