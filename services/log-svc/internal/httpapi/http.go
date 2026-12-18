// Package httpapi exposes log-svc's read capabilities over HTTP.
//
// 背景：log-svc 此前只有 gRPC 面，HTTP 健康服务器上的 /api/ 子树虽然已用
// tenant.RequireTenant 包好，却**没有任何路由**——于是"HTTP 业务面为空"。
// 本包把 SearchLogs / GetLogStats / ListLogSources 三个只读能力映射成 REST：
//
//	GET /api/v1/logs?device_id=&agent_id=&level=&source=&keyword=&q=&from=&to=&limit=&offset=
//	GET /api/v1/logs/stats?from=&to=
//	GET /api/v1/logs/sources
//
// 租户**只从已鉴权上下文取**（RequireTenant 注入），绝不信任 query 里的 tenant_id，
// 避免越权读他人日志。
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"
	logv1 "opsmesh.io/log-svc/api/proto/v1"
	"opsmesh.io/log-svc/internal/service"

	applog "github.com/Levango7/OpsMesh/pkg/log"
	"github.com/Levango7/OpsMesh/pkg/tenant"
)

// lgr 服务端结构化日志。内部错误详情只进日志、不进 HTTP 响应体。
// pkg/log.Init 幂等（main 启动时也调用过一次），这里保证 httpapi 单测可独立输出 JSON 日志。
var lgr = applog.Init("log-svc")

const (
	defaultLimit = 100
	maxLimit     = 1000
)

// Handler wires the log read API onto a mux.
type Handler struct {
	svc *service.Service
}

// New creates a Handler.
func New(svc *service.Service) *Handler { return &Handler{svc: svc} }

// Register mounts the read routes on mux. mux is expected to already be wrapped
// by tenant.RequireTenant at the server level.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/logs", h.search)
	mux.HandleFunc("/api/v1/logs/stats", h.stats)
	mux.HandleFunc("/api/v1/logs/sources", h.sources)
}

type logEntryDTO struct {
	ID        int64  `json:"id"`
	TenantID  string `json:"tenant_id"`
	DeviceID  string `json:"device_id"`
	AgentID   string `json:"agent_id"`
	TaskID    string `json:"task_id"`
	Timestamp string `json:"timestamp,omitempty"`
	Level     string `json:"level"`
	Source    string `json:"source"`
	Message   string `json:"message"`
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tid, ok := tenantID(r)
	if !ok {
		return
	}
	q := r.URL.Query()

	req := &logv1.SearchLogsRequest{
		TenantId: tid,
		DeviceId: q.Get("device_id"),
		AgentId:  q.Get("agent_id"),
		Level:    q.Get("level"),
		Source:   q.Get("source"),
		Keyword:  q.Get("keyword"),
		Q:        q.Get("q"),
		Limit:    int32(clampLimit(q.Get("limit"))),
		Offset:   int32(parseNonNeg(q.Get("offset"))),
	}
	if t, ok, err := parseTime(q.Get("from")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid from: "+err.Error())
		return
	} else if ok {
		req.From = timestamppb.New(t)
	}
	if t, ok, err := parseTime(q.Get("to")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid to: "+err.Error())
		return
	} else if ok {
		req.To = timestamppb.New(t)
	}

	resp, err := h.svc.SearchLogs(r.Context(), req)
	if err != nil {
		writeInternalError(r.Context(), w, "logs.search", err)
		return
	}
	entries := make([]logEntryDTO, 0, len(resp.GetEntries()))
	for _, e := range resp.GetEntries() {
		entries = append(entries, toDTO(e))
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"entries": entries,
		"total":   resp.GetTotal(),
	})
}

func (h *Handler) stats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tid, ok := tenantID(r)
	if !ok {
		return
	}
	q := r.URL.Query()
	req := &logv1.GetLogStatsRequest{TenantId: tid}
	if t, ok, err := parseTime(q.Get("from")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid from: "+err.Error())
		return
	} else if ok {
		req.From = timestamppb.New(t)
	}
	if t, ok, err := parseTime(q.Get("to")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid to: "+err.Error())
		return
	} else if ok {
		req.To = timestamppb.New(t)
	}

	resp, err := h.svc.GetLogStats(r.Context(), req)
	if err != nil {
		writeInternalError(r.Context(), w, "logs.stats", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"total_entries": resp.GetTotalEntries(),
		"error_count":   resp.GetErrorCount(),
		"warn_count":    resp.GetWarnCount(),
		"info_count":    resp.GetInfoCount(),
		"source_counts": resp.GetSourceCounts(),
	})
}

func (h *Handler) sources(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tid, ok := tenantID(r)
	if !ok {
		return
	}
	resp, err := h.svc.ListLogSources(r.Context(), &logv1.ListLogSourcesRequest{TenantId: tid})
	if err != nil {
		writeInternalError(r.Context(), w, "logs.sources", err)
		return
	}
	sources := resp.GetSources()
	if sources == nil {
		sources = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"sources": sources})
}

func toDTO(e *logv1.LogEntry) logEntryDTO {
	d := logEntryDTO{
		ID:       e.GetId(),
		TenantID: e.GetTenantId(),
		DeviceID: e.GetDeviceId(),
		AgentID:  e.GetAgentId(),
		TaskID:   e.GetTaskId(),
		Level:    e.GetLevel(),
		Source:   e.GetSource(),
		Message:  e.GetMessage(),
	}
	if ts := e.GetTimestamp(); ts != nil {
		d.Timestamp = ts.AsTime().Format(time.RFC3339Nano)
	}
	return d
}

// tenantID reads the tenant from the authenticated request context. RequireTenant
// guarantees it is present; a miss means the route was mounted without it.
func tenantID(r *http.Request) (string, bool) {
	tid, err := tenant.TenantIDFromContext(r.Context())
	if err != nil || strings.TrimSpace(tid) == "" {
		return "", false
	}
	return tid, true
}

func clampLimit(raw string) int {
	if raw == "" {
		return defaultLimit
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultLimit
	}
	if n > maxLimit {
		return maxLimit
	}
	return n
}

func parseNonNeg(raw string) int {
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func parseTime(raw string) (time.Time, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false, err
	}
	return t, true, nil
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeInternalError 内部错误统一出口（500）。
// 语义与 controlplane.writeInternalError 对齐：原始 err 只写服务端日志（保留排障能力），
// 客户端仅收到固定脱敏文案，避免把存储/后端内部细节（DSN、表名、路径等）回吐给调用方。
// op 为排障定位用的操作名，仅进日志、不进响应。
func writeInternalError(ctx context.Context, w http.ResponseWriter, op string, err error) {
	lgr.Error(ctx, "log-svc: "+op, err)
	writeError(w, http.StatusInternalServerError, "internal server error")
}
