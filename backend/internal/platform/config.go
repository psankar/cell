package platform

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ServiceName      string
	Port             string
	Environment      string
	CellID           string
	DatabaseURL      string
	CellRoutes       map[string]string
	MeshSharedSecret string
	ShutdownTimeout  time.Duration
	ReadinessTimeout time.Duration
}

func Load(serviceName, defaultPort string) (Config, error) {
	shutdownTimeout, err := durationEnv("SHUTDOWN_TIMEOUT", 10*time.Second)
	if err != nil {
		return Config{}, err
	}
	readinessTimeout, err := durationEnv("READINESS_TIMEOUT", 2*time.Second)
	if err != nil {
		return Config{}, err
	}

	config := Config{
		ServiceName:      serviceName,
		Port:             envOr("PORT", defaultPort),
		Environment:      envOr("APP_ENV", "development"),
		CellID:           strings.TrimSpace(os.Getenv("CELL_ID")),
		DatabaseURL:      strings.TrimSpace(os.Getenv("DATABASE_URL")),
		CellRoutes:       routeEnv("CELL_ROUTES"),
		MeshSharedSecret: strings.TrimSpace(os.Getenv("MESH_SHARED_SECRET")),
		ShutdownTimeout:  shutdownTimeout,
		ReadinessTimeout: readinessTimeout,
	}

	if config.CellID == "" {
		return Config{}, fmt.Errorf("CELL_ID is required")
	}
	if config.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}
	if config.MeshSharedSecret == "" {
		return Config{}, fmt.Errorf("MESH_SHARED_SECRET is required")
	}
	if len(config.MeshSharedSecret) < 16 {
		return Config{}, fmt.Errorf("MESH_SHARED_SECRET must be at least 16 characters")
	}
	for cellID, rawURL := range config.CellRoutes {
		parsed, err := url.Parse(rawURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return Config{}, fmt.Errorf("invalid CELL_ROUTES URL for %s", cellID)
		}
	}
	if _, err := strconv.Atoi(config.Port); err != nil {
		return Config{}, fmt.Errorf("PORT must be numeric: %w", err)
	}
	return config, nil
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func routeEnv(key string) map[string]string {
	values := make(map[string]string)
	for value := range strings.SplitSeq(os.Getenv(key), ",") {
		parts := strings.SplitN(strings.TrimSpace(value), "=", 2)
		if len(parts) == 2 && strings.TrimSpace(parts[0]) != "" && strings.TrimSpace(parts[1]) != "" {
			values[strings.TrimSpace(parts[0])] = strings.TrimRight(strings.TrimSpace(parts[1]), "/")
		}
	}
	return values
}

func durationEnv(key string, fallback time.Duration) (time.Duration, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", key, err)
	}
	return parsed, nil
}
