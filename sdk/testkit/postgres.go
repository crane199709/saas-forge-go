package testkit

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	postgresImage    = "postgres:17-alpine"
	postgresAdminUsr = "postgres"
	postgresAdminPwd = "postgres"
	postgresAdminDB  = "postgres"
)

// PostgresFixture 保存进程内共享的 PostgreSQL 17 容器连接信息。
type PostgresFixture struct {
	Host     string
	Port     string
	AdminURL string
}

// IsolatedServiceDB 描述为单个测试用例准备的隔离 PostgreSQL 数据库、业务 Schema，
// 以及按生产同款最小权限模型创建的独立迁移账号和运行期应用账号（均无 SUPERUSER 与 BYPASSRLS）。
type IsolatedServiceDB struct {
	Database     string
	Schema       string
	MigratorRole string
	AppRole      string
	AdminURL     string
	MigratorURL  string
	AppURL       string
}

var sharedPG sharedFixture[PostgresFixture]

// SharedPostgres 返回进程内共享的 PostgreSQL 17 容器夹具，首次调用时懒启动。
func SharedPostgres(t testing.TB) *PostgresFixture {
	t.Helper()
	return sharedPG.get(t, func(ctx context.Context) (*PostgresFixture, error) {
		req := testcontainers.ContainerRequest{
			Image:        postgresImage,
			ExposedPorts: []string{"5432/tcp"},
			Env: map[string]string{
				"POSTGRES_USER":     postgresAdminUsr,
				"POSTGRES_PASSWORD": postgresAdminPwd,
				"POSTGRES_DB":       postgresAdminDB,
			},
			// PostgreSQL 官方镜像首次初始化时会启动一次临时实例再重启正式实例，
			// 因此等待 "ready to accept connections" 日志出现 2 次才能确认就绪。
			WaitingFor: wait.ForAll(
				wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
				wait.ForListeningPort("5432/tcp"),
			).WithDeadline(containerStartupTimeout),
		}
		host, port, err := startAndResolvePort(ctx, "postgres", req, "5432/tcp")
		if err != nil {
			return nil, err
		}
		return &PostgresFixture{
			Host:     host,
			Port:     port,
			AdminURL: postgresURL(host, port, postgresAdminUsr, postgresAdminPwd, postgresAdminDB),
		}, nil
	})
}

type sqlStep struct {
	name string
	sql  string
}

