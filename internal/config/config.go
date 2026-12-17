package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime settings for LinkDeck.
type Config struct {
	// Server listeners
	ListenAddr     string // Primary admin + static + optional pull address (default 127.0.0.1:8080)
	DistListenAddr string // Optional dedicated distribution-only listener (e.g. :8443); if empty, /s/* is served on ListenAddr
	PublicBaseURL  string // Public base URL used to compose pull links in UI (e.g. https://sub.example.com)

	// Static asset delivery (Go server proxies/serves frontend assets)
	StaticDir     string // Optional filesystem directory override for built dist assets (takes precedence over embedded dist)
	FrontendProxy string // Optional dev reverse proxy URL (e.g. http://127.0.0.1:5173) for Vite HMR via Go server

	// Persistence & encryption
	DataDir   string // Directory for SQLite database (default ./data)
	DBPath    string // SQLite database file path (default ./data/linkdeck.db)
	KeyPath   string // Separate master key file path (default ./data/master.key, kept separate from DB backups)
	MasterKey string // Optional hex/base64 master key from env (LINKDECK_MASTER_KEY)

	// Security & Auth
	AdminPassword       string   // Optional single-admin password; when empty on localhost, local-private mode is enabled
	AllowedPrivateHosts []string // Explicit allowlist of private hosts for SSRF fetcher (for local/LAN upstream sources)
	AllowInsecureTLS    bool     // Never enabled by default

	// Probe engine settings
	RunnerID            string
	AddressFamily       string        // ipv4 | ipv6 | dual
	RuleVersion         string        // e.g. web-v1
	SingBoxBin          string        // Path to sing-box binary for config validation (auto-detected if empty)
	ProbeMode           string        // auto | mihomo | mock
	ProbeTimeout        time.Duration // Per-request probe timeout (default 8s)
	BaseProbeInterval   time.Duration // Default 15m
	BaseProbeTTL        time.Duration // Default 45m
	WebProbeInterval    time.Duration // Default 6h
	WebProbeTTL         time.Duration // Default 12h
	BaseTargetURL       string        // Default https://www.gstatic.com/generate_204
	ChatGPTTargetURL    string        // Default https://chatgpt.com
	GeminiTargetURL     string        // Default https://gemini.google.com
	PerHostConcurrency  int           // Default 2
	ProbeDoHServers     []string      // Multi-DoH servers for isolated Mihomo DNS resolution
	SpeedTestURL        string        // Primary speed test URL (kept for compatibility; comma-separated supported via LINKDECK_SPEEDTEST_URL)
	SpeedTestURLs       []string      // Multi-CDN fallback chain for download speed tests
	SpeedTestMaxBytes   int64         // Default 25 MiB cap per node
	SpeedTestDuration   time.Duration // Default 6s cap per node
	HistoryRetentionDay int           // Default 30 days
	DisableScheduler    bool          // Disable background scheduler (useful in tests)
}

