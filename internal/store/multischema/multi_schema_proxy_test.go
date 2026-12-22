// multi_schema_proxy_test.go 测试 MultiSchemaStore 的代理方法路由。
//
// 覆盖范围（用 MemoryStore 作为 mock factory，无需 MySQL）：
//   - 全局路由（globalStore）：RBAC / K8s / 模板 / 刷新令牌 / 告警治理 / Agent 日志
//   - 租户路由（storeFor）：告警规则 / 配额 / 任务审批 / 设备指标 / 任务查询
//
// 测试策略与 multi_schema_test.go 一致：注入 mockStoreFactory（MemoryStore mock）。
package multischema

import (
	"context"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
)

// newTestMultiSchema 构造测试用 MultiSchemaStore（MemoryStore mock factory）。
// 返回 MultiSchemaStore 和已创建 schema 名列表（供调试）。
func newTestMultiSchema() (*MultiSchemaStore, *[]string) {
	created := []string{}
	m := newMultiSchemaWithFactory(DefaultSchemaNamer("opsmesh_tenant_"), mockStoreFactory(&created))
	return m, &created
}

// ============================================================================
// 全局路由代理：RBAC / K8s / 模板 / 刷新令牌 / 告警治理 / Agent 日志
// ============================================================================

// TestMultiSchemaStore_GlobalProxy_RBAC 验证 RBAC 代理方法路由到全局 store。
func TestMultiSchemaStore_GlobalProxy_RBAC(t *testing.T) {
	m, _ := newTestMultiSchema()

	// 预填充用户应可见
	if got := m.GetUser(context.Background(), "user-admin"); got == nil {
		t.Fatal("GetUser 预填充 admin 应存在")
	}
	if got := m.GetUserByUsername(context.Background(), "admin"); got == nil {
		t.Fatal("GetUserByUsername 预填充 admin 应存在")
	}
	if got := m.GetUser(context.Background(), "nope"); got != nil {
		t.Fatal("GetUser 不存在应返回 nil")
	}

	// CreateUser
	u := m.CreateUser(context.Background(), &User{Username: "proxy-user", PasswordHash: "h", RoleIDs: []string{"role-viewer"}})
	if u == nil || u.ID == "" {
		t.Fatal("CreateUser 代理失败")
	}
	// UpdateUser
	if !m.UpdateUser(context.Background(), &User{ID: u.ID, Email: "proxy@test.com"}) {
		t.Fatal("UpdateUser 代理失败")
	}
	// ChangePassword
	if !m.ChangePassword(context.Background(), u.ID, "newhash") {
		t.Fatal("ChangePassword 代理失败")
	}
	// ListUsers
	if list := m.ListUsers(context.Background()); len(list) < 4 {
		t.Fatalf("ListUsers = %d, want >= 4", len(list))
	}
	// DeleteUser
	if !m.DeleteUser(context.Background(), u.ID) {
		t.Fatal("DeleteUser 代理失败")
	}

	// Role
	r := m.CreateRole(context.Background(), &Role{Name: "proxy-role", Permissions: []string{"device:read"}})
	if r == nil {
		t.Fatal("CreateRole 代理失败")
	}
	if m.GetRole(context.Background(), r.ID) == nil {
		t.Fatal("GetRole 代理失败")
	}
	if !m.UpdateRole(context.Background(), &Role{ID: r.ID, Description: "updated"}) {
		t.Fatal("UpdateRole 代理失败")
	}
	if list := m.ListRoles(context.Background()); len(list) < 4 {
		t.Fatalf("ListRoles = %d, want >= 4", len(list))
	}
	if !m.DeleteRole(context.Background(), r.ID) {
		t.Fatal("DeleteRole 代理失败")
	}

	// Permission
	if perms := m.ListPermissions(context.Background()); len(perms) == 0 {
		t.Fatal("ListPermissions 代理失败")
	}
}

