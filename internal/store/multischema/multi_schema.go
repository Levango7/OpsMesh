// multi_schema.go 实现 多租户 schema 隔离。
//
// 设计目标：每个租户路由到独立的 MySQL schema（database），实现物理级数据隔离。
// 相比行级隔离（tenant_id 列），schema 隔离提供更强的隔离边界：
//   - 单租户故障/误删不影响其他租户；
//   - 单租户可独立备份/迁移/清理；
//   - 跨租户查询必须显式聚合，避免误漏 tenant_id 过滤导致越权。
//
// 路由策略：
//   - 显式 tenantID 参数的方法（如 Snapshot(tenantID)）直接路由；
//   - payload 内含 TenantID 的方法（如 Register(*AgentInfo)）从 payload 提取；
//   - 无 tenant 上下文的方法（如 Heartbeat(agentID,...)）经反查索引
//     （agentTenant/deviceTenant/taskTenant）定位租户；
//   - 跨租户聚合方法（如 PendingDepth()）遍历所有 schema 求和/合并；
//   - Leader 选举在所有 schema 上续租，任一为主即为主（leader 周期任务遍历所有 schema）。
//
// 安全（SQL 注入防护）：schema 名经 SchemaNamer 白名单校验（只允许 [a-zA-Z0-9_]），
// 非法字符直接返回 error，不会拼进 DSN/SQL。
package multischema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Levango7/OpsMesh/internal/events"
	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store/sqlstore"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
	"github.com/Levango7/OpsMesh/internal/store/storekit"
)

// SchemaNamer 把租户名映射为 MySQL schema（database）名。
// 返回 error 表示租户名非法（含 SQL 注入字符等），调用方应拒绝。
type SchemaNamer func(tenant string) (string, error)

// errEmptyTenant 表示租户标识为空，无法路由到独立 schema。
var errEmptyTenant = errors.New("multi-schema: 租户标识为空，无法路由")

// DefaultSchemaNamer 返回默认的 schema 命名函数：prefix + tenant。
//
// 安全（SQL 注入防护）：对 tenant 做白名单校验，只允许 [a-zA-Z0-9_]，
// 含任何其他字符（如 ' ; -- 空格 等）直接返回 error，避免拼进 DSN/SQL 造成注入。
// prefix 本身也做同样校验，防止运维配置的 prefix 含非法字符。
func DefaultSchemaNamer(prefix string) SchemaNamer {
	return func(tenant string) (string, error) {
		if tenant == "" {
			return "", errEmptyTenant
		}
		if err := validateIdent(tenant); err != nil {
			return "", fmt.Errorf("multi-schema: tenant %q 非法: %w", tenant, err)
		}
		if err := validateIdent(prefix); err != nil {
			return "", fmt.Errorf("multi-schema: schema-prefix %q 非法: %w", prefix, err)
		}
		return prefix + tenant, nil
	}
}

// validateIdent 校验标识符只含 [a-zA-Z0-9_]，防 SQL 注入。
// 空串视为合法（prefix 允许为空，tenant 由调用方单独校验非空）。
func validateIdent(s string) error {
	for _, r := range s {
		isLower := r >= 'a' && r <= 'z'
		isUpper := r >= 'A' && r <= 'Z'
		isDigit := r >= '0' && r <= '9'
		isUnderscore := r == '_'
		if !isLower && !isUpper && !isDigit && !isUnderscore {
			return fmt.Errorf("含非法字符 %q（只允许字母数字下划线）", r)
		}
	}
	return nil
}

// dsnForSchema 把 baseDSN 中的 database 名替换为 schema 名。
// MySQL DSN 格式：user:pass@tcp(host:port)/dbname?params
// 找到最后一个 '/' 之后、'?' 之前（或末尾）的部分，替换为 schema。
// 若 DSN 不含 '/'（无效格式），原样返回（让 sql.Open 报错）。
func dsnForSchema(baseDSN, schema string) string {
	slashIdx := strings.LastIndex(baseDSN, "/")
	if slashIdx == -1 {
		return baseDSN
	}
	afterSlash := baseDSN[slashIdx+1:]
	qIdx := strings.Index(afterSlash, "?")
	if qIdx == -1 {
		return baseDSN[:slashIdx+1] + schema
	}
	return baseDSN[:slashIdx+1] + schema + afterSlash[qIdx:]
}

// MultiSchemaStore 多租户 schema 隔离存储：每个租户路由到独立的 *SQLStore（独立 schema/database）。
//
// 实现 Store 接口的所有方法，内部按 tenant 路由到对应的 SQLStore。
// 惰性创建：第一次访问某 tenant 时创建对应的 SQLStore（建表）。
//
// 反查索引（agentTenant/deviceTenant/taskTenant）用于无 tenant 参数的方法路由：
//   - Register/UpsertDevice/CreateTask/Provision 时填充索引；
//   - Heartbeat(agentID)/GetTasks(agentID)/Device(id)/Agent(id)/TaskResult(taskID) 等经索引反查租户。
//
// 线程安全：所有字段访问经 m.mu 保护。store 方法本身不回调 MultiSchemaStore，无死锁风险。
type MultiSchemaStore struct {
	mu            sync.RWMutex
	baseDSN       string // 基础 DSN（database 名会被替换为 schema 名）
	redisAddr     string // Redis 地址（所有 schema 共享，仅作缓存）
	redisPassword string // Redis 认证口令（空=不发送 AUTH）
	namer         SchemaNamer
	storeFactory  func(schema string) (Store, error) // 创建新 schema 的 store（生产用 *SQLStore，测试可注入 mock）
	stores        map[string]Store                   // tenantID -> per-tenant store

	// 配置项（创建新 schema 时传播给 *SQLStore）
	demo   bool
	bus    events.Bus
	secret string

	// 反查索引：无 tenant 参数的方法经此定位租户
	agentTenant  map[string]string // agentID  -> tenantID
	deviceTenant map[string]string // deviceID -> tenantID
	taskTenant   map[string]string // taskID   -> tenantID
}

// NewMultiSchemaStore 构造多租户 schema 隔离存储。
// baseDSN 为基础 MySQL DSN（database 名会被替换为各租户的 schema 名）。
// redisAddr 为空则跳过 Redis 缓存；redisPassword 为空表示未设 --requirepass。
// namer 为租户→schema 名的映射函数（含 SQL 注入防护）。
func NewMultiSchemaStore(baseDSN, redisAddr, redisPassword string, namer SchemaNamer) (*MultiSchemaStore, error) {
	if namer == nil {
		return nil, errors.New("multi-schema: namer 为 nil")
	}
	m := &MultiSchemaStore{
		baseDSN:       baseDSN,
		redisAddr:     redisAddr,
		redisPassword: redisPassword,
		namer:         namer,
		stores:        make(map[string]Store),
		agentTenant:   make(map[string]string),
		deviceTenant:  make(map[string]string),
		taskTenant:    make(map[string]string),
		secret:        storekit.MustRandHex(32),
	}
	m.storeFactory = m.defaultStoreFactory
	return m, nil
}

