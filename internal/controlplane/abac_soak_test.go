package controlplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const abacEnforceSoakAllowlist = "DELETE /api/v1/devices/{id}"

type abacEnforceSoakWorkerResult struct {
	allowWorker   bool
	allowRequests int
	denyRequests  int
	deniedAudits  int
	metrics       string
}

func requireABACEnforceSoakMetric(t *testing.T, rendered, decision string, want int) {
	t.Helper()
	prefix := fmt.Sprintf(`opsmesh_abac_enforce_decisions_total{decision=%q,method=%q} `, decision, http.MethodDelete)
	wantLine := fmt.Sprintf("%s%d", prefix, want)
	for _, line := range strings.Split(rendered, "\n") {
		if strings.HasPrefix(line, prefix) {
			if line != wantLine {
				t.Errorf("%s 指标为 %q, want %q", decision, line, wantLine)
			}
			return
		}
	}
	t.Errorf("缺少 %s/DELETE 指标，期望 %q", decision, wantLine)
}

func TestABACEnforceSoak_ConcurrentDenyAndAllow(t *testing.T) {
	const (
		workerCount       = 4
		requestsPerWorker = 100
	)
	beforeDenied := ABACEnforceDeniedTotal.Load()
	beforeEval := ABACEnforceEvalTotal.Load()

	var handlerCalls atomic.Int64
	var wg sync.WaitGroup
	errCh := make(chan error, workerCount)
	resultCh := make(chan abacEnforceSoakWorkerResult, workerCount)

	for worker := 0; worker < workerCount; worker++ {
		worker := worker
		wg.Add(1)
		go func() {
			defer wg.Done()

			allowWorker := worker < 2
			s, st := newABACEnforceTestServer(abacEnforceSoakAllowlist)
			result := abacEnforceSoakWorkerResult{allowWorker: allowWorker}
			var firstErr error
			fail := func(format string, args ...any) {
				if firstErr == nil {
					firstErr = fmt.Errorf(format, args...)
				}
			}

			if allowWorker {
				if err := s.addABACPolicy(abacPolicy{
					ID:       fmt.Sprintf("allow-soak-%d", worker),
					TenantID: "t1",
					Subject:  "*",
					Resource: "*",
					Action:   "*",
					Effect:   "allow",
				}); err != nil {
					fail("注册 allow 策略失败: %v", err)
				}
			}

			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				handlerCalls.Add(1)
				w.WriteHeader(http.StatusAccepted)
			})
			handler := s.abacEnforceMiddleware(next)
			if firstErr == nil {
				for i := 0; i < requestsPerWorker; i++ {
					req := newABACEnforceRequest(http.MethodDelete, fmt.Sprintf("/api/v1/devices/dev-%d", i))
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, req)
					switch {
					case allowWorker && rec.Code == http.StatusAccepted:
						result.allowRequests++
					case !allowWorker && rec.Code == http.StatusForbidden:
						result.denyRequests++
					default:
						fail("请求 %d 状态=%d, allow=%v", i, rec.Code, allowWorker)
					}
				}
			}

			for _, event := range st.Audits() {
				if event != nil && event.Action == "abac_enforce_denied" {
					result.deniedAudits++
				}
			}
			result.metrics = s.metrics.Render()
			if firstErr != nil {
				errCh <- fmt.Errorf("worker %d: %w", worker, firstErr)
			}
			resultCh <- result
		}()
	}

	wg.Wait()
	close(errCh)
	close(resultCh)
	for err := range errCh {
		t.Error(err)
	}

	var allowRequests, denyRequests, deniedAudits int
	results := make([]abacEnforceSoakWorkerResult, 0, workerCount)
	for result := range resultCh {
		results = append(results, result)
		allowRequests += result.allowRequests
		denyRequests += result.denyRequests
		deniedAudits += result.deniedAudits
	}
	if got, want := allowRequests, 200; got != want {
		t.Errorf("allow 请求数=%d, want %d", got, want)
	}
	if got, want := denyRequests, 200; got != want {
		t.Errorf("deny 请求数=%d, want %d", got, want)
	}
	if got, want := deniedAudits, 200; got != want {
		t.Errorf("拒绝审计数=%d, want %d", got, want)
	}
	if got, want := handlerCalls.Load(), int64(200); got != want {
		t.Errorf("handler 调用数=%d, want %d", got, want)
	}
	if got, want := ABACEnforceDeniedTotal.Load()-beforeDenied, int64(200); got != want {
		t.Errorf("ABACEnforceDeniedTotal 增量=%d, want %d", got, want)
	}
	if got, want := ABACEnforceEvalTotal.Load()-beforeEval, int64(400); got != want {
		t.Errorf("ABACEnforceEvalTotal 增量=%d, want %d", got, want)
	}
	for _, result := range results {
		if result.allowWorker {
			requireABACEnforceSoakMetric(t, result.metrics, abacEnforceDecisionAllow, requestsPerWorker)
			requireABACEnforceSoakMetric(t, result.metrics, abacEnforceDecisionDeny, 0)
		} else {
			requireABACEnforceSoakMetric(t, result.metrics, abacEnforceDecisionAllow, 0)
			requireABACEnforceSoakMetric(t, result.metrics, abacEnforceDecisionDeny, requestsPerWorker)
		}
	}
}

