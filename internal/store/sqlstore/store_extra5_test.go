// store_extra5_test.go 补全 SQLStore 在 DB 不可达时的错误路径测试。
package sqlstore

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/storekit"
)

// newSQLStoreWithBadDB 构造一个 DB 指向不可达端口的 SQLStore。
func newSQLStoreWithBadDB() *SQLStore {
	db, _ := sql.Open("mysql", "root:@tcp(127.0.0.1:1)/test?parseTime=true&timeout=1s")
	return &SQLStore{
		db:               db,
		dialect:          mysqlDialect{},
		secret:           "test-secret",
		deviceMetrics:    make(map[string]*storekit.MetricsRing),
		agentSecretCache: make(map[string]string),
	}
}

func TestSQLStore_GetUser_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if u := s.GetUser(context.Background(), "u1"); u != nil {
		t.Fatal("GetUser DB 不可达应返回 nil")
	}
}

func TestSQLStore_GetUserByUsername_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if u := s.GetUserByUsername(context.Background(), "admin"); u != nil {
		t.Fatal("GetUserByUsername DB 不可达应返回 nil")
	}
}

func TestSQLStore_ListUsers_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if u := s.ListUsers(context.Background()); u != nil {
		t.Fatal("ListUsers DB 不可达应返回 nil")
	}
}

func TestSQLStore_CreateUser_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if u := s.CreateUser(context.Background(), &User{ID: "u1", Username: "test"}); u != nil {
		t.Fatal("CreateUser DB 不可达应返回 nil")
	}
}

func TestSQLStore_GetRole_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.GetRole(context.Background(), "r1"); r != nil {
		t.Fatal("GetRole DB 不可达应返回 nil")
	}
}

func TestSQLStore_ListRoles_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.ListRoles(context.Background()); r != nil {
		t.Fatal("ListRoles DB 不可达应返回 nil")
	}
}

func TestSQLStore_ListK8sClusters_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if c := s.ListK8sClusters(context.Background(), "t1"); c != nil {
		t.Fatal("ListK8sClusters DB 不可达应返回 nil")
	}
}

func TestSQLStore_GetK8sCluster_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if c := s.GetK8sCluster(context.Background(), "k1"); c != nil {
		t.Fatal("GetK8sCluster DB 不可达应返回 nil")
	}
}

func TestSQLStore_SaveK8sCluster_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if err := s.SaveK8sCluster(context.Background(), &K8sCluster{ID: "k1", TenantID: "t1"}); err == nil {
		t.Fatal("SaveK8sCluster DB 不可达应返回错误")
	}
}

func TestSQLStore_DeleteK8sCluster_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.DeleteK8sCluster(context.Background(), "k1") {
		t.Fatal("DeleteK8sCluster DB 不可达应返回 false")
	}
}

func TestSQLStore_Agents_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if a := s.Agents(context.Background(), "t1"); a != nil {
		t.Fatal("Agents DB 不可达应返回 nil")
	}
}

func TestSQLStore_Agent_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if a := s.Agent(context.Background(), "a1"); a != nil {
		t.Fatal("Agent DB 不可达应返回 nil")
	}
}

func TestSQLStore_Device_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if d := s.Device(context.Background(), "d1"); d != nil {
		t.Fatal("Device DB 不可达应返回 nil")
	}
}

func TestSQLStore_Alerts_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if a := s.Alerts(context.Background(), "t1"); a != nil {
		t.Fatal("Alerts DB 不可达应返回 nil")
	}
}

func TestSQLStore_Alert_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if a := s.Alert(context.Background(), "alert-1"); a != nil {
		t.Fatal("Alert DB 不可达应返回 nil")
	}
}

func TestSQLStore_ListAlertRules_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.ListAlertRules(context.Background(), "t1"); r != nil {
		t.Fatal("ListAlertRules DB 不可达应返回 nil")
	}
}

func TestSQLStore_DeleteAlertRule_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.DeleteAlertRule(context.Background(), "ar1", "default") {
		t.Fatal("DeleteAlertRule DB 不可达应返回 false")
	}
}

func TestSQLStore_Audits_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if a := s.Audits(context.Background()); a != nil {
		t.Fatal("Audits DB 不可达应返回 nil")
	}
}

func TestSQLStore_QueryAudits_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if a := s.QueryAudits(context.Background(), "t1", "", time.Time{}, time.Time{}, 100); a != nil {
		t.Fatal("QueryAudits DB 不可达应返回 nil")
	}
}

func TestSQLStore_GetTasks_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.GetTasks(context.Background(), "a1"); r != nil {
		t.Fatal("GetTasks DB 不可达应返回 nil")
	}
}

func TestSQLStore_AllTasks_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.AllTasks(context.Background(), "t1"); r != nil {
		t.Fatal("AllTasks DB 不可达应返回 nil")
	}
}

