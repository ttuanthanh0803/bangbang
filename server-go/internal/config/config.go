// Package config loads and validates runtime server configuration from flags and env vars.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bangbang/server-go/internal/netutil"
)

// Config holds immutable process startup settings.
type Config struct {
	Bind                 string
	HTTPPort             int
	TCPBind              string
	TCPPort              int
	PolicyPort           int
	LogLevel             string
	LaunchID             string
	DataDir              string
	WWWDir               string
	AssetR2URL           string
	AssetPreferR2        bool
	AssetR2Redirect      bool
	AssetFallbackURL     string
	AssetCacheFallback   bool
	PublicQueryURL       string
	DatabaseURL          string
	DBMaxConns           int32
	DBMaxConnLifetime    time.Duration
	DBMaxConnIdleTime    time.Duration
	AdvertiseHost        string
	SecureCookies        bool
	EnableAdminBuff      bool
	AdminKeyFile         string
	PprofAddr            string
	ShutdownTimeout      time.Duration
	SkipGamedata         bool
	TrustedProxies       string
	TCPProxyProtocol     bool
	TCPMaxConnsPerIP     int
	TCPConnectRatePerMin int
	AuthHashConcurrency  int
}

// Defaults returns the baseline server configuration matching Python launcher defaults.
func Defaults() Config {
	return Config{
		Bind:                 "127.0.0.1",
		HTTPPort:             19083,
		TCPBind:              "0.0.0.0",
		TCPPort:              49119,
		PolicyPort:           41843,
		LogLevel:             "debug",
		DataDir:              "../data",
		WWWDir:               "../www",
		AssetPreferR2:        true,
		AssetCacheFallback:   true,
		DBMaxConns:           80,
		DBMaxConnLifetime:    30 * time.Minute,
		DBMaxConnIdleTime:    5 * time.Minute,
		AdvertiseHost:        "127.0.0.1",
		ShutdownTimeout:      10 * time.Second,
		TCPMaxConnsPerIP:     30,
		TCPConnectRatePerMin: 60,
	}
}

// Addr returns the host:port listen address for the HTTP/WS server.
func (c Config) Addr() string {
	return net.JoinHostPort(c.Bind, strconv.Itoa(c.HTTPPort))
}

// EffectiveAdvertiseHost returns AdvertiseHost when explicitly configured, or auto-detects
// the host LAN IP when listening on 0.0.0.0 so remote Flash clients can connect.
func (c Config) EffectiveAdvertiseHost() string {
	if c.AdvertiseHost != "" && c.AdvertiseHost != "127.0.0.1" && c.AdvertiseHost != "0.0.0.0" {
		return c.AdvertiseHost
	}
	if c.TCPBind == "0.0.0.0" || c.TCPBind == "::" {
		if conn, err := net.DialTimeout("udp", "1.1.1.1:80", 500*time.Millisecond); err == nil {
			defer func() { _ = conn.Close() }()
			if udpAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok && udpAddr.IP != nil {
				ip := udpAddr.IP.String()
				if ip != "" && !strings.HasPrefix(ip, "127.") {
					return ip
				}
			}
		}
	}
	if c.AdvertiseHost != "" {
		return c.AdvertiseHost
	}
	return "127.0.0.1"
}

