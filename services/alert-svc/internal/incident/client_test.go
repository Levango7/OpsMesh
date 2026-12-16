package incident

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/services/alert-svc/internal/store"
)

func TestIngestAlertPostsContractToIngest(t *testing.T) {
	var gotPath, gotTenantHeader, gotContentType string
	var got ingestAlert
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotTenantHeader = r.Header.Get("X-Tenant-ID")
		gotContentType = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"inc-1"}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/", 3*time.Second)
	ts := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	a := &store.Alert{
		AlertID:   "a-1",
		TenantID:  "t-1",
		DeviceID:  "dev-9",
		RuleID:    "r-7",
		Severity:  "critical",
		Message:   "cpu > 95%",
		Metric:    "cpu_usage",
		CreatedAt: ts,
	}
	if err := c.IngestAlert(context.Background(), a); err != nil {
		t.Fatalf("IngestAlert: %v", err)
	}

	if gotPath != "/api/v1/alerts/ingest" {
		t.Errorf("path = %q, want /api/v1/alerts/ingest", gotPath)
	}
	if gotTenantHeader != "t-1" {
		t.Errorf("X-Tenant-ID = %q, want t-1", gotTenantHeader)
	}
	if gotContentType != "application/json" {
		t.Errorf("Content-Type = %q", gotContentType)
	}
	if got.ID != "a-1" || got.TenantID != "t-1" || got.DeviceID != "dev-9" {
		t.Errorf("identity fields mismatch: %+v", got)
	}
	if got.Source != "alert-svc" {
		t.Errorf("source = %q, want alert-svc", got.Source)
	}
	if got.Metric != "cpu_usage" || got.Message != "cpu > 95%" {
		t.Errorf("payload fields mismatch: %+v", got)
	}
	if got.Severity != "critical" {
		t.Errorf("severity = %q, want critical", got.Severity)
	}
	if !got.Timestamp.Equal(ts) {
		t.Errorf("timestamp = %v, want %v", got.Timestamp, ts)
	}
	if got.Labels["rule_id"] != "r-7" {
		t.Errorf("labels.rule_id = %q, want r-7", got.Labels["rule_id"])
	}
}

func TestIngestAlertRejectsNon2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`missing tenant_id in alert payload`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, 3*time.Second)
	err := c.IngestAlert(context.Background(), &store.Alert{AlertID: "x"})
	if err == nil {
		t.Fatal("expected error on 400, got nil")
	}
}

func TestMapSeverity(t *testing.T) {
	cases := map[string]string{
		"critical": "critical",
		"fatal":    "critical",
		"error":    "high",
		"high":     "high",
		"warning":  "medium",
		"warn":     "medium",
		"medium":   "medium",
		"low":      "low",
		"info":     "info",
		"":         "medium",
		"bogus":    "medium",
	}
	for in, want := range cases {
		if got := mapSeverity(in); got != want {
			t.Errorf("mapSeverity(%q) = %q, want %q", in, got, want)
		}
	}
}