// TestMultiSchemaStore_GlobalProxy_K8s 验证 K8s 集群代理方法路由到全局 store。
func TestMultiSchemaStore_GlobalProxy_K8s(t *testing.T) {
	m, _ := newTestMultiSchema()

	c := &K8sCluster{Name: "proxy-cluster", Server: "https://1.2.3.4:6443", Kubeconfig: "cfg", Status: "online"}
	if err := m.SaveK8sCluster(context.Background(), c); err != nil {
		t.Fatalf("SaveK8sCluster 代理失败: %v", err)
	}
	if got := m.GetK8sCluster(context.Background(), c.ID); got == nil || got.Name != "proxy-cluster" {
		t.Fatalf("GetK8sCluster 代理失败: %+v", got)
	}
	if list := m.ListK8sClusters(context.Background(), ""); len(list) != 1 {
		t.Fatalf("ListK8sClusters = %d, want 1", len(list))
	}
	if !m.DeleteK8sCluster(context.Background(), c.ID) {
		t.Fatal("DeleteK8sCluster 代理失败")
	}
}

// TestMultiSchemaStore_GlobalProxy_Templates 验证 OS/中间件模板代理方法路由到全局 store。
func TestMultiSchemaStore_GlobalProxy_Templates(t *testing.T) {
	m, _ := newTestMultiSchema()

	// OS 模板
	ot := &OSTemplate{Name: "proxy-centos", OS: "centos", Version: "7"}
	if err := m.SaveOSTemplate(context.Background(), ot); err != nil {
		t.Fatalf("SaveOSTemplate 代理失败: %v", err)
	}
	if got := m.GetOSTemplate(context.Background(), ot.ID); got == nil || got.Name != "proxy-centos" {
		t.Fatalf("GetOSTemplate 代理失败: %+v", got)
	}
	if list := m.ListOSTemplates(context.Background(), ""); len(list) != 1 {
		t.Fatalf("ListOSTemplates = %d, want 1", len(list))
	}
	if !m.DeleteOSTemplate(context.Background(), ot.ID) {
		t.Fatal("DeleteOSTemplate 代理失败")
	}

	// 中间件模板
	mt := &MiddlewareTemplate{Name: "proxy-mysql", Type: "mysql", Version: "8.0"}
	if err := m.SaveMiddlewareTemplate(context.Background(), mt); err != nil {
		t.Fatalf("SaveMiddlewareTemplate 代理失败: %v", err)
	}
	if got := m.GetMiddlewareTemplate(context.Background(), mt.ID); got == nil || got.Name != "proxy-mysql" {
		t.Fatalf("GetMiddlewareTemplate 代理失败: %+v", got)
	}
	if list := m.ListMiddlewareTemplates(context.Background(), ""); len(list) != 1 {
		t.Fatalf("ListMiddlewareTemplates = %d, want 1", len(list))
	}
	if !m.DeleteMiddlewareTemplate(context.Background(), mt.ID) {
		t.Fatal("DeleteMiddlewareTemplate 代理失败")
	}
}

// TestMultiSchemaStore_GlobalProxy_RefreshToken 验证刷新令牌代理方法路由到全局 store。
func TestMultiSchemaStore_GlobalProxy_RefreshToken(t *testing.T) {
	m, _ := newTestMultiSchema()

	rt := &RefreshToken{TokenHash: "proxy-hash", UserID: "u1", ExpiresAt: time.Now().Add(24 * time.Hour)}
	if err := m.SaveRefreshToken(context.Background(), rt); err != nil {
		t.Fatalf("SaveRefreshToken 代理失败: %v", err)
	}
	if got := m.GetRefreshToken(context.Background(), "proxy-hash"); got == nil || got.UserID != "u1" {
		t.Fatalf("GetRefreshToken 代理失败: %+v", got)
	}
	// ConsumeRefreshToken
	got, ok := m.ConsumeRefreshToken(context.Background(), "proxy-hash")
	if !ok || got == nil {
		t.Fatal("ConsumeRefreshToken 代理失败")
	}
	// 二次消费失败
	if _, ok := m.ConsumeRefreshToken(context.Background(), "proxy-hash"); ok {
		t.Fatal("二次 ConsumeRefreshToken 应失败")
	}
	// 重新保存后 Delete
	m.SaveRefreshToken(context.Background(), &RefreshToken{TokenHash: "proxy-hash2", UserID: "u2"})
	if !m.DeleteRefreshToken(context.Background(), "proxy-hash2") {
		t.Fatal("DeleteRefreshToken 代理失败")
	}
}

