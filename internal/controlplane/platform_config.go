package controlplane

// platform_config.go 实现 Phase 6 平台配置/健康检查/指标 HTTP handler。
//
// API 端点：
//   - GET /api/v1/platform/config   平台配置
//   - PUT /api/v1/platform/config   更新平台配置
//   - GET /api/v1/platform/health   平台健康检查
//   - GET /api/v1/platform/metrics  平台指标汇总

import (
	"encoding/json"
	"net/http"
	"runtime"
	"time"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/plugin"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// PlatformConfigView 平台配置视图（内部类型，避免与生成的 OpenAPI 类型冲突）。
type PlatformConfigView struct {
	Version           string `json:"version"`
	BuildTime         string `json:"buildTime"`
	GoVersion         string `json:"goVersion"`
	DefaultTenant     string `json:"defaultTenant"`
	MaxTenants        int    `json:"maxTenants"`
	EnableMarketplace bool   `json:"enableMarketplace"`
	EnableBilling     bool   `json:"enableBilling"`
	UpdatedAt         string `json:"updatedAt"`
}

// PlatformHealth 平台健康检查视图。
type PlatformHealth struct {
	Status     string            `json:"status"`     // ok|degraded|down
	Components map[string]string `json:"components"` // 组件名→状态
	Timestamp  string            `json:"timestamp"`
}

// PlatformMetrics 平台指标汇总视图。
type PlatformMetrics struct {
	Tenants       int `json:"tenants"`
	Devices       int `json:"devices"`
	Tasks         int `json:"tasks"`
	Alerts        int `json:"alerts"`
	APIKeys       int `json:"apiKeys"`
	Plugins       int `json:"plugins"`
	Subscriptions int `json:"subscriptions"`
	Invoices      int `json:"invoices"`
}

// handlePlatformConfig 处理 GET/PUT /api/v1/platform/config。
func (s *Server) handlePlatformConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleGetPlatformConfig(w, r)
	case http.MethodPut:
		s.handleUpdatePlatformConfig(w, r)
	default:
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

// platformConfigStoreKey 平台配置在 store ConfigStore 中的键（tenant="default"）。
const platformConfigStoreKey = "platform/config"

// defaultPlatformConfig 返回出厂默认平台配置（store 未设置时回退）。
func defaultPlatformConfig() PlatformConfigView {
	return PlatformConfigView{
		Version:           "0.6.0",
		BuildTime:         time.Now().Format("2006-01-02"),
		GoVersion:         runtime.Version(),
		DefaultTenant:     "default",
		MaxTenants:        100,
		EnableMarketplace: true,
		EnableBilling:     true,
		UpdatedAt:         time.Now().Format(time.RFC3339),
	}
}

// handleGetPlatformConfig 处理 GET /api/v1/platform/config。
// 优先读 store（tenant=default, key=platform/config）；未设置时回退出厂默认。
func (s *Server) handleGetPlatformConfig(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requirePermission(w, r, "platform:read"); !ok {
		return
	}
	cfg := defaultPlatformConfig()
	if item, ok := s.store.GetConfig(r.Context(), "default", platformConfigStoreKey); ok && item != nil && item.Value != "" {
		if err := json.Unmarshal([]byte(item.Value), &cfg); err != nil {
			// 存储数据损坏：回退默认，不阻断查询。
			cfg = defaultPlatformConfig()
		}
	}
	paginate.WriteJSON(w, http.StatusOK, cfg)
}

// handleUpdatePlatformConfig 处理 PUT /api/v1/platform/config。
//
// 真实持久化：把请求体序列化为 JSON 写入 store.ConfigStore（tenant=default, key=platform/config）。
// 成功返回实际值；失败返回 500；审计 Action 为 platform_config_update（不再带 _simulated 后缀）。
func (s *Server) handleUpdatePlatformConfig(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.requirePermission(w, r, "platform:write")
	if !ok {
		return
	}
	var body PlatformConfigView
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	// 扩展点 config.preSet（可阻断）：插件可在此拒绝本次配置写入。
	// 无插件注册时 FireHook 直接返回 nil（len(handlers)==0），零开销零副作用。
	if err := s.firePluginHook(r.Context(), plugin.HookConfigPreSet, plugin.Event{
		Name:    "platform/config",
		Payload: &body,
		Ctx:     r.Context(),
	}); err != nil {
		// pre 阶段阻断 = 业务尚未落库，按 4xx 回给客户端，错误详情不回吐内部细节。
		logx.Warn(r.Context(), "controlplane: config.preSet 钩子阻断配置写入", err)
		paginate.WriteJSON(w, http.StatusBadRequest,
			map[string]string{"error": "config update rejected by plugin policy"})
		return
	}
	body.UpdatedAt = time.Now().Format(time.RFC3339)
	raw, err := json.Marshal(body)
	if err != nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "serialize config failed"})
		return
	}
	item := s.store.SetConfig(r.Context(), &store.ConfigItem{
		Key:         platformConfigStoreKey,
		TenantID:    "default",
		Value:       string(raw),
		Format:      "json",
		Description: "platform config",
		UpdatedBy:   caller.ID,
	})
	if item == nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "persist platform config failed"})
		return
	}
	// 审计：真实落库后的更新事件。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "platform_config_update", Target: platformConfigStoreKey, Detail: "persisted to store",
	})
	// 扩展点 config.postSet（不可阻断）：配置**已落库**，此处的失败不回滚。
	//
	// 为什么失败也不回滚：此时业务事实已经提交，若因插件失败把响应改成 5xx，
	// 客户端会认为"没生效"而重试，实际第一次已经写入——比插件失败本身更糟。
	// 故 error 只进日志与审计（post 语义见 internal/plugin/hooks.go）。
	if err := s.firePluginHook(r.Context(), plugin.HookConfigPostSet, plugin.Event{
		Name:    "platform/config",
		Payload: &body,
		Ctx:     r.Context(),
	}); err != nil {
		logx.Warn(r.Context(), "controlplane: config.postSet 钩子失败（配置已落库，不回滚）", err)
		s.audit(r.Context(), &proto.AuditEvent{
			TenantID: "default", UserID: caller.ID, Action: "plugin_hook_failed",
			Target: string(plugin.HookConfigPostSet), Detail: "post 钩子失败，配置已落库未回滚",
		})
	}
	paginate.WriteJSON(w, http.StatusOK, body)
}

