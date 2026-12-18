package store

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/auth"
)

// DefaultTenantID 平台默认租户（与 controlplane internal/store/model.DefaultTenantID
// 同值）：users.tenant_id 为空的行归属此租户。登录响应、/auth/me 与租户过滤统一
// 走这一常量，避免「登录空串、/me default」的字节级不一致（2026-11-19 预演 D5）。
const DefaultTenantID = "default"

// User represents a user in the store.
//
// P0 安全修复：PasswordHash 必须带 `json:"-"`。此前该字段无序列化屏蔽，
// handleUserDetail(GET) 与 handleUpdateUser 直接把本结构体交给 writeJSON，
// 导致任何持有 user:read 的调用方（含被伪造 token 提升的 attacker）都能批量
// 拉取 cost-12 bcrypt 哈希离线爆破。对齐 controlplane internal/store/models.go:24 的做法。
//
// 2FA（B1/TOTP）：TOTPSecret/TOTPPendingSecret 与 PasswordHash 同性质——
// 泄露即可离线算出未来任意时刻的验证码，故同样 `json:"-"`（对外响应统一走
// 网关 toPublicStoreUser 显式白名单，双重屏蔽）。TOTPPendingSecret 是 enroll→
// activate 两步绑定流程的暂存位：activate 验码成功前 secret 不进入生效位，
// 勾销"扫了码但没验码"的半启用状态。secret 本体在响应中永不回传（唯一例外：
// enroll 响应返回一次性 otpauth URI 供扫码绑定，属绑定必需）。
type User struct {
	ID                 string
	Username           string
	Email              string
	PasswordHash       string `json:"-"`
	Status             string
	RoleIDs            []string
	TenantID           string
	CreatedAt          time.Time
	MustChangePassword bool
	TOTPSecret         string `json:"-"` // 生效中的 TOTP 密钥（base32）；TOTPEnabled=true 时非空
	TOTPPendingSecret  string `json:"-"` // enroll 暂存密钥；activate 成功后清空
	TOTPEnabled        bool   // 登录二因子开关（opt-in；登录流据此发起挑战）
}

// TOTPChallenge 是登录二因子的一次性挑战令牌的服务端记录。
//
// 安全语义：token 明文只在登录响应里出现一次；存储侧只存 SHA-256 哈希
// （与 refresh_tokens 同口径，key 不落明文）。TTL ≤120s 且**单次有效**——
// 消费即删（ConsumeTOTPChallenge 原子读删），重复提交/过期/篡改一律失配。
type TOTPChallenge struct {
	TokenHash string
	UserID    string
	ExpiresAt time.Time
	CreatedAt time.Time
}

// Role represents a role in the store.
type Role struct {
	ID          string
	Name        string
	Description string
	Permissions []string
	CreatedAt   time.Time
}

// Permission represents a permission in the store.
type Permission struct {
	ID          string
	Name        string
	Description string
	Group       string
}

// RefreshToken represents a refresh token in the store.
type RefreshToken struct {
	TokenHash string
	UserID    string
	TenantID  string
	DeviceFP  string
	ExpiresAt time.Time
	CreatedAt time.Time
}

// MemoryStore is an in-memory implementation of the auth store.
type MemoryStore struct {
	mu             sync.RWMutex
	users          map[string]*User
	usersByName    map[string]string
	roles          map[string]*Role
	rolesByName    map[string]string
	permissions    map[string]*Permission
	refreshTokens  map[string]*RefreshToken
	totpChallenges map[string]*TOTPChallenge
	blacklist      map[string]time.Time
}

// NewMemoryStore creates a new MemoryStore with default permissions and admin user.
func NewMemoryStore() *MemoryStore {
	s := &MemoryStore{
		users:          make(map[string]*User),
		usersByName:    make(map[string]string),
		roles:          make(map[string]*Role),
		rolesByName:    make(map[string]string),
		permissions:    make(map[string]*Permission),
		refreshTokens:  make(map[string]*RefreshToken),
		totpChallenges: make(map[string]*TOTPChallenge),
		blacklist:      make(map[string]time.Time),
	}
	s.seedPermissions()
	s.seedAdminRole()
	s.seedOperatorRole()
	s.seedViewerRole()
	s.seedAdminUser()
	return s
}