// TestMultiSchemaStore_GlobalProxy_AlertGov 验证告警治理代理方法路由到全局 store。
func TestMultiSchemaStore_GlobalProxy_AlertGov(t *testing.T) {
	m, _ := newTestMultiSchema()

	// Silence
	s := m.CreateSilence(context.Background(), &SilenceRule{Reason: "proxy-silence", MatchLabels: map[string]string{"severity": "critical"}})
	if s == nil || s.ID == "" {
		t.Fatal("CreateSilence 代理失败")
	}
	if got := m.GetSilence(context.Background(), s.ID); got == nil || got.Reason != "proxy-silence" {
		t.Fatalf("GetSilence 代理失败: %+v", got)
	}
	if list := m.ListSilences(context.Background(), ""); len(list) != 1 {
		t.Fatalf("ListSilences = %d, want 1", len(list))
	}
	if !m.DeleteSilence(context.Background(), s.ID, "") {
		t.Fatal("DeleteSilence 代理失败")
	}

	// NotifyChannel
	c := m.CreateNotifyChannel(context.Background(), &NotifyChannel{Name: "proxy-ch", Type: "dingtalk", Enabled: true})
	if c == nil || c.ID == "" {
		t.Fatal("CreateNotifyChannel 代理失败")
	}
	if !m.UpdateNotifyChannel(context.Background(), &NotifyChannel{ID: c.ID, Name: "updated-ch"}) {
		t.Fatal("UpdateNotifyChannel 代理失败")
	}
	if got := m.GetNotifyChannel(context.Background(), c.ID); got == nil || got.Name != "updated-ch" {
		t.Fatalf("GetNotifyChannel 代理失败: %+v", got)
	}
	if list := m.ListNotifyChannels(context.Background(), ""); len(list) != 1 {
		t.Fatalf("ListNotifyChannels = %d, want 1", len(list))
	}
	if !m.DeleteNotifyChannel(context.Background(), c.ID, "") {
		t.Fatal("DeleteNotifyChannel 代理失败")
	}

	// NotifyTemplate
	tpl := m.CreateNotifyTemplate(context.Background(), &NotifyTemplate{Name: "proxy-tpl", Type: "alert", Title: "t", Body: "b"})
	if tpl == nil || tpl.ID == "" {
		t.Fatal("CreateNotifyTemplate 代理失败")
	}
	if !m.UpdateNotifyTemplate(context.Background(), &NotifyTemplate{ID: tpl.ID, Title: "updated"}) {
		t.Fatal("UpdateNotifyTemplate 代理失败")
	}
	if got := m.GetNotifyTemplate(context.Background(), tpl.ID); got == nil || got.Title != "updated" {
		t.Fatalf("GetNotifyTemplate 代理失败: %+v", got)
	}
	if list := m.ListNotifyTemplates(context.Background(), ""); len(list) != 1 {
		t.Fatalf("ListNotifyTemplates = %d, want 1", len(list))
	}
	if !m.DeleteNotifyTemplate(context.Background(), tpl.ID, "") {
		t.Fatal("DeleteNotifyTemplate 代理失败")
	}
}

// TestMultiSchemaStore_GlobalProxy_AgentLogs 验证 Agent 日志代理方法路由到全局 store。
func TestMultiSchemaStore_GlobalProxy_AgentLogs(t *testing.T) {
	m, _ := newTestMultiSchema()

	report := &proto.LogReport{
		AgentID: "agent-1", LogName: "/var/log/syslog",
		Lines: []proto.LogLine{{Message: "line1"}},
	}
	if err := m.SaveLogs(context.Background(), "t1", report); err != nil {
		t.Fatalf("SaveLogs 代理失败: %v", err)
	}
	got := m.AgentLogs(context.Background(), "t1", "", "")
	if len(got) != 1 {
		t.Fatalf("AgentLogs = %d, want 1", len(got))
	}
	if got[0].TenantID != "t1" {
		t.Fatalf("TenantID = %q, want t1", got[0].TenantID)
	}
	// nil 入参
	if err := m.SaveLogs(context.Background(), "t1", nil); err != nil {
		t.Fatal("SaveLogs(nil) 应返回 nil")
	}
}

