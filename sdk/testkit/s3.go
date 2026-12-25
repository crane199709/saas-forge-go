package testkit

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	s3Image     = "pgsty/silo:RELEASE.2026-10-18T00-00-00Z"
	s3AccessKey = "forge"
	s3SecretKey = "forge-local-secret"
	s3Region    = "us-east-1"
)

// S3Fixture holds connection metadata for the process-shared S3-compatible
// storage container.
type S3Fixture struct {
	Endpoint  string
	Region    string
	AccessKey string
	SecretKey string
}

// IsolatedBucket represents a dedicated S3 bucket provisioned for a single test.
type IsolatedBucket struct {
	S3Fixture
	Bucket string
	Client *s3.Client
}

var sharedS3 sharedFixture[S3Fixture]

// SharedS3 returns the process-shared S3-compatible container fixture, starting
// it lazily on first use.
func SharedS3(t testing.TB) *S3Fixture {
	t.Helper()
	return sharedS3.get(t, func(ctx context.Context) (*S3Fixture, error) {
		req := testcontainers.ContainerRequest{
			Image:        s3Image,
			ExposedPorts: []string{"9000/tcp"},
			Cmd:          []string{"silo", "server", "/data"},
			Env: map[string]string{
				"MINIO_ROOT_USER":     s3AccessKey,
				"MINIO_ROOT_PASSWORD": s3SecretKey,
			},
			WaitingFor: wait.ForAll(
				wait.ForHTTP("/minio/health/live").WithPort("9000/tcp"),
				wait.ForListeningPort("9000/tcp"),
			).WithDeadline(containerStartupTimeout),
		}
		host, port, err := startAndResolvePort(ctx, "s3", req, "9000/tcp")
		if err != nil {
			return nil, err
		}
		return &S3Fixture{
			Endpoint:  fmt.Sprintf("http://%s:%s", host, port),
			Region:    s3Region,
			AccessKey: s3AccessKey,
			SecretKey: s3SecretKey,
		}, nil
	})
}

// NewIsolatedBucket creates a unique S3 bucket for the test and deletes all of
// its objects and the bucket itself on cleanup.
func (f *S3Fixture) NewIsolatedBucket(t testing.TB) *IsolatedBucket {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	awsCfg, err := config.LoadDefaultConfig(
		ctx,
		config.WithRegion(f.Region),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(f.AccessKey, f.SecretKey, "")),
	)
	if err != nil {
		t.Fatalf("testkit: load aws config: %v", err)
	}

	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(f.Endpoint)
		o.UsePathStyle = true
	})

	bucket := "forge-test-" + randomHex(6)
	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{
		Bucket: aws.String(bucket),
	}); err != nil {
		t.Fatalf("testkit: create bucket %s: %v", bucket, err)
	}

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanCancel()

		paginator := s3.NewListObjectsV2Paginator(client, &s3.ListObjectsV2Input{
			Bucket: aws.String(bucket),
		})
		for paginator.HasMorePages() {
			page, err := paginator.NextPage(cleanCtx)
			if err != nil {
				break
			}
			for _, obj := range page.Contents {
				_, _ = client.DeleteObject(cleanCtx, &s3.DeleteObjectInput{
					Bucket: aws.String(bucket),
					Key:    obj.Key,
				})
			}
		}
		_, _ = client.DeleteBucket(cleanCtx, &s3.DeleteBucketInput{
			Bucket: aws.String(bucket),
		})
	})

	return &IsolatedBucket{
		S3Fixture: *f,
		Bucket:    bucket,
		Client:    client,
	}
}
