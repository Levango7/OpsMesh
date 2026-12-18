package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	authv1 "github.com/Levango7/OpsMesh/services/auth-svc/api/proto/v1"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/auth"
	"github.com/Levango7/OpsMesh/services/auth-svc/internal/store"
)

// Errors returned by the service.
var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrUserNotFound       = errors.New("user not found")
	ErrUserExists         = errors.New("user already exists")
	ErrRoleNotFound       = errors.New("role not found")
	ErrRoleExists         = errors.New("role already exists")
	ErrTokenInvalid       = errors.New("token is invalid or expired")
	ErrTokenRevoked       = errors.New("token has been revoked")
	ErrPasswordMismatch   = errors.New("old password does not match")
)

// AccountInactiveError 表示用户名与口令均已验证通过，但账号状态不是 active。
//
// 只在密码校验成功之后返回——判据顺序是防用户名枚举的承重墙：未持正确口令的
// 调用方始终只看到 ErrInvalidCredentials，无法借状态文案探测账号是否存在
// （对齐 controlplane auth_login.go:203-221 的 VerifyPassword → Status 顺序）。
type AccountInactiveError struct {
	Status string
}

func (e *AccountInactiveError) Error() string {
	if e.Status == "" {
		return "account not active"
	}
	return "account not active: " + e.Status
}

// Service implements the auth service business logic.
type Service struct {
	jwtEngine *auth.Engine
	store     store.Store
	// guardStatus 登录防护状态查询（TD-60 切流后控制面需要判断账号是否被本侧锁）。
	// 由 cmd 在建好 HTTP 网关后注入；为 nil 时查询回退为「未锁定」的保守答案
	// （宁可少拦，不可把「查不到」说成「被锁」而误拒合法登录）。
	guardStatus LoginGuardStatusReader
}

// LoginGuardStatusReader 登录防护状态读取口（由 HTTP 网关的 loginGuard 实现）。
// 定义在 service 包内是刻意为之：避免 service → internal/http 的倒置依赖。
type LoginGuardStatusReader interface {
	Status(username string) GuardStatusSnapshot
}

// GuardStatusSnapshot 与 http 包的 GuardStatus 同构，由适配层转换。
type GuardStatusSnapshot struct {
	Username       string
	Locked         bool
	RetryAfterSecs int64
	FailCount      int
	WindowSecs     int64
}

// SetLoginGuardStatus 注入登录防护状态读取口（nil 表示不注入）。
func (s *Service) SetLoginGuardStatus(r LoginGuardStatusReader) {
	s.guardStatus = r
}

// NewService creates a new Service.
func NewService(engine *auth.Engine, st store.Store) *Service {
	return &Service{
		jwtEngine: engine,
		store:     st,
	}
}

// Store 暴露内部 store 供 HTTP 网关使用（注册审批的 pending 覆盖/用户详情直读）。
// 网关只做读+状态字段写，业务逻辑仍走 service 方法——暴露 store 是受控妥协
// （审批流需要 UpdateUser 细粒度字段控制，proto 未覆盖该语义）。
func (s *Service) Store() store.Store {
	return s.store
}

// changePasswordTokenTTL is the TTL for the short-lived change-password token.
// mustChangePassword=true 用户登录时不签发常规全量 token，仅签发此短时效 token（5min），
// 语义对齐 internal/controlplane/auth_login.go 的 internal 轨实现（changePasswordTokenExpiry）。
const changePasswordTokenTTL = 5 * time.Minute

// Login authenticates a user and returns tokens.
//
// 安全语义（Critical 修复，双轨安全漂移消除）：mustChangePassword=true 的用户
// （如 admin/admin123 首登）密码校验通过后【不】签发常规全量 token——否则弱口令
// 用户持有效 access token 可直接访问全部受保护 API，与 internal 轨
// （internal/controlplane/auth_login.go）的强制改密语义漂移。
// 改为签发 5min 短时效改密专用 token（IssueTokenWithTTL），响应标记
// MustChangePassword=true 并附 ChangePasswordToken；改密成功（须重新 Login）
// 后才签发正式 at+rt。
func (s *Service) Login(ctx context.Context, req *authv1.LoginRequest) (*authv1.TokenResponse, error) {
	u, err := s.authenticate(req.Username, req.Password)
	if err != nil {
		return nil, err
	}
	// 首登强制改密：仅签 5min 改密专用 token，不签常规 at+rt（防弱口令直取全量权限）。
	if u.MustChangePassword {
		return s.issueChangePasswordTokens(u)
	}
	return s.issueTokens(u, "", resolveTenantID(req.GetTenantId()))
}