// ============================================================================
// 租户路由代理：告警规则 / 配额 / 任务审批 / 设备指标 / 任务查询
// ============================================================================

// TestMultiSchemaStore_TenantProxy_AlertRule 验证告警规则代理方法按 tenantID 路由。
func TestMultiSchemaStore_TenantProxy_AlertRule(t *testing.T) {
	m, _ := newTestMultiSchema()

	// CreateAlertRule（从 r.TenantID 路由）
	r := m.CreateAlertRule(context.Background(), &AlertRule{TenantID: "t1", Metric: "cpu", Op: ">", Threshold: 90, Enabled: true})
	if r == nil || r.ID == "" {
		t.Fatal("CreateAlertRule 代理失败")
	}
	// ListAlertRules（直接用 tenantID 路由）
	if list := m.ListAlertRules(context.Background(), "t1"); len(list) != 1 {
		t.Fatalf("ListAlertRules(t1) = %d, want 1", len(list))
	}
	// GetAlertRule（遍历所有 schema）
	if got := m.GetAlertRule(context.Background(), r.ID); got == nil || got.Metric != "cpu" {
		t.Fatalf("GetAlertRule 代理失败: %+v", got)
	}
	// UpdateAlertRule（遍历所有 schema）
	r.Threshold = 95
	if !m.UpdateAlertRule(context.Background(), r) {
		t.Fatal("UpdateAlertRule 代理失败")
	}
	// DeleteAlertRule（遍历所有 schema）
	if !m.DeleteAlertRule(context.Background(), r.ID, "t1") {
		t.Fatal("DeleteAlertRule 代理失败")
	}
	// nil 入参
	if m.CreateAlertRule(context.Background(), nil) != nil {
		t.Fatal("CreateAlertRule(nil) 应返回 nil")
	}
	if m.UpdateAlertRule(context.Background(), nil) {
		t.Fatal("UpdateAlertRule(nil) 应返回 false")
	}
}

// TestMultiSchemaStore_TenantProxy_Quota 验证配额代理方法按 tenantID 路由。
func TestMultiSchemaStore_TenantProxy_Quota(t *testing.T) {
	m, _ := newTestMultiSchema()

	cfg := &QuotaConfig{MaxDevices: 100, MaxTasks: 50}
	if err := m.SetQuota(context.Background(), "t1", cfg); err != nil {
		t.Fatalf("SetQuota 代理失败: %v", err)
	}
	got, err := m.GetQuota(context.Background(), "t1")
	if err != nil || got == nil || got.MaxDevices != 100 {
		t.Fatalf("GetQuota 代理失败: (%+v, %v)", got, err)
	}
	// 空租户
	if got, _ := m.GetQuota(context.Background(), ""); got != nil {
		t.Fatal("GetQuota(\"\") 应返回 nil")
	}
	if err := m.SetQuota(context.Background(), "", cfg); err == nil {
		t.Fatal("SetQuota(\"\") 应报错")
	}
}

// TestMultiSchemaStore_TenantProxy_ApproveReject 验证任务审批代理方法按 tenantID 路由。
func TestMultiSchemaStore_TenantProxy_ApproveReject(t *testing.T) {
	m, _ := newTestMultiSchema()

	// 先注册 agent + 创建审批任务
	a := m.Register(context.Background(), &proto.AgentInfo{AgentID: "agent-1", Segment: "seg-a", TenantID: "t1"})
	tk, err := m.CreateTask(context.Background(), &proto.Task{AgentID: a.AgentID, TenantID: "t1", Type: "shell", Command: "danger", ApprovalRequired: true})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if tk.Status != "pending_approval" {
		t.Fatalf("审批任务状态 = %q, want pending_approval", tk.Status)
	}
	// ApproveTask
	if !m.ApproveTask(context.Background(), tk.TaskID, "t1", "u1") {
		t.Fatal("ApproveTask 代理失败")
	}
	if got := m.TaskByID(context.Background(), tk.TaskID); got.Status != "pending" {
		t.Fatalf("审批后状态 = %q, want pending", got.Status)
	}
	// RejectTask（创建另一个审批任务）
	tk2, err := m.CreateTask(context.Background(), &proto.Task{AgentID: a.AgentID, TenantID: "t1", Type: "shell", Command: "danger2", ApprovalRequired: true})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if !m.RejectTask(context.Background(), tk2.TaskID, "t1", "u1") {
		t.Fatal("RejectTask 代理失败")
	}
	if got := m.TaskByID(context.Background(), tk2.TaskID); got.Status != "rejected" {
		t.Fatalf("驳回后状态 = %q, want rejected", got.Status)
	}
	// 空租户
	if m.ApproveTask(context.Background(), "nope", "", "") {
		t.Fatal("ApproveTask 空租户应返回 false")
	}
	if m.RejectTask(context.Background(), "nope", "", "") {
		t.Fatal("RejectTask 空租户应返回 false")
	}
}