// seedPermissions seeds the default permissions.
func (s *MemoryStore) seedPermissions() {
	perms := []Permission{
		{ID: "perm-1", Name: "user:read", Description: "Read users", Group: "user"},
		{ID: "perm-2", Name: "user:write", Description: "Create/update users", Group: "user"},
		{ID: "perm-2b", Name: "user:approve", Description: "Approve/reject user registration", Group: "user"},
		{ID: "perm-3", Name: "user:delete", Description: "Delete users", Group: "user"},
		{ID: "perm-4", Name: "role:read", Description: "Read roles", Group: "role"},
		{ID: "perm-5", Name: "role:write", Description: "Create/update roles", Group: "role"},
		{ID: "perm-6", Name: "role:delete", Description: "Delete roles", Group: "role"},
		{ID: "perm-7", Name: "role:assign", Description: "Assign roles to users", Group: "role"},
		{ID: "perm-8", Name: "permission:read", Description: "Read permissions", Group: "permission"},
	}
	for i := range perms {
		s.permissions[perms[i].ID] = &perms[i]
	}
}

// seedAdminRole seeds the admin role with all permissions.
func (s *MemoryStore) seedAdminRole() {
	perms := make([]string, 0, len(s.permissions))
	for _, p := range s.permissions {
		perms = append(perms, p.Name)
	}
	role := &Role{
		ID:          "role-admin",
		Name:        "admin",
		Description: "Administrator with full access",
		Permissions: perms,
		CreatedAt:   time.Now(),
	}
	s.roles[role.ID] = role
	s.rolesByName[role.Name] = role.ID
}

// seedOperatorRole seeds the operator role（2026-10-13 补种，演练移交项）。
//
// 背景：controlplane 的预置角色是三件套 admin/operator/viewer（internal/store/
// memory/memory.go 的 seedRBAC + sqlstore/sql_rbac.go 的 seedRBAC），而本侧
// 只 seed 了 admin/viewer ⇒ controlplane 侧持 `role-operator` 的用户被
// cutover-migrate 搬过来时，`DroppedRoles=[role-operator]`（对侧无此角色），
// 用户 /me 出现 `roleIDs:[]` / `permissions:null`——迁移成功但身份面残废。
//
// 权限投影（为什么是"全部只读"）：controlplane 的 operator 派生规则
// （internal/store/model/perm.go RolePermissions）只覆盖业务组（device/task/
// alert/deploy/...），**刻意不含 user/role 的任何权限**（用户与角色管理是
// admin 专属）；而本服务权限目录只有 user/role/permission 三组。把该规则投影
// 到本目录 ⇒ operator 在目录内恰好等于"全部 `*:read`"——与 viewer 同集是
// **符合控制面语义的结果，不是偷懒**：控制面里 operator 同样不持 user/role 的
// read（业务组的 read 它才有）。operator/viewer 的层级区分在业务面（控制面
// RBAC 按 token roles 展开），不在本目录内。将来本目录若长出业务组，按
// controlplane 同款 operatorGroups 规则扩展本函数即可。
func (s *MemoryStore) seedOperatorRole() {
	perms := make([]string, 0, len(s.permissions))
	for _, p := range s.permissions {
		if strings.HasSuffix(p.Name, ":read") {
			perms = append(perms, p.Name)
		}
	}
	sort.Strings(perms)
	role := &Role{
		ID:          "role-operator",
		Name:        "operator",
		Description: "Operator (read-only within auth-svc catalog; business-plane RBAC decided by controlplane)",
		Permissions: perms,
		CreatedAt:   time.Now(),
	}
	s.roles[role.ID] = role
	s.rolesByName[role.Name] = role.ID
}

