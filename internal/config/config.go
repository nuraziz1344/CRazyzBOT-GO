package config

import (
	"log/slog"
	"os"
	"strconv"
	"time"

	"crazyzbot-go/internal/logutil"
)

const (
	defaultEarthquakeMinMagnitude = 3.5
	defaultEarthquakeMaxEventAge  = 15 * time.Minute
)

var exitFunc = os.Exit

type Config struct {
	PostgresDSN            string
	LogLevel               string
	CommandPrefix          string
	EarthquakeMinMagnitude float64
	EarthquakeMaxEventAge  time.Duration

	// Proxy configuration
	ProxyEnabled         bool
	ProxyCountry         string
	ProxyRefreshInterval time.Duration
	ProxyCheckInterval   time.Duration
}

func LoadConfig() *Config {
	logLevel := os.Getenv("LOG_LEVEL")
	if logLevel == "" {
		logLevel = "warn"
	}
	logutil.InitJSONLogger(logLevel)

	postgresDSN := os.Getenv("POSTGRES_DSN")
	if postgresDSN == "" {
		slog.Error("POSTGRES_DSN is required")
		exitFunc(1)
	}

	prefix := os.Getenv("COMMAND_PREFIX")
	if prefix == "" {
		prefix = "/"
	}

	minMagnitude := defaultEarthquakeMinMagnitude
	if raw := os.Getenv("EARTHQUAKE_MIN_MAGNITUDE"); raw != "" {
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil && parsed > 0 {
			minMagnitude = parsed
		} else {
			slog.Warn("Invalid EARTHQUAKE_MIN_MAGNITUDE, using default", "value", raw, "default", defaultEarthquakeMinMagnitude)
		}
	}

	maxEventAge := defaultEarthquakeMaxEventAge
	if raw := os.Getenv("EARTHQUAKE_MAX_EVENT_AGE"); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
			maxEventAge = parsed
		} else {
			slog.Warn("Invalid EARTHQUAKE_MAX_EVENT_AGE, using default", "value", raw, "default", defaultEarthquakeMaxEventAge.String())
		}
	}

	// Proxy config
	proxyCountry := os.Getenv("PROXY_COUNTRY")
	proxyEnabled := os.Getenv("PROXY_ENABLED")
	if proxyCountry == "" {
		proxyCountry = "ID"
	}

	refreshInterval := 30 * time.Minute
	if val := os.Getenv("PROXY_REFRESH_INTERVAL"); val != "" {
		if d, err := time.ParseDuration(val); err == nil {
			refreshInterval = d
		} else {
			slog.Warn("Invalid PROXY_REFRESH_INTERVAL, using default", "value", val, "default", refreshInterval.String(), "error", err)
		}
	}
	checkInterval := 5 * time.Minute
	if val := os.Getenv("PROXY_CHECK_INTERVAL"); val != "" {
		if d, err := time.ParseDuration(val); err == nil && d > 0 {
			checkInterval = d
		} else {
			slog.Warn("Invalid PROXY_CHECK_INTERVAL, using default", "value", val, "default", checkInterval.String())
		}
	}

	return &Config{
		PostgresDSN:            postgresDSN,
		LogLevel:               logLevel,
		CommandPrefix:          prefix,
		EarthquakeMinMagnitude: minMagnitude,
		EarthquakeMaxEventAge:  maxEventAge,
		ProxyEnabled:           proxyEnabled == "true" || proxyEnabled == "1",
		ProxyCountry:           proxyCountry,
		ProxyRefreshInterval:   refreshInterval,
		ProxyCheckInterval:     checkInterval,
	}
}