// newMultiSchemaWithFactory 测试用构造函数：注入自定义 store 工厂，避免依赖真实 MySQL。
// 生产代码应使用 NewMultiSchemaStore。
func newMultiSchemaWithFactory(namer SchemaNamer, factory func(schema string) (Store, error)) *MultiSchemaStore {
	return &MultiSchemaStore{
		namer:        namer,
		storeFactory: factory,
		stores:       make(map[string]Store),
		agentTenant:  make(map[string]string),
		deviceTenant: make(map[string]string),
		taskTenant:   make(map[string]string),
		secret:       storekit.MustRandHex(32),
	}
}

// defaultStoreFactory 生产路径工厂：为指定 schema 名创建 *SQLStore（DSN 中 database 替换为 schema），
// 并传播 bus/secret/demo 配置。
//
// 建 schema（CI smoke 实测捕获的生产 bug 修复）：此前直接对目标 schema 建连——
// 全仓无一处 CREATE DATABASE，schema 不存在时 NewSQLStore 首次建表即报
// "Unknown database"，CreateTicket 等写入静默返回 nil（首租户数据丢失）。
// 现在先用无库名 DSN 执行 CREATE DATABASE IF NOT EXISTS（schema 名已经过
// validateIdent 白名单，无注入面），再建 per-schema 连接。
func (m *MultiSchemaStore) defaultStoreFactory(schema string) (Store, error) {
	if err := ensureSchemaExists(m.baseDSN, schema); err != nil {
		return nil, fmt.Errorf("multi-schema: 确保 schema %q 存在失败: %w", schema, err)
	}
	dsn := dsnForSchema(m.baseDSN, schema)
	ss, err := sqlstore.NewSQLStore(dsn, m.redisAddr, m.redisPassword)
	if err != nil {
		return nil, fmt.Errorf("multi-schema: 创建 schema %q 的 SQLStore 失败: %w", schema, err)
	}
	return ss.WithBus(m.bus).WithSecret(m.secret).WithDemo(m.demo), nil
}

