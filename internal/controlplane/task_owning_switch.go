// task_owning_switch.go — 运行期切换「新任务归属」开关（TD-60 软回退，免重启）。
//
// 背景：切流阶段 TASK_SVC_OWNS_NEW_TASKS=true 时控制面本地建任务/批次会 409，将新任务
// 导向 task-svc。硬回退（关 TASK_SVC_PROXY_ENABLED）是启动期 mux 结构性的，需重启；
// 而「软回退」只需关闭增量开关——cutover.Router.TaskOwnsNewTasks() 每次请求都读
// os.Getenv("TASK_SVC_OWNS_NEW_TASKS")（无缓存），因此进程内 os.Setenv 立即生效。
//
// 本端点把这一操作做成受控管理动作：POST /api/v1/admin/service-routing/task-owning
// 鉴权 platform:write（admin-only）、写审计；只影响本进程生命周期，重启后回落启动环境变量。
package controlplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
)

const taskOwnsNewTasksEnv = "TASK_SVC_OWNS_NEW_TASKS"

// handleTaskOwningSwitch 处理 POST /api/v1/admin/service-routing/task-owning。
// 请求体：{"ownsNewTasks": true|false}。
func (s *Server) handleTaskOwningSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		paginate.JSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	u, ok := s.requireProd(w, r, "platform:write")
	if !ok {
		return
	}
	var body struct {
		OwnsNewTasks *bool `json:"ownsNewTasks"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.OwnsNewTasks == nil {
		paginate.JSONError(w, http.StatusBadRequest, `body must be {"ownsNewTasks": true|false}`)
		return
	}
	prev := os.Getenv(taskOwnsNewTasksEnv) == "true"
	val := "false"
	if *body.OwnsNewTasks {
		val = "true"
	}
	if err := os.Setenv(taskOwnsNewTasksEnv, val); err != nil {
		// 5xx 不回传原始 err.Error()（错误泄露门禁）：细节只进日志，客户端拿固定文案。
		logx.Error(r.Context(), "运行期切换 task 归属开关失败（os.Setenv）", err,
			"env", taskOwnsNewTasksEnv, "value", val)
		paginate.JSONError(w, http.StatusInternalServerError, "set env failed")
		return
	}
	tenantID, userID := "", ""
	if u != nil {
		tenantID, userID = u.TenantID, u.ID
	}
	if s.store != nil {
		s.audit(r.Context(), &proto.AuditEvent{
			TenantID: tenantID,
			UserID:   userID,
			Action:   "cutover_task_owning_switch",
			Target:   r.URL.Path,
			Detail:   sanitizeAuditDetail(fmt.Sprintf("TASK_SVC_OWNS_NEW_TASKS %v -> %s", prev, val)),
		})
	}
	logx.Warn(r.Context(), "运行期切换 task 增量归属开关（软回退）",
		"from", prev, "to", val, "actor", userID)
	paginate.WriteJSON(w, http.StatusOK, map[string]any{
		"ownsNewTasks": *body.OwnsNewTasks,
		"env":          taskOwnsNewTasksEnv,
		"source":       "runtime",
		"note":         "进程内 os.Setenv，Router 请求时读取立即生效；重启后回落启动环境变量；总闸 TASK_SVC_PROXY_ENABLED 为启动期（硬回退需重启）",
	})
}