// TestMultiSchemaStore_TenantProxy_DeviceMetrics 验证设备指标代理方法经反查索引路由。
func TestMultiSchemaStore_TenantProxy_DeviceMetrics(t *testing.T) {
	m, _ := newTestMultiSchema()

	// 注册 agent（建立 agentTenant 反查索引）
	a := m.Register(context.Background(), &proto.AgentInfo{AgentID: "agent-1", Segment: "seg-a", TenantID: "t1"})
	devID := "dev-" + a.AgentID
	// UpsertDevice 建立 deviceTenant 反查索引（Register 不建 device 索引）
	m.UpsertDevice(context.Background(), &proto.DeviceInfo{DeviceID: devID, Segment: "seg-a", TenantID: "t1", AgentID: a.AgentID, State: "online"})

	// StoreDeviceMetrics
	metrics := &proto.DeviceMetrics{DeviceID: devID, CPU: proto.CPUMetrics{Cores: 4, Usage: 50}}
	m.StoreDeviceMetrics(context.Background(), devID, metrics)
	// DeviceMetrics
	got := m.DeviceMetrics(context.Background(), devID)
	if got == nil || got.CPU.Cores != 4 {
		t.Fatalf("DeviceMetrics 代理失败: %+v", got)
	}
	// DeviceMetricsHistory
	m.StoreDeviceMetrics(context.Background(), devID, &proto.DeviceMetrics{DeviceID: devID, CPU: proto.CPUMetrics{Cores: 8}, CollectedAt: time.Now()})
	if hist := m.DeviceMetricsHistory(context.Background(), devID, time.Time{}); len(hist) != 2 {
		t.Fatalf("DeviceMetricsHistory = %d, want 2", len(hist))
	}
	// 未知设备
	if got := m.DeviceMetrics(context.Background(), "unknown-dev"); got != nil {
		t.Fatal("DeviceMetrics 未知设备应返回 nil")
	}
	m.StoreDeviceMetrics(context.Background(), "unknown-dev", metrics)       // 不应 panic
	m.DeviceMetricsHistory(context.Background(), "unknown-dev", time.Time{}) // 不应 panic
	// AgentSecret
	if got := m.AgentSecret(context.Background(), a.AgentID); got == "" {
		t.Fatal("AgentSecret 代理失败")
	}
	if got := m.AgentSecret(context.Background(), "unknown-agent"); got != "" {
		t.Fatal("AgentSecret 未知 agent 应返回空串")
	}
}

