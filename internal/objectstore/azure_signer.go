package objectstore

import (
	"context"
	"net/http"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/service"
)

// gocloud can't sign Azure user delegation SAS (plan finding 4), so the
// Azure signer uses the SDK directly: a user delegation key from the
// service's own identity, cached, and a SAS for one blob signed with it.

const (
	// delegationKeyLifetime is how long a fetched user delegation key is
	// valid. Azure allows up to 7 days.
	delegationKeyLifetime = time.Hour
	// clockSkew backdates SAS and key start times, so a store whose clock
	// runs slightly behind still accepts them.
	clockSkew = 5 * time.Minute
)

// delegationKeySource fetches user delegation keys. *service.Client is one;
// unit tests use a fake.
type delegationKeySource interface {
	GetUserDelegationCredential(ctx context.Context, info service.KeyInfo, o *service.GetUserDelegationCredentialOptions) (*service.UserDelegationCredential, error)
}

// delegationKeyCache holds one user delegation key and fetches a new one
// before a SAS signed with it could outlive it.
type delegationKeyCache struct {
	source delegationKeySource
	now    func() time.Time

	mu      sync.Mutex
	cred    *service.UserDelegationCredential
	expires time.Time
}

// get returns a key valid for at least lifetime more.
func (c *delegationKeyCache) get(ctx context.Context, lifetime time.Duration) (*service.UserDelegationCredential, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.cred != nil && now.Add(lifetime+clockSkew).Before(c.expires) {
		return c.cred, nil
	}
	expires := now.Add(delegationKeyLifetime).UTC()
	cred, err := c.source.GetUserDelegationCredential(ctx, service.KeyInfo{
		Start:  to.Ptr(now.Add(-clockSkew).UTC().Format(sas.TimeFormat)),
		Expiry: to.Ptr(expires.Format(sas.TimeFormat)),
	}, nil)
	if err != nil {
		return nil, wrapError(connect.CodeInternal, err, "azure: get user delegation key")
	}
	c.cred, c.expires = cred, expires
	return cred, nil
}

// azureSigner signs user delegation SAS URLs for one container.
type azureSigner struct {
	container     *container.Client
	containerName string
	keys          *delegationKeyCache
	protocol      sas.Protocol
}

func (s *azureSigner) signPut(ctx context.Context, key string, p putParams) (SignedRequest, error) {
	// A SAS can't bind the size or checksum; record checks both.
	u, err := s.sign(ctx, key, sas.BlobPermissions{Create: true, Write: true}, p.lifetime, "")
	if err != nil {
		return SignedRequest{}, err
	}
	return SignedRequest{URL: u, Method: http.MethodPut, Headers: map[string]string{
		"x-ms-blob-type": "BlockBlob",
		"Content-Type":   p.contentType,
	}}, nil
}

func (s *azureSigner) signGet(ctx context.Context, key string, p getParams) (SignedRequest, error) {
	var disposition string
	if p.fileName != "" {
		disposition = contentDisposition(p.fileName)
	}
	u, err := s.sign(ctx, key, sas.BlobPermissions{Read: true}, p.lifetime, disposition)
	if err != nil {
		return SignedRequest{}, err
	}
	return SignedRequest{URL: u, Method: http.MethodGet, Headers: map[string]string{}}, nil
}

func (s *azureSigner) sign(ctx context.Context, key string, perms sas.BlobPermissions, lifetime time.Duration, disposition string) (string, error) {
	cred, err := s.keys.get(ctx, lifetime)
	if err != nil {
		return "", err
	}
	now := s.keys.now()
	qp, err := sas.BlobSignatureValues{
		Protocol:           s.protocol,
		StartTime:          now.Add(-clockSkew).UTC(),
		ExpiryTime:         now.Add(lifetime).UTC(),
		Permissions:        perms.String(),
		ContainerName:      s.containerName,
		BlobName:           key,
		ContentDisposition: disposition,
	}.SignWithUserDelegation(cred)
	if err != nil {
		return "", wrapError(connect.CodeInternal, err, "azure: sign SAS for %s", key)
	}
	return s.container.NewBlobClient(key).URL() + "?" + qp.Encode(), nil
}

func (*azureSigner) readIfMatch(etag string) func(func(any) bool) error {
	return func(as func(any) bool) error {
		var o *blob.DownloadStreamOptions
		if !as(&o) {
			return newError(connect.CodeInternal, "azure: BeforeRead got no DownloadStreamOptions")
		}
		o.AccessConditions = &blob.AccessConditions{
			ModifiedAccessConditions: &blob.ModifiedAccessConditions{IfMatch: to.Ptr(azcore.ETag(etag))},
		}
		return nil
	}
}

func (*azureSigner) copyIfMatch(etag string) func(func(any) bool) error {
	return func(as func(any) bool) error {
		var o *blob.StartCopyFromURLOptions
		if !as(&o) {
			return newError(connect.CodeInternal, "azure: BeforeCopy got no StartCopyFromURLOptions")
		}
		o.SourceModifiedAccessConditions = &blob.SourceModifiedAccessConditions{SourceIfMatch: to.Ptr(azcore.ETag(etag))}
		return nil
	}
}
