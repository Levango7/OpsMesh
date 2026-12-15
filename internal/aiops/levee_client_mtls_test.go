package aiops

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

type clientPKI struct {
	caCert *x509.Certificate
	caKey  *ecdsa.PrivateKey
	caPEM  []byte
}

func newClientPKI(t *testing.T) *clientPKI {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "opsmesh-mtls-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &clientPKI{caCert: cert, caKey: key, caPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (p *clientPKI) leafFiles(t *testing.T, server bool) (certFile, keyFile string, cert tls.Certificate) {
	t.Helper()
	return p.leafFilesWithValidity(t, server, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
}

func (p *clientPKI) leafFilesWithValidity(t *testing.T, server bool, notBefore, notAfter time.Time) (certFile, keyFile string, cert tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "opsmesh-mtls-test-leaf"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	if server {
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.caCert, &key.PublicKey, p.caKey)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	dir := t.TempDir()
	certFile = filepath.Join(dir, "cert.pem")
	keyFile = filepath.Join(dir, "key.pem")
	require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyFile, keyPEM, 0o600))
	return certFile, keyFile, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestLEVEEClientMTLSSubmitsWithoutBearer(t *testing.T) {
	pki := newClientPKI(t)
	_, _, serverCert := pki.leafFiles(t, true)
	clientCertFile, clientKeyFile, _ := pki.leafFiles(t, false)

	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(pki.caPEM))
	var sawAuthorization string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NotEmpty(t, r.TLS.PeerCertificates, "server must receive the client certificate")
		sawAuthorization = r.Header.Get("Authorization")
		assert.Equal(t, "t1", r.Header.Get("X-Tenant-ID"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"schema_version":"ai-change/v1","proposal_id":"proposal-1","revision":2,"tenant_id":"t1","proposal_digest":{"alg":"sha256","value":"digest-1"},"state":"received","approval_state":"pending","received_at":"2026-12-08T00:00:00Z"}`))
	}))
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS12,
	}
	srv.StartTLS()
	defer srv.Close()

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caFile, pki.caPEM, 0o600))
	client, err := NewLEVEEClientWithTLS(srv.URL, "", 5*time.Second, clientCertFile, clientKeyFile, caFile)
	require.NoError(t, err)
	require.True(t, client.Configured(), "client certificate alone is a configured service identity")

	record := &model.AIChangeOutboxRecord{
		TenantID: "t1", Revision: 2, ContentDigest: "digest-1",
		Payload: []byte(`{"proposal_id":"proposal-1"}`),
	}
	acceptance, err := client.Submit(t.Context(), record)
	require.NoError(t, err)
	assert.Equal(t, "proposal-1", acceptance.ProposalID)
	assert.Equal(t, "", sawAuthorization, "a pure mTLS client must not invent a bearer token")
}

func TestLEVEEClientTLSValidation(t *testing.T) {
	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	require.NoError(t, os.WriteFile(caFile, []byte("not a cert"), 0o600))

	_, err := NewLEVEEClientWithTLS("https://levee.example", "", time.Second, "cert.pem", "", "")
	require.ErrorContains(t, err, "certificate and key")
	_, err = NewLEVEEClientWithTLS("http://levee.example", "", time.Second, "cert.pem", "key.pem", "")
	require.ErrorContains(t, err, "https://")
	_, err = NewLEVEEClientWithTLS("https://levee.example", "token", time.Second, "", "", caFile)
	require.ErrorContains(t, err, "contains no certificates")
}

func TestLEVEEClientRejectsExpiredClientCertificate(t *testing.T) {
	pki := newClientPKI(t)
	now := time.Now()
	certFile, keyFile, _ := pki.leafFilesWithValidity(t, false, now.Add(-2*time.Hour), now.Add(-time.Hour))

	_, err := NewLEVEEClientWithTLS("https://levee.example", "", time.Second, certFile, keyFile, "")
	require.ErrorContains(t, err, "client certificate expired",
		"an expired service identity must fail at startup, not as an opaque handshake error later")
}