// Load parses configuration with precedence: CLI flags > environment variables > defaults.
func Load(args []string, getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	cfg := Defaults()
	if err := applyEnv(&cfg, getenv); err != nil {
		return Config{}, err
	}

	fs := flag.NewFlagSet("bangbang-server", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.Bind, "bind", cfg.Bind, "HTTP/WS bind host")
	fs.IntVar(&cfg.HTTPPort, "port", cfg.HTTPPort, "HTTP/WS listen port")
	fs.StringVar(&cfg.TCPBind, "tcp-bind", cfg.TCPBind, "Flash Sixcube TCP & Policy bind host")
	fs.IntVar(&cfg.TCPPort, "tcp-port", cfg.TCPPort, "Flash Sixcube TCP listen port (0 disables)")
	fs.IntVar(&cfg.PolicyPort, "policy-port", cfg.PolicyPort, "Flash socket policy listen port (0 disables)")
	fs.StringVar(&cfg.LogLevel, "log-level", cfg.LogLevel, "log level (debug|info|warn|error)")
	fs.StringVar(&cfg.LaunchID, "launch-id", cfg.LaunchID, "launcher instance identifier")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "path to data directory")
	fs.StringVar(&cfg.WWWDir, "www-dir", cfg.WWWDir, "path to www directory")
	fs.StringVar(&cfg.AssetR2URL, "asset-r2-url", cfg.AssetR2URL, "base URL of R2 public bucket for missing local assets")
	fs.BoolVar(&cfg.AssetPreferR2, "asset-prefer-r2", cfg.AssetPreferR2, "prefer R2 bucket before local www-dir assets")
	fs.BoolVar(&cfg.AssetR2Redirect, "asset-r2-redirect", cfg.AssetR2Redirect, "redirect R2 asset requests (302) instead of proxying")
	fs.StringVar(&cfg.AssetFallbackURL, "asset-fallback-url", cfg.AssetFallbackURL, "optional upstream fallback URL when asset is missing locally and in R2")
	fs.BoolVar(&cfg.AssetCacheFallback, "asset-cache-fallback", cfg.AssetCacheFallback, "cache fallback-downloaded assets into www-dir")
	fs.StringVar(&cfg.PublicQueryURL, "public-query-url", cfg.PublicQueryURL, "base URL advertised in S1016 m_queryUrl for Flash .php CAPI queries")
	fs.StringVar(&cfg.DatabaseURL, "database-url", cfg.DatabaseURL, "PostgreSQL connection URL")
	var maxConns int
	fs.IntVar(&maxConns, "db-max-conns", int(cfg.DBMaxConns), "PostgreSQL pool max connections")
	fs.DurationVar(&cfg.DBMaxConnLifetime, "db-max-conn-lifetime", cfg.DBMaxConnLifetime, "PostgreSQL pool max connection lifetime")
	fs.DurationVar(&cfg.DBMaxConnIdleTime, "db-max-conn-idle-time", cfg.DBMaxConnIdleTime, "PostgreSQL pool max connection idle time")
	fs.StringVar(&cfg.AdvertiseHost, "advertise-host", cfg.AdvertiseHost, "Advertised host in S906 server list")
	fs.BoolVar(&cfg.SecureCookies, "secure-cookies", cfg.SecureCookies, "Set Secure flag on auth cookies")
	fs.BoolVar(&cfg.EnableAdminBuff, "enable-admin-buff", cfg.EnableAdminBuff, "Enable loopback-only /admin/buff endpoints")
	fs.StringVar(&cfg.AdminKeyFile, "admin-key-file", cfg.AdminKeyFile, "Private key file outside www for local admin endpoints")
	fs.StringVar(&cfg.PprofAddr, "pprof-addr", cfg.PprofAddr, "loopback pprof listen address")
	fs.DurationVar(&cfg.ShutdownTimeout, "shutdown-timeout", cfg.ShutdownTimeout, "graceful shutdown timeout")
	fs.BoolVar(&cfg.SkipGamedata, "skip-gamedata", cfg.SkipGamedata, "skip loading gamedata on startup")
	fs.StringVar(&cfg.TrustedProxies, "trusted-proxies", cfg.TrustedProxies, "comma-separated CIDR/IP list of trusted reverse proxies")
	fs.BoolVar(&cfg.TCPProxyProtocol, "tcp-proxy-protocol", cfg.TCPProxyProtocol, "enable HAProxy PROXY protocol v1/v2 on TCP listeners from trusted proxies")
	fs.IntVar(&cfg.TCPMaxConnsPerIP, "tcp-max-conns-per-ip", cfg.TCPMaxConnsPerIP, "max concurrent TCP connections per client IP (<= 0 disables)")
	fs.IntVar(&cfg.TCPConnectRatePerMin, "tcp-connect-rate-per-min", cfg.TCPConnectRatePerMin, "max new TCP connections per minute per client IP (<= 0 disables)")
	fs.IntVar(&cfg.AuthHashConcurrency, "auth-hash-concurrency", cfg.AuthHashConcurrency, "max concurrent Argon2id hashes (0 uses NumCPU)")

	if err := fs.Parse(args); err != nil {
		return Config{}, fmt.Errorf("parse flags: %w", err)
	}
	if maxConns <= 0 {
		return Config{}, fmt.Errorf("db-max-conns must be positive, got %d", maxConns)
	}
	cfg.DBMaxConns = int32(maxConns)
	cfg.AssetR2URL = normalizeOptionalURL(cfg.AssetR2URL)
	cfg.AssetFallbackURL = normalizeOptionalURL(cfg.AssetFallbackURL)
	cfg.PublicQueryURL = normalizeOptionalURL(cfg.PublicQueryURL)
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func applyEnv(cfg *Config, getenv func(string) string) error {
	if v := strings.TrimSpace(getenv("BB_BIND")); v != "" {
		cfg.Bind = v
	}
	if v := strings.TrimSpace(getenv("BB_TCP_BIND")); v != "" {
		cfg.TCPBind = v
	}
	if v := strings.TrimSpace(getenv("BB_TCP_PORT")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid BB_TCP_PORT %q: %w", v, err)
		}
		cfg.TCPPort = n
	}
	if v := strings.TrimSpace(getenv("BB_POLICY_PORT")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid BB_POLICY_PORT %q: %w", v, err)
		}
		cfg.PolicyPort = n
	}
	if v := strings.TrimSpace(getenv("BB_HTTP_PORT")); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid BB_HTTP_PORT %q: %w", v, err)
		}
		cfg.HTTPPort = p
	}
	if v := strings.TrimSpace(getenv("BB_LOG_LEVEL")); v != "" {
		cfg.LogLevel = v
	}
	if v := strings.TrimSpace(getenv("BB_LAUNCH_ID")); v != "" {
		cfg.LaunchID = v
	}
	if v := strings.TrimSpace(getenv("BB_DATA_DIR")); v != "" {
		cfg.DataDir = v
	}
	if v := strings.TrimSpace(getenv("BB_WWW_DIR")); v != "" {
		cfg.WWWDir = v
	}
	if v := strings.TrimSpace(getenv("BB_ASSET_R2_URL")); v != "" {
		cfg.AssetR2URL = normalizeOptionalURL(v)
	}
	if v := strings.TrimSpace(getenv("BB_ASSET_PREFER_R2")); v != "" {
		b, err := parseBool(v)
		if err != nil {
			return fmt.Errorf("invalid BB_ASSET_PREFER_R2 %q: %w", v, err)
		}
		cfg.AssetPreferR2 = b
	}
	if v := strings.TrimSpace(getenv("BB_ASSET_R2_REDIRECT")); v != "" {
		b, err := parseBool(v)
		if err != nil {
			return fmt.Errorf("invalid BB_ASSET_R2_REDIRECT %q: %w", v, err)
		}
		cfg.AssetR2Redirect = b
	}
	if v := strings.TrimSpace(getenv("BB_ASSET_FALLBACK_URL")); v != "" {
		cfg.AssetFallbackURL = normalizeOptionalURL(v)
	}
	if v := strings.TrimSpace(getenv("BB_ASSET_CACHE_FALLBACK")); v != "" {
		b, err := parseBool(v)
		if err != nil {
			return fmt.Errorf("invalid BB_ASSET_CACHE_FALLBACK %q: %w", v, err)
		}
		cfg.AssetCacheFallback = b
	}
	if v := strings.TrimSpace(getenv("BB_PUBLIC_QUERY_URL")); v != "" {
		cfg.PublicQueryURL = normalizeOptionalURL(v)
	}
	if v := strings.TrimSpace(getenv("BB_DATABASE_URL")); v != "" {
		cfg.DatabaseURL = v
	}
	if v := strings.TrimSpace(getenv("BB_DB_MAX_CONNS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return fmt.Errorf("invalid BB_DB_MAX_CONNS %q", v)
		}
		cfg.DBMaxConns = int32(n)
	}
	if v := strings.TrimSpace(getenv("BB_ADVERTISE_HOST")); v != "" {
		cfg.AdvertiseHost = v
	}
	if v := strings.TrimSpace(getenv("BB_SECURE_COOKIES")); v != "" {
		b, err := parseBool(v)
		if err != nil {
			return fmt.Errorf("invalid BB_SECURE_COOKIES %q: %w", v, err)
		}
		cfg.SecureCookies = b
	}
	if v := strings.TrimSpace(getenv("BB_ENABLE_ADMIN_BUFF")); v != "" {
		b, err := parseBool(v)
		if err != nil {
			return fmt.Errorf("invalid BB_ENABLE_ADMIN_BUFF %q: %w", v, err)
		}
		cfg.EnableAdminBuff = b
	}
	if v := strings.TrimSpace(getenv("BB_ADMIN_KEY_FILE")); v != "" {
		cfg.AdminKeyFile = v
	}
	if v := strings.TrimSpace(getenv("BB_PPROF_ADDR")); v != "" {
		cfg.PprofAddr = v
	}
	if v := strings.TrimSpace(getenv("BB_SHUTDOWN_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid BB_SHUTDOWN_TIMEOUT %q: %w", v, err)
		}
		cfg.ShutdownTimeout = d
	}
	if v := strings.TrimSpace(getenv("BB_SKIP_GAMEDATA")); v != "" {
		b, err := parseBool(v)
		if err != nil {
			return fmt.Errorf("invalid BB_SKIP_GAMEDATA %q: %w", v, err)
		}
		cfg.SkipGamedata = b
	}
	if v := strings.TrimSpace(getenv("BB_TRUSTED_PROXIES")); v != "" {
		cfg.TrustedProxies = v
	}
	if v := strings.TrimSpace(getenv("BB_TCP_PROXY_PROTOCOL")); v != "" {
		b, err := parseBool(v)
		if err != nil {
			return fmt.Errorf("invalid BB_TCP_PROXY_PROTOCOL %q: %w", v, err)
		}
		cfg.TCPProxyProtocol = b
	}
	if v := strings.TrimSpace(getenv("BB_TCP_MAX_CONNS_PER_IP")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid BB_TCP_MAX_CONNS_PER_IP %q: %w", v, err)
		}
		cfg.TCPMaxConnsPerIP = n
	}
	if v := strings.TrimSpace(getenv("BB_TCP_CONNECT_RATE_PER_MIN")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid BB_TCP_CONNECT_RATE_PER_MIN %q: %w", v, err)
		}
		cfg.TCPConnectRatePerMin = n
	}
	if v := strings.TrimSpace(getenv("BB_AUTH_HASH_CONCURRENCY")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid BB_AUTH_HASH_CONCURRENCY %q: %w", v, err)
		}
		cfg.AuthHashConcurrency = n
	}
	return nil
}

