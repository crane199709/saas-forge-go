package testkit

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const natsImage = "nats:2.11-alpine"

// NATSFixture 保存进程内共享的 NATS JetStream 容器连接信息。
type NATSFixture struct {
	URL string
}

// IsolatedStream 表示为单个测试用例分配的独立 JetStream 流（Stream）与主题前缀（Subject Prefix）。
type IsolatedStream struct {
	URL           string
	StreamName    string
	SubjectPrefix string
	Conn          *nats.Conn
	JetStream     jetstream.JetStream
	Stream        jetstream.Stream
}

// Subject 在当前测试的隔离主题前缀下拼接完整的 NATS 主题名（如 "test.events.a1b2.tenant.created"）。
func (s *IsolatedStream) Subject(suffix string) string {
	return s.SubjectPrefix + "." + strings.TrimPrefix(suffix, ".")
}

var sharedNATS sharedFixture[NATSFixture]

// SharedNATS 返回进程内共享的 NATS JetStream 容器夹具；首次调用时懒启动（启用 -js 与 8222 监控端口）。
func SharedNATS(t testing.TB) *NATSFixture {
	t.Helper()
	return sharedNATS.get(t, func(ctx context.Context) (*NATSFixture, error) {
		req := testcontainers.ContainerRequest{
			Image:        natsImage,
			ExposedPorts: []string{"4222/tcp", "8222/tcp"},
			Cmd:          []string{"-js", "-m", "8222"},
			WaitingFor: wait.ForAll(
				wait.ForHTTP("/healthz").WithPort("8222/tcp"),
				wait.ForListeningPort("4222/tcp"),
			).WithDeadline(containerStartupTimeout),
		}
		host, port, err := startAndResolvePort(ctx, "nats", req, "4222/tcp")
		if err != nil {
			return nil, err
		}
		return &NATSFixture{
			URL: fmt.Sprintf("nats://%s:%s", host, port),
		}, nil
	})
}

// NewIsolatedStream 为单个测试用例创建独立的内存模式 JetStream 流和主题命名空间，
// 并通过 t.Cleanup 注册自动回收回调，在测试结束后删除流并关闭连接。
func (f *NATSFixture) NewIsolatedStream(t testing.TB, baseName string) *IsolatedStream {
	t.Helper()
	cleanBase := sanitizeIdentifier(baseName)
	suffix := randomHex(4)
	streamName := strings.ToUpper(fmt.Sprintf("TEST_%s_%s", cleanBase, suffix))
	subjectPrefix := fmt.Sprintf("test.%s.%s", cleanBase, suffix)

	nc, err := nats.Connect(f.URL, nats.Timeout(10*time.Second))
	if err != nil {
		t.Fatalf("testkit: connect nats %s: %v", f.URL, err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		t.Fatalf("testkit: init jetstream: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// NATS 主题通配符 ".>" 匹配该前缀下的任意多级子主题。
	stream, err := js.CreateStream(ctx, jetstream.StreamConfig{
		Name:     streamName,
		Subjects: []string{subjectPrefix + ".>"},
		Storage:  jetstream.MemoryStorage,
	})
	if err != nil {
		nc.Close()
		t.Fatalf("testkit: create jetstream stream %s: %v", streamName, err)
	}

	// t.Cleanup 会在该测试及其全部子测试完成后自动执行，无论测试通过还是失败。
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_ = js.DeleteStream(cleanCtx, streamName)
		nc.Close()
	})

	return &IsolatedStream{
		URL:           f.URL,
		StreamName:    streamName,
		SubjectPrefix: subjectPrefix,
		Conn:          nc,
		JetStream:     js,
		Stream:        stream,
	}
}