// LoginWithFP 带设备指纹的登录（A1 HTTP 网关专用——gRPC proto 不含 FP 字段，
// HTTP 层从 X-Device-FP 头读取后走本方法；语义与 Login 一致 + FP 绑定 rt）。
func (s *Service) LoginWithFP(ctx context.Context, req *authv1.LoginRequest, deviceFP string) (*authv1.TokenResponse, error) {
	u, err := s.authenticate(req.Username, req.Password)
	if err != nil {
		return nil, err
	}
	if u.MustChangePassword {
		return s.issueChangePasswordTokens(u)
	}
	return s.issueTokens(u, deviceFP, resolveTenantID(req.GetTenantId()))
}

// Authenticate 校验用户名与口令并返回 active 用户（HTTP 网关 2FA 挑战流专用导出）。
//
// 为什么需要它（B1 2FA）：TOTPEnabled 用户的登录必须拆成两步——口令通过后
// **不能**立刻签发 at/rt，而要先发一次性挑战、等 /2fa/verify 验码。网关需要
// "先拿到用户、检查 TOTPEnabled、再决定签发还是挑战"，因此把 authenticate
// 与 issueTokens 的耦合点拆开。错误语义与 authenticate 完全一致：
// ErrInvalidCredentials（查无此人/口令错）或 *AccountInactiveError（口令对但状态
// 非 active，且**只在口令校验后**返回——防枚举顺序不变）。
func (s *Service) Authenticate(_ context.Context, username, password string) (*store.User, error) {
	return s.authenticate(username, password)
}

// LoginUserWithFP 为**已通过口令校验**的用户签发会话（2FA 验证通过后的终局签发口，
// 与 LoginWithFP 的会话语义逐字段一致：mustChangePassword → 5min 改密专用 token；
// 否则 at+rt，FP 绑定，租户取用户归属）。
// 调用方契约：必须先经 Authenticate 或 2FA 挑战验证取得 *store.User，禁止对
// 未验证身份调用（本方法自身不验口令——这正是它的存在意义：口令校验只发生一次）。
func (s *Service) LoginUserWithFP(_ context.Context, u *store.User, deviceFP string) (*authv1.TokenResponse, error) {
	if u == nil {
		return nil, ErrInvalidCredentials
	}
	if u.MustChangePassword {
		return s.issueChangePasswordTokens(u)
	}
	return s.issueTokens(u, deviceFP, resolveTenantID(u.TenantID))
}

// authenticate 校验用户名与口令，返回 active 用户。
//
// 返回 ErrInvalidCredentials（查无此人或口令错误）或 *AccountInactiveError
// （口令正确但状态非 active）。状态检查**必须**在口令校验之后：反序会让
// 仅知道用户名的攻击者直接拿到账号状态（用户名枚举回归）。
func (s *Service) authenticate(username, password string) (*store.User, error) {
	u := s.store.GetUserByUsername(username)
	if u == nil {
		return nil, ErrInvalidCredentials
	}
	if !auth.VerifyPassword(u.PasswordHash, password) {
		return nil, ErrInvalidCredentials
	}
	if u.Status != "active" {
		return nil, &AccountInactiveError{Status: u.Status}
	}
	return u, nil
}

