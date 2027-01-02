package testutil

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// SeaweedFSImage is the SeaweedFS image used by tests and compose.yaml.
const SeaweedFSImage = "chrislusf/seaweedfs:4.57@sha256:ac75168c58bd25cb9a01ae7e41647373c53a20894ed5696f3aa2d17f12a29e6f"

// Throwaway S3 credentials for the test container. Signatures are checked
// only when the store has at least one identity, so tests always use one.
const (
	SeaweedFSAccessKey = "civil-os-test"
	SeaweedFSSecretKey = "civil-os-test-secret"
	SeaweedFSRegion    = "us-east-1"
)

const seaweedFSConfig = `{"identities":[{"name":"test","credentials":[{"accessKey":"` +
	SeaweedFSAccessKey + `","secretKey":"` + SeaweedFSSecretKey +
	`"}],"actions":["Admin","Read","Write","List","Tagging"]}]}`

// SeaweedFS is a running SeaweedFS S3 gateway.
type SeaweedFS struct {
	// Endpoint is the S3 endpoint as the test process reaches it,
	// e.g. http://127.0.0.1:32768.
	Endpoint string
}

var (
	seaweedOnce sync.Once
	seaweed     SeaweedFS
	seaweedErr  error
)

// StartSeaweedFS starts one SeaweedFS container per test binary.
// Testcontainers' reaper removes it when the process exits.
func StartSeaweedFS(t testing.TB) SeaweedFS {
	t.Helper()
	seaweedOnce.Do(func() {
		ctx := context.Background()
		c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
			ContainerRequest: testcontainers.ContainerRequest{
				Image: SeaweedFSImage,
				// Each bucket takes several volumes, and each test a bucket. The
				// image's limit depends on the free disk, and CI runs out of it.
				Cmd: []string{"server", "-dir=/data", "-volume.max=10000", "-s3", "-s3.port=8333",
					"-s3.config=/etc/seaweedfs/s3.json"},
				ExposedPorts: []string{"8333/tcp"},
				Files: []testcontainers.ContainerFile{{
					Reader:            strings.NewReader(seaweedFSConfig),
					ContainerFilePath: "/etc/seaweedfs/s3.json",
					FileMode:          0o644,
				}},
				WaitingFor: wait.ForHTTP("/healthz").WithPort("8333/tcp").
					WithStartupTimeout(2 * time.Minute),
			},
			Started: true,
		})
		if err != nil {
			seaweedErr = fmt.Errorf("start %s: %w", SeaweedFSImage, err)
			return
		}
		host, err := c.Host(ctx)
		if err != nil {
			seaweedErr = err
			return
		}
		port, err := c.MappedPort(ctx, "8333/tcp")
		if err != nil {
			seaweedErr = err
			return
		}
		seaweed = SeaweedFS{Endpoint: fmt.Sprintf("http://%s:%d", host, port.Num())}
	})
	if seaweedErr != nil {
		t.Fatalf("seaweedfs test container: %v", seaweedErr)
	}
	return seaweed
}

// Client returns an S3 client with the container's admin credentials, for
// test setup such as creating buckets.
func (s SeaweedFS) Client() *s3.Client {
	return s3.New(s3.Options{
		Region:       SeaweedFSRegion,
		BaseEndpoint: aws.String(s.Endpoint),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider(SeaweedFSAccessKey, SeaweedFSSecretKey, ""),
		// The SDK's default CRC32 would add headers presigned URLs can't carry.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
	})
}

// NewBucket creates a bucket named for the test and returns its name.
func (s SeaweedFS) NewBucket(t testing.TB) string {
	t.Helper()
	name := strings.ReplaceAll(newName(t), "_", "-")
	if len(name) > 63 {
		name = strings.TrimRight(name[:63], "-")
	}
	if _, err := s.Client().CreateBucket(context.Background(), &s3.CreateBucketInput{Bucket: aws.String(name)}); err != nil {
		t.Fatalf("create bucket %s: %v", name, err)
	}
	return name
}

// BucketURL returns a gocloud.dev s3:// bucket URL for the bucket, in the
// form deployments use. The credentials come from AWS_ACCESS_KEY_ID and
// AWS_SECRET_ACCESS_KEY; SetSeaweedFSCredentials sets them for a test.
func (s SeaweedFS) BucketURL(bucket string) string {
	return "s3://" + bucket + "?endpoint=" + s.Endpoint + "&region=" + SeaweedFSRegion +
		"&use_path_style=true&request_checksum_calculation=when_required"
}

// SetSeaweedFSCredentials sets the AWS credential variables gocloud's
// default chain reads, for the duration of the test.
func SetSeaweedFSCredentials(t testing.TB) {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", SeaweedFSAccessKey)
	t.Setenv("AWS_SECRET_ACCESS_KEY", SeaweedFSSecretKey)
	// Keep a developer's own AWS config out of the tests.
	t.Setenv("AWS_CONFIG_FILE", "/dev/null")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "/dev/null")
	t.Setenv("AWS_PROFILE", "")
}
