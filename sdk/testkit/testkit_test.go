package testkit_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"

	"github.com/crane199709/saas-forge-go/sdk/testkit"
)

// TestMain 是 Go 测试包的全局入口函数：m.Run() 运行完本包所有测试后，
// 统一调用 testkit.CleanupAll() 销毁共享容器，再以原退出码结束进程。
func TestMain(m *testing.M) {
	code := m.Run()
	testkit.CleanupAll()
	os.Exit(code)
}

// TestSharedPostgresIsolationAndRestrictedRoles 验证 PostgreSQL 共享容器复用、独立建库隔离，
// 以及迁移账号/应用账号的最小权限边界（均无 SUPERUSER/BYPASSRLS，应用账号仅可 DML 不可 DDL）。
func TestSharedPostgresIsolationAndRestrictedRoles(t *testing.T) {
	// t.Parallel() 允许该用例与同包其他并行测试同时执行，缩短集成测试总耗时。
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pgA := testkit.SharedPostgres(t)
	pgB := testkit.SharedPostgres(t)
	if pgA.AdminURL != pgB.AdminURL {
		t.Fatalf("expected shared postgres container reuse, got %s vs %s", pgA.AdminURL, pgB.AdminURL)
	}

	svcA := pgA.NewIsolatedService(t, "core")
	svcB := pgB.NewIsolatedService(t, "core")
	if svcA.Database == svcB.Database {
		t.Fatalf("expected isolated databases for distinct calls, both got %s", svcA.Database)
	}

	// 校验迁移角色与应用角色均为非超级用户且不具备绕过 RLS 的权限（NOBYPASSRLS）。
	adminConn, err := pgx.Connect(ctx, svcA.AdminURL)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	defer func() { _ = adminConn.Close(ctx) }()

	for _, role := range []string{svcA.MigratorRole, svcA.AppRole} {
		var isSuper, bypassRLS bool
		err := adminConn.QueryRow(
			ctx,
			"SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = $1",
			role,
		).Scan(&isSuper, &bypassRLS)
		if err != nil {
			t.Fatalf("query pg_roles for %s: %v", role, err)
		}
		if isSuper || bypassRLS {
			t.Fatalf("role %s must not be superuser or bypassrls (super=%v, bypassrls=%v)", role, isSuper, bypassRLS)
		}
	}

	// 迁移角色可以在自己的 Schema 内使用 extensions.ltree 类型建表。
	migConn, err := pgx.Connect(ctx, svcA.MigratorURL)
	if err != nil {
		t.Fatalf("connect migrator: %v", err)
	}
	defer func() { _ = migConn.Close(ctx) }()

	_, err = migConn.Exec(ctx, `
		CREATE TABLE probe_items (
			id TEXT PRIMARY KEY,
			path ltree NOT NULL
		)
	`)
	if err != nil {
		t.Fatalf("migrator create table with ltree: %v", err)
	}

	// 运行期应用角色可以执行 INSERT/SELECT 等 DML，但禁止执行 CREATE TABLE 等 DDL。
	appConnA, err := pgx.Connect(ctx, svcA.AppURL)
	if err != nil {
		t.Fatalf("connect app A: %v", err)
	}
	defer func() { _ = appConnA.Close(ctx) }()

	if _, err := appConnA.Exec(ctx, "INSERT INTO probe_items (id, path) VALUES ('1', 'root.child')"); err != nil {
		t.Fatalf("app role insert failed: %v", err)
	}
	var gotPath string
	if err := appConnA.QueryRow(ctx, "SELECT path::text FROM probe_items WHERE id = '1'").Scan(&gotPath); err != nil {
		t.Fatalf("app role select failed: %v", err)
	}
	if gotPath != "root.child" {
		t.Fatalf("expected path root.child, got %q", gotPath)
	}
	if _, err := appConnA.Exec(ctx, "CREATE TABLE forbidden_table (id INT)"); err == nil {
		t.Fatalf("expected app role DDL to fail, but it succeeded")
	}

	// 隔离库 B 无法看到隔离库 A 创建的表。
	appConnB, err := pgx.Connect(ctx, svcB.AppURL)
	if err != nil {
		t.Fatalf("connect app B: %v", err)
	}
	defer func() { _ = appConnB.Close(ctx) }()

	var dummy string
	if err := appConnB.QueryRow(ctx, "SELECT id FROM probe_items LIMIT 1").Scan(&dummy); err == nil {
		t.Fatalf("expected isolated database B not to see probe_items from A")
	}
}