// seedViewerRole seeds the read-only viewer role (默认绑定给自注册用户)。
//
// 派生规则与 controlplane internal/store/model/perm.go 的 RolePermissions() 完全一致：
// **全部 `*:read` 权限点**。刻意从权限目录现算而非硬编码清单——目录将来新增只读点时
// viewer 自动获得，且不会因为手抄清单漏项而与 admin 的派生逻辑漂移。
// 安全性：viewer 只含 read，不含 write/delete/approve/assign ⇒ 新注册用户
// 既不能审批自己的注册（user:approve），也不能建号或改角色（user:write/role:*），
// 无自我提权路径。
func (s *MemoryStore) seedViewerRole() {
	perms := make([]string, 0, len(s.permissions))
	for _, p := range s.permissions {
		if strings.HasSuffix(p.Name, ":read") {
			perms = append(perms, p.Name)
		}
	}
	sort.Strings(perms)
	role := &Role{
		ID:          "role-viewer",
		Name:        "viewer",
		Description: "Read-only user, view only (default for self-registered users)",
		Permissions: perms,
		CreatedAt:   time.Now(),
	}
	s.roles[role.ID] = role
	s.rolesByName[role.Name] = role.ID
}

// seedAdminUser seeds the default admin user.
// bcrypt 失败必须可见：原 `hash, _ :=` 吞错误会把空 PasswordHash 落入用户表，
// admin 永远无法登录且无任何日志。此处快速失败（熵源不可用属不可恢复
// 的系统级故障，与 auth.randHex 的 panic 语义一致），拒绝带坏数据启动。
// 退出语义保持 stdlib Fatalf 原样：ERROR 日志 + os.Exit(1)。
func (s *MemoryStore) seedAdminUser() {
	hash, err := auth.HashPassword("admin123")
	if err != nil {
		logx.Error(context.Background(), "auth-store: seed admin password hash failed", err,
			"service", "auth-svc", "fatal", true)
		os.Exit(1)
	}
	user := &User{
		ID:                 "user-admin",
		Username:           "admin",
		Email:              "admin@opsmesh.io",
		PasswordHash:       hash,
		Status:             "active",
		RoleIDs:            []string{"role-admin"},
		CreatedAt:          time.Now(),
		MustChangePassword: true,
	}
	s.users[user.ID] = user
	s.usersByName[user.Username] = user.ID
}

// --- User operations ---

// GetUser returns a user by ID.
func (s *MemoryStore) GetUser(id string) *User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.users[id]
	if !ok {
		return nil
	}
	cp := *u
	return &cp
}

// GetUserByUsername returns a user by username.
func (s *MemoryStore) GetUserByUsername(username string) *User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.usersByName[username]
	if !ok {
		return nil
	}
	u, ok := s.users[id]
	if !ok {
		return nil
	}
	cp := *u
	return &cp
}

// ListUsers returns all users.
func (s *MemoryStore) ListUsers() []*User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*User, 0, len(s.users))
	for _, u := range s.users {
		cp := *u
		out = append(out, &cp)
	}
	return out
}

// CreateUser creates a user.
func (s *MemoryStore) CreateUser(u *User) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.usersByName[u.Username]; exists {
		return nil, fmt.Errorf("username already exists")
	}
	if u.ID == "" {
		u.ID = "user-" + uuid.New().String()
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now()
	}
	if u.Status == "" {
		u.Status = "active"
	}
	s.users[u.ID] = u
	s.usersByName[u.Username] = u.ID
	return u, nil
}

// UpdateUser updates a user.
func (s *MemoryStore) UpdateUser(u *User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.users[u.ID]
	if !ok {
		return fmt.Errorf("user not found")
	}
	if u.Email != "" {
		existing.Email = u.Email
	}
	if u.Status != "" {
		existing.Status = u.Status
	}
	if u.RoleIDs != nil {
		existing.RoleIDs = u.RoleIDs
	}
	return nil
}

