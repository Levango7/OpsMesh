package aigateway

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPromptStoreFailuresReturn500(t *testing.T) {
	h := &AIGatewayHandler{promptStore: &SQLPromptTemplateStore{}}
	tests := []struct {
		name string
		call func(http.ResponseWriter, *http.Request)
	}{
		{"list", func(w http.ResponseWriter, r *http.Request) { h.HandlePromptTemplates(w, r) }},
		{"get", func(w http.ResponseWriter, r *http.Request) { h.HandlePromptTemplate(w, r, "p1") }},
		{"delete", func(w http.ResponseWriter, r *http.Request) { h.HandlePromptTemplate(w, r, "p1") }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			method := http.MethodGet
			if tc.name == "delete" {
				method = http.MethodDelete
			}
			req := httptest.NewRequest(method, "/api/v1/ai/prompts/p1", nil)
			rec := httptest.NewRecorder()
			tc.call(rec, req)
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("SQL 故障应返回 500，实际=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestWritePromptStoreErrorDoesNotLeakDatabaseDetails(t *testing.T) {
	rec := httptest.NewRecorder()
	writePromptStoreError(rec, errors.New("secret DSN and driver details"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret DSN") {
		t.Fatalf("响应泄露底层错误: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	writePromptStoreError(rec, ErrPromptTemplateNotFound)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("既有业务错误应保持 400，实际=%d", rec.Code)
	}
}
