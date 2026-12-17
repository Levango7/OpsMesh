package aiops

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/Levango7/OpsMesh/internal/logx"
)

// switchableTransport lets ReloadTLS publish a new *http.Transport without
// mutating http.Client.Transport while Submit is using it. In-flight requests
// keep the previous transport; the next request takes the new one.
type switchableTransport struct {
	current atomic.Pointer[http.Transport]
}

func newSwitchableTransport(rt *http.Transport) *switchableTransport {
	t := &switchableTransport{}
	t.current.Store(rt)
	return t
}

func (t *switchableTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt := t.current.Load()
	if rt == nil {
		return nil, fmt.Errorf("levee mTLS: no transport configured")
	}
	return rt.RoundTrip(req)
}

// loadTLSClientConfig reads the client identity and optional CA exactly the way
// startup does. It is shared by the constructor and ReloadTLS so the expiry
// policy cannot drift between them.
func loadTLSClientConfig(certFile, keyFile, caFile string) (*tls.Config, *x509.Certificate, bool, error) {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	var leaf *x509.Certificate
	mtls := false
	if certFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, nil, false, fmt.Errorf("levee mTLS: load client key pair: %w", err)
		}
		parsed, perr := x509.ParseCertificate(cert.Certificate[0])
		if perr != nil {
			return nil, nil, false, fmt.Errorf("levee mTLS: parse client certificate: %w", perr)
		}
		cert.Leaf = parsed
		now := time.Now().UTC()
		if !parsed.NotAfter.After(now) {
			return nil, nil, false, fmt.Errorf("levee mTLS: client certificate expired at %s", parsed.NotAfter.UTC().Format(time.RFC3339))
		}
		if parsed.NotAfter.Before(now.Add(30 * 24 * time.Hour)) {
			logx.Warn(context.Background(), "aiops: LEVEE client certificate expires within 30 days",
				"not_after", parsed.NotAfter.UTC().Format(time.RFC3339),
				"days_left", int(parsed.NotAfter.Sub(now).Hours()/24))
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
		leaf = parsed
		mtls = true
	}
	if caFile != "" {
		pemBytes, err := os.ReadFile(caFile)
		if err != nil {
			return nil, nil, false, fmt.Errorf("levee mTLS: read CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, nil, false, fmt.Errorf("levee mTLS: CA file %q contains no certificates", caFile)
		}
		tlsCfg.RootCAs = pool
	}
	return tlsCfg, leaf, mtls, nil
}

// SetExpiryObserver installs a best-effort callback for the current client
// certificate NotAfter. The metrics registry uses it; nil disables updates.
func (c *LEVEEClient) SetExpiryObserver(fn func(time.Time)) {
	if c == nil {
		return
	}
	c.observerMu.Lock()
	c.observer = fn
	c.observerMu.Unlock()
	if fn != nil && c.certNotAfter.Load() > 0 {
		fn(time.Unix(c.certNotAfter.Load(), 0).UTC())
	}
}

// ClientCertNotAfter returns the loaded client certificate NotAfter, or the
// zero time when this client has no client certificate.
func (c *LEVEEClient) ClientCertNotAfter() time.Time {
	if c == nil || c.certNotAfter.Load() <= 0 {
		return time.Time{}
	}
	return time.Unix(c.certNotAfter.Load(), 0).UTC()
}

func (c *LEVEEClient) recordCertExpiry(leaf *x509.Certificate) {
	var notAfter time.Time
	if leaf != nil {
		notAfter = leaf.NotAfter.UTC()
		c.certNotAfter.Store(notAfter.Unix())
	} else {
		c.certNotAfter.Store(0)
	}
	c.observerMu.RLock()
	observer := c.observer
	c.observerMu.RUnlock()
	if observer != nil {
		observer(notAfter)
	}
}

// ReloadTLS re-reads the configured cert/key/CA files and atomically swaps the
// transport. A malformed or expired new identity returns an error and leaves
// the previous certificate serving, mirroring the server-side reload rule.
func (c *LEVEEClient) ReloadTLS() error {
	if c == nil || c.transport == nil {
		return fmt.Errorf("levee mTLS: client has no TLS configuration to reload")
	}
	tlsCfg, leaf, mtls, err := loadTLSClientConfig(c.certFile, c.keyFile, c.caFile)
	if err != nil {
		return err
	}
	c.transport.current.Store(&http.Transport{TLSClientConfig: tlsCfg})
	c.mtls = mtls
	c.recordCertExpiry(leaf)
	return nil
}

// StartTLSReload polls the same files until ctx is cancelled. <=0 disables the
// loop; the deployment opts in with --aiops-levee-tls-reload-interval.
func (c *LEVEEClient) StartTLSReload(ctx context.Context, interval time.Duration) {
	if c == nil || c.transport == nil || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := c.ReloadTLS(); err != nil {
					logx.Warn(ctx, "aiops: LEVEE client certificate reload failed; keeping the previous identity", "error", err)
				}
			}
		}
	}()
}
