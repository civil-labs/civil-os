package objectstore

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/service"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gocloud.dev/blob"
	"gocloud.dev/blob/azureblob"
	_ "gocloud.dev/blob/s3blob" // s3:// URLs

	"github.com/civil-labs/civil-os/internal/envconfig"
)

// bucket is one opened bucket and the signer for its host.
type bucket struct {
	blob   *blob.Bucket
	signer signer
}

// openOptions are for tests: production opens with none.
type openOptions struct {
	// httpClient, if set, carries every Azure request.
	httpClient *http.Client
	// azureCredential, if set, replaces DefaultAzureCredential.
	azureCredential azcore.TokenCredential
	// now, if set, replaces time.Now.
	now func() time.Time
}

// openBucket opens a bucket URL with no path and picks its signer. Only S3
// (and S3-compatible) and Azure buckets can be signed; any other scheme is
// refused.
func openBucket(ctx context.Context, rawURL string, o openOptions) (*bucket, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse bucket URL: %w", err)
	}
	if u.Scheme != "s3" && u.Scheme != "azblob" {
		return nil, fmt.Errorf("unsupported bucket URL scheme %q: object storage signs only s3:// and azblob:// buckets", u.Scheme)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, fmt.Errorf("bucket URL %s://%s has a path; give the bucket only", u.Scheme, u.Host)
	}
	switch u.Scheme {
	case "s3":
		b, err := blob.OpenBucket(ctx, rawURL)
		if err != nil {
			return nil, err
		}
		var client *s3.Client
		if !b.As(&client) {
			b.Close()
			return nil, errors.New("s3 bucket opened without an AWS SDK v2 client")
		}
		return &bucket{blob: b, signer: s3Signer{bucket: b}}, nil
	default: // azblob
		return openAzure(ctx, u, o)
	}
}

// openAzure opens an azblob://<container> URL. The service URL is built as
// gocloud builds it, from AZURE_STORAGE_ACCOUNT, AZURE_STORAGE_DOMAIN and
// AZURE_STORAGE_PROTOCOL, or the URL's storage_account, domain and protocol
// parameters. It must be production-style (<account>.<domain>), because
// the SDK signs for the account named by the host's first label; the local
// emulator's path-style form is refused. Credentials are always the
// service's own identity (DefaultAzureCredential): no account keys.
func openAzure(ctx context.Context, u *url.URL, o openOptions) (*bucket, error) {
	opts := azureblob.ServiceURLOptions{
		AccountName:   os.Getenv("AZURE_STORAGE_ACCOUNT"),
		StorageDomain: os.Getenv("AZURE_STORAGE_DOMAIN"),
		Protocol:      os.Getenv("AZURE_STORAGE_PROTOCOL"),
	}
	for param, values := range u.Query() {
		if len(values) > 1 {
			return nil, fmt.Errorf("azblob URL: %s given more than once", param)
		}
		switch v := values[0]; param {
		case "storage_account":
			opts.AccountName = v
		case "domain":
			opts.StorageDomain = v
		case "protocol":
			opts.Protocol = v
		default:
			return nil, fmt.Errorf("azblob URL: unsupported parameter %q", param)
		}
	}
	if strings.HasPrefix(opts.StorageDomain, "localhost") || strings.HasPrefix(opts.StorageDomain, "127.0.0.1") {
		return nil, fmt.Errorf("azblob URL: domain %q makes a path-style service URL, which can't sign user delegation SAS; use a host such as <account>.blob.localhost", opts.StorageDomain)
	}
	serviceURL, err := azureblob.NewServiceURL(&opts)
	if err != nil {
		return nil, err
	}
	cred := o.azureCredential
	if cred == nil {
		if cred, err = azidentity.NewDefaultAzureCredential(nil); err != nil {
			return nil, fmt.Errorf("azure credential: %w", err)
		}
	}
	var clientOpts service.ClientOptions
	if o.httpClient != nil {
		clientOpts.Transport = o.httpClient
	}
	svc, err := service.NewClient(string(serviceURL)+"/", cred, &clientOpts)
	if err != nil {
		return nil, err
	}
	name := u.Host
	cc := svc.NewContainerClient(name)
	b, err := azureblob.OpenBucket(ctx, cc, nil)
	if err != nil {
		return nil, err
	}
	now := o.now
	if now == nil {
		now = time.Now
	}
	protocol := sas.ProtocolHTTPS
	if opts.Protocol == "http" {
		protocol = sas.ProtocolHTTPSandHTTP
	}
	return &bucket{blob: b, signer: &azureSigner{
		container:     cc,
		containerName: name,
		keys:          &delegationKeyCache{source: svc, now: now},
		protocol:      protocol,
	}}, nil
}

// Store gives a service's modules their purposes' buckets. Open it once at
// startup with OpenAll.
type Store struct {
	registry *Registry
	buckets  map[string]*bucket // by Purpose.String()
	now      func() time.Time
}

// OpenAll opens the bucket of every registered purpose for a service, from
// CIVIL_OS_<SERVICE>_<MODULE>_<PURPOSE>_BUCKET_URL. It returns one error
// naming every missing setting, or every setting whose bucket can't be
// opened, so a misconfigured service refuses to start and says why.
// Purposes sharing a URL share one opened bucket.
func OpenAll(ctx context.Context, env envconfig.Env, service string, r *Registry) (*Store, error) {
	return openAll(ctx, env, service, r, openOptions{})
}

func openAll(ctx context.Context, env envconfig.Env, service string, r *Registry, o openOptions) (*Store, error) {
	purposes := r.Purposes()
	urls, err := bucketURLs(env, service, purposes)
	if err != nil {
		return nil, err
	}
	now := o.now
	if now == nil {
		now = time.Now
	}
	s := &Store{registry: r, buckets: make(map[string]*bucket, len(purposes)), now: now}
	opened := make(map[string]*bucket)
	var failed []string
	for _, p := range purposes {
		raw := urls[p.String()]
		b, ok := opened[raw]
		if !ok {
			if b, err = openBucket(ctx, raw, o); err != nil {
				failed = append(failed, fmt.Sprintf("%s: %v", SettingName(service, p), err))
				continue
			}
			opened[raw] = b
		}
		s.buckets[p.String()] = b
	}
	if len(failed) > 0 {
		s.Close()
		return nil, fmt.Errorf("can't open bucket URL settings: %s", strings.Join(failed, "; "))
	}
	return s, nil
}

// Close closes every opened bucket.
func (s *Store) Close() error {
	seen := make(map[*bucket]bool)
	var errs []error
	for _, b := range s.buckets {
		if !seen[b] {
			seen[b] = true
			errs = append(errs, b.blob.Close())
		}
	}
	return errors.Join(errs...)
}
