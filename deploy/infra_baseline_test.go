package deploy_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"go.yaml.in/yaml/v3"

	"github.com/crane199709/saas-forge-go/sdk/testkit"
)

// composeFile 仅声明本测试关心的 docker-compose.yml 子集字段，供 yaml.Unmarshal 解析校验。
type composeFile struct {
	Services map[string]struct {
		Image   string   `yaml:"image"`
		Command []string `yaml:"command"`
	} `yaml:"services"`
}

// TestDockerComposeContainsOnlyGoNativeStack 校验 deploy/docker-compose.yml 严格遵守 ADR-0001：
// 仅包含 Go 原生基础设施栈（PostgreSQL 17、Redis 8、NATS JetStream、S3），不包含已移除的 Nacos/RocketMQ。
func TestDockerComposeContainsOnlyGoNativeStack(t *testing.T) {
	raw, err := os.ReadFile("docker-compose.yml")
	if err != nil {
		t.Fatalf("read docker-compose.yml: %v", err)
	}

	var cfg composeFile
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse docker-compose.yml: %v", err)
	}

	expected := map[string]bool{
		"postgres":  true,
		"redis":     true,
		"nats":      true,
		"nats-init": true,
		"s3":        true,
		"s3-init":   true,
	}
	if len(cfg.Services) != len(expected) {
		t.Fatalf("expected exactly %d services, got %d (%v)", len(expected), len(cfg.Services), cfg.Services)
	}

	for name, svc := range cfg.Services {
		if !expected[name] {
			t.Fatalf("unexpected service %q in docker-compose.yml", name)
		}
		lowerName := strings.ToLower(name)
		lowerImg := strings.ToLower(svc.Image)
		if strings.Contains(lowerName, "nacos") || strings.Contains(lowerName, "rocketmq") ||
			strings.Contains(lowerImg, "nacos") || strings.Contains(lowerImg, "rocketmq") {
			t.Fatalf("removed middleware found in docker-compose.yml: %s (%s)", name, svc.Image)
		}
	}

	if !strings.HasPrefix(cfg.Services["postgres"].Image, "postgres:17") {
		t.Fatalf("expected postgres:17 image, got %q", cfg.Services["postgres"].Image)
	}
	if !strings.HasPrefix(cfg.Services["redis"].Image, "redis:8") {
		t.Fatalf("expected redis:8 image, got %q", cfg.Services["redis"].Image)
	}
	hasJetStreamFlag := false
	for _, arg := range cfg.Services["nats"].Command {
		if arg == "-js" {
			hasJetStreamFlag = true
			break
		}
	}
	if !hasJetStreamFlag {
		t.Fatalf("expected nats command to enable JetStream (-js), got %v", cfg.Services["nats"].Command)
	}
}