// ensureSchemaExists 用无库名 DSN 连接（不选中任何 database）并建目标 schema。
// CREATE DATABASE IF NOT EXISTS 幂等；多副本并发建同名库由 MySQL 原子保证。
func ensureSchemaExists(baseDSN, schema string) error {
	// 剥掉 DSN 中的 database 名（保留参数）：user:pass@tcp(host:port)?params。
	// dsnForSchema 的解析逻辑复用——把库名替换为空后，LastIndex('/') 的后段即参数段。
	dsn := dsnForSchema(baseDSN, "")
	if dsn == baseDSN {
		return fmt.Errorf("DSN 缺少 database 段（无 '/'），无法推导无库名连接: %s", "dsn-redacted")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return fmt.Errorf("open(no-db dsn): %w", err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS `"+schema+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		return fmt.Errorf("create database %s: %w", schema, err)
	}
	return nil
}

// WithBus 注入事件总线（store 构造后由控制面注入）。
// 影响后续创建的 schema；已创建的 schema 不受影响（其 bus 在创建时已注入）。
// 线程安全：非并发安全，须在 Start/首次并发访问前调用。
func (m *MultiSchemaStore) WithBus(b events.Bus) *MultiSchemaStore {
	m.mu.Lock()
	m.bus = b
	m.mu.Unlock()
	return m
}

// WithSecret 注入 B1 install token 的 HMAC 签名密钥。
// 多副本控制面共享同一 MySQL 时须注入一致密钥。
// 影响后续创建的 schema；已创建的 schema 不受影响。
// 线程安全：非并发安全，须在 Start/首次并发访问前调用。
func (m *MultiSchemaStore) WithSecret(secret string) *MultiSchemaStore {
	if secret != "" {
		m.mu.Lock()
		m.secret = secret
		m.mu.Unlock()
	}
	return m
}

// WithDemo 设置演示模式：传播到所有已创建的 schema 及后续创建的 schema。
func (m *MultiSchemaStore) WithDemo(b bool) Store {
	m.mu.Lock()
	m.demo = b
	for _, s := range m.stores {
		s.WithDemo(b)
	}
	m.mu.Unlock()
	return m
}

// storeFor 获取或惰性创建指定租户的 store。
// tenantID 为空时返回 errEmptyTenant（调用方应拒绝空租户）。
// namer 返回错误时透传（含 SQL 注入防护错误）。
func (m *MultiSchemaStore) storeFor(tenantID string) (Store, error) {
	if tenantID == "" {
		return nil, errEmptyTenant
	}
	// 快路径：读锁查已创建的 store。
	m.mu.RLock()
	s, ok := m.stores[tenantID]
	m.mu.RUnlock()
	if ok {
		return s, nil
	}
	// 慢路径：写锁创建新 store（double-check 防重复创建）。
	schema, err := m.namer(tenantID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.stores[tenantID]; ok {
		return s, nil
	}
	ns, err := m.storeFactory(schema)
	if err != nil {
		return nil, err
	}
	m.stores[tenantID] = ns
	return ns, nil
}

// allStores 返回所有已创建 store 的快照（slice），避免调用方遍历时持锁。
func (m *MultiSchemaStore) allStores() []Store {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Store, 0, len(m.stores))
	for _, s := range m.stores {
		out = append(out, s)
	}
	return out
}

// lookupAgentTenant 经反查索引定位 agent 所属租户。返回空串表示未注册过。
func (m *MultiSchemaStore) lookupAgentTenant(agentID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.agentTenant[agentID]
}

func (m *MultiSchemaStore) lookupDeviceTenant(deviceID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.deviceTenant[deviceID]
}

func (m *MultiSchemaStore) lookupTaskTenant(taskID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.taskTenant[taskID]
}

// setAgentTenant 更新 agent→租户索引（写锁）。
func (m *MultiSchemaStore) setAgentTenant(agentID, tenantID string) {
	m.mu.Lock()
	m.agentTenant[agentID] = tenantID
	m.mu.Unlock()
}

func (m *MultiSchemaStore) setDeviceTenant(deviceID, tenantID string) {
	m.mu.Lock()
	m.deviceTenant[deviceID] = tenantID
	m.mu.Unlock()
}

func (m *MultiSchemaStore) setTaskTenant(taskID, tenantID string) {
	m.mu.Lock()
	m.taskTenant[taskID] = tenantID
	m.mu.Unlock()
}

// ============================================================================
// DeviceStore 实现（10 方法）
// ============================================================================

// Register 注册 agent：从 a.TenantID 路由到对应 schema，并填充 agent 反查索引。
func (m *MultiSchemaStore) Register(ctx context.Context, a *proto.AgentInfo) *proto.AgentInfo {
	s, err := m.storeFor(a.TenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[multi-schema] Register 路由失败 tenant=%q: %v", a.TenantID, err)
		return a
	}
	// 先注册成功再写反查索引：子 store 拒绝（跨租户重绑定防护，P1-2）时不得把索引
	// 指向新租户，否则该 agent 的后续操作会被路由到错误的 schema（查无此人）。
	reg := s.Register(ctx, a)
	if reg == nil {
		return nil
	}
	m.setAgentTenant(a.AgentID, a.TenantID)
	return reg
}

// Heartbeat 更新 agent 状态：经 agentTenant 反查租户路由。
func (m *MultiSchemaStore) Heartbeat(ctx context.Context, agentID, status string, load int) bool {
	tenant := m.lookupAgentTenant(agentID)
	if tenant == "" {
		return false
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return false
	}
	return s.Heartbeat(ctx, agentID, status, load)
}

// Device 按 deviceID 返回单台设备：经 deviceTenant 反查租户路由。
func (m *MultiSchemaStore) Device(ctx context.Context, id string) *proto.DeviceInfo {
	tenant := m.lookupDeviceTenant(id)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.Device(ctx, id)
}

// Results 返回某 agent 的上报结果：经 agentTenant 反查租户路由。
func (m *MultiSchemaStore) Results(ctx context.Context, agentID string) []*proto.TaskResult {
	tenant := m.lookupAgentTenant(agentID)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.Results(ctx, agentID)
}

// UpsertDevice 写入/更新设备：从 d.TenantID 路由，并填充 device 反查索引。
func (m *MultiSchemaStore) UpsertDevice(ctx context.Context, d *proto.DeviceInfo) {
	if d == nil || d.DeviceID == "" {
		return
	}
	s, err := m.storeFor(d.TenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[multi-schema] UpsertDevice 路由失败 tenant=%q: %v", d.TenantID, err)
		return
	}
	m.setDeviceTenant(d.DeviceID, d.TenantID)
	s.UpsertDevice(ctx, d)
}

// RetireDevice 退役设备：直接用 tenantID 路由。
func (m *MultiSchemaStore) RetireDevice(ctx context.Context, id, tenantID string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.RetireDevice(ctx, id, tenantID)
}

// Snapshot 返回设备视图：直接用 tenantID 路由。
func (m *MultiSchemaStore) Snapshot(ctx context.Context, tenantID string) map[string][]proto.DeviceInfo {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.Snapshot(ctx, tenantID)
}

// Agents 返回已注册 agent：直接用 tenantID 路由。
func (m *MultiSchemaStore) Agents(ctx context.Context, tenantID string) []*proto.AgentInfo {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.Agents(ctx, tenantID)
}

// Agent 按 agentID 返回单台 agent：经 agentTenant 反查租户路由。
func (m *MultiSchemaStore) Agent(ctx context.Context, id string) *proto.AgentInfo {
	tenant := m.lookupAgentTenant(id)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.Agent(ctx, id)
}

// AgentSecret 返回该 agent 的 HMAC 签名密钥（gRPC 身份绑定）。
// 经 agentTenant 反查租户路由到对应 schema 的 store，再委托其 AgentSecret。
// agent 不存在或未生成密钥时返回空串。
func (m *MultiSchemaStore) AgentSecret(ctx context.Context, agentID string) string {
	tenant := m.lookupAgentTenant(agentID)
	if tenant == "" {
		return ""
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return ""
	}
	return s.AgentSecret(ctx, agentID)
}

// RetireStaleDevices F5 离线超龄自动归档：遍历所有 schema 求和（leader 周期执行）。
func (m *MultiSchemaStore) RetireStaleDevices(ctx context.Context, maxAge time.Duration) int {
	total := 0
	for _, s := range m.allStores() {
		total += s.RetireStaleDevices(ctx, maxAge)
	}
	return total
}

// StoreDeviceMetrics 存储设备最新监控指标：经 deviceTenant 反查租户路由。
// deviceID 未知（无租户索引）时尝试用 metrics.TenantID 兜底（agent 首次上报时索引可能未建）。
func (m *MultiSchemaStore) StoreDeviceMetrics(ctx context.Context, deviceID string, metrics *proto.DeviceMetrics) {
	if deviceID == "" || metrics == nil {
		return
	}
	tenant := m.lookupDeviceTenant(deviceID)
	if tenant == "" {
		return // 未知设备，丢弃（避免误写到 default schema）
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return
	}
	s.StoreDeviceMetrics(ctx, deviceID, metrics)
}

// DeviceMetrics 返回设备最新监控指标：经 deviceTenant 反查租户路由。
func (m *MultiSchemaStore) DeviceMetrics(ctx context.Context, deviceID string) *proto.DeviceMetrics {
	tenant := m.lookupDeviceTenant(deviceID)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.DeviceMetrics(ctx, deviceID)
}

// DeviceMetricsHistory 返回设备监控指标历史时序（环形缓冲查询）：
// 经 deviceTenant 反查租户路由后转发到子 store。
func (m *MultiSchemaStore) DeviceMetricsHistory(ctx context.Context, deviceID string, since time.Time) []proto.DeviceMetrics {
	tenant := m.lookupDeviceTenant(deviceID)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.DeviceMetricsHistory(ctx, deviceID, since)
}

// ============================================================================
// TaskStore 实现（12 方法）
// ============================================================================

// GetTasks 返回指定 agent 的待执行任务：经 agentTenant 反查租户路由。
func (m *MultiSchemaStore) GetTasks(ctx context.Context, agentID string) []*proto.Task {
	tenant := m.lookupAgentTenant(agentID)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.GetTasks(ctx, agentID)
}

// TasksByParent 返回指定 parent_id 的全部任务：经 taskTenant 反查租户路由。
func (m *MultiSchemaStore) TasksByParent(ctx context.Context, parentID string) []*proto.Task {
	tenant := m.lookupTaskTenant(parentID)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.TasksByParent(ctx, parentID)
}

// ClaimTask 原子领取任务：经 agentTenant 反查租户路由，领取成功后填充 task 反查索引。
func (m *MultiSchemaStore) ClaimTask(ctx context.Context, agentID string) *proto.Task {
	tenant := m.lookupAgentTenant(agentID)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	t := s.ClaimTask(ctx, agentID)
	if t != nil {
		m.setTaskTenant(t.TaskID, tenant)
	}
	return t
}

// CreateTask 下发任务：从 t.TenantID 路由，并填充 task 反查索引。
// 注意：setTaskTenant 必须在 s.CreateTask 之后调用，因为 store 会分配 TaskID（t.TaskID 入参可能为空）。
//
// 2026-10-12 缺口 3：租户库路由失败从"记 storefail 后返回入参装作成功"改为**返回 error**。
// 旧行为的后果：控制面给客户端 201，任务却从未进入任何库，agent 永远领不到。
func (m *MultiSchemaStore) CreateTask(ctx context.Context, t *proto.Task) (*proto.Task, error) {
	s, err := m.storeFor(t.TenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[multi-schema] CreateTask 路由失败 tenant=%q: %v", t.TenantID, err)
		return nil, fmt.Errorf("[multi-schema] CreateTask 路由失败 tenant=%q: %w", t.TenantID, err)
	}
	ret, err := s.CreateTask(ctx, t)
	if err != nil {
		return nil, err
	}
	if ret != nil && ret.TaskID != "" {
		m.setTaskTenant(ret.TaskID, t.TenantID)
	}
	return ret, nil
}

// SubmitResult 接收 agent 上报结果：经 taskTenant 反查租户路由（兜底用 agentTenant）。
func (m *MultiSchemaStore) SubmitResult(ctx context.Context, res *proto.TaskResult) {
	tenant := m.lookupTaskTenant(res.TaskID)
	if tenant == "" {
		tenant = m.lookupAgentTenant(res.AgentID)
	}
	if tenant == "" {
		logx.Warn(context.Background(), "multi-schema: SubmitResult 无法定位租户，丢弃", "taskID", res.TaskID, "agentID", res.AgentID)
		return
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return
	}
	s.SubmitResult(ctx, res)
}

// AllTasks 返回全部任务：直接用 tenantID 路由。
func (m *MultiSchemaStore) AllTasks(ctx context.Context, tenantID string) []*proto.Task {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.AllTasks(ctx, tenantID)
}

// TaskByID 按 taskID 返回单条任务：经 taskTenant 反查租户路由后直查。
func (m *MultiSchemaStore) TaskByID(ctx context.Context, taskID string) *proto.Task {
	tenant := m.lookupTaskTenant(taskID)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.TaskByID(ctx, taskID)
}

// TaskResult 按 taskID 返回单条结果：经 taskTenant 反查租户路由。
func (m *MultiSchemaStore) TaskResult(ctx context.Context, taskID string) *proto.TaskResult {
	tenant := m.lookupTaskTenant(taskID)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.TaskResult(ctx, taskID)
}

// CancelTask 取消任务：直接用 tenantID 路由。
func (m *MultiSchemaStore) CancelTask(ctx context.Context, id, tenantID string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.CancelTask(ctx, id, tenantID)
}

// PendingDepth 返回 pending 任务总数：遍历所有 schema 求和。
func (m *MultiSchemaStore) PendingDepth(ctx context.Context) int {
	total := 0
	for _, s := range m.allStores() {
		total += s.PendingDepth(ctx)
	}
	return total
}

// ReclaimStaleTasks 复位超期 running 任务：遍历所有 schema 求和（leader 周期执行）。
func (m *MultiSchemaStore) ReclaimStaleTasks(ctx context.Context, maxAge time.Duration) int {
	total := 0
	for _, s := range m.allStores() {
		total += s.ReclaimStaleTasks(ctx, maxAge)
	}
	return total
}

// CancelledTaskIDs 返回 cancelled 任务 ID：经 agentTenant 反查租户路由。
func (m *MultiSchemaStore) CancelledTaskIDs(ctx context.Context, agentID string) []string {
	tenant := m.lookupAgentTenant(agentID)
	if tenant == "" {
		return nil
	}
	s, err := m.storeFor(tenant)
	if err != nil {
		return nil
	}
	return s.CancelledTaskIDs(ctx, agentID)
}

// FireDueSchedules 评估定时模板并派生实例：遍历所有 schema 求和（leader 周期执行）。
func (m *MultiSchemaStore) FireDueSchedules(ctx context.Context, now time.Time) int {
	total := 0
	for _, s := range m.allStores() {
		total += s.FireDueSchedules(ctx, now)
	}
	return total
}

// ============================================================================
// AlertStore 实现（5 方法）
// ============================================================================

// Alerts 返回活跃告警：直接用 tenantID 路由。
func (m *MultiSchemaStore) Alerts(ctx context.Context, tenantID string) []*proto.Alert {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.Alerts(ctx, tenantID)
}

// AddAlert 记录告警：从 a.TenantID 路由。
func (m *MultiSchemaStore) AddAlert(ctx context.Context, a *proto.Alert) {
	if a == nil {
		return
	}
	s, err := m.storeFor(a.TenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[multi-schema] AddAlert 路由失败 tenant=%q: %v", a.TenantID, err)
		return
	}
	s.AddAlert(ctx, a)
}

// Alert 按 alertID 返回单条告警：遍历所有 schema 查找，任一找到即返回。
func (m *MultiSchemaStore) Alert(ctx context.Context, id string) *proto.Alert {
	for _, s := range m.allStores() {
		if a := s.Alert(ctx, id); a != nil {
			return a
		}
	}
	return nil
}

// AckAlert 确认告警：直接用 tenantID 路由。
func (m *MultiSchemaStore) AckAlert(ctx context.Context, id, tenantID, by string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.AckAlert(ctx, id, tenantID, by)
}

// SilenceAlert 静默告警：直接用 tenantID 路由。
func (m *MultiSchemaStore) SilenceAlert(ctx context.Context, id, tenantID, by string, until time.Time, comment string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.SilenceAlert(ctx, id, tenantID, by, until, comment)
}

// RecordResolution 按 Resolution.TenantID 路由到对应 schema。
func (m *MultiSchemaStore) RecordResolution(ctx context.Context, r *proto.AlertResolution) (*proto.ResolutionReceipt, error) {
	if r == nil {
		return nil, fmt.Errorf("resolution is required")
	}
	s, err := m.storeFor(r.TenantID)
	if err != nil {
		return nil, err
	}
	return s.RecordResolution(ctx, r)
}

// Resolution 按 tenant+alert+change 查询处理结果。
func (m *MultiSchemaStore) Resolution(ctx context.Context, alertID, changeID, tenantID string) *proto.AlertResolution {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.Resolution(ctx, alertID, changeID, tenantID)
}

// LatestResolution 按 tenant 路由到对应 schema，返回该告警跨 Change 的最新结果。
func (m *MultiSchemaStore) LatestResolution(ctx context.Context, alertID, tenantID string) (*proto.AlertResolution, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, err
	}
	return s.LatestResolution(ctx, alertID, tenantID)
}

// RecordAssessment 按 Assessment.TenantID 路由到对应 schema。
func (m *MultiSchemaStore) RecordAssessment(ctx context.Context, a *proto.RecommendationAssessment) (*proto.RecommendationAssessment, bool, error) {
	if a == nil {
		return nil, false, fmt.Errorf("assessment is required")
	}
	s, err := m.storeFor(a.TenantID)
	if err != nil {
		return nil, false, err
	}
	return s.RecordAssessment(ctx, a)
}

// Assessments 按 tenant 路由到对应 schema。
func (m *MultiSchemaStore) Assessments(ctx context.Context, alertID, tenantID string) ([]*proto.RecommendationAssessment, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, err
	}
	return s.Assessments(ctx, alertID, tenantID)
}

// ============================================================================
// QuotaStore 实现（多租户资源配额，2 方法）
// ============================================================================

// GetQuota 返回租户配额配置：直接用 tenantID 路由。
func (m *MultiSchemaStore) GetQuota(ctx context.Context, tenantID string) (*QuotaConfig, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, nil
	}
	return s.GetQuota(ctx, tenantID)
}

// SetQuota 设置或更新租户配额：直接用 tenantID 路由。
func (m *MultiSchemaStore) SetQuota(ctx context.Context, tenantID string, cfg *QuotaConfig) error {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return err
	}
	return s.SetQuota(ctx, tenantID, cfg)
}

// ListQuotas 返回所有租户的配额配置：遍历所有 schema。
func (m *MultiSchemaStore) ListQuotas(ctx context.Context) ([]*QuotaConfig, error) {
	out := make([]*QuotaConfig, 0)
	for _, ns := range m.namedStores() {
		cfgs, err := ns.store.ListQuotas(ctx)
		if err != nil {
			continue
		}
		for _, cfg := range cfgs {
			cp := *cfg
			cp.TenantID = ns.name
			out = append(out, &cp)
		}
	}
	return out, nil
}

// ============================================================================
// AuditStore 实现（3 方法）
// ============================================================================

// Audit 记录审计事件：从 e.TenantID 路由。
func (m *MultiSchemaStore) Audit(ctx context.Context, e *proto.AuditEvent) {
	if e == nil {
		return
	}
	s, err := m.storeFor(e.TenantID)
	if err != nil {
		// 审计留痕不应因路由失败而丢弃，降级到所有 schema 各记一份（确保留痕）。
		storefail.RecordCtx(ctx, "[multi-schema] Audit 路由失败 tenant=%q，降级广播: %v", e.TenantID, err)
		for _, s := range m.allStores() {
			s.Audit(ctx, e)
		}
		return
	}
	s.Audit(ctx, e)
}

// Audits 返回审计事件：遍历所有 schema 合并（按时间倒序排列）。
func (m *MultiSchemaStore) Audits(ctx context.Context) []*proto.AuditEvent {
	var out []*proto.AuditEvent
	for _, s := range m.allStores() {
		out = append(out, s.Audits(ctx)...)
	}
	// 按时间倒序排列（跨 schema 合并后重排）。
	sortAuditsDesc(out)
	return out
}

// QueryAudits 按条件过滤审计事件：tenant 非空时直接路由；为空时遍历所有 schema 合并。
func (m *MultiSchemaStore) QueryAudits(ctx context.Context, tenant, action string, since, until time.Time, limit int) []*proto.AuditEvent {
	if tenant != "" {
		s, err := m.storeFor(tenant)
		if err != nil {
			return nil
		}
		return s.QueryAudits(ctx, tenant, action, since, until, limit)
	}
	// tenant 为空：跨 schema 合并。
	var out []*proto.AuditEvent
	for _, s := range m.allStores() {
		out = append(out, s.QueryAudits(ctx, "", action, since, until, 0)...)
	}
	sortAuditsDesc(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// QueryHighRiskAudits 返回指定租户的高风险审计事件：tenant 非空时直接路由；为空时遍历所有 schema 合并。
func (m *MultiSchemaStore) QueryHighRiskAudits(ctx context.Context, tenant string, since, until time.Time, limit int) []*proto.AuditEvent {
	if tenant != "" {
		s, err := m.storeFor(tenant)
		if err != nil {
			return nil
		}
		return s.QueryHighRiskAudits(ctx, tenant, since, until, limit)
	}
	// tenant 为空：跨 schema 合并。
	var out []*proto.AuditEvent
	for _, s := range m.allStores() {
		out = append(out, s.QueryHighRiskAudits(ctx, "", since, until, 0)...)
	}
	sortAuditsDesc(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// sortAuditsDesc 按时间倒序排列审计事件（跨 schema 合并后重排）。
func sortAuditsDesc(out []*proto.AuditEvent) {
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
}

// namedStore 带 schema 名的 store（仅用于需要可辨识遍历的内部场景）。
type namedStore struct {
	name  string
	store Store
}

// namedStores 返回按 schema 名排序的 store 快照（map 遍历无序，排序保证输出稳定）。
func (m *MultiSchemaStore) namedStores() []namedStore {
	m.mu.RLock()
	out := make([]namedStore, 0, len(m.stores))
	for name, s := range m.stores {
		out = append(out, namedStore{name: name, store: s})
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// VerifyAuditChain 审计链校验（P1-3）：
//   - tenant 非空（租户自检 / 对外 API）：只路由该租户 schema，输出不含其他租户信息；
//   - tenant 为空（平台级自检，仅服务端 leader 使用）：逐 schema 校验后汇总。
//     各 schema 的链彼此独立，故不合并 id 区间，只在 Note 中逐 schema 列明。
func (m *MultiSchemaStore) VerifyAuditChain(ctx context.Context, tenant string, limit int) (*AuditChainVerifyResult, error) {
	if tenant != "" {
		s, err := m.storeFor(tenant)
		if err != nil {
			return &AuditChainVerifyResult{
				Supported: false,
				Note:      fmt.Sprintf("租户 %q 的 schema 不可用: %v", tenant, err),
			}, nil
		}
		return s.VerifyAuditChain(ctx, tenant, limit)
	}
	agg := &AuditChainVerifyResult{OK: true, HeadConsistent: true}
	var notes []string
	for _, ns := range m.namedStores() {
		res, err := ns.store.VerifyAuditChain(ctx, "", limit)
		if err != nil {
			return nil, fmt.Errorf("schema %s 审计链校验失败: %w", ns.name, err)
		}
		if res == nil || !res.Supported {
			notes = append(notes, ns.name+" 不支持链式校验")
			continue
		}
		agg.Supported = true
		agg.Checked += res.Checked
		agg.LegacyRows += res.LegacyRows
		agg.HeadConsistent = agg.HeadConsistent && res.HeadConsistent
		if res.ChainHeadHash != "" {
			agg.ChainHeadID, agg.ChainHeadHash = res.ChainHeadID, res.ChainHeadHash
		}
		if !res.OK && agg.OK {
			agg.OK = false
			agg.FirstBadID = res.FirstBadID
			agg.Reason = fmt.Sprintf("schema %s: %s", ns.name, res.Reason)
		}
		notes = append(notes, fmt.Sprintf("%s 校验 %d 行/链头 id=%d", ns.name, res.Checked, res.ChainHeadID))
	}
	if !agg.Supported {
		agg.OK = false
		agg.Note = "所有 schema 均不提供链式校验（内存后端或未应用迁移 019）"
		return agg, nil
	}
	agg.Note = "平台级汇总（各 schema 链彼此独立，未合并 id 区间）：" + strings.Join(notes, "；")
	return agg, nil
}

// ArchiveAuditLog 逐 schema 归档超龄审计行（各 schema 独立，单个失败不阻断其余）。
// 返回归档总行数；首个错误通过返回值的 error 上报（便于 leader 日志告警）。
func (m *MultiSchemaStore) ArchiveAuditLog(ctx context.Context, retainDays, batch int) (int, error) {
	if retainDays <= 0 {
		return 0, nil
	}
	total := 0
	var firstErr error
	for _, ns := range m.namedStores() {
		n, err := ns.store.ArchiveAuditLog(ctx, retainDays, batch)
		if err != nil {
			storefail.RecordCtx(ctx, "[multi-schema] schema %s 审计归档失败: %v", ns.name, err)
			if firstErr == nil {
				firstErr = fmt.Errorf("schema %s: %w", ns.name, err)
			}
			continue
		}
		total += n
	}
	return total, firstErr
}

// ============================================================================
// TokenStore 实现（4 方法）
// ============================================================================

// Provision 签发 install token：直接用 tenantID 路由，成功后填充 device 反查索引。
func (m *MultiSchemaStore) Provision(ctx context.Context, deviceID, host, tenantID string) (token, bootstrap string, err error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return "", "", err
	}
	tok, boot, e := s.Provision(ctx, deviceID, host, tenantID)
	if e == nil {
		m.setDeviceTenant(deviceID, tenantID)
	}
	return tok, boot, e
}

// IssueToken 生成 install token：直接用 tenantID 路由。
func (m *MultiSchemaStore) IssueToken(ctx context.Context, deviceID, tenantID string, ttl time.Duration) (token string, err error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return "", err
	}
	return s.IssueToken(ctx, deviceID, tenantID, ttl)
}

// ConsumeToken 校验并消费 token：遍历所有 schema 尝试，任一成功即返回。
// token 是全局唯一的（HMAC 签名含 nonce），只会在一个 schema 上成功。
func (m *MultiSchemaStore) ConsumeToken(ctx context.Context, token string) (deviceID, tenantID string, ok bool) {
	for _, s := range m.allStores() {
		if d, t, found := s.ConsumeToken(ctx, token); found {
			return d, t, true
		}
	}
	return "", "", false
}

// CleanupTokens 清理过期 token：遍历所有 schema 求和（leader 周期执行）。
func (m *MultiSchemaStore) CleanupTokens(ctx context.Context, batch int) int {
	total := 0
	for _, s := range m.allStores() {
		total += s.CleanupTokens(ctx, batch)
	}
	return total
}

// ============================================================================
// LeaderStore 实现（2 方法）
// ============================================================================

// RenewLeadership 在所有 schema 上续租，任一为主即为主。
// leader 周期任务（ReclaimStaleTasks/FireDueSchedules/RetireStaleDevices/CleanupTokens）
// 遍历所有 schema 执行，故任一 schema 为主即可推动所有 schema 的周期任务。
func (m *MultiSchemaStore) RenewLeadership(ctx context.Context, ttl time.Duration) bool {
	anyLeader := false
	for _, s := range m.allStores() {
		if s.RenewLeadership(ctx, ttl) {
			anyLeader = true
		}
	}
	return anyLeader
}

// IsLeader 返回是否任一 schema 持有领导租约。
func (m *MultiSchemaStore) IsLeader(ctx context.Context) bool {
	for _, s := range m.allStores() {
		if s.IsLeader(ctx) {
			return true
		}
	}
	return false
}

// ============================================================================
// NetworkStore 实现
// ============================================================================

// QueryNetworkMetrics 查询指定租户最近时间窗口内的聚合指标均值。
func (m *MultiSchemaStore) QueryNetworkMetrics(ctx context.Context, tenantID string, since time.Time) map[string]float64 {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return map[string]float64{"cpu_usage": 0, "memory_usage": 0, "temperature": 0}
	}
	return s.QueryNetworkMetrics(ctx, tenantID, since)
}

// CalculateUsage 计算指定租户的资源用量统计。
func (m *MultiSchemaStore) CalculateUsage(ctx context.Context, tenantID string) (*Usage, bool) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, false
	}
	return s.CalculateUsage(ctx, tenantID)
}

// 编译期断言：MultiSchemaStore 实现 Store 接口。
var (
	_ DeviceStore         = (*MultiSchemaStore)(nil)
	_ TaskStore           = (*MultiSchemaStore)(nil)
	_ AlertStore          = (*MultiSchemaStore)(nil)
	_ AuditStore          = (*MultiSchemaStore)(nil)
	_ TokenStore          = (*MultiSchemaStore)(nil)
	_ LeaderStore         = (*MultiSchemaStore)(nil)
	_ UserStore           = (*MultiSchemaStore)(nil)
	_ RoleStore           = (*MultiSchemaStore)(nil)
	_ PermissionStore     = (*MultiSchemaStore)(nil)
	_ K8sClusterStore     = (*MultiSchemaStore)(nil)
	_ TemplateStore       = (*MultiSchemaStore)(nil)
	_ RefreshTokenStore   = (*MultiSchemaStore)(nil)
	_ SilenceStore        = (*MultiSchemaStore)(nil)
	_ NotifyChannelStore  = (*MultiSchemaStore)(nil)
	_ NotifyTemplateStore = (*MultiSchemaStore)(nil)
	_ WebhookStore        = (*MultiSchemaStore)(nil)
	_ ScriptStore         = (*MultiSchemaStore)(nil)
	_ Store               = (*MultiSchemaStore)(nil)
)

// ============================================================================
// UserStore / RoleStore / PermissionStore 实现
// ============================================================================
//
// 多租户 schema 隔离下用户中心的路由策略：
//   - 用户/角色/权限为平台级资源（跨租户共享，不按租户隔离），统一固定路由到
//     "global" schema（确定性路由）；
//   - 这与 device/task/alert 等租户隔离资源不同：用户中心是平台级管理，
//     admin/operator/viewer 等预定义用户需跨租户可见。
//   - storeFor 对 "global" 幂等：首次调用惰性创建并缓存到 m.stores["global"]，
//     后续调用直接命中缓存，始终返回同一 store 实例。
//
// 安全修复（Critical）：原实现遍历 m.stores（Go map 迭代顺序随机）取"任一 schema"
// 作为全局 store——多租户部署（≥2 租户）下，用户中心的读写每次调用可能路由到
// 【不同】schema：登录在 schema A 写入的会话数据，下一次校验可能落到 schema B，
// 表现为 admin 登录随机失败、用户中心数据漂移。改为固定路由 "global" schema，
// 保证每次调用落在同一 schema（确定性），彻底消除随机路由。

// globalStore 返回用于用户中心的全局 store（固定路由 "global" schema，确定性）。
// 用户/角色/权限为平台级资源，不按租户隔离，统一固定落 "global" schema：
// storeFor 惰性创建（首次访问创建 schema）且对已创建的 schema 幂等返回
// （快路径 map 命中，见 storeFor 实现），因此本方法每次调用返回同一 store 实例。
func (m *MultiSchemaStore) globalStore() (Store, error) {
	return m.storeFor("global")
}

// GetUser 按 ID 返回单用户（路由到全局 store）。
func (m *MultiSchemaStore) GetUser(ctx context.Context, id string) *User {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.GetUser(ctx, id)
}

// GetUserByUsername 按用户名返回单用户（路由到全局 store）。
func (m *MultiSchemaStore) GetUserByUsername(ctx context.Context, username string) *User {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.GetUserByUsername(ctx, username)
}

// ListUsers 返回全部用户（路由到全局 store）。
func (m *MultiSchemaStore) ListUsers(ctx context.Context) []*User {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.ListUsers(ctx)
}

// CreateUser 创建用户（路由到全局 store）。
func (m *MultiSchemaStore) CreateUser(ctx context.Context, u *User) *User {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.CreateUser(ctx, u)
}

// UpdateUser 更新用户（路由到全局 store）。
func (m *MultiSchemaStore) UpdateUser(ctx context.Context, u *User) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.UpdateUser(ctx, u)
}

// DeleteUser 删除用户（路由到全局 store）。
func (m *MultiSchemaStore) DeleteUser(ctx context.Context, id string) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.DeleteUser(ctx, id)
}

// ChangePassword 改密（安全债，路由到全局 store）。
func (m *MultiSchemaStore) ChangePassword(ctx context.Context, userID, newPasswordHash string) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.ChangePassword(ctx, userID, newPasswordHash)
}

// GetRole 按 ID 返回单角色（路由到全局 store）。
func (m *MultiSchemaStore) GetRole(ctx context.Context, id string) *Role {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.GetRole(ctx, id)
}

// ListRoles 返回全部角色（路由到全局 store）。
func (m *MultiSchemaStore) ListRoles(ctx context.Context) []*Role {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.ListRoles(ctx)
}

// CreateRole 创建角色（路由到全局 store）。
func (m *MultiSchemaStore) CreateRole(ctx context.Context, r *Role) *Role {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.CreateRole(ctx, r)
}

// UpdateRole 更新角色（路由到全局 store）。
func (m *MultiSchemaStore) UpdateRole(ctx context.Context, r *Role) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.UpdateRole(ctx, r)
}

// DeleteRole 删除角色（路由到全局 store）。
func (m *MultiSchemaStore) DeleteRole(ctx context.Context, id string) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.DeleteRole(ctx, id)
}

// ListPermissions 返回全部预定义权限（路由到全局 store）。
func (m *MultiSchemaStore) ListPermissions(ctx context.Context) []*Permission {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.ListPermissions(ctx)
}

// ============================================================================
// K8sClusterStore 实现（Phase 3，路由到全局 store）
// ============================================================================

// ListK8sClusters 返回 K8s 集群配置（路由到全局 store；tenantID 过滤）。
func (m *MultiSchemaStore) ListK8sClusters(ctx context.Context, tenantID string) []*K8sCluster {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.ListK8sClusters(ctx, tenantID)
}

// GetK8sCluster 按 ID 返回单个集群配置（路由到全局 store）。
func (m *MultiSchemaStore) GetK8sCluster(ctx context.Context, id string) *K8sCluster {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.GetK8sCluster(ctx, id)
}

// SaveK8sCluster 创建或更新集群配置（路由到全局 store），返回持久化错误。
func (m *MultiSchemaStore) SaveK8sCluster(ctx context.Context, c *K8sCluster) error {
	s, err := m.globalStore()
	if err != nil {
		return err
	}
	return s.SaveK8sCluster(ctx, c)
}

// DeleteK8sCluster 删除集群配置（路由到全局 store）。
func (m *MultiSchemaStore) DeleteK8sCluster(ctx context.Context, id string) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.DeleteK8sCluster(ctx, id)
}

// ============================================================================
// 任务审批：ApproveTask / RejectTask（按 tenantID 路由，与 CancelTask 同模式）
// ============================================================================

// ApproveTask 审批通过任务：直接用 tenantID 路由。
func (m *MultiSchemaStore) ApproveTask(ctx context.Context, id, tenantID, approvedBy string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.ApproveTask(ctx, id, tenantID, approvedBy)
}

// RejectTask 驳回任务：直接用 tenantID 路由。
func (m *MultiSchemaStore) RejectTask(ctx context.Context, id, tenantID, approvedBy string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.RejectTask(ctx, id, tenantID, approvedBy)
}

// CreateTaskWithIdempotency 下发任务并做 (tenantID, idempotencyKey) 去重：从 t.TenantID 路由。
func (m *MultiSchemaStore) CreateTaskWithIdempotency(ctx context.Context, t *proto.Task) (*proto.Task, error) {
	s, err := m.storeFor(t.TenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[multi-schema] CreateTaskWithIdempotency 路由失败 tenant=%q: %v", t.TenantID, err)
		return nil, fmt.Errorf("[multi-schema] CreateTaskWithIdempotency 路由失败 tenant=%q: %w", t.TenantID, err)
	}
	ret, err := s.CreateTaskWithIdempotency(ctx, t)
	if err != nil {
		return nil, err
	}
	if ret != nil && ret.TaskID != "" {
		m.setTaskTenant(ret.TaskID, t.TenantID)
	}
	return ret, nil
}

// GetTaskByIdempotencyKey 按 (tenantID, idempotencyKey) 查已存在任务：直接用 tenantID 路由。
func (m *MultiSchemaStore) GetTaskByIdempotencyKey(ctx context.Context, tenantID, key string) *proto.Task {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.GetTaskByIdempotencyKey(ctx, tenantID, key)
}

// ListTasksByPriority 按优先级降序分页列出任务：直接用 tenantID 路由。
func (m *MultiSchemaStore) ListTasksByPriority(ctx context.Context, tenantID string, offset, limit int) ([]*proto.Task, int, error) {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil, 0, err
	}
	return s.ListTasksByPriority(ctx, tenantID, offset, limit)
}

// RetryDeadLetterTask 重新入队死信任务：直接用 tenantID 路由。
func (m *MultiSchemaStore) RetryDeadLetterTask(ctx context.Context, id, tenantID string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.RetryDeadLetterTask(ctx, id, tenantID)
}

// DeleteTask 删除任务：直接用 tenantID 路由。
func (m *MultiSchemaStore) DeleteTask(ctx context.Context, id, tenantID string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.DeleteTask(ctx, id, tenantID)
}

// ============================================================================
// 告警规则：CreateAlertRule / ListAlertRules / DeleteAlertRule
// ============================================================================

// CreateAlertRule 创建告警规则：从 r.TenantID 路由（与 AddAlert 同模式）。
func (m *MultiSchemaStore) CreateAlertRule(ctx context.Context, r *AlertRule) *AlertRule {
	if r == nil {
		return nil
	}
	s, err := m.storeFor(r.TenantID)
	if err != nil {
		storefail.RecordCtx(ctx, "[multi-schema] CreateAlertRule 路由失败 tenant=%q: %v", r.TenantID, err)
		return nil
	}
	return s.CreateAlertRule(ctx, r)
}

// ListAlertRules 返回告警规则：直接用 tenantID 路由（与 Alerts 同模式）。
func (m *MultiSchemaStore) ListAlertRules(ctx context.Context, tenantID string) []*AlertRule {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return nil
	}
	return s.ListAlertRules(ctx, tenantID)
}

// DeleteAlertRule 删除告警规则：按 tenantID 路由到对应 schema，校验归属。
func (m *MultiSchemaStore) DeleteAlertRule(ctx context.Context, id, tenantID string) bool {
	s, err := m.storeFor(tenantID)
	if err != nil {
		return false
	}
	return s.DeleteAlertRule(ctx, id, tenantID)
}

// GetAlertRule 按 ID 返回单个告警规则（M2 持久化补全）。
// 遍历所有 schema 查找（与 DeleteAlertRule 同模式：规则 ID 跨 schema 唯一性弱）。
func (m *MultiSchemaStore) GetAlertRule(ctx context.Context, id string) *AlertRule {
	for _, s := range m.allStores() {
		if r := s.GetAlertRule(ctx, id); r != nil {
			return r
		}
	}
	return nil
}

// UpdateAlertRule 更新告警规则（M2 持久化补全）。
// 遍历所有 schema 尝试更新（与 DeleteAlertRule 同模式）。
func (m *MultiSchemaStore) UpdateAlertRule(ctx context.Context, r *AlertRule) bool {
	if r == nil {
		return false
	}
	for _, s := range m.allStores() {
		if s.UpdateAlertRule(ctx, r) {
			return true
		}
	}
	return false
}

// ============================================================================
// OS/中间件部署模板：TemplateStore 实现（路由到全局 store，与 K8sClusterStore 同模式）
// ============================================================================

// SaveOSTemplate 创建或更新 OS 安装模板（路由到全局 store）。
func (m *MultiSchemaStore) SaveOSTemplate(ctx context.Context, t *OSTemplate) error {
	s, err := m.globalStore()
	if err != nil {
		return err
	}
	return s.SaveOSTemplate(ctx, t)
}

// ListOSTemplates 返回 OS 安装模板（路由到全局 store；tenantID 过滤）。
func (m *MultiSchemaStore) ListOSTemplates(ctx context.Context, tenantID string) []*OSTemplate {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.ListOSTemplates(ctx, tenantID)
}

// GetOSTemplate 按 ID 返回单个 OS 安装模板（路由到全局 store）。
func (m *MultiSchemaStore) GetOSTemplate(ctx context.Context, id string) *OSTemplate {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.GetOSTemplate(ctx, id)
}

// DeleteOSTemplate 删除 OS 安装模板（路由到全局 store）。
func (m *MultiSchemaStore) DeleteOSTemplate(ctx context.Context, id string) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.DeleteOSTemplate(ctx, id)
}

// SaveMiddlewareTemplate 创建或更新中间件部署模板（路由到全局 store）。
func (m *MultiSchemaStore) SaveMiddlewareTemplate(ctx context.Context, t *MiddlewareTemplate) error {
	s, err := m.globalStore()
	if err != nil {
		return err
	}
	return s.SaveMiddlewareTemplate(ctx, t)
}

// ListMiddlewareTemplates 返回中间件部署模板（路由到全局 store；tenantID 过滤）。
func (m *MultiSchemaStore) ListMiddlewareTemplates(ctx context.Context, tenantID string) []*MiddlewareTemplate {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.ListMiddlewareTemplates(ctx, tenantID)
}

// GetMiddlewareTemplate 按 ID 返回单个中间件部署模板（路由到全局 store）。
func (m *MultiSchemaStore) GetMiddlewareTemplate(ctx context.Context, id string) *MiddlewareTemplate {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.GetMiddlewareTemplate(ctx, id)
}

// DeleteMiddlewareTemplate 删除中间件部署模板（路由到全局 store）。
func (m *MultiSchemaStore) DeleteMiddlewareTemplate(ctx context.Context, id string) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.DeleteMiddlewareTemplate(ctx, id)
}

// ============================================================================
// 刷新令牌：SaveRefreshToken / GetRefreshToken / DeleteRefreshToken
// 路由到全局 store（token_hash 为全局唯一主键，跨 schema 查询需全局视角，
// 与 K8sCluster/Template 同模式）。
// ============================================================================

// SaveRefreshToken 保存/更新 refresh token（路由到全局 store），返回持久化错误。
func (m *MultiSchemaStore) SaveRefreshToken(ctx context.Context, rt *RefreshToken) error {
	s, err := m.globalStore()
	if err != nil {
		return err
	}
	return s.SaveRefreshToken(ctx, rt)
}

// GetRefreshToken 按 token_hash 返回单个 refresh token（路由到全局 store）。
func (m *MultiSchemaStore) GetRefreshToken(ctx context.Context, tokenHash string) *RefreshToken {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.GetRefreshToken(ctx, tokenHash)
}

// DeleteRefreshToken 按 token_hash 删除 refresh token（路由到全局 store）。
func (m *MultiSchemaStore) DeleteRefreshToken(ctx context.Context, tokenHash string) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.DeleteRefreshToken(ctx, tokenHash)
}

// ConsumeRefreshToken 原子消费 refresh token（路由到全局 store）。
// token_hash 为全局唯一主键，跨 schema 查询需全局视角，与 Save/Get/Delete 同模式。
func (m *MultiSchemaStore) ConsumeRefreshToken(ctx context.Context, tokenHash string) (*RefreshToken, bool) {
	s, err := m.globalStore()
	if err != nil {
		return nil, false
	}
	return s.ConsumeRefreshToken(ctx, tokenHash)
}

// CleanupRefreshTokens 清理过期 refresh token（路由到全局 store）。
// 仅 leader 周期调用，返回清理条数。DB 不可用时返回 0。
func (m *MultiSchemaStore) CleanupRefreshTokens(ctx context.Context) int {
	s, err := m.globalStore()
	if err != nil {
		return 0
	}
	return s.CleanupRefreshTokens(ctx)
}

// ============================================================================
// M2 集成：SilenceRule / NotifyChannel / NotifyTemplate
// 路由到全局 store（与 RefreshToken 同模式：ID 为全局唯一主键）。
// ============================================================================

// CreateSilence 创建静默规则（路由到全局 store）。
func (m *MultiSchemaStore) CreateSilence(ctx context.Context, sr *SilenceRule) *SilenceRule {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.CreateSilence(ctx, sr)
}

// DeleteSilence 删除静默规则（路由到全局 store）。
func (m *MultiSchemaStore) DeleteSilence(ctx context.Context, id, tenantID string) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.DeleteSilence(ctx, id, tenantID)
}

// ListSilences 返回静默规则（路由到全局 store）。
func (m *MultiSchemaStore) ListSilences(ctx context.Context, tenantID string) []*SilenceRule {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.ListSilences(ctx, tenantID)
}

// GetSilence 按 ID 返回单个静默规则（M2 持久化补全；路由到全局 store）。
func (m *MultiSchemaStore) GetSilence(ctx context.Context, id string) *SilenceRule {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.GetSilence(ctx, id)
}

// CreateNotifyChannel 创建通知渠道（路由到全局 store）。
func (m *MultiSchemaStore) CreateNotifyChannel(ctx context.Context, c *NotifyChannel) *NotifyChannel {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.CreateNotifyChannel(ctx, c)
}

// UpdateNotifyChannel 更新通知渠道（路由到全局 store）。
func (m *MultiSchemaStore) UpdateNotifyChannel(ctx context.Context, c *NotifyChannel) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.UpdateNotifyChannel(ctx, c)
}

// DeleteNotifyChannel 删除通知渠道（路由到全局 store）。
func (m *MultiSchemaStore) DeleteNotifyChannel(ctx context.Context, id, tenantID string) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.DeleteNotifyChannel(ctx, id, tenantID)
}

// GetNotifyChannel 按 ID 返回单个通知渠道（路由到全局 store）。
func (m *MultiSchemaStore) GetNotifyChannel(ctx context.Context, id string) *NotifyChannel {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.GetNotifyChannel(ctx, id)
}

// ListNotifyChannels 返回通知渠道（路由到全局 store）。
func (m *MultiSchemaStore) ListNotifyChannels(ctx context.Context, tenantID string) []*NotifyChannel {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.ListNotifyChannels(ctx, tenantID)
}

// CreateNotifyTemplate 创建通知模板（路由到全局 store）。
func (m *MultiSchemaStore) CreateNotifyTemplate(ctx context.Context, t *NotifyTemplate) *NotifyTemplate {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.CreateNotifyTemplate(ctx, t)
}

// UpdateNotifyTemplate 更新通知模板（路由到全局 store）。
func (m *MultiSchemaStore) UpdateNotifyTemplate(ctx context.Context, t *NotifyTemplate) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.UpdateNotifyTemplate(ctx, t)
}

// DeleteNotifyTemplate 删除通知模板（路由到全局 store）。
func (m *MultiSchemaStore) DeleteNotifyTemplate(ctx context.Context, id, tenantID string) bool {
	s, err := m.globalStore()
	if err != nil {
		return false
	}
	return s.DeleteNotifyTemplate(ctx, id, tenantID)
}

// GetNotifyTemplate 按 ID 返回单个通知模板（路由到全局 store）。
func (m *MultiSchemaStore) GetNotifyTemplate(ctx context.Context, id string) *NotifyTemplate {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.GetNotifyTemplate(ctx, id)
}

// ListNotifyTemplates 返回通知模板（路由到全局 store）。
func (m *MultiSchemaStore) ListNotifyTemplates(ctx context.Context, tenantID string) []*NotifyTemplate {
	s, err := m.globalStore()
	if err != nil {
		return nil
	}
	return s.ListNotifyTemplates(ctx, tenantID)
}
