package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"example.com/multicell/internal/platform"
)

type peerResult struct {
	URL      string `json:"url"`
	CellID   string `json:"cellId,omitempty"`
	Status   string `json:"status"`
	Error    string `json:"error,omitempty"`
	Duration int64  `json:"durationMs"`
}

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

	client := &http.Client{Timeout: 3 * time.Second}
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
	mux.HandleFunc("/internal/v1/info", platform.Method(http.MethodGet, func(w http.ResponseWriter, _ *http.Request) {
		platform.WriteJSON(w, http.StatusOK, map[string]string{
			"cellId": config.CellID, "environment": config.Environment, "service": config.ServiceName,
		})
	}))
	mux.HandleFunc("/internal/v1/peers", platform.Method(http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
		results := checkPeers(r.Context(), client, config.InternalPeers)
		platform.WriteJSON(w, http.StatusOK, map[string]any{"cellId": config.CellID, "peers": results})
	}))

	if err := platform.Run(context.Background(), config, logger, platform.Middleware(logger, metrics, mux)); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func checkPeers(ctx context.Context, client *http.Client, peers []string) []peerResult {
	results := make([]peerResult, len(peers))
	var group sync.WaitGroup
	for index, peer := range peers {
		group.Add(1)
		go func() {
			defer group.Done()
			started := time.Now()
			results[index] = peerResult{URL: peer, Status: "unavailable"}
			parsed, err := url.Parse(peer + "/internal/v1/info")
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				results[index].Error = "invalid peer URL"
				return
			}
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
			if err != nil {
				results[index].Error = err.Error()
				return
			}
			response, err := client.Do(request)
			results[index].Duration = time.Since(started).Milliseconds()
			if err != nil {
				results[index].Error = err.Error()
				return
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				results[index].Error = response.Status
				return
			}
			var info struct {
				CellID string `json:"cellId"`
			}
			if err := json.NewDecoder(response.Body).Decode(&info); err != nil {
				results[index].Error = "invalid peer response"
				return
			}
			results[index].CellID = info.CellID
			results[index].Status = "ok"
		}()
	}
	group.Wait()
	return results
}
