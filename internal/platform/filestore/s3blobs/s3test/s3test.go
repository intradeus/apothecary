// Package s3test gives tests a real S3 server: one throwaway RustFS
// container per test binary, started on first use and removed when the
// binary exits, however it exits (testcontainers' reaper), with a bucket of
// its own for each test. RustFS (Apache-2.0) rather than MinIO, whose
// licence the project does not take on.
//
// Tests skip unless TEST_S3 is set, so `go test ./...` needs nothing
// running; `task go:test:s3` and `task go:test` set it. Once set, a missing
// docker daemon is a failure, not a skip: a run that asked for S3 must not
// pass without it.
//
// Only tests import this: the container library must stay out of the daemon.
package s3test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Image is the S3 server the tests run on, pinned: a RustFS upgrade is a
// deliberate change.
const Image = "rustfs/rustfs:1.0.7"

// EnableVar turns the tests on.
const EnableVar = "TEST_S3"

// The server's key pair: a throwaway container's, not a secret.
const (
	AccessKey = "apothecary-test"
	SecretKey = "apothecary-test-secret"
)

var (
	startOnce sync.Once
	endpoint  string
	startErr  error
)

func start() {
	// The images are public: pull them anonymously (pgtest says why).
	if os.Getenv("DOCKER_AUTH_CONFIG") == "" {
		_ = os.Setenv("DOCKER_AUTH_CONFIG", "{}")
	}
	ctx := context.Background()
	c, err := testcontainers.Run(ctx, Image,
		testcontainers.WithEnv(map[string]string{"RUSTFS_ACCESS_KEY": AccessKey, "RUSTFS_SECRET_KEY": SecretKey}),
		testcontainers.WithExposedPorts("9000/tcp"),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/health").WithPort("9000/tcp")))
	if err != nil {
		startErr = fmt.Errorf("start %s: %w", Image, err)
		return
	}
	if endpoint, err = c.PortEndpoint(ctx, "9000/tcp", "http"); err != nil {
		startErr = err
		return
	}
	startErr = ready(ctx)
}

// ready waits until the server makes a bucket: /health answers before its
// storage does, and a loaded machine sees 503s in between.
func ready(ctx context.Context) error {
	client := client()
	deadline := time.Now().Add(time.Minute)
	for {
		_, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("s3test-ready")})
		var owned *types.BucketAlreadyOwnedByYou
		if err == nil || errors.As(err, &owned) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s never took a bucket: %w", Image, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Endpoint is the server's URL, or the test's end.
func Endpoint(t *testing.T) string {
	t.Helper()
	if os.Getenv(EnableVar) == "" {
		t.Skip(EnableVar + " not set: this test needs an S3 server, a throwaway RustFS container (task go:test:s3)")
	}
	startOnce.Do(start)
	if startErr != nil {
		t.Fatalf("s3test: %v", startErr)
	}
	return endpoint
}

// Client is an S3 client on the server, path-style, with its key pair.
func Client(t *testing.T) *s3.Client {
	t.Helper()
	Endpoint(t)
	return client()
}

func client() *s3.Client {
	return s3.New(s3.Options{
		BaseEndpoint: aws.String(endpoint), Region: "us-east-1", UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider(AccessKey, SecretKey, ""),
	})
}

// Bucket makes a new, empty bucket and returns its name. The container goes
// with the binary, so the bucket is left to it.
func Bucket(t *testing.T) string {
	t.Helper()
	client := Client(t)
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	name := "t-" + hex.EncodeToString(b)
	if _, err := client.CreateBucket(context.Background(), &s3.CreateBucketInput{Bucket: aws.String(name)}); err != nil {
		t.Fatalf("s3test: create bucket: %v", err)
	}
	return name
}
