// Package main 是 forge-core（平台核心业务服务）的可执行入口，负责加载配置、
// 执行独立迁移账号的嵌入式 goose 迁移、建立受限运行池与受控认证发现池，并启动双 Realm 认证与核心 HTTP 服务。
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
	"syscall"

	"github.com/crane199709/saas-forge-go/sdk"
	sdkcfg "github.com/crane199709/saas-forge-go/sdk/config"
	"github.com/crane199709/saas-forge-go/sdk/db"
	"github.com/crane199709/saas-forge-go/sdk/telemetry"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/iam"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/server"
	"github.com/crane199709/saas-forge-go/services/forge-core/migrations"
	"github.com/redis/go-redis/v9"
)

func main() {
	configFile := flag.String("config", os.Getenv("FORGE_CORE_CONFIG_FILE"), "可选的 forge-core 主 YAML 配置文件路径")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, *configFile); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "forge-core 启动或运行失败: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, configFile string) error {
	var loadOpts []sdkcfg.Option
	if trimmed := strings.TrimSpace(configFile); trimmed != "" {
		loadOpts = append(loadOpts, sdkcfg.WithYAMLFile(trimmed))
	}

	cfg, err := server.LoadConfig(loadOpts...)
	if err != nil {
		return fmt.Errorf("加载 forge-core 配置失败: %w", err)
	}

	logger := telemetry.NewLogger(telemetry.LogConfig{
		Service: "forge-core",
		Level:   parseLogLevel(cfg.LogLevel),
	})

	shutdownTracing, tp, err := telemetry.InitTracing(ctx, telemetry.TraceConfig{
		ServiceName:    "forge-core",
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

	// 1. 启动时使用独立的迁移账号（core_migrator）执行嵌入式 SQL 迁移，执行完毕后立即关闭迁移连接。
	if _, err := db.Migrate(ctx, db.MigrateConfig{
		MigratorDSN:  cfg.Database.MigratorDSN.Value(),
		MigrationsFS: migrations.FS,
		Logger:       logger,
	}); err != nil {
		return fmt.Errorf("执行 core schema 迁移失败: %w", err)
	}

	// 2. 使用运行期受限账号（core_app，无 BYPASSRLS）分别建立常规业务池与独立受控认证发现池。
	appPool, err := db.OpenPool(ctx, db.PoolConfig{
		DSN:      cfg.Database.AppDSN.Value(),
		MaxConns: cfg.Database.MaxConns,
	})
	if err != nil {
		return fmt.Errorf("打开核心业务数据库连接池失败: %w", err)
	}
	defer appPool.Close()

	discoveryDSN := strings.TrimSpace(cfg.Database.DiscoveryDSN.Value())
	if discoveryDSN == "" {
		discoveryDSN = cfg.Database.AppDSN.Value()
	}
	discoveryPool, err := db.OpenPool(ctx, db.PoolConfig{
		DSN:      discoveryDSN,
		MaxConns: cfg.Database.DiscoveryMaxConns,
	})
	if err != nil {
		return fmt.Errorf("打开认证发现数据库连接池失败: %w", err)
	}
	defer discoveryPool.Close()

	redisClient := redis.NewClient(&redis.Options{
		Addr:         cfg.Redis.Addr,
		Password:     cfg.Redis.Password.Value(),
		DB:           cfg.Redis.DB,
		DialTimeout:  cfg.Redis.DialTimeout,
		ReadTimeout:  cfg.Redis.ReadTimeout,
		WriteTimeout: cfg.Redis.WriteTimeout,
	})
	defer func() { _ = redisClient.Close() }()

	iamStore, err := iam.NewStore(appPool, discoveryPool)
	if err != nil {
		return fmt.Errorf("初始化 IAM 存储层失败: %w", err)
	}
	redisStore, err := iam.NewRedisStore(redisClient, cfg.Redis.KeyPrefix)
	if err != nil {
		return fmt.Errorf("初始化 IAM Redis 存储层失败: %w", err)
	}
	iamSvc, err := server.BuildIAMServiceFromConfig(cfg, iamStore, redisStore)
	if err != nil {
		return fmt.Errorf("初始化 IAM 认证服务失败: %w", err)
	}

	coreSrv, err := server.New(server.Options{
		AppPool:        appPool,
		IAMService:     iamSvc,
		Logger:         logger,
		TracerProvider: tp,
	})
	if err != nil {
		return fmt.Errorf("装配 forge-core HTTP 服务失败: %w", err)
	}

	httpSrv := &http.Server{
		Addr:              cfg.Server.ListenAddr,
		Handler:           coreSrv.Handler(),
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("forge-core 开始监听", "addr", cfg.Server.ListenAddr, "sdk_version", sdk.Version)
		if serveErr := httpSrv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case serveErr := <-errCh:
		return serveErr
	case <-ctx.Done():
		logger.Info("收到退出信号，开始优雅关闭 forge-core")
		shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.Server.ShutdownTimeout)
		defer cancel()
		return httpSrv.Shutdown(shutCtx)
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
