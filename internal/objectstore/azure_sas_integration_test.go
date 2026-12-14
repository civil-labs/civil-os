//go:build integration

package objectstore

// Step 2.2 of docs/archive/object-storage/plan.md: whether Azurite issues user
// delegation keys and honours a user delegation SAS signed with one. Kept as
// a test so the Azure path is exercised without an Azure account.
//
// The Azure SDK takes the account name it signs for from the first label of
// the service URL's host, so the URL must be production-style
// (<account>.blob.<domain>). testutil.StartAzurite's URL is.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/service"

	"github.com/civil-labs/civil-os/internal/testutil"
)

func TestAzureUserDelegationSAS(t *testing.T) {
	az := testutil.StartAzurite(t)
	ctx := context.Background()
	svc, err := service.NewClient(az.ServiceURL, az.Credential, &service.ClientOptions{
		ClientOptions: azcore.ClientOptions{Transport: az.HTTPClient},
	})
	if err != nil {
		t.Fatal(err)
	}
	const container = "sas-spike"
	if _, err := svc.NewContainerClient(container).Create(ctx, nil); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	cred, err := svc.GetUserDelegationCredential(ctx, service.KeyInfo{
		Start:  to.Ptr(now.Add(-time.Minute).Format(sas.TimeFormat)),
		Expiry: to.Ptr(now.Add(time.Hour).Format(sas.TimeFormat)),
	}, nil)
	if err != nil {
		t.Fatalf("get user delegation key: %v", err)
	}

	sign := func(t *testing.T, blobName string, perms sas.BlobPermissions, expiry time.Time) string {
		t.Helper()
		qp, err := sas.BlobSignatureValues{
			Protocol:      sas.ProtocolHTTPS,
			StartTime:     now.Add(-time.Minute),
			ExpiryTime:    expiry,
			Permissions:   perms.String(),
			ContainerName: container,
			BlobName:      blobName,
		}.SignWithUserDelegation(cred)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSuffix(az.ServiceURL, "/") + "/" + container + "/" + blobName + "?" + qp.Encode()
	}
	put := func(t *testing.T, url string, body []byte) int {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("x-ms-blob-type", "BlockBlob")
		req.Header.Set("Content-Type", "text/plain")
		res, err := az.HTTPClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		msg, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode >= 300 {
			t.Logf("PUT %d: %s", res.StatusCode, msg)
		}
		return res.StatusCode
	}
	body := []byte("synthetic upload body for the SAS spike")
	createWrite := sas.BlobPermissions{Create: true, Write: true}

	t.Run("upload through the SAS", func(t *testing.T) {
		if got := put(t, sign(t, "pending/a", createWrite, now.Add(15*time.Minute)), body); got != http.StatusCreated {
			t.Fatalf("status %d, want 201", got)
		}
		dl, err := svc.NewContainerClient(container).NewBlobClient("pending/a").DownloadStream(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(dl.Body)
		dl.Body.Close()
		if !bytes.Equal(got, body) {
			t.Errorf("stored %q", got)
		}
	})

	t.Run("SAS is for one blob", func(t *testing.T) {
		u := sign(t, "pending/b", createWrite, now.Add(15*time.Minute))
		u = strings.Replace(u, "/pending/b?", "/pending/c?", 1)
		if got := put(t, u, body); got != http.StatusForbidden {
			t.Errorf("status %d, want 403", got)
		}
	})

	t.Run("expired SAS", func(t *testing.T) {
		if got := put(t, sign(t, "pending/d", createWrite, now.Add(-time.Second)), body); got != http.StatusForbidden {
			t.Errorf("status %d, want 403", got)
		}
	})

	t.Run("read-only SAS cannot write", func(t *testing.T) {
		if got := put(t, sign(t, "pending/e", sas.BlobPermissions{Read: true}, now.Add(15*time.Minute)), body); got != http.StatusForbidden {
			t.Errorf("status %d, want 403", got)
		}
	})
}
