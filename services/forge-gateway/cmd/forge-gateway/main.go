// Package main 是 forge-gateway（统一边缘路由、认证即时失效、按租户限流与 OpenAPI 聚合网关）的可执行入口。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/crane199709/saas-forge-go/sdk"
	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	sdkcfg "github.com/crane199709/saas-forge-go/sdk/config"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/crane199709/saas-forge-go/services/forge-gateway/internal/gateway"
	"github.com/redis/go-redis/v9"
)

func main() {
	configFile := flag.String("config", os.Getenv("FORGE_GATEWAY_CONFIG_FILE"), "可选的网关主 YAML 配置文件路径")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, *configFile); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "forge-gateway 启动或运行失败: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, configFile string) error {
	var loadOpts []sdkcfg.Option
	if trimmed := strings.TrimSpace(configFile); trimmed != "" {
		loadOpts = append(loadOpts, sdkcfg.WithYAMLFile(trimmed))
	}

	cfg, routes, err := gateway.LoadConfig(loadOpts...)
	if err != nil {
		return fmt.Errorf("加载网关配置失败: %w", err)
	}

	logger := telemetry.NewLogger(telemetry.LogConfig{
		Service: "forge-gateway",
		Level:   parseLogLevel(cfg.LogLevel),
	})

	shutdownTracing, tp, err := telemetry.InitTracing(ctx, telemetry.TraceConfig{
		ServiceName:    "forge-gateway",
		ServiceVersion: sdk.Version,
	})
	if err != nil {
		return fmt.Errorf("初始化 OpenTelemetry 失败: %w", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.Server.ShutdownTimeout)
		defer cancel()
		_ = shutdownTracing(shutCtx)
	}()

	redisClient := redis.NewClient(&redis.Options{
		Addr:         cfg.Redis.Addr,
		Password:     cfg.Redis.Password.Value(),
		DB:           cfg.Redis.DB,
		DialTimeout:  cfg.Redis.DialTimeout,
		ReadTimeout:  cfg.Redis.ReadTimeout,
		WriteTimeout: cfg.Redis.WriteTimeout,
	})
	defer func() { _ = redisClient.Close() }()

	verifier, err := auth.NewVerifier(
		auth.RealmConfig{
			Realm:              authctx.RealmTenant,
			Issuer:             cfg.Auth.Tenant.Issuer,
			JWKSURL:            cfg.Auth.Tenant.JWKSURL,
			Audience:           cfg.Auth.Tenant.Audience,
			RefreshInterval:    cfg.Auth.Tenant.RefreshInterval,
			MinRefreshInterval: cfg.Auth.Tenant.MinRefreshInterval,
		},
		auth.RealmConfig{
			Realm:              authctx.RealmPlatform,
			Issuer:             cfg.Auth.Platform.Issuer,
			JWKSURL:            cfg.Auth.Platform.JWKSURL,
			Audience:           cfg.Auth.Platform.Audience,
			RefreshInterval:    cfg.Auth.Platform.RefreshInterval,
			MinRefreshInterval: cfg.Auth.Platform.MinRefreshInterval,
		},
	)
	if err != nil {
		return fmt.Errorf("初始化双 Realm JWKS 验签器失败: %w", err)
	}

	gw, err := gateway.New(gateway.Options{
		Routes:         routes,
		Verifier:       verifier,
		StateChecker:   gateway.NewRedisStateVerifier(redisClient, cfg.Redis.KeyPrefix),
		RateLimiter:    gateway.NewRedisTenantRateLimiter(redisClient, cfg.Redis.KeyPrefix, cfg.RateLimit.Window),
		RateLimit:      cfg.RateLimit,
		OpenAPI:        cfg.OpenAPI,
		TrustedProxies: cfg.TrustedProxies,
		Logger:         logger,
		TracerProvider: tp,
	})
	if err != nil {
		return fmt.Errorf("初始化网关处理器失败: %w", err)
	}
	defer gw.Close()

	// 使用独立的子 context 与 WaitGroup 管理后台热重载协程：
	// 按 defer LIFO 顺序，先取消后台任务并等待全部协程退出，再释放 gw.Close() 与底层资源，避免孤儿协程。
	bgCtx, cancelBg := context.WithCancel(ctx)
	var bgWG sync.WaitGroup
	defer func() {
		cancelBg()
		bgWG.Wait()
	}()

	// 启动路由文件轮询监听，同时注册 SIGHUP 信号以支持运维主动触发零中断热重载。
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		gw.WatchRoutesFile(bgCtx, cfg.RoutesFile, cfg.ReloadInterval)
	}()

	sighup := make(chan os.Signal, 1)
	signal.Notify(sighup, syscall.SIGHUP)
	defer signal.Stop(sighup)
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		for {
			select {
			case <-bgCtx.Done():
				return
			case <-sighup:
				if reloadErr := gw.ReloadRoutesFile(cfg.RoutesFile); reloadErr != nil {
					logger.ErrorContext(bgCtx, "收到 SIGHUP 但路由重载失败，保留旧快照", "error", reloadErr.Error())
				} else {
					logger.InfoContext(bgCtx, "收到 SIGHUP，网关路由热重载完成", "routes_file", cfg.RoutesFile)
				}
			}
		}
	}()

	srv := &http.Server{
		Addr:              cfg.Server.ListenAddr,
		Handler:           gw.Handler(),
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("forge-gateway 开始监听", "addr", cfg.Server.ListenAddr, "sdk_version", sdk.Version)
		if serveErr := srv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case serveErr := <-errCh:
		return serveErr
	case <-ctx.Done():
		logger.Info("收到退出信号，开始优雅关闭 forge-gateway")
		shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.Server.ShutdownTimeout)
		defer cancel()
		return srv.Shutdown(shutCtx)
	}
}

func parseLogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