// Load reads configuration from environment variables with safe production defaults.
func Load() (*Config, error) {
	dataDir := getEnv("LINKDECK_DATA_DIR", "./data")
	cfg := &Config{
		ListenAddr:          getEnv("LINKDECK_LISTEN_ADDR", "127.0.0.1:8080"),
		DistListenAddr:      os.Getenv("LINKDECK_DIST_LISTEN_ADDR"),
		PublicBaseURL:       strings.TrimRight(os.Getenv("LINKDECK_PUBLIC_BASE_URL"), "/"),
		StaticDir:           os.Getenv("LINKDECK_STATIC_DIR"),
		FrontendProxy:       strings.TrimRight(os.Getenv("LINKDECK_FRONTEND_PROXY"), "/"),
		DataDir:             dataDir,
		DBPath:              getEnv("LINKDECK_DB_PATH", dataDir+"/linkdeck.db"),
		KeyPath:             getEnv("LINKDECK_KEY_PATH", dataDir+"/master.key"),
		MasterKey:           os.Getenv("LINKDECK_MASTER_KEY"),
		AdminPassword:       os.Getenv("LINKDECK_ADMIN_PASSWORD"),
		AllowedPrivateHosts: splitCSV(os.Getenv("LINKDECK_ALLOWED_PRIVATE_HOSTS")),
		RunnerID:            getEnv("LINKDECK_RUNNER_ID", "Local-Runner-01"),
		AddressFamily:       getEnv("LINKDECK_ADDRESS_FAMILY", "ipv4"),
		RuleVersion:         getEnv("LINKDECK_RULE_VERSION", "trace-v2"),
		SingBoxBin:          os.Getenv("LINKDECK_SINGBOX_BIN"),
		ProbeMode:           getEnv("LINKDECK_PROBE_MODE", "auto"),
		ProbeTimeout:        getDuration("LINKDECK_PROBE_TIMEOUT", 8*time.Second),
		BaseProbeInterval:   getDuration("LINKDECK_BASE_PROBE_INTERVAL", 15*time.Minute),
		BaseProbeTTL:        getDuration("LINKDECK_BASE_PROBE_TTL", 45*time.Minute),
		WebProbeInterval:    getDuration("LINKDECK_WEB_PROBE_INTERVAL", 6*time.Hour),
		WebProbeTTL:         getDuration("LINKDECK_WEB_PROBE_TTL", 12*time.Hour),
		BaseTargetURL:       getEnv("LINKDECK_BASE_TARGET_URL", "https://connectivitycheck.gstatic.com/generate_204"),
		ChatGPTTargetURL:    getEnv("LINKDECK_CHATGPT_TARGET_URL", "https://chatgpt.com/cdn-cgi/trace"),
		GeminiTargetURL:     getEnv("LINKDECK_GEMINI_TARGET_URL", "https://www.cloudflare.com/cdn-cgi/trace"),
		PerHostConcurrency:  getInt("LINKDECK_PER_HOST_CONCURRENCY", 2),
		ProbeDoHServers:     loadProbeDoHServers(),
		SpeedTestURL:        getEnv("LINKDECK_SPEEDTEST_URL", "https://dl.google.com/chrome/mac/universal/stable/GGRO/googlechrome.dmg"),
		SpeedTestURLs:       loadSpeedTestURLs(),
		SpeedTestMaxBytes:   int64(getInt("LINKDECK_SPEEDTEST_MAX_MB", 25)) * 1024 * 1024,
		SpeedTestDuration:   getDuration("LINKDECK_SPEEDTEST_DURATION", 6*time.Second),
		HistoryRetentionDay: getInt("LINKDECK_HISTORY_RETENTION_DAYS", 30),
		DisableScheduler:    getBool("LINKDECK_DISABLE_SCHEDULER", false),
	}

	if cfg.PerHostConcurrency < 1 {
		cfg.PerHostConcurrency = 2
	}
	if cfg.ProbeTimeout < time.Second {
		return nil, fmt.Errorf("LINKDECK_PROBE_TIMEOUT must be >= 1s")
	}
	return cfg, nil
}

func getEnv(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}

func getInt(k string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func getBool(k string, fallback bool) bool {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

func getDuration(k string, fallback time.Duration) time.Duration {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}

func loadProbeDoHServers() []string {
	if custom := splitCSV(os.Getenv("LINKDECK_PROBE_DOH_SERVERS")); len(custom) > 0 {
		return custom
	}
	return []string{
		"https://dns.alidns.com/dns-query",
		"https://sm2.doh.pub/dns-query",
		"https://223.5.5.5/dns-query",
		"https://120.53.53.53/dns-query",
	}
}

func loadSpeedTestURLs() []string {
	if custom := splitCSV(os.Getenv("LINKDECK_SPEEDTEST_URL")); len(custom) > 0 {
		return custom
	}
	return []string{
		"https://dl.google.com/chrome/mac/universal/stable/GGRO/googlechrome.dmg",
		"https://cachefly.cachefly.net/50mb.test",
		"https://download.cdn.mozilla.net/pub/firefox/releases/133.0/win64/en-US/Firefox%20Setup%20133.0.exe",
		"https://speed.cloudflare.com/__down?bytes=25000000",
	}
}

func splitCSV(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ManagedMihomoPath is the application-owned kernel installation path.
func (c *Config) ManagedMihomoPath() string { return filepath.Join(c.DataDir, "bin", "mihomo") }

// EffectiveMihomoBin returns the application-managed kernel path.
func (c *Config) EffectiveMihomoBin() string {
	return c.ManagedMihomoPath()
}
