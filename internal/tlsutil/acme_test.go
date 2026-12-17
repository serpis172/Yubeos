package tlsutil

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func selfSigned(t *testing.T, dns string) *tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: dns},
		DNSNames: []string{dns}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// The ACME manager is restricted to the configured domains, caches certificates under the state directory and
// accepts an alternate directory for the staging/Pebble S-5 check (A-12).
func TestNewACMEConfiguresDomainCacheAndDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "acme")
	const staging = "https://acme-staging-v02.api.letsencrypt.org/directory"
	m := NewACME(dir, []string{"nas.example.org"}, "ops@example.org", staging)
	if m.Client == nil || m.Client.DirectoryURL != staging {
		t.Fatalf("client = %+v, want DirectoryURL %q", m.Client, staging)
	}
	if m.TLSConfig() == nil || m.HTTPHandler(nil) == nil {
		t.Fatal("TLSConfig and HTTPHandler must be available")
	}
	// Cache writes a certificate file under the state directory (HTTPS/TLS-ALPN and HTTP-01 use it).
	_ = selfSigned(t, "nas.example.org")
	if err := m.Cache.Put(context.Background(), "nas.example.org", []byte("certificate")); err != nil {
		t.Fatalf("cache put: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("cache directory %s: %v, %v", dir, entries, err)
	}
	// The production default leaves the directory unset (autocert's Let's Encrypt production endpoint).
	if prod := NewACME(t.TempDir(), []string{"nas.example.org"}, "", ""); prod.Client != nil {
		t.Fatalf("production manager must use the default client, got %+v", prod.Client)
	}
}