// TestSharedRedisIsolation 验证 Redis 共享容器复用以及不同测试间基于独立键前缀的数据隔离。
func TestSharedRedisIsolation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	redisA := testkit.SharedRedis(t)
	redisB := testkit.SharedRedis(t)
	if redisA.Addr != redisB.Addr {
		t.Fatalf("expected shared redis container reuse, got %s vs %s", redisA.Addr, redisB.Addr)
	}

	isoA := redisA.NewIsolatedPrefix(t)
	isoB := redisB.NewIsolatedPrefix(t)
	if isoA.Prefix == isoB.Prefix {
		t.Fatalf("expected distinct prefixes, both got %s", isoA.Prefix)
	}

	if err := isoA.Client.Set(ctx, isoA.Key("probe"), "val-a", time.Minute).Err(); err != nil {
		t.Fatalf("redis set A: %v", err)
	}
	if err := isoB.Client.Set(ctx, isoB.Key("probe"), "val-b", time.Minute).Err(); err != nil {
		t.Fatalf("redis set B: %v", err)
	}

	valA, err := isoA.Client.Get(ctx, isoA.Key("probe")).Result()
	if err != nil || valA != "val-a" {
		t.Fatalf("expected val-a, got %q (err=%v)", valA, err)
	}
	valB, err := isoB.Client.Get(ctx, isoB.Key("probe")).Result()
	if err != nil || valB != "val-b" {
		t.Fatalf("expected val-b, got %q (err=%v)", valB, err)
	}
}

// TestSharedNATSJetStreamIsolation 验证 NATS JetStream 共享容器复用以及不同测试间的独立流/主题隔离。
func TestSharedNATSJetStreamIsolation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	natsA := testkit.SharedNATS(t)
	natsB := testkit.SharedNATS(t)
	if natsA.URL != natsB.URL {
		t.Fatalf("expected shared NATS container reuse, got %s vs %s", natsA.URL, natsB.URL)
	}

	streamA := natsA.NewIsolatedStream(t, "events")
	streamB := natsB.NewIsolatedStream(t, "events")
	if streamA.StreamName == streamB.StreamName || streamA.SubjectPrefix == streamB.SubjectPrefix {
		t.Fatalf("expected isolated streams and subject prefixes")
	}

	subjectA := streamA.Subject("tenant.created")
	if _, err := streamA.JetStream.Publish(ctx, subjectA, []byte("hello-a")); err != nil {
		t.Fatalf("publish to stream A: %v", err)
	}

	msgA, err := streamA.Stream.GetMsg(ctx, 1)
	if err != nil {
		t.Fatalf("get msg from stream A: %v", err)
	}
	if string(msgA.Data) != "hello-a" {
		t.Fatalf("expected hello-a, got %q", string(msgA.Data))
	}

	infoB, err := streamB.Stream.Info(ctx)
	if err != nil {
		t.Fatalf("stream B info: %v", err)
	}
	if infoB.State.Msgs != 0 {
		t.Fatalf("expected isolated stream B to have 0 messages, got %d", infoB.State.Msgs)
	}
}

// TestSharedS3Isolation 验证兼容 S3 共享容器复用以及不同测试间的独立存储桶隔离。
func TestSharedS3Isolation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	s3A := testkit.SharedS3(t)
	s3B := testkit.SharedS3(t)
	if s3A.Endpoint != s3B.Endpoint {
		t.Fatalf("expected shared S3 container reuse, got %s vs %s", s3A.Endpoint, s3B.Endpoint)
	}

	bucketA := s3A.NewIsolatedBucket(t)
	bucketB := s3B.NewIsolatedBucket(t)
	if bucketA.Bucket == bucketB.Bucket {
		t.Fatalf("expected distinct isolated buckets, both got %s", bucketA.Bucket)
	}

	if _, err := bucketA.Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucketA.Bucket),
		Key:    aws.String("probe.txt"),
		Body:   bytes.NewReader([]byte("s3-ok")),
	}); err != nil {
		t.Fatalf("put object in bucket A: %v", err)
	}

	out, err := bucketA.Client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucketA.Bucket),
		Key:    aws.String("probe.txt"),
	})
	if err != nil {
		t.Fatalf("get object from bucket A: %v", err)
	}
	defer func() { _ = out.Body.Close() }()
	data, err := io.ReadAll(out.Body)
	if err != nil {
		t.Fatalf("read object body: %v", err)
	}
	if string(data) != "s3-ok" {
		t.Fatalf("expected s3-ok, got %q", string(data))
	}

	if _, err := bucketB.Client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucketB.Bucket),
		Key:    aws.String("probe.txt"),
	}); err == nil {
		t.Fatalf("expected isolated bucket B not to contain probe.txt from bucket A")
	}
}
