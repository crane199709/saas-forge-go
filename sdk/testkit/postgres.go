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

var sharedPG sharedFixture[PostgresFixture]

// SharedPostgres returns the process-shared PostgreSQL 17 container fixture,
// starting it lazily on first use.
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

// NewIsolatedService creates an isolated database inside the shared PostgreSQL
// container with the target service schema, extensions.ltree, and separate
// restricted migrator and application login roles. All resources are dropped
// automatically when the test finishes.
//
// Keep the privilege model aligned with deploy/postgres/init/lib/provision-service.sql.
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