func TestSQLStore_TaskByID_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.TaskByID(context.Background(), "t1"); r != nil {
		t.Fatal("TaskByID DB 不可达应返回 nil")
	}
}

func TestSQLStore_Results_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.Results(context.Background(), "a1"); r != nil {
		t.Fatal("Results DB 不可达应返回 nil")
	}
}

func TestSQLStore_ClaimTask_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.ClaimTask(context.Background(), "a1"); r != nil {
		t.Fatal("ClaimTask DB 不可达应返回 nil")
	}
}

func TestSQLStore_PendingDepth_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if d := s.PendingDepth(context.Background()); d != 0 {
		t.Fatalf("PendingDepth DB 不可达应返回 0, got %d", d)
	}
}

func TestSQLStore_ListOSTemplates_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.ListOSTemplates(context.Background(), "t1"); r != nil {
		t.Fatal("ListOSTemplates DB 不可达应返回 nil")
	}
}

func TestSQLStore_GetOSTemplate_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.GetOSTemplate(context.Background(), "os1"); r != nil {
		t.Fatal("GetOSTemplate DB 不可达应返回 nil")
	}
}

func TestSQLStore_SaveOSTemplate_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if err := s.SaveOSTemplate(context.Background(), &OSTemplate{ID: "os1", TenantID: "t1"}); err == nil {
		t.Fatal("SaveOSTemplate DB 不可达应返回错误")
	}
}

func TestSQLStore_ListMiddlewareTemplates_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.ListMiddlewareTemplates(context.Background(), "t1"); r != nil {
		t.Fatal("ListMiddlewareTemplates DB 不可达应返回 nil")
	}
}

func TestSQLStore_GetMiddlewareTemplate_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.GetMiddlewareTemplate(context.Background(), "mw1"); r != nil {
		t.Fatal("GetMiddlewareTemplate DB 不可达应返回 nil")
	}
}

func TestSQLStore_SaveMiddlewareTemplate_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if err := s.SaveMiddlewareTemplate(context.Background(), &MiddlewareTemplate{ID: "mw1", TenantID: "t1"}); err == nil {
		t.Fatal("SaveMiddlewareTemplate DB 不可达应返回错误")
	}
}

func TestSQLStore_SaveRefreshToken_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if err := s.SaveRefreshToken(context.Background(), &RefreshToken{TokenHash: "h1"}); err == nil {
		t.Fatal("SaveRefreshToken DB 不可达应返回错误")
	}
}

func TestSQLStore_GetRefreshToken_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.GetRefreshToken(context.Background(), "h1"); r != nil {
		t.Fatal("GetRefreshToken DB 不可达应返回 nil")
	}
}

func TestSQLStore_DeleteRefreshToken_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.DeleteRefreshToken(context.Background(), "h1") {
		t.Fatal("DeleteRefreshToken DB 不可达应返回 false")
	}
}

func TestSQLStore_ConsumeRefreshToken_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	rt, ok := s.ConsumeRefreshToken(context.Background(), "h1")
	if rt != nil || ok {
		t.Fatal("ConsumeRefreshToken DB 不可达应返回 nil, false")
	}
}

func TestSQLStore_CreateSilence_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.CreateSilence(context.Background(), &SilenceRule{ID: "s1", TenantID: "t1"}); r != nil {
		t.Fatal("CreateSilence DB 不可达应返回 nil")
	}
}

func TestSQLStore_ListSilences_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.ListSilences(context.Background(), "t1"); r != nil {
		t.Fatal("ListSilences DB 不可达应返回 nil")
	}
}

func TestSQLStore_GetSilence_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.GetSilence(context.Background(), "s1"); r != nil {
		t.Fatal("GetSilence DB 不可达应返回 nil")
	}
}

func TestSQLStore_DeleteSilence_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.DeleteSilence(context.Background(), "s1", "t1") {
		t.Fatal("DeleteSilence DB 不可达应返回 false")
	}
}

func TestSQLStore_CreateNotifyChannel_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.CreateNotifyChannel(context.Background(), &NotifyChannel{ID: "ch1", TenantID: "t1"}); r != nil {
		t.Fatal("CreateNotifyChannel DB 不可达应返回 nil")
	}
}

func TestSQLStore_ListNotifyChannels_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.ListNotifyChannels(context.Background(), "t1"); r != nil {
		t.Fatal("ListNotifyChannels DB 不可达应返回 nil")
	}
}

func TestSQLStore_CreateNotifyTemplate_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.CreateNotifyTemplate(context.Background(), &NotifyTemplate{ID: "tpl1", TenantID: "t1"}); r != nil {
		t.Fatal("CreateNotifyTemplate DB 不可达应返回 nil")
	}
}