// handlePlatformHealth 处理 GET /api/v1/platform/health：平台健康检查。
func (s *Server) handlePlatformHealth(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requirePermission(w, r, "platform:read"); !ok {
		return
	}
	components := map[string]string{
		"store":   "ok",
		"agent":   "ok",
		"task":    "ok",
		"alert":   "ok",
		"billing": "ok",
	}
	health := PlatformHealth{
		Status:     "ok",
		Components: components,
		Timestamp:  time.Now().Format(time.RFC3339),
	}
	paginate.WriteJSON(w, http.StatusOK, health)
}

// handlePlatformMetrics 处理 GET /api/v1/platform/metrics：平台指标汇总。
func (s *Server) handlePlatformMetrics(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requirePermission(w, r, "platform:read"); !ok {
		return
	}
	metrics := PlatformMetrics{
		Tenants:       len(s.store.ListTenants(r.Context())),
		Devices:       len(s.store.Snapshot(r.Context(), "")),
		Tasks:         s.store.PendingDepth(r.Context()),
		Alerts:        len(s.store.Alerts(r.Context(), "")),
		APIKeys:       len(s.store.ListAPIKeys(r.Context(), "")),
		Plugins:       len(s.store.ListPlugins(r.Context())),
		Subscriptions: len(s.store.ListSubscriptions(r.Context(), "")),
		Invoices:      len(s.store.ListInvoices(r.Context(), "")),
	}
	paginate.WriteJSON(w, http.StatusOK, metrics)
}