// DeleteUser deletes a user.
func (s *MemoryStore) DeleteUser(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok {
		return fmt.Errorf("user not found")
	}
	delete(s.usersByName, u.Username)
	delete(s.users, id)
	return nil
}

// ChangePassword changes a user's password.
func (s *MemoryStore) ChangePassword(userID, newHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return fmt.Errorf("user not found")
	}
	u.PasswordHash = newHash
	u.MustChangePassword = false
	return nil
}

// SetMustChangePassword 置首登强制改密标记（A2 admin 轮换：ChangePassword 清标记后置回）。
func (s *MemoryStore) SetMustChangePassword(userID string, mustChange bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return fmt.Errorf("user not found")
	}
	u.MustChangePassword = mustChange
	return nil
}

// --- TOTP / 2FA operations（B1）---

// SetTOTPEnrollment 登记 enroll 阶段的暂存密钥（不启用；activate 验码后才生效）。
// 幂等：重复 enroll 直接覆盖旧暂存密钥（旧二维码作废，新码生效）。
func (s *MemoryStore) SetTOTPEnrollment(userID, pendingSecret string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return fmt.Errorf("user not found")
	}
	u.TOTPPendingSecret = pendingSecret
	return nil
}

// ActivateTOTP 激活 2FA：暂存密钥转入生效位并置 enabled。前置条件是已 enroll
// （无暂存密钥时报错——防"未验码即启用"的半启用状态）。
func (s *MemoryStore) ActivateTOTP(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return fmt.Errorf("user not found")
	}
	if u.TOTPPendingSecret == "" {
		return fmt.Errorf("no pending totp enrollment")
	}
	u.TOTPSecret = u.TOTPPendingSecret
	u.TOTPPendingSecret = ""
	u.TOTPEnabled = true
	return nil
}

// DisableTOTP 关闭 2FA：清空生效密钥/暂存密钥/开关三件套（自服务或管理员路径）。
// 幂等：未启用时也成功返回（disable 是清理语义，不制造 409 噪音）。
func (s *MemoryStore) DisableTOTP(userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return fmt.Errorf("user not found")
	}
	u.TOTPSecret = ""
	u.TOTPPendingSecret = ""
	u.TOTPEnabled = false
	return nil
}

// SaveTOTPChallenge 保存一次性登录挑战（含过期时间；存储侧只存哈希）。
func (s *MemoryStore) SaveTOTPChallenge(ch *TOTPChallenge) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 顺手清理过期项（防 map 无界增长；挑战量=登录量，线性扫可接受）。
	now := time.Now()
	for h, c := range s.totpChallenges {
		if now.After(c.ExpiresAt) {
			delete(s.totpChallenges, h)
		}
	}
	s.totpChallenges[ch.TokenHash] = ch
}

// ConsumeTOTPChallenge 原子读删一次性挑战（单次有效语义：读出即删）。
// 已过期视同不存在（false）。返回 false 的情况：不存在/已消费/已过期。
func (s *MemoryStore) ConsumeTOTPChallenge(tokenHash string) (*TOTPChallenge, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.totpChallenges[tokenHash]
	if !ok {
		return nil, false
	}
	delete(s.totpChallenges, tokenHash)
	if time.Now().After(ch.ExpiresAt) {
		return nil, false
	}
	cp := *ch
	return &cp, true
}

// --- Role operations ---

// GetRole returns a role by ID.
func (s *MemoryStore) GetRole(id string) *Role {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.roles[id]
	if !ok {
		return nil
	}
	cp := *r
	return &cp
}

// GetRoleByName returns a role by name.
func (s *MemoryStore) GetRoleByName(name string) *Role {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.rolesByName[name]
	if !ok {
		return nil
	}
	r, ok := s.roles[id]
	if !ok {
		return nil
	}
	cp := *r
	return &cp
}

