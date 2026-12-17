package metrics

import (
	"fmt"
	"time"
)

// SetLEVEEClientCertExpiry records the NotAfter instant of the client
// certificate OpsMesh presents to LEVEE. It is a snapshot gauge: reloading the
// certificate updates the same series instead of creating a new one.
func (m *M) SetLEVEEClientCertExpiry(notAfter time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leveeClientCertExpiry = notAfter.UTC().Unix()
}

// LEVEEClientCertExpiry returns the recorded NotAfter as Unix seconds.
// Zero means no client certificate is configured.
func (m *M) LEVEEClientCertExpiry() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.leveeClientCertExpiry
}

// appendCertGauge renders the client-certificate expiry series. Called with
// the registry lock held.
func (m *M) appendCertGauge(b []byte) []byte {
	b = append(b, "# HELP opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds Unix timestamp of the client certificate NotAfter used for OpsMesh -> LEVEE mTLS (0 = not configured)\n"...)
	b = append(b, "# TYPE opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds gauge\n"...)
	b = append(b, fmt.Sprintf("opsmesh_aiops_levee_client_cert_expiry_timestamp_seconds %d\n", m.leveeClientCertExpiry)...)
	return b
}
