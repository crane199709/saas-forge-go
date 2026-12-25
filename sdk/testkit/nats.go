package testkit

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const natsImage = "nats:2.11-alpine"

// NATSFixture holds connection metadata for the process-shared NATS JetStream
// container.
type NATSFixture struct {
	URL string
}

// IsolatedStream represents a dedicated JetStream stream and subject prefix for
// a single test case.
type IsolatedStream struct {
	URL           string
	StreamName    string
	SubjectPrefix string
	Conn          *nats.Conn
	JetStream     jetstream.JetStream
	Stream        jetstream.Stream
}

// Subject builds a full NATS subject under the test's isolated subject prefix.
func (s *IsolatedStream) Subject(suffix string) string {
	return s.SubjectPrefix + "." + strings.TrimPrefix(suffix, ".")
}

var (
	natsOnce    sync.Once
	natsFixture *NATSFixture
	natsErr     error
)

// SharedNATS returns the process-shared NATS JetStream container fixture,
// starting it lazily on first use.
func SharedNATS(t testing.TB) *NATSFixture {
	t.Helper()
	natsOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), containerStartupTimeout)
		defer cancel()

		req := testcontainers.ContainerRequest{
			Image:        natsImage,
			ExposedPorts: []string{"4222/tcp", "8222/tcp"},
			Cmd:          []string{"-js", "-m", "8222"},
			WaitingFor: wait.ForAll(
				wait.ForHTTP("/healthz").WithPort("8222/tcp"),
				wait.ForListeningPort("4222/tcp"),
			).WithDeadline(containerStartupTimeout),
		}
		container, err := StartContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: req,
			Started:          true,
		})
		if err != nil {
			natsErr = fmt.Errorf("start nats container: %w", err)
			return
		}
		registerContainer(container)

		host, err := container.Host(ctx)
		if err != nil {
			natsErr = fmt.Errorf("nats host: %w", err)
			return
		}
		mappedPort, err := container.MappedPort(ctx, "4222/tcp")
		if err != nil {
			natsErr = fmt.Errorf("nats port: %w", err)
			return
		}
		natsFixture = &NATSFixture{
			URL: fmt.Sprintf("nats://%s:%s", host, mappedPort.Port()),
		}
	})
	if natsErr != nil {
		t.Fatalf("testkit: %v", natsErr)
	}
	return natsFixture
}

// NewIsolatedStream creates a dedicated JetStream stream and subject namespace
// for the test, deleting the stream and closing the connection on cleanup.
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

	stream, err := js.CreateStream(ctx, jetstream.StreamConfig{
		Name:     streamName,
		Subjects: []string{subjectPrefix + ".>"},
		Storage:  jetstream.MemoryStorage,
	})
	if err != nil {
		nc.Close()
		t.Fatalf("testkit: create jetstream stream %s: %v", streamName, err)
	}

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
