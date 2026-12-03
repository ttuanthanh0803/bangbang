package config_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/config"
)

func mapEnv(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := config.Load(nil, nil)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Bind != "127.0.0.1" || cfg.HTTPPort != 19083 {
		t.Fatalf("unexpected addr defaults: %s:%d", cfg.Bind, cfg.HTTPPort)
	}
	if cfg.Addr() != "127.0.0.1:19083" {
		t.Fatalf("Addr() = %q, want 127.0.0.1:19083", cfg.Addr())
	}
	if cfg.ShutdownTimeout != 10*time.Second {
		t.Fatalf("ShutdownTimeout = %v, want 10s", cfg.ShutdownTimeout)
	}
	if cfg.AssetR2URL != "" || cfg.AssetFallbackURL != "" {
		t.Fatalf("expected asset URLs disabled by default, got r2=%q fallback=%q", cfg.AssetR2URL, cfg.AssetFallbackURL)
	}
	if !cfg.AssetCacheFallback {
		t.Fatal("AssetCacheFallback = false, want true")
	}
	if cfg.DBMaxConns != 80 {
		t.Fatalf("DBMaxConns = %d, want 80", cfg.DBMaxConns)
	}
	if cfg.TCPMaxConnsPerIP != 30 || cfg.TCPConnectRatePerMin != 60 || cfg.TCPProxyProtocol {
		t.Fatalf("unexpected TCP guard defaults: max=%d rate=%d proxy=%v", cfg.TCPMaxConnsPerIP, cfg.TCPConnectRatePerMin, cfg.TCPProxyProtocol)
	}
}

func TestLoadPrecedenceFlagsOverEnv(t *testing.T) {
	env := mapEnv(map[string]string{
		"BB_BIND":                 "0.0.0.0",
		"BB_HTTP_PORT":            "18080",
		"BB_LOG_LEVEL":            "warning",
		"BB_LAUNCH_ID":            "env-launch",
		"BB_PPROF_ADDR":           "127.0.0.1:6060",
		"BB_SHUTDOWN_TIMEOUT":     "15s",
		"BB_SKIP_GAMEDATA":        "true",
		"BB_ASSET_R2_URL":         "https://pub-env.r2.dev",
		"BB_ASSET_R2_REDIRECT":    "true",
		"BB_ASSET_FALLBACK_URL":   "https://netzone.id.vn",
		"BB_ASSET_CACHE_FALLBACK": "false",
	})
	args := []string{"--port", "19999", "--launch-id", "flag-launch", "--asset-r2-url", "https://pub-flag.r2.dev"}
	cfg, err := config.Load(args, env)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if cfg.Bind != "0.0.0.0" {
		t.Fatalf("Bind = %q, want 0.0.0.0", cfg.Bind)
	}
	if cfg.HTTPPort != 19999 {
		t.Fatalf("HTTPPort = %d, want 19999", cfg.HTTPPort)
	}
	if cfg.LaunchID != "flag-launch" {
		t.Fatalf("LaunchID = %q, want flag-launch", cfg.LaunchID)
	}
	if cfg.ShutdownTimeout != 15*time.Second {
		t.Fatalf("ShutdownTimeout = %v, want 15s", cfg.ShutdownTimeout)
	}
	if !cfg.SkipGamedata {
		t.Fatal("SkipGamedata = false, want true")
	}
	if cfg.AssetR2URL != "https://pub-flag.r2.dev" {
		t.Fatalf("AssetR2URL = %q, want https://pub-flag.r2.dev", cfg.AssetR2URL)
	}
	if !cfg.AssetR2Redirect {
		t.Fatal("AssetR2Redirect = false, want true")
	}
	if cfg.AssetFallbackURL != "https://netzone.id.vn" {
		t.Fatalf("AssetFallbackURL = %q, want https://netzone.id.vn", cfg.AssetFallbackURL)
	}
	if cfg.AssetCacheFallback {
		t.Fatal("AssetCacheFallback = true, want false")
	}
	lvl, err := config.ParseLogLevel(cfg.LogLevel)
	if err != nil || lvl != slog.LevelWarn {
		t.Fatalf("ParseLogLevel(%q) = (%v, %v), want warn", cfg.LogLevel, lvl, err)
	}
}

func TestLoadValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{name: "port too high", args: []string{"--port", "70000"}},
		{name: "bad log level", args: []string{"--log-level", "verbose"}},
		{name: "non-positive shutdown timeout", args: []string{"--shutdown-timeout", "0s"}},
		{name: "non-loopback pprof ipv4", args: []string{"--pprof-addr", "0.0.0.0:6060"}},
		{name: "non-loopback pprof hostname", args: []string{"--pprof-addr", "example.com:6060"}},
		{name: "bad env port", env: map[string]string{"BB_HTTP_PORT": "abc"}},
		{name: "bad env duration", env: map[string]string{"BB_SHUTDOWN_TIMEOUT": "nope"}},
		{name: "bad asset r2 scheme", args: []string{"--asset-r2-url", "ftp://pub.r2.dev"}},
		{name: "bad asset r2 url", args: []string{"--asset-r2-url", "not-a-url"}},
		{name: "bad asset fallback scheme", args: []string{"--asset-fallback-url", "file:///etc/passwd"}},
		{name: "bad env cache fallback", env: map[string]string{"BB_ASSET_CACHE_FALLBACK": "maybe"}},
		{name: "bad env prefer r2", env: map[string]string{"BB_ASSET_PREFER_R2": "maybe"}},
		{name: "bad env r2 redirect", env: map[string]string{"BB_ASSET_R2_REDIRECT": "maybe"}},
		{name: "bad public query url", args: []string{"--public-query-url", "ftp://capi.example.com"}},
		{name: "admin key file without enable-admin-buff", args: []string{"--admin-key-file", "/tmp/k"}},
		{name: "bad trusted proxies", args: []string{"--trusted-proxies", "127.0.0.1/32,bad-ip"}},
		{name: "negative auth hash concurrency", args: []string{"--auth-hash-concurrency", "-1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := config.Load(tc.args, mapEnv(tc.env)); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
		})
	}
}

func TestLoopbackPprofAccepted(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:6060", "localhost:6060", "[::1]:6060"} {
		if _, err := config.Load([]string{"--pprof-addr", addr}, nil); err != nil {
			t.Fatalf("expected loopback pprof addr %q to be valid, got: %v", addr, err)
		}
	}
}

func TestPythonEnvNormalizationParity(t *testing.T) {
	env := mapEnv(map[string]string{
		"BB_ASSET_PREFER_R2":      "yes",
		"BB_ASSET_CACHE_FALLBACK": "no",
		"BB_ASSET_FALLBACK_URL":   "off",
		"BB_ASSET_R2_URL":         "https://cdn.example.com///",
		"BB_PUBLIC_QUERY_URL":     "https://bangbang.ttuanthanh.tech/capi///",
	})
	cfg, err := config.Load(nil, env)
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}
	if !cfg.AssetPreferR2 {
		t.Fatal("AssetPreferR2 = false, want true for 'yes'")
	}
	if cfg.AssetCacheFallback {
		t.Fatal("AssetCacheFallback = true, want false for 'no'")
	}
	if cfg.AssetFallbackURL != "" {
		t.Fatalf("AssetFallbackURL = %q, want empty for 'off'", cfg.AssetFallbackURL)
	}
	if cfg.AssetR2URL != "https://cdn.example.com" {
		t.Fatalf("AssetR2URL = %q, want trailing slash trimmed", cfg.AssetR2URL)
	}
	if cfg.PublicQueryURL != "https://bangbang.ttuanthanh.tech/capi" {
		t.Fatalf("PublicQueryURL = %q, want trailing slash trimmed", cfg.PublicQueryURL)
	}
}
