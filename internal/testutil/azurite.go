package testutil

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// AzuriteImage is the Azure Storage emulator used by the object storage tests.
const AzuriteImage = "mcr.microsoft.com/azure-storage/azurite:3.38.0@sha256:c26024d62bf4a5b88a40968afd217234c00e1fc9a4790dc6105d1ca7979f6eec"

// AzuriteAccount is Azurite's built-in storage account.
const AzuriteAccount = "devstoreaccount1"

// azuriteHost is the production-style host name for AzuriteAccount.
// Azurite reads the account from it; the test client never resolves it.
const azuriteHost = AzuriteAccount + ".blob.localhost"

// Azurite is a running Azurite blob service with OAuth enabled. OAuth needs
// HTTPS, so it serves a certificate made for this test run.
type Azurite struct {
	// ServiceURL is the blob service URL for AzuriteAccount, in the
	// production style Azure uses (account name first in the host), e.g.
	// https://devstoreaccount1.blob.localhost:32768/. The Azure SDK takes the
	// account name for a user delegation SAS from the host's first label.
	ServiceURL string
	// HTTPClient trusts the container's certificate and sends every request
	// to the container, whatever the host name.
	HTTPClient *http.Client
	// Credential issues tokens Azurite's "basic" OAuth mode accepts. It
	// checks their claims, not their signature.
	Credential azcore.TokenCredential
}

var (
	azuriteOnce sync.Once
	azurite     Azurite
	azuriteErr  error
)

// StartAzurite starts one Azurite container per test binary.
// Testcontainers' reaper removes it when the process exits.
func StartAzurite(t testing.TB) Azurite {
	t.Helper()
	azuriteOnce.Do(func() { azurite, azuriteErr = startAzurite(context.Background()) })
	if azuriteErr != nil {
		t.Fatalf("azurite test container: %v", azuriteErr)
	}
	return azurite
}

func startAzurite(ctx context.Context) (Azurite, error) {
	certPEM, keyPEM, pool, err := selfSignedCert()
	if err != nil {
		return Azurite{}, err
	}
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: AzuriteImage,
			Cmd: []string{"azurite-blob", "--blobHost", "0.0.0.0", "--blobPort", "10000",
				"--oauth", "basic", "--cert", "/certs/cert.pem", "--key", "/certs/key.pem",
				"--skipApiVersionCheck", "--inMemoryPersistence"},
			ExposedPorts: []string{"10000/tcp"},
			Files: []testcontainers.ContainerFile{
				{Reader: bytes.NewReader(certPEM), ContainerFilePath: "/certs/cert.pem", FileMode: 0o644},
				{Reader: bytes.NewReader(keyPEM), ContainerFilePath: "/certs/key.pem", FileMode: 0o644},
			},
			WaitingFor: wait.ForListeningPort("10000/tcp").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		return Azurite{}, fmt.Errorf("start %s: %w", AzuriteImage, err)
	}
	host, err := c.Host(ctx)
	if err != nil {
		return Azurite{}, err
	}
	port, err := c.MappedPort(ctx, "10000/tcp")
	if err != nil {
		return Azurite{}, err
	}
	addr := net.JoinHostPort(host, port.Port())
	var dialer net.Dialer
	httpClient := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
	}}
	return Azurite{
		ServiceURL: fmt.Sprintf("https://%s/", net.JoinHostPort(azuriteHost, port.Port())),
		HTTPClient: httpClient,
		Credential: fakeAzureCredential{},
	}, nil
}

// selfSignedCert makes a throwaway certificate for localhost, azuriteHost
// and the loopback addresses.
func selfSignedCert() (certPEM, keyPEM []byte, pool *x509.CertPool, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		DNSNames:              []string{"localhost", azuriteHost},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, nil, err
	}
	pool = x509.NewCertPool()
	pool.AddCert(cert)
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return certPEM, keyPEM, pool, nil
}

// fakeAzureCredential returns an unsigned JWT with the claims Azurite's
// basic OAuth checks: a storage audience, an Entra issuer and a lifetime.
type fakeAzureCredential struct{}

func (fakeAzureCredential) GetToken(_ context.Context, _ policy.TokenRequestOptions) (azcore.AccessToken, error) {
	now := time.Now()
	exp := now.Add(time.Hour)
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	tok := enc(map[string]string{"alg": "none", "typ": "JWT"}) + "." + enc(map[string]any{
		"aud": "https://storage.azure.com",
		"iss": "https://sts.windows.net/00000000-0000-0000-0000-000000000000/",
		"oid": "00000000-0000-0000-0000-000000000001",
		"tid": "00000000-0000-0000-0000-000000000000",
		"iat": now.Unix(),
		"nbf": now.Add(-time.Minute).Unix(),
		"exp": exp.Unix(),
	}) + "."
	return azcore.AccessToken{Token: tok, ExpiresOn: exp}, nil
}
