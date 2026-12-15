package aiops

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Levango7/OpsMesh/internal/store/model"
)

func reloadAcceptance(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"schema_version": "ai-change/v1", "proposal_id": "proposal-1", "revision": 1,
		"tenant_id": "t1", "proposal_digest": map[string]string{"alg": "sha256", "value": "digest-1"},
		"state": "awaiting_approval", "approval_state": "pending", "received_at": "2026-12-15T00:00:00Z",
	})
}

func submitRecord() *model.AIChangeOutboxRecord {
	return &model.AIChangeOutboxRecord{
		TenantID: "t1", Revision: 1, ContentDigest: "digest-1",
		Payload: []byte(`{"proposal_id":"proposal-1"}`),
	}
}

func copyClientFile(t *testing.T, from, to string) {
	t.Helper()
	raw, err := os.ReadFile(from)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(to, raw, 0o600))
}

func TestLEVEEClientReloadUsesNewCertificateWithoutRestart(t *testing.T) {
	pki := newClientPKI(t)
	_, _, serverCert := pki.leafFiles(t, true)
	certA, keyA, _ := pki.leafFiles(t, false)

	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(pki.caPEM))
	var lastSerial atomic.Value
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NotEmpty(t, r.TLS.PeerCertificates)
		lastSerial.Store(r.TLS.PeerCertificates[0].SerialNumber.String())
		reloadAcceptance(w)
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
	client, err := NewLEVEEClientWithTLS(srv.URL, "", 5*time.Second, certA, keyA, caFile)
	require.NoError(t, err)
	_, err = client.Submit(t.Context(), submitRecord())
	require.NoError(t, err)
	first := lastSerial.Load().(string)

	certB, keyB, _ := pki.leafFiles(t, false)
	copyClientFile(t, certB, certA)
	copyClientFile(t, keyB, keyA)
	require.NoError(t, client.ReloadTLS())
	_, err = client.Submit(t.Context(), submitRecord())
	require.NoError(t, err)
	second := lastSerial.Load().(string)

	assert.NotEqual(t, first, second,
		"after ReloadTLS the next request must present the new client certificate")
	assert.False(t, client.ClientCertNotAfter().IsZero())
}

func TestLEVEEClientReloadRejectsExpiredCertificateAndKeepsServing(t *testing.T) {
	pki := newClientPKI(t)
	_, _, serverCert := pki.leafFiles(t, true)
	now := time.Now()
	cert, key, _ := pki.leafFilesWithValidity(t, false, now.Add(-time.Hour), now.Add(24*time.Hour))

	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(pki.caPEM))
	var lastSerial atomic.Value
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastSerial.Store(r.TLS.PeerCertificates[0].SerialNumber.String())
		reloadAcceptance(w)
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
	client, err := NewLEVEEClientWithTLS(srv.URL, "", 5*time.Second, cert, key, caFile)
	require.NoError(t, err)
	_, err = client.Submit(t.Context(), submitRecord())
	require.NoError(t, err)
	before := lastSerial.Load().(string)

	expiredCert, expiredKey, _ := pki.leafFilesWithValidity(t, false, now.Add(-2*time.Hour), now.Add(-time.Hour))
	copyClientFile(t, expiredCert, cert)
	copyClientFile(t, expiredKey, key)
	require.ErrorContains(t, client.ReloadTLS(), "expired")

	_, err = client.Submit(t.Context(), submitRecord())
	require.NoError(t, err, "a rejected reload must leave the previous identity usable")
	assert.Equal(t, before, lastSerial.Load().(string))
}
