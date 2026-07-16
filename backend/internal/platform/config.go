package platform

import (
	"fmt"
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
	InternalPeers    []string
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
		InternalPeers:    csvEnv("INTERNAL_SERVER2_URLS"),
		ShutdownTimeout:  shutdownTimeout,
		ReadinessTimeout: readinessTimeout,
	}

	if config.CellID == "" {
		return Config{}, fmt.Errorf("CELL_ID is required")
	}
	if config.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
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

func csvEnv(key string) []string {
	var values []string
	for value := range strings.SplitSeq(os.Getenv(key), ",") {
		if value = strings.TrimSpace(value); value != "" {
			values = append(values, strings.TrimRight(value, "/"))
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