// TestPostgresInitScriptsProvisionCoreAndDemoSchemas 启动干净的 PostgreSQL 17 容器并挂载
// deploy/postgres/init 初始化脚本，端到端验证 ltree 扩展、双角色最小权限以及跨 Schema 隔离。
func TestPostgresInitScriptsProvisionCoreAndDemoSchemas(t *testing.T) {
	initDir, err := filepath.Abs(filepath.Join("postgres", "init"))
	if err != nil {
		t.Fatalf("resolve postgres init dir: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// 将本地初始化 SQL 拷贝到容器的 /docker-entrypoint-initdb.d/，PostgreSQL 首次启动时会自动执行。
	container, err := testkit.StartContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "postgres:17-alpine",
			ExposedPorts: []string{"5432/tcp"},
			Env: map[string]string{
				"POSTGRES_DB":       "forge",
				"POSTGRES_USER":     "postgres",
				"POSTGRES_PASSWORD": "postgres",
			},
			Files: []testcontainers.ContainerFile{
				{
					HostFilePath:      filepath.Join(initDir, "01-service-schemas.sql"),
					ContainerFilePath: "/docker-entrypoint-initdb.d/01-service-schemas.sql",
					FileMode:          0o644,
				},
				{
					HostFilePath:      filepath.Join(initDir, "lib", "provision-service.sql"),
					ContainerFilePath: "/docker-entrypoint-initdb.d/lib/provision-service.sql",
					FileMode:          0o644,
				},
			},
			WaitingFor: wait.ForAll(
				wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
				wait.ForListeningPort("5432/tcp"),
			).WithDeadline(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("start postgres with init scripts: %v", err)
	}
	defer func() { _ = container.Terminate(context.Background()) }()

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("container host: %v", err)
	}
	mappedPort, err := container.MappedPort(ctx, "5432/tcp")
	if err != nil {
		t.Fatalf("container port: %v", err)
	}

	pgURL := func(user, password string) string {
		u := &url.URL{
			Scheme:   "postgres",
			User:     url.UserPassword(user, password),
			Host:     fmt.Sprintf("%s:%s", host, mappedPort.Port()),
			Path:     "/forge",
			RawQuery: "sslmode=disable",
		}
		return u.String()
	}

	adminConn, err := pgx.Connect(ctx, pgURL("postgres", "postgres"))
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	defer func() { _ = adminConn.Close(ctx) }()

	// 校验 ltree 扩展已安装到共享的 extensions Schema 中（用于部门树 ABAC 查询）。
	var extSchema string
	if err := adminConn.QueryRow(
		ctx,
		`SELECT n.nspname
		   FROM pg_extension e
		   JOIN pg_namespace n ON n.oid = e.extnamespace
		  WHERE e.extname = 'ltree'`,
	).Scan(&extSchema); err != nil {
		t.Fatalf("verify ltree extension: %v", err)
	}
	if extSchema != "extensions" {
		t.Fatalf("expected ltree in extensions schema, got %q", extSchema)
	}

	// 校验 core 与 demo 两个服务的 Schema 归属及迁移/运行期角色的最小权限约束。
	for _, svc := range []string{"core", "demo"} {
		migrator := svc + "_migrator"
		app := svc + "_app"

		var owner string
		if err := adminConn.QueryRow(
			ctx,
			"SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = $1",
			svc,
		).Scan(&owner); err != nil {
			t.Fatalf("query schema %s owner: %v", svc, err)
		}
		if owner != migrator {
			t.Fatalf("expected schema %s owned by %s, got %s", svc, migrator, owner)
		}

		for _, role := range []string{migrator, app} {
			var canLogin, isSuper, bypassRLS, createDB, createRole, repl bool
			if err := adminConn.QueryRow(
				ctx,
				`SELECT rolcanlogin, rolsuper, rolbypassrls, rolcreatedb, rolcreaterole, rolreplication
				   FROM pg_roles
				  WHERE rolname = $1`,
				role,
			).Scan(&canLogin, &isSuper, &bypassRLS, &createDB, &createRole, &repl); err != nil {
				t.Fatalf("query role %s: %v", role, err)
			}
			if !canLogin || isSuper || bypassRLS || createDB || createRole || repl {
				t.Fatalf(
					"role %s violates least-privilege constraints: login=%v super=%v bypassrls=%v createdb=%v createrole=%v repl=%v",
					role, canLogin, isSuper, bypassRLS, createDB, createRole, repl,
				)
			}
		}
	}

	// 校验跨 Schema 隔离与角色分工：
	// core_migrator 可建表 -> core_app 可读写但不可建表 -> demo_app 无权访问 core 的表。
	coreMig, err := pgx.Connect(ctx, pgURL("core_migrator", "core_migrator"))
	if err != nil {
		t.Fatalf("connect core_migrator: %v", err)
	}
	defer func() { _ = coreMig.Close(ctx) }()

	if _, err := coreMig.Exec(ctx, "CREATE TABLE init_probe (id INT PRIMARY KEY, path ltree NOT NULL)"); err != nil {
		t.Fatalf("core_migrator create table: %v", err)
	}

	coreApp, err := pgx.Connect(ctx, pgURL("core_app", "core_app"))
	if err != nil {
		t.Fatalf("connect core_app: %v", err)
	}
	defer func() { _ = coreApp.Close(ctx) }()

	if _, err := coreApp.Exec(ctx, "INSERT INTO init_probe (id, path) VALUES (1, 'a.b')"); err != nil {
		t.Fatalf("core_app insert failed: %v", err)
	}
	if _, err := coreApp.Exec(ctx, "CREATE TABLE should_fail (id INT)"); err == nil {
		t.Fatalf("expected core_app DDL to fail")
	}

	demoApp, err := pgx.Connect(ctx, pgURL("demo_app", "demo_app"))
	if err != nil {
		t.Fatalf("connect demo_app: %v", err)
	}
	defer func() { _ = demoApp.Close(ctx) }()

	var id int
	if err := demoApp.QueryRow(ctx, "SELECT id FROM core.init_probe LIMIT 1").Scan(&id); err == nil {
		t.Fatalf("expected demo_app to be denied access to core.init_probe")
	}
}