func TestSQLStore_ListNotifyTemplates_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.ListNotifyTemplates(context.Background(), "t1"); r != nil {
		t.Fatal("ListNotifyTemplates DB 不可达应返回 nil")
	}
}

func TestSQLStore_Provision_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	_, _, err := s.Provision(context.Background(), "d1", "host", "t1")
	if err == nil {
		t.Fatal("Provision DB 不可达应返回错误")
	}
}

func TestSQLStore_IssueToken_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	_, err := s.IssueToken(context.Background(), "d1", "t1", 15*time.Minute)
	if err == nil {
		t.Fatal("IssueToken DB 不可达应返回错误")
	}
}

func TestSQLStore_ConsumeToken_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if _, _, ok := s.ConsumeToken(context.Background(), "tok1"); ok {
		t.Fatal("ConsumeToken DB 不可达应返回 false")
	}
}

func TestSQLStore_GetQuota_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	cfg, err := s.GetQuota(context.Background(), "t1")
	if cfg != nil || err != nil {
		t.Fatalf("GetQuota DB 不可达应返回 nil, nil, got %+v, %v", cfg, err)
	}
}

func TestSQLStore_SetQuota_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if err := s.SetQuota(context.Background(), "t1", &QuotaConfig{}); err == nil {
		t.Fatal("SetQuota DB 不可达应返回错误")
	}
}

// TestSQLStore_CreateTask_BadDB 验证 CreateTask 在 DB 不可达时**返回错误**。
//
// 2026-10-12 缺口 3 反转：原判据是"DB 不可达仍应返回 task"——INSERT 失败时把入参
// 当成已落库返回，handler 据此给客户端 201，而库里没有这条任务、agent 永远领不到。
// 现在契约为 (task, error)：INSERT 失败必须返回 nil task + error。
func TestSQLStore_CreateTask_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	tIn := &proto.Task{TaskID: "t1", AgentID: "a1", TenantID: "t1"}
	tOut, err := s.CreateTask(context.Background(), tIn)
	if err == nil {
		t.Fatal("CreateTask DB 不可达应返回错误（缺口 3：不得返回入参装作已落库）")
	}
	if tOut != nil {
		t.Fatalf("CreateTask DB 不可达应返回 nil task，实得 %+v", tOut)
	}
}

func TestSQLStore_ApproveTask_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.ApproveTask(context.Background(), "t1", "t1", "admin") {
		t.Fatal("ApproveTask DB 不可达应返回 false")
	}
}

func TestSQLStore_RejectTask_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.RejectTask(context.Background(), "t1", "t1", "admin") {
		t.Fatal("RejectTask DB 不可达应返回 false")
	}
}

func TestSQLStore_CancelTask_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.CancelTask(context.Background(), "t1", "t1") {
		t.Fatal("CancelTask DB 不可达应返回 false")
	}
}

// ============================================================================
// 补充更多 BadDB 错误路径
// ============================================================================

func TestSQLStore_AddAlert_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	s.AddAlert(context.Background(), &proto.Alert{AlertID: "a1"}) // 不应 panic
}

func TestSQLStore_AckAlert_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.AckAlert(context.Background(), "a1", "t1", "admin") {
		t.Fatal("AckAlert DB 不可达应返回 false")
	}
}

func TestSQLStore_SilenceAlert_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.SilenceAlert(context.Background(), "a1", "t1", "admin", time.Now().Add(time.Hour), "comment") {
		t.Fatal("SilenceAlert DB 不可达应返回 false")
	}
}

func TestSQLStore_Audit_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	s.Audit(context.Background(), &proto.AuditEvent{Action: "test"}) // 不应 panic
}

func TestSQLStore_Register_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	a := s.Register(context.Background(), &proto.AgentInfo{AgentID: "a1"})
	if a == nil {
		t.Fatal("Register 应返回非 nil")
	}
}

func TestSQLStore_Heartbeat_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.Heartbeat(context.Background(), "a1", "online", 0) {
		t.Fatal("Heartbeat DB 不可达应返回 false")
	}
}

func TestSQLStore_Snapshot_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if m := s.Snapshot(context.Background(), "t1"); m != nil {
		t.Fatal("Snapshot DB 不可达应返回 nil")
	}
}

func TestSQLStore_AgentSecret_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if secret := s.AgentSecret(context.Background(), "a1"); secret != "" {
		t.Fatal("AgentSecret DB 不可达应返回空")
	}
}

func TestSQLStore_UpsertDevice_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	s.UpsertDevice(context.Background(), &proto.DeviceInfo{DeviceID: "d1"}) // 不应 panic
}

func TestSQLStore_RetireDevice_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.RetireDevice(context.Background(), "d1", "t1") {
		t.Fatal("RetireDevice DB 不可达应返回 false")
	}
}

func TestSQLStore_RetireStaleDevices_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if n := s.RetireStaleDevices(context.Background(), time.Hour); n != 0 {
		t.Fatalf("RetireStaleDevices DB 不可达应返回 0, got %d", n)
	}
}