// ListRoles returns all roles.
func (s *MemoryStore) ListRoles() []*Role {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Role, 0, len(s.roles))
	for _, r := range s.roles {
		cp := *r
		out = append(out, &cp)
	}
	return out
}

// CreateRole creates a role.
func (s *MemoryStore) CreateRole(r *Role) (*Role, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.rolesByName[r.Name]; exists {
		return nil, fmt.Errorf("role name already exists")
	}
	if r.ID == "" {
		r.ID = "role-" + uuid.New().String()
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	s.roles[r.ID] = r
	s.rolesByName[r.Name] = r.ID
	return r, nil
}

// UpdateRole updates a role.
func (s *MemoryStore) UpdateRole(r *Role) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.roles[r.ID]
	if !ok {
		return fmt.Errorf("role not found")
	}
	if r.Description != "" {
		existing.Description = r.Description
	}
	if r.Permissions != nil {
		existing.Permissions = r.Permissions
	}
	return nil
}

// DeleteRole deletes a role.
func (s *MemoryStore) DeleteRole(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.roles[id]
	if !ok {
		return fmt.Errorf("role not found")
	}
	delete(s.rolesByName, r.Name)
	delete(s.roles, id)
	return nil
}

// --- Permission operations ---

// ListPermissions returns all permissions.
func (s *MemoryStore) ListPermissions() []*Permission {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Permission, 0, len(s.permissions))
	for _, p := range s.permissions {
		cp := *p
		out = append(out, &cp)
	}
	return out
}

// --- Refresh token operations ---

// SaveRefreshToken saves a refresh token.
func (s *MemoryStore) SaveRefreshToken(rt *RefreshToken) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshTokens[rt.TokenHash] = rt
}

// GetRefreshToken returns a refresh token by hash.
func (s *MemoryStore) GetRefreshToken(tokenHash string) *RefreshToken {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rt, ok := s.refreshTokens[tokenHash]
	if !ok {
		return nil
	}
	cp := *rt
	return &cp
}

// DeleteRefreshToken deletes a refresh token.
func (s *MemoryStore) DeleteRefreshToken(tokenHash string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.refreshTokens[tokenHash]; !ok {
		return false
	}
	delete(s.refreshTokens, tokenHash)
	return true
}

// DeleteRefreshTokensByUser 删除某用户的全部刷新令牌（内存实现：全表扫一遍）。
// 表的规模是"在线会话数"，且此操作只在回退时按用户触发，线性扫可接受。
func (s *MemoryStore) DeleteRefreshTokensByUser(userID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, rt := range s.refreshTokens {
		if rt != nil && rt.UserID == userID {
			delete(s.refreshTokens, h)
			n++
		}
	}
	return n
}

// ConsumeRefreshToken atomically reads and deletes a refresh token.
func (s *MemoryStore) ConsumeRefreshToken(tokenHash string) (*RefreshToken, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.refreshTokens[tokenHash]
	if !ok {
		return nil, false
	}
	delete(s.refreshTokens, tokenHash)
	cp := *rt
	return &cp, true
}

// --- Blacklist operations ---

// BlacklistJTI blacklists a JWT JTI.
func (s *MemoryStore) BlacklistJTI(jti string, ttl time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blacklist[jti] = time.Now().Add(ttl)
}

// IsBlacklisted checks if a JTI is blacklisted.
func (s *MemoryStore) IsBlacklisted(jti string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	expiry, ok := s.blacklist[jti]
	if !ok {
		return false
	}
	if time.Now().After(expiry) {
		return false
	}
	return true
}

// PurgeBlacklist removes expired blacklist entries.
func (s *MemoryStore) PurgeBlacklist() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for jti, expiry := range s.blacklist {
		if now.After(expiry) {
			delete(s.blacklist, jti)
		}
	}
}

// Close is a no-op for MemoryStore (implements Store interface).
func (s *MemoryStore) Close() error {
	return nil
}