// TrustedProxyPrefixes parses TrustedProxies into normalized CIDR prefixes.
func (c Config) TrustedProxyPrefixes() ([]netip.Prefix, error) {
	return netutil.ParseTrustedProxies(c.TrustedProxies)
}

// Validate ensures configuration values are safe and well-formed.
func (c Config) Validate() error {
	if strings.TrimSpace(c.Bind) == "" {
		return errors.New("bind host must not be empty")
	}
	if c.HTTPPort < 0 || c.HTTPPort > 65535 {
		return fmt.Errorf("port %d out of range [0, 65535]", c.HTTPPort)
	}
	if c.TCPPort < 0 || c.TCPPort > 65535 {
		return fmt.Errorf("tcp-port %d out of range [0, 65535]", c.TCPPort)
	}
	if c.PolicyPort < 0 || c.PolicyPort > 65535 {
		return fmt.Errorf("policy-port %d out of range [0, 65535]", c.PolicyPort)
	}
	if c.DBMaxConns <= 0 {
		return fmt.Errorf("db-max-conns must be positive, got %d", c.DBMaxConns)
	}
	if _, err := ParseLogLevel(c.LogLevel); err != nil {
		return err
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown-timeout must be positive, got %s", c.ShutdownTimeout)
	}
	if c.PprofAddr != "" {
		host, _, err := net.SplitHostPort(c.PprofAddr)
		if err != nil {
			return fmt.Errorf("invalid pprof-addr %q: %w", c.PprofAddr, err)
		}
		if !isLoopbackHost(host) {
			return fmt.Errorf("pprof-addr %q must bind to loopback (127.0.0.1, localhost, or ::1)", c.PprofAddr)
		}
	}
	if c.AdminKeyFile != "" && !c.EnableAdminBuff {
		return errors.New("admin-key-file requires enable-admin-buff")
	}
	if err := validateOptionalHTTPURL("asset-r2-url", normalizeOptionalURL(c.AssetR2URL)); err != nil {
		return err
	}
	if err := validateOptionalHTTPURL("asset-fallback-url", normalizeOptionalURL(c.AssetFallbackURL)); err != nil {
		return err
	}
	if err := validateOptionalHTTPURL("public-query-url", normalizeOptionalURL(c.PublicQueryURL)); err != nil {
		return err
	}
	if _, err := c.TrustedProxyPrefixes(); err != nil {
		return err
	}
	if c.AuthHashConcurrency < 0 {
		return fmt.Errorf("auth-hash-concurrency must be non-negative, got %d", c.AuthHashConcurrency)
	}
	return nil
}

func normalizeOptionalURL(raw string) string {
	val := strings.TrimRight(strings.TrimSpace(raw), "/")
	switch strings.ToLower(val) {
	case "", "off", "none", "disabled":
		return ""
	default:
		return val
	}
}

func parseBool(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "yes":
		return true, nil
	case "no":
		return false, nil
	default:
		return strconv.ParseBool(raw)
	}
}

func validateOptionalHTTPURL(flagName, raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", flagName, raw, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid %s %q: must use http or https scheme with a non-empty host", flagName, raw)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ParseLogLevel converts a textual log level into a slog.Level.
func ParseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("unsupported log-level %q", raw)
	}
}