func TestSQLStore_UpdateNotifyChannel_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.UpdateNotifyChannel(context.Background(), &NotifyChannel{ID: "ch1", TenantID: "t1"}) {
		t.Fatal("UpdateNotifyChannel DB 不可达应返回 false")
	}
}

func TestSQLStore_DeleteNotifyChannel_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.DeleteNotifyChannel(context.Background(), "ch1", "t1") {
		t.Fatal("DeleteNotifyChannel DB 不可达应返回 false")
	}
}

func TestSQLStore_GetNotifyChannel_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.GetNotifyChannel(context.Background(), "ch1"); r != nil {
		t.Fatal("GetNotifyChannel DB 不可达应返回 nil")
	}
}

func TestSQLStore_UpdateNotifyTemplate_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.UpdateNotifyTemplate(context.Background(), &NotifyTemplate{ID: "tpl1", TenantID: "t1"}) {
		t.Fatal("UpdateNotifyTemplate DB 不可达应返回 false")
	}
}

func TestSQLStore_DeleteNotifyTemplate_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.DeleteNotifyTemplate(context.Background(), "tpl1", "t1") {
		t.Fatal("DeleteNotifyTemplate DB 不可达应返回 false")
	}
}

func TestSQLStore_GetNotifyTemplate_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.GetNotifyTemplate(context.Background(), "tpl1"); r != nil {
		t.Fatal("GetNotifyTemplate DB 不可达应返回 nil")
	}
}

func TestSQLStore_GetAlertRule_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.GetAlertRule(context.Background(), "ar1"); r != nil {
		t.Fatal("GetAlertRule DB 不可达应返回 nil")
	}
}

func TestSQLStore_UpdateAlertRule_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.UpdateAlertRule(context.Background(), &AlertRule{ID: "ar1", TenantID: "t1"}) {
		t.Fatal("UpdateAlertRule DB 不可达应返回 false")
	}
}

func TestSQLStore_UpdateUser_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.UpdateUser(context.Background(), &User{ID: "u1"}) {
		t.Fatal("UpdateUser DB 不可达应返回 false")
	}
}

func TestSQLStore_ChangePassword_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.ChangePassword(context.Background(), "u1", "newhash") {
		t.Fatal("ChangePassword DB 不可达应返回 false")
	}
}

func TestSQLStore_DeleteUser_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.DeleteUser(context.Background(), "u1") {
		t.Fatal("DeleteUser DB 不可达应返回 false")
	}
}

func TestSQLStore_CreateRole_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.CreateRole(context.Background(), &Role{ID: "r1"}); r != nil {
		t.Fatal("CreateRole DB 不可达应返回 nil")
	}
}

func TestSQLStore_UpdateRole_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.UpdateRole(context.Background(), &Role{ID: "r1"}) {
		t.Fatal("UpdateRole DB 不可达应返回 false")
	}
}

func TestSQLStore_DeleteRole_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.DeleteRole(context.Background(), "r1") {
		t.Fatal("DeleteRole DB 不可达应返回 false")
	}
}

func TestSQLStore_ListPermissions_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if p := s.ListPermissions(context.Background()); p != nil {
		t.Fatal("ListPermissions DB 不可达应返回 nil")
	}
}

func TestSQLStore_TasksByParent_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.TasksByParent(context.Background(), "p1"); r != nil {
		t.Fatal("TasksByParent DB 不可达应返回 nil")
	}
}

func TestSQLStore_SubmitResult_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	s.SubmitResult(context.Background(), &proto.TaskResult{TaskID: "t1"}) // 不应 panic
}

func TestSQLStore_TaskResult_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.TaskResult(context.Background(), "t1"); r != nil {
		t.Fatal("TaskResult DB 不可达应返回 nil")
	}
}

func TestSQLStore_CancelledTaskIDs_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if r := s.CancelledTaskIDs(context.Background(), "a1"); r != nil {
		t.Fatal("CancelledTaskIDs DB 不可达应返回 nil")
	}
}

func TestSQLStore_DeleteOSTemplate_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.DeleteOSTemplate(context.Background(), "os1") {
		t.Fatal("DeleteOSTemplate DB 不可达应返回 false")
	}
}

func TestSQLStore_DeleteMiddlewareTemplate_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if s.DeleteMiddlewareTemplate(context.Background(), "mw1") {
		t.Fatal("DeleteMiddlewareTemplate DB 不可达应返回 false")
	}
}

func TestSQLStore_CleanupTokens_BadDB(t *testing.T) {
	s := newSQLStoreWithBadDB()
	if n := s.CleanupTokens(context.Background(), 100); n != 0 {
		t.Fatalf("CleanupTokens DB 不可达应返回 0, got %d", n)
	}
}
