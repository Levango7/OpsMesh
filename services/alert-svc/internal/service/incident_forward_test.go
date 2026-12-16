package service

import (
	"context"
	"errors"
	"sync"
	"testing"

	alertv1 "github.com/Levango7/OpsMesh/services/alert-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/alert-svc/internal/store"
)

type fakeIncidentSink struct {
	mu     sync.Mutex
	alerts []*store.Alert
	err    error
}

func (f *fakeIncidentSink) IngestAlert(_ context.Context, a *store.Alert) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.alerts = append(f.alerts, a)
	return f.err
}

func (f *fakeIncidentSink) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.alerts)
}

func newFiringRuleService(t *testing.T) *Service {
	t.Helper()
	svc := newTestService()
	_, err := svc.CreateRule(context.Background(), &alertv1.CreateRuleRequest{
		Rule: &alertv1.AlertRule{
			Name:      "High CPU",
			TenantId:  "tenant-1",
			Metric:    "cpu_usage",
			Op:        ">",
			Threshold: 80.0,
			Severity:  "critical",
			Enabled:   true,
		},
	})
	if err != nil {
		t.Fatalf("CreateRule: %v", err)
	}
	return svc
}

func TestEvaluateForwardsFiredAlertToIncidentSink(t *testing.T) {
	svc := newFiringRuleService(t)
	sink := &fakeIncidentSink{}
	svc.SetIncidentSink(sink)

	_, err := svc.Evaluate(context.Background(), &alertv1.EvaluateRequest{
		TenantId: "tenant-1",
		DeviceId: "device-1",
		Metrics:  map[string]float64{"cpu_usage": 95.0},
	})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if sink.count() != 1 {
		t.Fatalf("fired alert should be forwarded once, got %d", sink.count())
	}
	a := sink.alerts[0]
	if a.AlertID == "" || a.TenantID != "tenant-1" || a.DeviceID != "device-1" {
		t.Fatalf("forwarded alert identity wrong: %+v", a)
	}
	if a.Metric != "cpu_usage" || a.Severity != "critical" {
		t.Fatalf("forwarded alert fields wrong: %+v", a)
	}
}

func TestEvaluateDoesNotForwardWhenNotFiring(t *testing.T) {
	svc := newFiringRuleService(t)
	sink := &fakeIncidentSink{}
	svc.SetIncidentSink(sink)

	_, err := svc.Evaluate(context.Background(), &alertv1.EvaluateRequest{
		TenantId: "tenant-1",
		DeviceId: "device-1",
		Metrics:  map[string]float64{"cpu_usage": 50.0},
	})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if sink.count() != 0 {
		t.Fatalf("non-firing evaluation must not forward, got %d", sink.count())
	}
}

func TestEvaluateSinkFailureDoesNotFailEvaluation(t *testing.T) {
	svc := newFiringRuleService(t)
	svc.SetIncidentSink(&fakeIncidentSink{err: errors.New("incident-svc down")})

	resp, err := svc.Evaluate(context.Background(), &alertv1.EvaluateRequest{
		TenantId: "tenant-1",
		DeviceId: "device-1",
		Metrics:  map[string]float64{"cpu_usage": 95.0},
	})
	if err != nil {
		t.Fatalf("sink failure must not fail Evaluate, got: %v", err)
	}
	if len(resp.GetAlerts()) != 1 {
		t.Fatalf("alert should still be produced, got %d", len(resp.GetAlerts()))
	}
}