// TestMultiSchemaStore_TenantProxy_TaskQueries 验证任务查询代理方法经反查索引路由。
func TestMultiSchemaStore_TenantProxy_TaskQueries(t *testing.T) {
	m, _ := newTestMultiSchema()

	// 注册 agent + 创建任务（建立 taskTenant 反查索引）
	a := m.Register(context.Background(), &proto.AgentInfo{AgentID: "agent-1", Segment: "seg-a", TenantID: "t1"})
	tk, err := m.CreateTask(context.Background(), &proto.Task{AgentID: a.AgentID, TenantID: "t1", Type: "shell", Command: "echo"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	// TaskByID
	if got := m.TaskByID(context.Background(), tk.TaskID); got == nil || got.TaskID != tk.TaskID {
		t.Fatalf("TaskByID 代理失败: %+v", got)
	}
	// 未知 taskID
	if m.TaskByID(context.Background(), "nope") != nil {
		t.Fatal("TaskByID 未知应返回 nil")
	}
	// GetTasks
	if got := m.GetTasks(context.Background(), a.AgentID); len(got) != 1 {
		t.Fatalf("GetTasks = %d, want 1", len(got))
	}
	// ClaimTask + TaskResult
	m.ClaimTask(context.Background(), a.AgentID)
	m.SubmitResult(context.Background(), &proto.TaskResult{TaskID: tk.TaskID, AgentID: a.AgentID, ExitCode: 0, Stdout: "ok"})
	if got := m.TaskResult(context.Background(), tk.TaskID); got == nil || got.Stdout != "ok" {
		t.Fatalf("TaskResult 代理失败: %+v", got)
	}
	// TasksByParent（创建带 ParentID 的任务）
	m.CreateTask(context.Background(), &proto.Task{AgentID: a.AgentID, TenantID: "t1", Type: "shell", Command: "child", ParentID: tk.TaskID})
	if got := m.TasksByParent(context.Background(), tk.TaskID); len(got) != 1 {
		t.Fatalf("TasksByParent = %d, want 1", len(got))
	}
	// CancelledTaskIDs
	m.CreateTask(context.Background(), &proto.Task{AgentID: a.AgentID, TenantID: "t1", Type: "shell", Command: "cancel-me"})
	// 取消最后一个任务
	tasks := m.GetTasks(context.Background(), a.AgentID)
	if len(tasks) > 0 {
		m.CancelTask(context.Background(), tasks[len(tasks)-1].TaskID, "t1")
	}
	// CancelTask 代理
	if m.CancelTask(context.Background(), "nope", "t1") {
		t.Fatal("CancelTask 不存在应返回 false")
	}
}

// TestMultiSchemaStore_TenantProxy_Alerts 验证告警代理方法按 tenantID 路由。
func TestMultiSchemaStore_TenantProxy_Alerts(t *testing.T) {
	m, _ := newTestMultiSchema()

	// AddAlert（从 a.TenantID 路由）
	m.AddAlert(context.Background(), &proto.Alert{AlertID: "a1", TenantID: "t1", DeviceID: "d1", Severity: "critical"})
	// Alerts
	if got := m.Alerts(context.Background(), "t1"); len(got) != 1 {
		t.Fatalf("Alerts(t1) = %d, want 1", len(got))
	}
	// Alert（遍历所有 schema）
	if got := m.Alert(context.Background(), "a1"); got == nil || got.Severity != "critical" {
		t.Fatalf("Alert 代理失败: %+v", got)
	}
	// AckAlert
	if !m.AckAlert(context.Background(), "a1", "t1", "u1") {
		t.Fatal("AckAlert 代理失败")
	}
	// SilenceAlert
	if !m.SilenceAlert(context.Background(), "a1", "t1", "u1", time.Time{}, "维护") {
		t.Fatal("SilenceAlert 代理失败")
	}
	// nil 入参
	m.AddAlert(context.Background(), nil) // 不应 panic
	// 空租户
	if m.Alerts(context.Background(), "") != nil {
		t.Fatal("Alerts(\"\") 应返回 nil（空租户路由失败）")
	}
}

// ============================================================================
// 构造方法：NewMultiSchemaStore / WithBus / WithSecret
// ============================================================================

// TestMultiSchemaStore_NewWithBusSecret 验证 NewMultiSchemaStore 构造 + WithBus/WithSecret 注入。
// NewMultiSchemaStore 不创建 SQLStore（惰性创建），无需数据库连接。
func TestMultiSchemaStore_NewWithBusSecret(t *testing.T) {
	namer := DefaultSchemaNamer("opsmesh_tenant_")
	m, err := NewMultiSchemaStore("root:@tcp(127.0.0.1:3306)/base", "", "", namer)
	if err != nil {
		t.Fatalf("NewMultiSchemaStore err = %v", err)
	}
	if m == nil {
		t.Fatal("NewMultiSchemaStore 返回 nil")
	}
	// nil namer 报错
	if _, err := NewMultiSchemaStore("", "", "", nil); err == nil {
		t.Fatal("NewMultiSchemaStore nil namer 应报错")
	}
	// WithBus
	bus := &recordingBus{}
	m.WithBus(bus)
	// WithSecret
	m.WithSecret("test-secret")
	m.WithSecret("") // 空密钥不覆盖
	// WithDemo
	m.WithDemo(true)
}
