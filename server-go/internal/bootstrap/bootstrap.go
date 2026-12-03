// Package bootstrap wires process dependencies, HTTP health/pprof endpoints, and graceful shutdown.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"github.com/bangbang/server-go/internal/app/auth"
	"github.com/bangbang/server-go/internal/app/economy"
	"github.com/bangbang/server-go/internal/app/lobby"
	"github.com/bangbang/server-go/internal/clock"
	"github.com/bangbang/server-go/internal/config"
	"github.com/bangbang/server-go/internal/gamedata"
	"github.com/bangbang/server-go/internal/session"
	pgstore "github.com/bangbang/server-go/internal/store/postgres"
	"github.com/bangbang/server-go/internal/store/postgres/sqlcdb"
	"github.com/bangbang/server-go/internal/transport/httpserver"
	"github.com/bangbang/server-go/internal/transport/tcpbridge"
	"github.com/bangbang/server-go/internal/transport/wsbridge"
)

// Options configures a server bootstrap Run invocation.
type Options struct {
	Config  config.Config
	Clock   clock.Clock
	Logger  *slog.Logger
	Catalog *gamedata.Catalog
	Pool    *pgxpool.Pool
	OnReady func(addr string)
}

// Run starts the BangBang Go server and blocks until ctx is canceled or a fatal error occurs.
func Run(ctx context.Context, opts Options) error {
	cfg := opts.Config
	if err := cfg.Validate(); err != nil {
		return err
	}

	clk := opts.Clock
	if clk == nil {
		clk = clock.NewReal()
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	startedAt := clk.Now()

	cat := opts.Catalog
	if cat == nil && !cfg.SkipGamedata {
		bootStart := clk.Now()
		loaded, err := gamedata.Load(cfg.DataDir)
		if err != nil {
			return fmt.Errorf("load gamedata: %w", err)
		}
		cat = loaded
		logger.Info("gamedata loaded",
			slog.Int("tables", cat.TableCount()),
			slog.Int("battle_maps", cat.BattleMapCount()),
			slog.Duration("duration", clk.Since(bootStart)),
		)
	}

	ln, err := net.Listen("tcp", cfg.Addr())
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.Addr(), err)
	}
	tcpAddr, _ := ln.Addr().(*net.TCPAddr)
	listenPort := uint16(cfg.HTTPPort)
	if tcpAddr != nil && tcpAddr.Port > 0 {
		listenPort = uint16(tcpAddr.Port)
	}

	pool := opts.Pool
	var ownedPool bool
	if pool == nil && cfg.DatabaseURL != "" {
		if err := pgstore.MigrateUp(ctx, cfg.DatabaseURL); err != nil {
			_ = ln.Close()
			return fmt.Errorf("migrate postgres: %w", err)
		}
		opened, err := pgstore.Open(ctx, cfg.DatabaseURL, pgstore.PoolConfig{
			MaxConns:        cfg.DBMaxConns,
			MaxConnLifetime: cfg.DBMaxConnLifetime,
			MaxConnIdleTime: cfg.DBMaxConnIdleTime,
		})
		if err != nil {
			_ = ln.Close()
			return fmt.Errorf("open postgres: %w", err)
		}
		pool = opened
		ownedPool = true
	}

	advHost := cfg.EffectiveAdvertiseHost()
	advPort := listenPort
	if cfg.TCPPort > 0 {
		advPort = uint16(cfg.TCPPort)
	}

	trustedProxies, err := cfg.TrustedProxyPrefixes()
	if err != nil {
		return fmt.Errorf("parse trusted proxies: %w", err)
	}

	var cache *session.Cache
	var authSvc *auth.Service
	var lobbySvc *lobby.Service
	var wsHandler *wsbridge.Handler
	var tcpServer *tcpbridge.Server
	var tcpLn net.Listener
	var policyLn net.Listener
	tcpCfg := tcpbridge.Config{
		TrustedProxies:    trustedProxies,
		ProxyProtocol:     cfg.TCPProxyProtocol,
		MaxConnsPerIP:     cfg.TCPMaxConnsPerIP,
		ConnectRatePerMin: cfg.TCPConnectRatePerMin,
	}
	if pool != nil {
		cache = session.NewCache()
		registry := session.NewOnlineRegistry()
		authCfg := auth.DefaultConfig()
		authCfg.HashConcurrency = cfg.AuthHashConcurrency
		if cat != nil {
			authCfg.OnUserRegistered = func(regCtx context.Context, q *sqlcdb.Queries, username string) error {
				_, err := lobby.EnsureProfileInTx(regCtx, q, cat, clk, username)
				return err
			}
		}
		authSvc = auth.NewService(pool, cache, clk, authCfg)
		lobbySvc = lobby.NewService(
			pool,
			cat,
			authSvc,
			cache,
			registry,
			clk,
			logger,
			advHost,
			advPort,
		)
		lobbySvc.SetQueryURL(cfg.PublicQueryURL)
		wsCfg := wsbridge.DefaultConfig()
		wsCfg.TrustedProxies = trustedProxies
		wsHandler = wsbridge.NewHandler(
			wsCfg,
			authSvc,
			cache,
			lobbySvc,
			lobbySvc,
			clk,
			logger,
		)
		tcpServer = tcpbridge.NewServerWithConfig(cache, lobbySvc, clk, logger, tcpCfg)
		lobbySvc.SetSessionCleanupRegistrar(func(cs *session.ClientSession, fn func()) {
			if tcpServer.HasSession(cs) {
				tcpServer.RegisterCleanup(cs, fn)
				return
			}
			wsHandler.RegisterCleanup(cs, fn)
		})

		if cfg.TCPPort > 0 {
			tcpAddrStr := net.JoinHostPort(cfg.TCPBind, strconv.Itoa(cfg.TCPPort))
			tcpLn, err = net.Listen("tcp", tcpAddrStr)
			if err != nil {
				_ = ln.Close()
				if ownedPool {
					pool.Close()
				}
				return fmt.Errorf("listen sixcube tcp %s: %w", tcpAddrStr, err)
			}
		}
		if cfg.PolicyPort > 0 {
			policyAddrStr := net.JoinHostPort(cfg.TCPBind, strconv.Itoa(cfg.PolicyPort))
			policyLn, err = net.Listen("tcp", policyAddrStr)
			if err != nil {
				if tcpLn != nil {
					_ = tcpLn.Close()
				}
				_ = ln.Close()
				if ownedPool {
					pool.Close()
				}
				return fmt.Errorf("listen flash policy %s: %w", policyAddrStr, err)
			}
		}
	}

	var adminKey string
	if cfg.EnableAdminBuff && pool != nil {
		keyPath := cfg.AdminKeyFile
		if keyPath == "" {
			keyPath = filepath.Join(cfg.DataDir, "admin_buff.key")
		}
		absKeyPath, absErr := filepath.Abs(keyPath)
		if absErr != nil {
			if policyLn != nil {
				_ = policyLn.Close()
			}
			if tcpLn != nil {
				_ = tcpLn.Close()
			}
			_ = ln.Close()
			if ownedPool {
				pool.Close()
			}
			return fmt.Errorf("resolve admin key path: %w", absErr)
		}
		adminKey, err = economy.LoadOrCreateAdminKey(absKeyPath)
		if err != nil {
			if policyLn != nil {
				_ = policyLn.Close()
			}
			if tcpLn != nil {
				_ = tcpLn.Close()
			}
			_ = ln.Close()
			if ownedPool {
				pool.Close()
			}
			return fmt.Errorf("load admin key: %w", err)
		}
	}

	mux := httpserver.NewMux(httpserver.Options{
		Pool:               pool,
		Catalog:            cat,
		AuthSvc:            authSvc,
		WSHandler:          wsHandler,
		Clock:              clk,
		Logger:             logger,
		WWWDir:             cfg.WWWDir,
		AssetR2URL:         cfg.AssetR2URL,
		AssetPreferR2:      cfg.AssetPreferR2,
		AssetR2Redirect:    cfg.AssetR2Redirect,
		AssetFallbackURL:   cfg.AssetFallbackURL,
		AssetCacheFallback: cfg.AssetCacheFallback,
		LaunchID:           cfg.LaunchID,
		AdvertiseHost:      advHost,
		TCPPort:            advPort,
		SecureCookies:      cfg.SecureCookies,
		EnableAdminBuff:    cfg.EnableAdminBuff,
		AdminKey:           adminKey,
		TrustedProxies:     trustedProxies,
		StartedAt: func() int64 {
			return clk.Since(startedAt).Milliseconds()
		},
	})
	handler := httpserver.WrapWithHardening(mux, httpserver.HardeningConfig{
		DisableRateLimit: true,
		TrustedProxies:   trustedProxies,
		Clock:            clk,
		Pool:             pool,
	})

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	var pprofLn net.Listener
	var pprofSrv *http.Server
	if cfg.PprofAddr != "" {
		pprofLn, err = net.Listen("tcp", cfg.PprofAddr)
		if err != nil {
			if policyLn != nil {
				_ = policyLn.Close()
			}
			if tcpLn != nil {
				_ = tcpLn.Close()
			}
			_ = ln.Close()
			if ownedPool {
				pool.Close()
			}
			return fmt.Errorf("listen pprof %s: %w", cfg.PprofAddr, err)
		}
		pprofMux := http.NewServeMux()
		pprofMux.HandleFunc("/debug/pprof/", pprof.Index)
		pprofMux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		pprofMux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		pprofMux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		pprofMux.HandleFunc("/debug/pprof/trace", pprof.Trace)
		pprofSrv = &http.Server{
			Handler:           pprofMux,
			ReadHeaderTimeout: 5 * time.Second,
		}
	}

	logger.Info("server listening",
		slog.String("addr", ln.Addr().String()),
		slog.String("instance", cfg.LaunchID),
	)
	if opts.OnReady != nil {
		opts.OnReady(ln.Addr().String())
	}

	g, gctx := errgroup.WithContext(ctx)

	if cache != nil {
		g.Go(func() error {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-gctx.Done():
					return nil
				case <-ticker.C:
					cache.PruneExpired(clk.Now())
				}
			}
		})
	}

	if lobbySvc != nil {
		g.Go(func() error {
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-gctx.Done():
					return nil
				case <-ticker.C:
					lobbySvc.SweepRooms(gctx)
				}
			}
		})
	}

	g.Go(func() error {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("http serve: %w", err)
		}
		return nil
	})

	if pprofSrv != nil {
		g.Go(func() error {
			if err := pprofSrv.Serve(pprofLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return fmt.Errorf("pprof serve: %w", err)
			}
			return nil
		})
	}

	if tcpLn != nil && tcpServer != nil {
		logger.Info("flash sixcube tcp listening", slog.String("addr", tcpLn.Addr().String()), slog.String("advertise_host", advHost), slog.Int("advertise_port", int(advPort)))
		g.Go(func() error {
			return tcpServer.Serve(gctx, tcpLn)
		})
	}
	if policyLn != nil {
		logger.Info("flash policy listening", slog.String("addr", policyLn.Addr().String()))
		g.Go(func() error {
			tcpbridge.ServePolicyWithConfig(gctx, policyLn, tcpCfg, clk, logger)
			return nil
		})
	}

	g.Go(func() error {
		<-gctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()

		var firstErr error
		if policyLn != nil {
			_ = policyLn.Close()
		}
		if tcpLn != nil {
			_ = tcpLn.Close()
		}
		if tcpServer != nil {
			tcpServer.CloseAll()
		}
		if wsHandler != nil {
			wsHandler.CloseAll()
		}
		if lobbySvc != nil {
			lobbySvc.Close()
		}
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
			firstErr = fmt.Errorf("http shutdown: %w", err)
		}
		if pprofSrv != nil {
			if err := pprofSrv.Shutdown(shutdownCtx); err != nil {
				_ = pprofSrv.Close()
				if firstErr == nil {
					firstErr = fmt.Errorf("pprof shutdown: %w", err)
				}
			}
		}
		if ownedPool {
			pool.Close()
		}
		logger.Info("server stopped")
		return firstErr
	})

	return g.Wait()
}
