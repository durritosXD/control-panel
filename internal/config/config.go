package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime settings loaded from environment variables.
// Keeping every host-specific path and toggle here allows deploying the same
// binary/image on any VPS or home server by only changing .env.
type Config struct {
	AppName           string
	ServerLabel       string
	BindAddr          string
	Port              int
	DataDir           string
	DBPath            string
	AppsDir           string
	ProcRoot          string
	DockerHost        string
	ComposeBin        string
	MonitorPaths      []string
	CookieSecure      bool
	TrustProxy        bool
	SessionTTL        time.Duration
	TelemetryInterval time.Duration
	AdminUser         string
	AdminPassword     string
	AdminPasswordHash string
}

// Load reads configuration from environment variables with safe defaults.
func Load() (*Config, error) {
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "server"
	}

	port, err := envInt("PANEL_PORT", 8090)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid PANEL_PORT: %v", err)
	}

	sessionHours, err := envInt("SESSION_TTL_HOURS", 24)
	if err != nil || sessionHours < 1 {
		sessionHours = 24
	}

	intervalSec, err := envInt("TELEMETRY_INTERVAL_SEC", 2)
	if err != nil || intervalSec < 1 || intervalSec > 60 {
		intervalSec = 2
	}

	dataDir := envStr("DATA_DIR", "./data")
	dbPath := envStr("DB_PATH", filepath.Join(dataDir, "panel.db"))

	rawPaths := envStr("MONITOR_PATHS", "/,/media")
	var monitorPaths []string
	for _, p := range strings.Split(rawPaths, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			monitorPaths = append(monitorPaths, filepath.Clean(p))
		}
	}
	if len(monitorPaths) == 0 {
		monitorPaths = []string{"/"}
	}

	appsDir := envStr("APPS_DIR", "/opt/apps")
	if abs, err := filepath.Abs(appsDir); err == nil {
		appsDir = abs
	}

	return &Config{
		AppName:           envStr("PANEL_NAME", "VPS Panel"),
		ServerLabel:       envStr("SERVER_LABEL", hostname),
		BindAddr:          envStr("PANEL_BIND", "127.0.0.1"),
		Port:              port,
		DataDir:           dataDir,
		DBPath:            dbPath,
		AppsDir:           appsDir,
		ProcRoot:          envStr("PROC_ROOT", "/proc"),
		DockerHost:        envStr("DOCKER_HOST", "unix:///var/run/docker.sock"),
		ComposeBin:        envStr("COMPOSE_BIN", "docker"),
		MonitorPaths:      monitorPaths,
		CookieSecure:      envBool("COOKIE_SECURE", true),
		TrustProxy:        envBool("TRUST_PROXY", true),
		SessionTTL:        time.Duration(sessionHours) * time.Hour,
		TelemetryInterval: time.Duration(intervalSec) * time.Second,
		AdminUser:         envStr("ADMIN_USERNAME", "admin"),
		AdminPassword:     os.Getenv("ADMIN_PASSWORD"),
		AdminPasswordHash: os.Getenv("ADMIN_PASSWORD_HASH"),
	}, nil
}

// ListenAddr returns the bind address and port (e.g. 127.0.0.1:8090).
func (c *Config) ListenAddr() string {
	return fmt.Sprintf("%s:%d", c.BindAddr, c.Port)
}

func envStr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) (int, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback, nil
	}
	return strconv.Atoi(v)
}

func envBool(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