// issueChangePasswordTokens issues a short-lived change-password-only token set
// for users with MustChangePassword=true. AccessToken 为 5min 短时效 token
// （ExpiresIn 为其剩余秒数），不附 RefreshToken（改密专用会话不可刷新）；
// 客户端应据 MustChangePassword=true 走 ChangePassword 流程后重新 Login。
func (s *Service) issueChangePasswordTokens(u *store.User) (*authv1.TokenResponse, error) {
	permissions := s.expandPermissions(u)
	accessToken, expiresIn, err := s.jwtEngine.IssueTokenWithTTL(u.ID, u.Username, u.TenantID, u.RoleIDs, permissions, changePasswordTokenTTL)
	if err != nil {
		return nil, fmt.Errorf("failed to issue change-password token: %w", err)
	}
	return &authv1.TokenResponse{
		AccessToken:         accessToken,
		ExpiresIn:           expiresIn,
		User:                toProtoUser(u),
		MustChangePassword:  true,
		ChangePasswordToken: accessToken,
	}, nil
}

// Logout revokes tokens.
func (s *Service) Logout(ctx context.Context, req *authv1.LogoutRequest) (*emptypb.Empty, error) {
	if req.RefreshToken != "" {
		s.store.DeleteRefreshToken(auth.HashRefreshToken(req.RefreshToken))
	}
	if req.AccessToken != "" {
		claims, err := s.jwtEngine.ValidateToken(req.AccessToken)
		if err == nil && claims.JTI != "" {
			ttl := time.Until(claims.ExpiresAt)
			if ttl > 0 {
				s.store.BlacklistJTI(claims.JTI, ttl)
			}
		}
	}
	return &emptypb.Empty{}, nil
}

// RefreshToken issues a new access token using a refresh token.
// mustChangePassword=true 的用户即使持有效 refresh token 也不签发常规全量 token
// （与 Login 同语义，防止经刷新通道绕过首登强制改密）。
func (s *Service) RefreshToken(ctx context.Context, req *authv1.RefreshTokenRequest) (*authv1.TokenResponse, error) {
	return s.refreshTokenFP(ctx, req.RefreshToken, "", "")
}

// RefreshTokenWithFP 带设备指纹的刷新（A1 HTTP 网关专用）：FP 非空且与签发时不匹配
// → 拒绝（防 rt 被盗后跨设备重放；空 FP 兼容旧客户端，controlplane 同语义）。
func (s *Service) RefreshTokenWithFP(ctx context.Context, refreshToken, deviceFP, tenantID string) (*authv1.TokenResponse, error) {
	return s.refreshTokenFP(ctx, refreshToken, deviceFP, tenantID)
}

func (s *Service) refreshTokenFP(_ context.Context, refreshToken, deviceFP, tenantID string) (*authv1.TokenResponse, error) {
	tokenHash := auth.HashRefreshToken(refreshToken)
	rt, ok := s.store.ConsumeRefreshToken(tokenHash)
	if !ok {
		return nil, ErrTokenInvalid
	}
	if time.Now().After(rt.ExpiresAt) {
		return nil, ErrTokenInvalid
	}
	// 设备指纹校验（A1）：签发时绑定了非空 FP 且本次携带的 FP 不匹配 → 视为跨设备重放拒绝。
	// 签发时 FP 为空（旧客户端）不校验——与 controlplane 的向后兼容语义一致。
	if rt.DeviceFP != "" && deviceFP != rt.DeviceFP {
		return nil, ErrTokenInvalid
	}
	u := s.store.GetUser(rt.UserID)
	if u == nil || u.Status != "active" {
		return nil, ErrTokenInvalid
	}
	if u.MustChangePassword {
		return nil, ErrTokenInvalid
	}
	// tenantID 优先级：调用方显式传入 > refresh token 记录中的 tenant_id > "default" 兜底。
	if tenantID == "" {
		tenantID = rt.TenantID
	}
	if tenantID == "" {
		tenantID = "default"
	}
	return s.issueTokens(u, deviceFP, tenantID)
}

// ValidateToken validates an access token.
func (s *Service) ValidateToken(ctx context.Context, req *authv1.ValidateTokenRequest) (*authv1.ValidateTokenResponse, error) {
	claims, err := s.jwtEngine.ValidateToken(req.Token)
	if err != nil {
		return nil, ErrTokenInvalid
	}
	if s.store.IsBlacklisted(claims.JTI) {
		return nil, ErrTokenRevoked
	}
	return &authv1.ValidateTokenResponse{
		Valid:       true,
		UserId:      claims.UserID,
		Username:    claims.Username,
		Roles:       claims.Roles,
		Permissions: claims.Permissions,
		TenantId:    claims.TenantID,
		ExpiresAt:   claims.ExpiresAt.Unix(),
	}, nil
}