func TestABACEnforceSoak_ConcurrentPanicFailsClosed(t *testing.T) {
	const (
		workerCount       = 4
		requestsPerWorker = 50
	)
	beforePanic := ABACEnforcePanicTotal.Load()
	beforeDenied := ABACEnforceDeniedTotal.Load()

	s, _ := newABACEnforceTestServer(abacEnforceSoakAllowlist)
	abacEnforceEvalHook = func(_ *Server, _, _, _, _, _ string) (bool, string, string) {
		panic("abac enforce soak panic")
	}
	defer func() { abacEnforceEvalHook = nil }()

	var handlerCalls atomic.Int64
	var forbiddenRequests atomic.Int64
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		handlerCalls.Add(1)
		w.WriteHeader(http.StatusAccepted)
	})
	handler := s.abacEnforceMiddleware(next)

	var wg sync.WaitGroup
	errCh := make(chan error, workerCount)
	for worker := 0; worker < workerCount; worker++ {
		worker := worker
		wg.Add(1)
		go func() {
			defer wg.Done()
			var firstErr error
			for i := 0; i < requestsPerWorker; i++ {
				req := newABACEnforceRequest(http.MethodDelete, fmt.Sprintf("/api/v1/devices/dev-%d", i))
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code == http.StatusForbidden {
					forbiddenRequests.Add(1)
				} else if firstErr == nil {
					firstErr = fmt.Errorf("请求 %d 状态=%d, want 403", i, rec.Code)
				}
			}
			if firstErr != nil {
				errCh <- fmt.Errorf("worker %d: %w", worker, firstErr)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}

	if got, want := forbiddenRequests.Load(), int64(200); got != want {
		t.Errorf("403 请求数=%d, want %d", got, want)
	}
	if got := handlerCalls.Load(); got != 0 {
		t.Errorf("panic 后 handler 调用数=%d, want 0", got)
	}
	if got, want := ABACEnforcePanicTotal.Load()-beforePanic, int64(200); got != want {
		t.Errorf("ABACEnforcePanicTotal 增量=%d, want %d", got, want)
	}
	if got, want := ABACEnforceDeniedTotal.Load()-beforeDenied, int64(200); got != want {
		t.Errorf("ABACEnforceDeniedTotal 增量=%d, want %d", got, want)
	}
	requireABACEnforceSoakMetric(t, s.metrics.Render(), abacEnforceDecisionError, 200)
}

func TestABACEnforceSoak_ConcurrentMixedStatusAndAudit(t *testing.T) {
	const (
		workerCount       = 4
		requestsPerWorker = 50
	)

	var handlerCalls atomic.Int64
	var wg sync.WaitGroup
	errCh := make(chan error, workerCount)
	resultCh := make(chan abacEnforceSoakWorkerResult, workerCount)

	for worker := 0; worker < workerCount; worker++ {
		worker := worker
		wg.Add(1)
		go func() {
			defer wg.Done()

			allowWorker := worker < 2
			s, st := newABACEnforceTestServer(abacEnforceSoakAllowlist)
			result := abacEnforceSoakWorkerResult{allowWorker: allowWorker}
			expectedTargets := make(map[string]struct{}, requestsPerWorker)
			var firstErr error
			fail := func(format string, args ...any) {
				if firstErr == nil {
					firstErr = fmt.Errorf(format, args...)
				}
			}

			if allowWorker {
				if err := s.addABACPolicy(abacPolicy{
					ID:       fmt.Sprintf("allow-mixed-soak-%d", worker),
					TenantID: "t1",
					Subject:  "*",
					Resource: "*",
					Action:   "*",
					Effect:   "allow",
				}); err != nil {
					fail("注册 allow 策略失败: %v", err)
				}
			}

			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				handlerCalls.Add(1)
				w.WriteHeader(http.StatusAccepted)
			})
			handler := s.abacEnforceMiddleware(next)
			if firstErr == nil {
				for i := 0; i < requestsPerWorker; i++ {
					path := fmt.Sprintf("/api/v1/devices/dev-%d", worker*requestsPerWorker+i)
					if !allowWorker {
						expectedTargets[path] = struct{}{}
					}
					req := newABACEnforceRequest(http.MethodDelete, path)
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, req)
					switch {
					case allowWorker && rec.Code == http.StatusAccepted:
						result.allowRequests++
					case !allowWorker && rec.Code == http.StatusForbidden:
						result.denyRequests++
						var response abacEnforceDeniedResponse
						if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
							fail("请求 %s 的 403 响应无法解码: %v", path, err)
						} else if !strings.Contains(response.Reason, "no matching policy") {
							fail("请求 %s 的 decision reason=%q", path, response.Reason)
						}
					default:
						fail("请求 %s 状态=%d, allow=%v", path, rec.Code, allowWorker)
					}
				}
			}

			for _, event := range st.Audits() {
				if event == nil || event.Action != "abac_enforce_denied" {
					continue
				}
				result.deniedAudits++
				if event.TenantID != "t1" || event.UserID != "alice" {
					fail("审计身份不符: tenant=%q user=%q", event.TenantID, event.UserID)
				}
				if _, ok := expectedTargets[event.Target]; !ok {
					fail("审计 target 不符: %q", event.Target)
				} else {
					delete(expectedTargets, event.Target)
				}
				if !strings.Contains(event.Detail, "no matching policy") {
					fail("审计 decision reason=%q", event.Detail)
				}
			}
			if len(expectedTargets) != 0 {
				fail("缺少 %d 条预期 target 的拒绝审计", len(expectedTargets))
			}
			if firstErr != nil {
				errCh <- fmt.Errorf("worker %d: %w", worker, firstErr)
			}
			resultCh <- result
		}()
	}

	wg.Wait()
	close(errCh)
	close(resultCh)
	for err := range errCh {
		t.Error(err)
	}

	var allowRequests, denyRequests, deniedAudits int
	for result := range resultCh {
		allowRequests += result.allowRequests
		denyRequests += result.denyRequests
		deniedAudits += result.deniedAudits
		if result.allowWorker && result.deniedAudits != 0 {
			t.Errorf("allow worker 拒绝审计数=%d, want 0", result.deniedAudits)
		}
		if !result.allowWorker && result.deniedAudits != requestsPerWorker {
			t.Errorf("deny worker 拒绝审计数=%d, want %d", result.deniedAudits, requestsPerWorker)
		}
	}
	if got, want := allowRequests, 100; got != want {
		t.Errorf("allow 请求数=%d, want %d", got, want)
	}
	if got, want := denyRequests, 100; got != want {
		t.Errorf("deny 请求数=%d, want %d", got, want)
	}
	if got, want := deniedAudits, 100; got != want {
		t.Errorf("拒绝审计数=%d, want %d", got, want)
	}
	if got, want := handlerCalls.Load(), int64(100); got != want {
		t.Errorf("handler 调用数=%d, want %d", got, want)
	}
}
