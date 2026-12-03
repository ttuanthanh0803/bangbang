package bootstrap_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/bangbang/server-go/internal/bootstrap"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/config"
)

func TestBootstrapHealthAndGracefulShutdown(t *testing.T) {
	cfg := config.Defaults()
	cfg.HTTPPort = 0
	cfg.LaunchID = "test-launch-123"
	cfg.SkipGamedata = true

	fakeClk := clock.NewFake(time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	readyCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- bootstrap.Run(ctx, bootstrap.Options{
			Config:  cfg,
			Clock:   fakeClk,
			Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
			OnReady: func(addr string) { readyCh <- addr },
		})
	}()

	var addr string
	select {
	case addr = <-readyCh:
	case err := <-errCh:
		t.Fatalf("Run exited early: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server ready")
	}

	fakeClk.Advance(250 * time.Millisecond)

	resp, err := http.Get("http://" + addr + "/health")
	if err != nil {
		t.Fatalf("GET /health failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var body struct {
		OK             bool   `json:"ok"`
		Service        string `json:"service"`
		Storage        string `json:"storage"`
		Instance       string `json:"instance"`
		GamedataTables int    `json:"gamedata_tables"`
		UptimeMS       int64  `json:"uptime_ms"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode /health JSON: %v", err)
	}
	if !body.OK || body.Service != "bangbang-go" || body.Storage != "none" || body.Instance != "test-launch-123" {
		t.Fatalf("unexpected /health payload: %+v", body)
	}
	if body.UptimeMS != 250 {
		t.Fatalf("uptime_ms = %d, want 250", body.UptimeMS)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff (WrapWithHardening wired)", got)
	}

	for _, ep := range []string{"/healthz", "/readyz", "/metrics"} {
		r2, err := http.Get("http://" + addr + ep)
		if err != nil {
			t.Fatalf("GET %s failed: %v", ep, err)
		}
		_ = r2.Body.Close()
		if r2.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", ep, r2.StatusCode)
		}
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Run returned error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown")
	}
}

func TestBootstrapLoadsRealGamedata(t *testing.T) {
	cfg := config.Defaults()
	cfg.HTTPPort = 0
	cfg.LaunchID = "real-gd"
	cfg.DataDir = filepath.Join("..", "..", "..", "data")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	readyCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		errCh <- bootstrap.Run(ctx, bootstrap.Options{
			Config:  cfg,
			Clock:   clock.NewReal(),
			Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
			OnReady: func(addr string) { readyCh <- addr },
		})
	}()

	var addr string
	select {
	case addr = <-readyCh:
	case err := <-errCh:
		t.Fatalf("Run exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for server ready")
	}

	resp, err := http.Get("http://" + addr + "/health")
	if err != nil {
		t.Fatalf("GET /health failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var body struct {
		OK             bool `json:"ok"`
		GamedataTables int  `json:"gamedata_tables"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode /health JSON: %v", err)
	}
	if !body.OK || body.GamedataTables != 98 {
		t.Fatalf("unexpected /health with real gamedata: %+v", body)
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Run shutdown error: %v", err)
	}
}