// CheckPermission checks if the token has the required permission.
func (s *Service) CheckPermission(ctx context.Context, req *authv1.CheckPermissionRequest) (*authv1.CheckPermissionResponse, error) {
	claims, err := s.jwtEngine.ValidateToken(req.Token)
	if err != nil {
		return &authv1.CheckPermissionResponse{Allowed: false}, nil
	}
	if s.store.IsBlacklisted(claims.JTI) {
		return &authv1.CheckPermissionResponse{Allowed: false}, nil
	}
	for _, p := range claims.Permissions {
		if p == req.Permission {
			return &authv1.CheckPermissionResponse{Allowed: true}, nil
		}
	}
	return &authv1.CheckPermissionResponse{Allowed: false}, nil
}

// GetLoginGuardStatus 查询指定账号的登录防护状态（只读）。
//
// 未注入 guard 时返回「未锁定 + 零计数」的保守答案：调用方（控制面）据此放行，
// 由本服务登录路径原有的 accountLocked 继续兜底。宁可少拦、不可误拒。
func (s *Service) GetLoginGuardStatus(ctx context.Context, username string) (GuardStatusSnapshot, error) {
	if username == "" {
		return GuardStatusSnapshot{}, errors.New("username is required")
	}
	if s.guardStatus == nil {
		return GuardStatusSnapshot{Username: username}, nil
	}
	return s.guardStatus.Status(username), nil
}

// CreateUser creates a new user.
func (s *Service) CreateUser(ctx context.Context, req *authv1.CreateUserRequest) (*authv1.User, error) {
	if req.Username == "" || req.Password == "" {
		return nil, errors.New("username and password are required")
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		return nil, fmt.Errorf("failed to hash password: %w", err)
	}
	_, err = s.store.CreateUser(&store.User{
		Username:           req.Username,
		Email:              req.Email,
		RoleIDs:            req.RoleIds,
		TenantID:           resolveTenantID(req.GetTenantId()),
		MustChangePassword: req.MustChangePassword,
	})
	if err != nil {
		if err.Error() == "username already exists" {
			return nil, ErrUserExists
		}
		return nil, err
	}
	u := s.store.GetUserByUsername(req.Username)
	// store.CreateUser 不落 PasswordHash（建用户与密码解耦），密码经
	// ChangePassword 二次写入——hash 已在上方算好，此处直接复用。
	if err := s.store.ChangePassword(u.ID, hash); err != nil {
		return nil, fmt.Errorf("set initial password: %w", err)
	}
	// ChangePassword 会顺带把 MustChangePassword 清成 false（语义：改密即完成强制轮换），
	// 而本路径的 ChangePassword 只是**写初始口令**、并非用户主动改密。若建号请求带了
	// mustChangePassword，须在此置回，否则该标记被无声吞掉——表现为「要求首登改密
	// 却没生效，用户拿到的就是长期口令」。与 A2 admin 轮换的补救方式一致
	// （cmd/auth-svc/main.go 的 rotateDefaultAdminPassword 同样建号后置回）。
	if req.MustChangePassword {
		if err := s.store.SetMustChangePassword(u.ID, true); err != nil {
			return nil, fmt.Errorf("set must-change-password: %w", err)
		}
	}
	return toProtoUser(u), nil
}

