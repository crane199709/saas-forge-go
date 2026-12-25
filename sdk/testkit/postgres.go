package testkit

import (
	"context"
	"fmt"
	"net/url"
	"sync"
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

// PostgresFixture holds connection metadata for the process-shared PostgreSQL
// 17 container.
type PostgresFixture struct {
	Host     string
	Port     string
	AdminURL string
}

// IsolatedServiceDB describes a dedicated per-test PostgreSQL database and
// schema provisioned with restricted migrator and runtime application roles
// (both NOSUPERUSER and NOBYPASSRLS).
type IsolatedServiceDB struct {
	Database     string
	Schema       string
	MigratorRole string
	AppRole      string
	AdminURL     string
	MigratorURL  string
	AppURL       string
}

var (
	pgOnce    sync.Once
	pgFixture *PostgresFixture
	pgErr     error
)

// SharedPostgres returns the process-shared PostgreSQL 17 container fixture,
// starting it lazily on first use.
func SharedPostgres(t testing.TB) *PostgresFixture {
	t.Helper()
	pgOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), containerStartupTimeout)
		defer cancel()

		req := testcontainers.ContainerRequest{
			Image:        postgresImage,
			ExposedPorts: []string{"5432/tcp"},
			Env: map[string]string{
				"POSTGRES_USER":     postgresAdminUsr,
				"POSTGRES_PASSWORD": postgresAdminPwd,
				"POSTGRES_DB":       postgresAdminDB,
			},
			WaitingFor: wait.ForAll(
				wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
				wait.ForListeningPort("5432/tcp"),
			).WithDeadline(containerStartupTimeout),
		}
		container, err := StartContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: req,
			Started:          true,
		})
		if err != nil {
			pgErr = fmt.Errorf("start postgres container: %w", err)
			return
		}
		registerContainer(container)

		host, err := container.Host(ctx)
		if err != nil {
			pgErr = fmt.Errorf("postgres host: %w", err)
			return
		}
		mappedPort, err := container.MappedPort(ctx, "5432/tcp")
		if err != nil {
			pgErr = fmt.Errorf("postgres port: %w", err)
			return
		}
		pgFixture = &PostgresFixture{
			Host:     host,
			Port:     mappedPort.Port(),
			AdminURL: postgresURL(host, mappedPort.Port(), postgresAdminUsr, postgresAdminPwd, postgresAdminDB),
		}
	})
	if pgErr != nil {
		t.Fatalf("testkit: %v", pgErr)
	}
	return pgFixture
}

// NewIsolatedService creates an isolated database inside the shared PostgreSQL
// container with the target service schema, extensions.ltree, and separate
// restricted migrator and application login roles. All resources are dropped
// automatically when the test finishes.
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

	if _, err := adminConn.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s", pgx.Identifier{dbName}.Sanitize())); err != nil {
		t.Fatalf("testkit: create isolated database %s: %v", dbName, err)
	}

	dbAdminURL := postgresURL(f.Host, f.Port, postgresAdminUsr, postgresAdminPwd, dbName)
	dbConn, err := pgx.Connect(ctx, dbAdminURL)
	if err != nil {
		t.Fatalf("testkit: connect isolated database %s: %v", dbName, err)
	}
	defer func() { _ = dbConn.Close(ctx) }()

	setupStmts := []string{
		"REVOKE CREATE ON SCHEMA public FROM PUBLIC",
		fmt.Sprintf("REVOKE ALL ON DATABASE %s FROM PUBLIC", pgx.Identifier{dbName}.Sanitize()),
		"CREATE SCHEMA IF NOT EXISTS extensions",
		"CREATE EXTENSION IF NOT EXISTS ltree SCHEMA extensions",
		fmt.Sprintf(
			"CREATE ROLE %s LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
			pgx.Identifier{migratorRole}.Sanitize(), migratorPwd,
		),
		fmt.Sprintf(
			"CREATE ROLE %s LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS",
			pgx.Identifier{appRole}.Sanitize(), appPwd,
		),
		fmt.Sprintf(
			"CREATE SCHEMA %s AUTHORIZATION %s",
			pgx.Identifier{schema}.Sanitize(), pgx.Identifier{migratorRole}.Sanitize(),
		),
		fmt.Sprintf(
			"GRANT CONNECT ON DATABASE %s TO %s, %s",
			pgx.Identifier{dbName}.Sanitize(),
			pgx.Identifier{migratorRole}.Sanitize(),
			pgx.Identifier{appRole}.Sanitize(),
		),
		fmt.Sprintf(
			"REVOKE ALL ON SCHEMA %s FROM PUBLIC, %s",
			pgx.Identifier{schema}.Sanitize(), pgx.Identifier{appRole}.Sanitize(),
		),
		fmt.Sprintf(
			"GRANT USAGE ON SCHEMA %s TO %s",
			pgx.Identifier{schema}.Sanitize(), pgx.Identifier{appRole}.Sanitize(),
		),
		fmt.Sprintf(
			"ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA %s GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %s",
			pgx.Identifier{migratorRole}.Sanitize(),
			pgx.Identifier{schema}.Sanitize(),
			pgx.Identifier{appRole}.Sanitize(),
		),
		fmt.Sprintf(
			"ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA %s GRANT USAGE, SELECT ON SEQUENCES TO %s",
			pgx.Identifier{migratorRole}.Sanitize(),
			pgx.Identifier{schema}.Sanitize(),
			pgx.Identifier{appRole}.Sanitize(),
		),
		fmt.Sprintf(
			"GRANT USAGE ON SCHEMA extensions TO %s, %s",
			pgx.Identifier{migratorRole}.Sanitize(), pgx.Identifier{appRole}.Sanitize(),
		),
		fmt.Sprintf(
			"ALTER ROLE %s IN DATABASE %s SET search_path = %s, extensions",
			pgx.Identifier{migratorRole}.Sanitize(),
			pgx.Identifier{dbName}.Sanitize(),
			pgx.Identifier{schema}.Sanitize(),
		),
		fmt.Sprintf(
			"ALTER ROLE %s IN DATABASE %s SET search_path = %s, extensions",
			pgx.Identifier{appRole}.Sanitize(),
			pgx.Identifier{dbName}.Sanitize(),
			pgx.Identifier{schema}.Sanitize(),
		),
	}
	for _, stmt := range setupStmts {
		if _, err := dbConn.Exec(ctx, stmt); err != nil {
			t.Fatalf("testkit: provision isolated database %s failed on %q: %v", dbName, stmt, err)
		}
	}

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