// NewIsolatedService 在共享 PostgreSQL 容器内创建独立的测试数据库、目标服务 Schema、
// extensions.ltree 扩展，以及分离的受限迁移角色和运行期应用角色；测试结束后通过 t.Cleanup 自动删库删角色。
//
// 维护注意：此处的权限模型须与 deploy/postgres/init/lib/provision-service.sql 保持一致。
func (f *PostgresFixture) NewIsolatedService(t testing.TB, serviceName string) *IsolatedServiceDB {
	t.Helper()
	schema := sanitizeIdentifier(serviceName)
	if len(schema) > 20 {
		schema = schema[:20]
	}

	suffix := randomHex(4)
	dbName := fmt.Sprintf("t_%s_%s", schema, suffix)
	migratorRole := dbName + "_mig"
	appRole := dbName + "_app"
	migratorPwd := "mig_" + randomHex(8)
	appPwd := "app_" + randomHex(8)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	adminConn, err := pgx.Connect(ctx, f.AdminURL)
	if err != nil {
		t.Fatalf("testkit: connect postgres admin: %v", err)
	}
	defer func() { _ = adminConn.Close(ctx) }()

	// pgx.Identifier{...}.Sanitize() 负责安全转义 SQL 标识符（库名、Schema 名、角色名），防止拼装语法错误。
	if _, err := adminConn.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s", pgx.Identifier{dbName}.Sanitize())); err != nil {
		t.Fatalf("testkit: create isolated database %s: %v", dbName, err)
	}

	dbAdminURL := postgresURL(f.Host, f.Port, postgresAdminUsr, postgresAdminPwd, dbName)
	dbConn, err := pgx.Connect(ctx, dbAdminURL)
	if err != nil {
		t.Fatalf("testkit: connect isolated database %s: %v", dbName, err)
	}
	defer func() { _ = dbConn.Close(ctx) }()

	// 按顺序执行与生产一致的隔离授权步骤：收回 PUBLIC 权限 -> 安装 ltree 扩展 -> 创建受限双角色 ->
	// 归属 Schema 给 migrator -> 通过 ALTER DEFAULT PRIVILEGES 让后续迁移建的表自动对 app 开放 DML（不含 DDL）。
	steps := []sqlStep{
		{name: "revoke public schema create", sql: "REVOKE CREATE ON SCHEMA public FROM PUBLIC"},
		{name: "revoke database public", sql: fmt.Sprintf("REVOKE ALL ON DATABASE %s FROM PUBLIC", pgx.Identifier{dbName}.Sanitize())},
		{name: "create extensions schema", sql: "CREATE SCHEMA IF NOT EXISTS extensions"},
		{name: "create ltree extension", sql: "CREATE EXTENSION IF NOT EXISTS ltree SCHEMA extensions"},
		{
			name: "create migrator role",
			sql: fmt.Sprintf(
				"CREATE ROLE %s LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
				pgx.Identifier{migratorRole}.Sanitize(), migratorPwd,
			),
		},
		{
			name: "create app role",
			sql: fmt.Sprintf(
				"CREATE ROLE %s LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
				pgx.Identifier{appRole}.Sanitize(), appPwd,
			),
		},
		{
			name: "create service schema",
			sql: fmt.Sprintf(
				"CREATE SCHEMA %s AUTHORIZATION %s",
				pgx.Identifier{schema}.Sanitize(), pgx.Identifier{migratorRole}.Sanitize(),
			),
		},
		{
			name: "grant database connect",
			sql: fmt.Sprintf(
				"GRANT CONNECT ON DATABASE %s TO %s, %s",
				pgx.Identifier{dbName}.Sanitize(),
				pgx.Identifier{migratorRole}.Sanitize(),
				pgx.Identifier{appRole}.Sanitize(),
			),
		},
		{
			name: "revoke schema privileges from public and app",
			sql: fmt.Sprintf(
				"REVOKE ALL ON SCHEMA %s FROM PUBLIC, %s",
				pgx.Identifier{schema}.Sanitize(), pgx.Identifier{appRole}.Sanitize(),
			),
		},
		{
			name: "grant schema usage to app",
			sql: fmt.Sprintf(
				"GRANT USAGE ON SCHEMA %s TO %s",
				pgx.Identifier{schema}.Sanitize(), pgx.Identifier{appRole}.Sanitize(),
			),
		},
		{
			name: "grant default table dml privileges to app",
			sql: fmt.Sprintf(
				"ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA %s GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %s",
				pgx.Identifier{migratorRole}.Sanitize(),
				pgx.Identifier{schema}.Sanitize(),
				pgx.Identifier{appRole}.Sanitize(),
			),
		},
		{
			name: "grant default sequence privileges to app",
			sql: fmt.Sprintf(
				"ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA %s GRANT USAGE, SELECT ON SEQUENCES TO %s",
				pgx.Identifier{migratorRole}.Sanitize(),
				pgx.Identifier{schema}.Sanitize(),
				pgx.Identifier{appRole}.Sanitize(),
			),
		},
		{
			name: "grant extensions usage",
			sql: fmt.Sprintf(
				"GRANT USAGE ON SCHEMA extensions TO %s, %s",
				pgx.Identifier{migratorRole}.Sanitize(), pgx.Identifier{appRole}.Sanitize(),
			),
		},
		{
			name: "set migrator search_path",
			sql: fmt.Sprintf(
				"ALTER ROLE %s IN DATABASE %s SET search_path = %s, extensions",
				pgx.Identifier{migratorRole}.Sanitize(),
				pgx.Identifier{dbName}.Sanitize(),
				pgx.Identifier{schema}.Sanitize(),
			),
		},
		{
			name: "set app search_path",
			sql: fmt.Sprintf(
				"ALTER ROLE %s IN DATABASE %s SET search_path = %s, extensions",
				pgx.Identifier{appRole}.Sanitize(),
				pgx.Identifier{dbName}.Sanitize(),
				pgx.Identifier{schema}.Sanitize(),
			),
		},
	}
	for _, step := range steps {
		if _, err := dbConn.Exec(ctx, step.sql); err != nil {
			t.Fatalf("testkit: provision isolated database %s failed at step %q: %v", dbName, step.name, err)
		}
	}

	// 测试结束时强制断开目标库上残留连接，然后删除临时数据库与两个角色，避免污染共享容器。
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanCancel()

		conn, err := pgx.Connect(cleanCtx, f.AdminURL)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(cleanCtx) }()

		_, _ = conn.Exec(
			cleanCtx,
			"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()",
			dbName,
		)
		_, _ = conn.Exec(cleanCtx, fmt.Sprintf("DROP DATABASE IF EXISTS %s", pgx.Identifier{dbName}.Sanitize()))
		_, _ = conn.Exec(cleanCtx, fmt.Sprintf("DROP ROLE IF EXISTS %s", pgx.Identifier{appRole}.Sanitize()))
		_, _ = conn.Exec(cleanCtx, fmt.Sprintf("DROP ROLE IF EXISTS %s", pgx.Identifier{migratorRole}.Sanitize()))
	})

	return &IsolatedServiceDB{
		Database:     dbName,
		Schema:       schema,
		MigratorRole: migratorRole,
		AppRole:      appRole,
		AdminURL:     dbAdminURL,
		MigratorURL:  postgresURL(f.Host, f.Port, migratorRole, migratorPwd, dbName),
		AppURL:       postgresURL(f.Host, f.Port, appRole, appPwd, dbName),
	}
}

func postgresURL(host, port, user, password, database string) string {
	u := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     fmt.Sprintf("%s:%s", host, port),
		Path:     "/" + database,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}