// RegisterUser 自注册路径：创建用户并**直接落定为 pending**（须管理员审批）。
//
// 与 CreateUser 的差别只在 Status：CreateUser 供管理员建号（默认 active），
// 本方法供公开注册（pending）。之所以单开一个方法而不是让网关建完再回写：
// 旧写法是「CreateUser(active) → UpdateUser(pending)」两步，窗口期内账号为
// active 且口令已落库，可被登录；本方法一次落库即终态。
// store.CreateUser 尊重非空 Status（仅空值才默认 active），故此处直接传 pending 即可。
func (s *Service) RegisterUser(ctx context.Context, req *authv1.CreateUserRequest) (*authv1.User, error) {
	if req.Username == "" || req.Password == "" {
		return nil, errors.New("username and password are required")
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		return nil, fmt.Errorf("failed to hash password: %w", err)
	}
	_, err = s.store.CreateUser(&store.User{
		Username: req.Username,
		Email:    req.Email,
		RoleIDs:  req.RoleIds, // 自注册默认角色（role-viewer，只读）由网关显式传入
		Status:   "pending",
		TenantID: resolveTenantID(req.GetTenantId()),
		// 自注册路径暂不置 MustChangePassword：注册口令由用户自选、且需管理员
		// 审批，行为与既往一致；是否改为「首登强制改密」属产品决策，不在本提交。
		MustChangePassword: false,
	})
	if err != nil {
		if err.Error() == "username already exists" {
			return nil, ErrUserExists
		}
		return nil, err
	}
	u := s.store.GetUserByUsername(req.Username)
	// 口令在 pending 之后写入：即使审批极快，登录也还要过 active 校验；
	// 而审批前口令缺失/状态 pending 双重挡住，杜绝「注册即被登录」的窗口。
	if err := s.store.ChangePassword(u.ID, hash); err != nil {
		return nil, fmt.Errorf("set initial password: %w", err)
	}
	return toProtoUser(u), nil
}

// GetUser retrieves a user by ID.
func (s *Service) GetUser(ctx context.Context, req *authv1.GetUserRequest) (*authv1.User, error) {
	u := s.store.GetUser(req.Id)
	if u == nil {
		return nil, ErrUserNotFound
	}
	return toProtoUser(u), nil
}

// UpdateUser updates a user.
func (s *Service) UpdateUser(ctx context.Context, req *authv1.UpdateUserRequest) (*authv1.User, error) {
	err := s.store.UpdateUser(&store.User{
		ID:      req.Id,
		Email:   req.Email,
		Status:  req.Status,
		RoleIDs: req.RoleIds,
	})
	if err != nil {
		return nil, ErrUserNotFound
	}
	u := s.store.GetUser(req.Id)
	return toProtoUser(u), nil
}

// UpdateUserFields 更新用户的可选字段（仅更新提供的非空字段）。
// email/status 非空才更新，roleIDs 非 nil 才更新。返回更新后的用户。
// 供 HTTP 网关 PUT /api/v1/users/{id} 使用（proto UpdateUserRequest 全量写入
// 语义未覆盖"仅更新提供字段"的细粒度场景，故 service 层提供本方法）。
func (s *Service) UpdateUserFields(_ context.Context, userID, email, status string, roleIDs []string) (*authv1.User, error) {
	u := s.store.GetUser(userID)
	if u == nil {
		return nil, ErrUserNotFound
	}
	if email != "" {
		u.Email = email
	}
	if status != "" {
		u.Status = status
	}
	if roleIDs != nil {
		u.RoleIDs = roleIDs
	}
	if err := s.store.UpdateUser(u); err != nil {
		return nil, ErrUserNotFound
	}
	return toProtoUser(s.store.GetUser(userID)), nil
}

// DeleteUser deletes a user.
func (s *Service) DeleteUser(ctx context.Context, req *authv1.DeleteUserRequest) (*emptypb.Empty, error) {
	err := s.store.DeleteUser(req.Id)
	if err != nil {
		return nil, ErrUserNotFound
	}
	return &emptypb.Empty{}, nil
}

// ListUsers lists all users.
func (s *Service) ListUsers(ctx context.Context, _ *emptypb.Empty) (*authv1.ListUsersResponse, error) {
	users := s.store.ListUsers()
	out := make([]*authv1.User, 0, len(users))
	for _, u := range users {
		out = append(out, toProtoUser(u))
	}
	return &authv1.ListUsersResponse{Users: out}, nil
}

