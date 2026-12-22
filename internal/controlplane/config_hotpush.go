package controlplane

// config_hotpush.go 实现 Phase 2 配置热推送 HTTP handler。
//
// API 端点：
//   - POST /api/v1/config/hotpush   热推送配置到指定设备
//   - POST /api/v1/config/canary    灰度配置发布
//   - GET  /api/v1/config/versions  查询配置版本历史
//
// 设计要点：
//   - 热推送通过 TaskStore.CreateTask 下发 file 类型任务（写配置文件到目标路径）；
//   - 配置版本通过 ConfigStore.SetConfig/ConfigHistory 管理；
//   - 鉴权：需 config:read/config:write 权限（复用 cmdb 领域权限）。

import (
	"net/http"
	"strconv"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// handleConfigHotpush 处理 POST /api/v1/config/hotpush：热推送配置到指定设备。
// 请求体：{agentID, key, value, path, format, description}
// 行为：先 SetConfig 保存配置版本，再 CreateTask 下发 file 类型任务写配置文件。
func (s *Server) handleConfigHotpush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	caller, ok := s.requirePermission(w, r, "cmdb:write")
	if !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	var body struct {
		AgentID     string `json:"agentID"`
		Key         string `json:"key"`
		Value       string `json:"value"`
		Path        string `json:"path"`
		Format      string `json:"format"`
		Description string `json:"description"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	if body.AgentID == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "agentID is required"})
		return
	}
	if body.Key == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "key is required"})
		return
	}
	if body.Path == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}
	// 租户隔离（P0-6）：目标设备必须属于调用方租户，否则租户 A 可经配置热推
	// 向租户 B 的 agent 写任意文件（任务队列按 agent_id 寻址，无租户维度）。
	if _, ok := s.requireTenantAgent(w, body.AgentID, actx.TenantID); !ok {
		return
	}
	// 1. 保存配置版本到 ConfigStore
	item := &store.ConfigItem{
		Key:         body.Key,
		Value:       body.Value,
		Format:      body.Format,
		Description: body.Description,
		TenantID:    actx.TenantID,
		UpdatedBy:   caller.ID,
	}
	if item.Format == "" {
		item.Format = "text"
	}
	saved := s.store.SetConfig(r.Context(), item)

	// 2. 下发 file 类型任务（写配置文件到目标路径）
	task := &proto.Task{
		AgentID:  body.AgentID,
		TenantID: actx.TenantID,
		Type:     proto.TaskTypeFile,
		Content:  body.Value,
		Path:     body.Path,
	}
	created, err := s.store.CreateTask(r.Context(), task)
	if err != nil {
		// 缺口 3：任务落库失败不再装作已推送——配置版本虽已保存，但文件没下发到
		// 目标 agent，客户端必须看到失败而不是一个永远不会被执行的 taskID。
		writeInternalError(r.Context(), w, "config_hotpush.create_task", err)
		return
	}

	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: caller.ID, Action: "config_hotpush", Target: body.Key, Detail: sanitizeAuditDetail("agent=" + body.AgentID + " path=" + body.Path),
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"configKey":     body.Key,
		"configVersion": saved.Version,
		"taskID":        created.TaskID,
		"agentID":       body.AgentID,
		"status":        "pushed",
	})
}

// handleConfigCanary 处理 POST /api/v1/config/canary：灰度配置发布。
// 请求体：{agentIDs: [], key, value, path, format, percentage}
// 行为：保存配置版本，向指定设备批量下发 file 类型任务。
func (s *Server) handleConfigCanary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	caller, ok := s.requirePermission(w, r, "cmdb:write")
	if !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	var body struct {
		AgentIDs   []string `json:"agentIDs"`
		Key        string   `json:"key"`
		Value      string   `json:"value"`
		Path       string   `json:"path"`
		Format     string   `json:"format"`
		Percentage int      `json:"percentage"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	if len(body.AgentIDs) == 0 {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "agentIDs is required (non-empty)"})
		return
	}
	if body.Key == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "key is required"})
		return
	}
	if body.Path == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}
	if body.Percentage < 0 || body.Percentage > 100 {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "percentage must be between 0 and 100"})
		return
	}
	// 租户隔离（P0-6）：整批设备逐一校验，任一不属于调用方租户即整体拒绝（403）。
	// 先全量校验再落库：避免「已给本租户设备下发了配置、同时给外租户设备建了任务」的
	// 半成功状态——灰度发布按批语义处理，批内出现越权目标即视为恶意/错误调用。
	for _, agentID := range body.AgentIDs {
		if _, ok := s.requireTenantAgent(w, agentID, actx.TenantID); !ok {
			return
		}
	}
	// 1. 保存配置版本
	item := &store.ConfigItem{
		Key:       body.Key,
		Value:     body.Value,
		Format:    body.Format,
		TenantID:  actx.TenantID,
		UpdatedBy: caller.ID,
	}
	if item.Format == "" {
		item.Format = "text"
	}
	saved := s.store.SetConfig(r.Context(), item)

	// 2. 批量下发 file 类型任务
	tasks := make([]map[string]string, 0, len(body.AgentIDs))
	for _, agentID := range body.AgentIDs {
		task := &proto.Task{
			AgentID:  agentID,
			TenantID: actx.TenantID,
			Type:     proto.TaskTypeFile,
			Content:  body.Value,
			Path:     body.Path,
		}
		created, err := s.store.CreateTask(r.Context(), task)
		if err != nil {
			// 缺口 3：同 handleConfigHotpush——灰度推送中的一个目标落库失败即整体
			// 报错，不让客户端拿到"已推送"的假象（前面的已保存版本不回滚，可重试）。
			writeInternalError(r.Context(), w, "config_canary.create_task", err)
			return
		}
		tasks = append(tasks, map[string]string{
			"agentID": agentID,
			"taskID":  created.TaskID,
		})
	}

	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: caller.ID, Action: "config_canary", Target: body.Key, Detail: sanitizeAuditDetail("agents=" + strconv.Itoa(len(body.AgentIDs)) + " pct=" + strconv.Itoa(body.Percentage)),
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"configKey":     body.Key,
		"configVersion": saved.Version,
		"percentage":    body.Percentage,
		"tasks":         tasks,
		"status":        "canary_pushed",
	})
}

// handleConfigVersions 处理 GET /api/v1/config/versions：查询配置版本历史。
// 查询参数：?key=xxx（必填）
func (s *Server) handleConfigVersions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if _, ok := s.requirePermission(w, r, "cmdb:read"); !ok {
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if actx.TenantID == "" {
		paginate.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing actx.TenantID context (X-Tenant-ID required)"})
		return
	}
	key := r.URL.Query().Get("key")
	if key == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "key query parameter is required"})
		return
	}
	history := s.store.ConfigHistory(r.Context(), actx.TenantID, key)
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"key":      key,
		"versions": history,
	})
}
