package metrics

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestLEVEEClientCertExpiryGauge(t *testing.T) {
	m := New()
	notAfter := time.Date(2027, 2, 3, 4, 5, 6, 0, time.UTC)
	m.SetLEVEEClientCertExpiry(notAfter)

	out := m.Render()
	assert.Contains(t, out,
		"# TYPE opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds gauge")
	assert.Contains(t, out,
		"opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds 1801627506")
	assert.Equal(t, notAfter.Unix(), m.LEVEEClientCertExpiry())
}

func TestLEVEEClientCertExpiryZeroWhenUnconfigured(t *testing.T) {
	m := New()
	assert.Equal(t, int64(0), m.LEVEEClientCertExpiry())
	assert.True(t, strings.Contains(m.Render(),
		"opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds 0"))
}