// ChangePassword changes a user's password.
func (s *Service) ChangePassword(ctx context.Context, req *authv1.ChangePasswordRequest) (*emptypb.Empty, error) {
	u := s.store.GetUser(req.UserId)
	if u == nil {
		return nil, ErrUserNotFound
	}
	if !auth.VerifyPassword(u.PasswordHash, req.OldPassword) {
		return nil, ErrPasswordMismatch
	}
	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		return nil, fmt.Errorf("failed to hash password: %w", err)
	}
	err = s.store.ChangePassword(req.UserId, newHash)
	if err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

// CreateRole creates a new role.
func (s *Service) CreateRole(ctx context.Context, req *authv1.CreateRoleRequest) (*authv1.Role, error) {
	if req.Name == "" {
		return nil, errors.New("role name is required")
	}
	_, err := s.store.CreateRole(&store.Role{
		Name:        req.Name,
		Description: req.Description,
		Permissions: req.Permissions,
	})
	if err != nil {
		if err.Error() == "role name already exists" {
			return nil, ErrRoleExists
		}
		return nil, err
	}
	r := s.store.GetRoleByName(req.Name)
	return &authv1.Role{
		Id:          r.ID,
		Name:        r.Name,
		Description: r.Description,
		Permissions: r.Permissions,
		CreatedAt:   timestamppb.New(r.CreatedAt),
	}, nil
}

// GetRole retrieves a role by ID.
func (s *Service) GetRole(ctx context.Context, req *authv1.GetRoleRequest) (*authv1.Role, error) {
	r := s.store.GetRole(req.Id)
	if r == nil {
		return nil, ErrRoleNotFound
	}
	return &authv1.Role{
		Id:          r.ID,
		Name:        r.Name,
		Description: r.Description,
		Permissions: r.Permissions,
		CreatedAt:   timestamppb.New(r.CreatedAt),
	}, nil
}

// UpdateRole updates a role.
func (s *Service) UpdateRole(ctx context.Context, req *authv1.UpdateRoleRequest) (*authv1.Role, error) {
	err := s.store.UpdateRole(&store.Role{
		ID:          req.Id,
		Description: req.Description,
		Permissions: req.Permissions,
	})
	if err != nil {
		return nil, ErrRoleNotFound
	}
	r := s.store.GetRole(req.Id)
	return &authv1.Role{
		Id:          r.ID,
		Name:        r.Name,
		Description: r.Description,
		Permissions: r.Permissions,
		CreatedAt:   timestamppb.New(r.CreatedAt),
	}, nil
}

// UpdateRoleFields 更新角色的可选字段（仅更新提供的非空字段）。
// description 非空才更新，permissions 非 nil 才更新。返回更新后的角色。
// 供 HTTP 网关 PUT /api/v1/roles/{id} 使用。
func (s *Service) UpdateRoleFields(_ context.Context, roleID, description string, permissions []string) (*authv1.Role, error) {
	r := s.store.GetRole(roleID)
	if r == nil {
		return nil, ErrRoleNotFound
	}
	if description != "" {
		r.Description = description
	}
	if permissions != nil {
		r.Permissions = permissions
	}
	if err := s.store.UpdateRole(r); err != nil {
		return nil, ErrRoleNotFound
	}
	updated := s.store.GetRole(roleID)
	return &authv1.Role{
		Id:          updated.ID,
		Name:        updated.Name,
		Description: updated.Description,
		Permissions: updated.Permissions,
		CreatedAt:   timestamppb.New(updated.CreatedAt),
	}, nil
}

// DeleteRole deletes a role.
func (s *Service) DeleteRole(ctx context.Context, req *authv1.DeleteRoleRequest) (*emptypb.Empty, error) {
	err := s.store.DeleteRole(req.Id)
	if err != nil {
		return nil, ErrRoleNotFound
	}
	return &emptypb.Empty{}, nil
}

// ListRoles lists all roles.
func (s *Service) ListRoles(ctx context.Context, _ *emptypb.Empty) (*authv1.ListRolesResponse, error) {
	roles := s.store.ListRoles()
	out := make([]*authv1.Role, 0, len(roles))
	for _, r := range roles {
		out = append(out, &authv1.Role{
			Id:          r.ID,
			Name:        r.Name,
			Description: r.Description,
			Permissions: r.Permissions,
			CreatedAt:   timestamppb.New(r.CreatedAt),
		})
	}
	return &authv1.ListRolesResponse{Roles: out}, nil
}

// AssignRole assigns a role to a user.
func (s *Service) AssignRole(ctx context.Context, req *authv1.AssignRoleRequest) (*emptypb.Empty, error) {
	u := s.store.GetUser(req.UserId)
	if u == nil {
		return nil, ErrUserNotFound
	}
	r := s.store.GetRole(req.RoleId)
	if r == nil {
		return nil, ErrRoleNotFound
	}
	found := false
	for _, rid := range u.RoleIDs {
		if rid == req.RoleId {
			found = true
			break
		}
	}
	if !found {
		u.RoleIDs = append(u.RoleIDs, req.RoleId)
	}
	err := s.store.UpdateUser(u)
	if err != nil {
		return nil, err
	}
	return &emptypb.Empty{}, nil
}

// ListPermissions lists all permissions.
func (s *Service) ListPermissions(ctx context.Context, _ *emptypb.Empty) (*authv1.ListPermissionsResponse, error) {
	perms := s.store.ListPermissions()
	out := make([]*authv1.Permission, 0, len(perms))
	for _, p := range perms {
		out = append(out, &authv1.Permission{
			Id:          p.ID,
			Name:        p.Name,
			Description: p.Description,
			Group:       p.Group,
		})
	}
	return &authv1.ListPermissionsResponse{Permissions: out}, nil
}

// issueTokens issues access and refresh tokens for a user.
// deviceFP 为设备指纹（A1 安全对齐 controlplane）：签发 at/rt 时均绑定——非空时
// 刷新与请求校验必须匹配（防 token 被盗后跨设备重放）；空=旧客户端兼容不校验（controlplane 同语义）。
// tenantID 写入 JWT claims.tenant_id 和 refresh token 记录；空串回退为 "default"。
func (s *Service) issueTokens(u *store.User, deviceFP string, tenantID string) (*authv1.TokenResponse, error) {
	permissions := s.expandPermissions(u)
	if tenantID == "" {
		tenantID = "default"
	}
	// at 绑定 deviceFP：ValidateToken 返回 DeviceFP 供调用方校验请求设备一致。
	accessToken, expiresIn, err := s.jwtEngine.IssueTokenWithDeviceFP(u.ID, u.Username, u.RoleIDs, permissions, deviceFP, s.jwtEngine.AccessTokenTTL(), u.TenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to issue token: %w", err)
	}
	refreshToken, err := s.jwtEngine.IssueRefreshToken()
	if err != nil {
		return nil, fmt.Errorf("failed to issue refresh token: %w", err)
	}
	s.store.SaveRefreshToken(&store.RefreshToken{
		TokenHash: auth.HashRefreshToken(refreshToken),
		UserID:    u.ID,
		TenantID:  tenantID,
		DeviceFP:  deviceFP,
		ExpiresAt: time.Now().Add(s.jwtEngine.RefreshTokenTTL()),
		CreatedAt: time.Now(),
	})
	return &authv1.TokenResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    expiresIn,
		User:         toProtoUser(u),
	}, nil
}

// resolveTenantID 将租户 ID 归一化，空串回退 "default"。
func resolveTenantID(tenantID string) string {
	if tenantID == "" {
		return "default"
	}
	return tenantID
}

// expandPermissions expands role IDs to permission strings.
func (s *Service) expandPermissions(u *store.User) []string {
	seen := make(map[string]bool)
	var out []string
	for _, rid := range u.RoleIDs {
		r := s.store.GetRole(rid)
		if r == nil {
			continue
		}
		for _, p := range r.Permissions {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// toProtoUser converts a store user to proto user.
func toProtoUser(u *store.User) *authv1.User {
	if u == nil {
		return nil
	}
	return &authv1.User{
		Id:                 u.ID,
		Username:           u.Username,
		Email:              u.Email,
		Status:             u.Status,
		TenantId:           u.TenantID,
		RoleIds:            u.RoleIDs,
		CreatedAt:          timestamppb.New(u.CreatedAt),
		MustChangePassword: u.MustChangePassword,
	}
}
