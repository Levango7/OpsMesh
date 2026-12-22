// Package controlplane 联邦管理器（控制面联邦）。
//
// 设计目标：把多个独立部署的 OpsMesh 控制面（典型场景：跨网段/跨 IDC/跨 K8s 集群）
// 互联为联邦，使运维人员可从任一控制面：
//   - 查看联邦内所有 peer 的设备视图（GET /api/v1/federation/devices）
//   - 把任务转发到指定 peer 的 agent（POST /api/v1/federation/forward/task）
//   - 查看 peer 列表与在线状态（GET /api/v1/federation/peers）
//
// 通信协议：peer 之间通过 HTTP/JSON 复用现有 REST API（/api/v1/tasks、/api/v1/devices、/healthz），
// 不引入新 gRPC 依赖，保证现有部署/网络策略无需变更。
//
// 容错设计：peer 不可达不影响本地服务，联邦 API 返回可用部分 + 不可达标记。
// 每个 peer 请求 5s 超时，避免一个慢 peer 拖垮联邦视图聚合。
package controlplane

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	authpkg "github.com/Levango7/OpsMesh/pkg/auth"

	"github.com/Levango7/OpsMesh/internal/config"
	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/logx"
	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// peerRequestTimeout 单个 peer 请求的超时（5s）。
// 取值理由：联邦视图聚合典型 peer 数 ≤ 10，5s × 10 = 50s 上限可接受；
// 单 peer 5s 足够覆盖正常 LAN/WAN RTT + 控制面处理时延。
const peerRequestTimeout = 5 * time.Second

// 进程级联邦防重放 nonce 缓存。nonce 语义是"整个进程见过即拒绝"，
// 因此不按 Server 实例隔离；TTL 取配置 FederationNonceTTLSeconds（默认 600s = 2×maxSkew）。
// 配置在进程生命周期内固定，故正常只有首次调用会创建；测试可用不同 TTL 重建。
var (
	federationNonceMu   sync.Mutex
	federationNoncesVal *authpkg.NonceCache
	federationNonceTTL  time.Duration

	// per-peer 验签密钥解析缓存：进程内配置固定，按条目内容缓存避免每请求重复解析。
	federationPeerResolverMu  sync.Mutex
	federationPeerResolverKey string
	federationPeerResolverVal *authpkg.FederationPeerResolver
)

// PeerStatus 描述一个联邦 peer 的地址与当前在线状态。
type PeerStatus struct {
	URL    string `json:"url"`    // peer 控制面 HTTP 地址（如 http://peer1:8080）
	Online bool   `json:"online"` // 是否在线（最近一次健康检查通过）
}

// FederationManager 管理联邦 peer 列表，提供跨网段任务转发与联邦设备视图聚合。
//
// 不持有自己的 goroutine（健康检查按调用即时执行），可被多个 HTTP handler 并发调用
// （http.Client 内部线程安全）。
//
// 硬化：
//   - tlsConfig：非空时出站请求走 mTLS（呈现客户端证书 + 校验证书链），防伪 peer/MITM；
//   - secret：全局联邦 HMAC 密钥（per-peer 无匹配时的兜底），非空时对转发的身份头签名；
//   - peerID/peerSecrets：本地 peer 身份与 per-peer 密钥（可选），匹配目标 peerURL 时优先使用。
type FederationManager struct {
	peers       []string                        // 不可变 peer 地址列表（构造时确定）
	httpClient  *http.Client                    // 共享 HTTP 客户端（带超时 + 可选 mTLS）
	localStore  store.Store                     // 本地存储引用（聚合设备视图时取本地数据）
	secret      string                          // 联邦共享 HMAC 密钥（空=无全局密钥）
	peerID      string                          // 本地 peer 身份（写入 X-Federation-Peer-ID）
	peerSecrets *authpkg.FederationPeerResolver // per-peer 密钥（nil=仅用全局密钥）
	tlsConfig   *tls.Config                     // 联邦 mTLS 配置（空=明文）
}

// defaultFederationPeerID 未显式配置本地 peer 身份时的默认值（与 config 默认一致）。
const defaultFederationPeerID = "default"

// FederationManagerOption 可选构造参数（保持 NewFederationManager 四参数签名向后兼容）。
type FederationManagerOption func(*FederationManager)

// WithFederationPeerID 设置本地 peer 身份（签名时写入 X-Federation-Peer-ID）。
func WithFederationPeerID(peerID string) FederationManagerOption {
	return func(f *FederationManager) {
		if peerID != "" {
			f.peerID = peerID
		}
	}
}

// WithFederationPeerSecrets 设置 per-peer 密钥解析结果（匹配目标 peerURL 时优先于全局密钥）。
func WithFederationPeerSecrets(peers []authpkg.FederationPeerSecret) FederationManagerOption {
	return func(f *FederationManager) {
		f.peerSecrets = authpkg.NewFederationPeerResolver(peers)
	}
}

// NewFederationManager 构造联邦管理器。peers 为空时返回 nil（调用方据此跳过联邦路由注册）。
// localStore 用于 FederatedDevices 聚合本地设备列表；secret/tlsConfig 为 硬化参数（可空）。
func NewFederationManager(peers []string, localStore store.Store, secret string, tlsConfig *tls.Config, opts ...FederationManagerOption) *FederationManager {
	if len(peers) == 0 {
		return nil
	}
	cli := &http.Client{Timeout: peerRequestTimeout}
	if tlsConfig != nil {
		cli.Transport = &http.Transport{TLSClientConfig: tlsConfig}
	}
	f := &FederationManager{
		peers:      peers,
		httpClient: cli,
		localStore: localStore,
		secret:     secret,
		peerID:     defaultFederationPeerID,
		tlsConfig:  tlsConfig,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	return f
}

// defaultFederationAllowedPaths 未显式配置 --federation-allowed-paths 时的入站路径前缀白名单：
// 仅覆盖联邦协议自身端点与 peer 间复用的任务/设备 REST 端点。
var defaultFederationAllowedPaths = []string{
	"/api/v1/federation/",
	"/api/v1/tasks",
	"/api/v1/devices",
}

// NewFederationManagerFromConfig 按配置构造联邦管理器（含 per-peer 密钥与本地 peer 身份）。
// 供 server 装配层使用；peers 为空时返回 (nil, nil)。
func NewFederationManagerFromConfig(cfg *config.Config, localStore store.Store, tlsConfig *tls.Config) (*FederationManager, error) {
	if cfg == nil {
		return nil, fmt.Errorf("federation: nil config")
	}
	// 非致命启动告警：配置了 peer 但未提供联邦 CA 时，联邦通道可能是明文/未双向校验。
	// 不阻断启动（兼容内网既有部署），仅提示运维补齐 mTLS 或网络层限制。
	if len(cfg.FederationPeers) > 0 && cfg.FederationCA == "" {
		logx.Warn(context.Background(),
			"controlplane: 已启用控制面联邦但 --federation-ca 为空；联邦流量未强制 mTLS 双向认证，建议配置 --federation-tls-cert/key/ca 或使用 NetworkPolicy 限制对端来源")
	}
	opts := []FederationManagerOption{WithFederationPeerID(cfg.FederationPeerID)}
	if len(cfg.FederationPeerSecrets) > 0 {
		peerSecrets, err := authpkg.ParseFederationPeerSecrets(cfg.FederationPeerSecrets)
		if err != nil {
			return nil, err
		}
		opts = append(opts, WithFederationPeerSecrets(peerSecrets))
	}
	return NewFederationManager(cfg.FederationPeers, localStore, cfg.FederationSecret, tlsConfig, opts...), nil
}

// Peers 返回每个 peer 的地址与在线状态（即时健康检查，并发可控：调用方按需缓存）。
// 单个 peer 健康检查失败不影响其他 peer 的状态返回（容错）。
func (f *FederationManager) Peers() []PeerStatus {
	out := make([]PeerStatus, 0, len(f.peers))
	for _, p := range f.peers {
		out = append(out, PeerStatus{
			URL:    p,
			Online: f.HealthCheck(context.Background(), p),
		})
	}
	return out
}

// HealthCheck 检查 peer 是否在线（GET <peer>/healthz，2xx 视为在线）。
// 超时/连接拒绝/非 2xx 均视为离线（不返回 error，调用方仅需 bool）。
func (f *FederationManager) HealthCheck(ctx context.Context, peerURL string) bool {
	endpoint := strings.TrimRight(peerURL, "/") + "/healthz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false
	}
	resp, err := f.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		logx.Warn(ctx, "controlplane: federation HealthCheck drain body 失败", err, "peer", peerURL)
	}
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

// ForwardTask 跨网段转发任务到指定 peer（POST <peer>/api/v1/tasks）。
// peer 侧按现有 handleCreateTask 逻辑创建任务并返回完整 Task（含分配的 TaskID）。
// 转发失败（peer 不可达 / 非 2xx）时返回 error，调用方决定如何向用户呈现。
//
// 注意：本方法不做租户隔离校验，由 peer 侧控制面按其网关注入的租户头自行校验。
// 调用方应在 handler 层把当前请求的 X-Tenant-ID 等 identity 头透传给 peer。
func (f *FederationManager) ForwardTask(ctx context.Context, peerURL string, task proto.Task, identityHeaders http.Header) (*proto.Task, error) {
	endpoint := strings.TrimRight(peerURL, "/") + "/api/v1/tasks"
	body, err := json.Marshal(task)
	if err != nil {
		return nil, fmt.Errorf("marshal task: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// 透传 identity 头（X-Tenant-ID / X-User-Id / X-User-Roles），让 peer 侧按网关注入逻辑鉴权。
	for _, h := range []string{"X-Tenant-ID", "X-User-Id", "X-User-Roles"} {
		if v := identityHeaders.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	// 对身份头 + 请求体做 HMAC 签名 + 时间戳 + nonce，peer 侧验签防伪造、重放与任务体篡改。
	if err := f.signFederationRequest(req, body); err != nil {
		return nil, err
	}
	resp, err := f.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("peer %s unreachable: %w", peerURL, err)
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("read peer %s response: %w", peerURL, readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("peer %s rejected task: status=%d body=%s", peerURL, resp.StatusCode, string(respBody))
	}
	var created proto.Task
	if err := json.Unmarshal(respBody, &created); err != nil {
		return nil, fmt.Errorf("decode peer response: %w", err)
	}
	return &created, nil
}

// signFederationRequest 对出站联邦请求的身份头与请求体做 HMAC 签名 + 时间戳 + nonce。
// canonical 与签名/验签实现统一收敛到 pkg/auth（同一份代码，controlplane 与 device-svc 共享），
// 本方法只负责取头、生成 nonce、写入 X-Federation-* 头。
//
// 密钥选择：目标 peerURL 命中 per-peer 配置时用其首个 secret 签名；否则回退全局共享密钥。
// 始终写入 X-Federation-Peer-ID（本地身份）。无任何可用密钥时返回错误，绝不发送未签名请求。
func (f *FederationManager) signFederationRequest(req *http.Request, body []byte) error {
	peerID := f.peerID
	if peerID == "" {
		peerID = defaultFederationPeerID
	}
	req.Header.Set(authpkg.FederationHeaderPeerID, peerID)
	target := federationRequestTargetURL(req)
	secret := ""
	if f.peerSecrets != nil {
		if _, perPeerSecret, ok := f.peerSecrets.SecretForURL(target); ok {
			secret = perPeerSecret
		}
	}
	if secret == "" {
		secret = f.secret
	}
	if secret == "" {
		return fmt.Errorf("federation: 目标 peer %q 无可用 HMAC 密钥（--federation-peer-secrets/--federation-secret 均未命中）: %w", target, authpkg.ErrFederationSecretMissing)
	}
	nonce, err := newFederationNonce()
	if err != nil {
		return fmt.Errorf("generate federation nonce: %w", err)
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	canonical := authpkg.FederationCanonicalString(
		req.Method,
		req.URL.Path,
		ts,
		nonce,
		req.Header.Get("X-Tenant-ID"),
		req.Header.Get("X-User-Id"),
		req.Header.Get("X-User-Roles"),
		authpkg.FederationBodySHA256(body),
	)
	req.Header.Set(authpkg.FederationHeaderForwarded, "1")
	req.Header.Set(authpkg.FederationHeaderTS, ts)
	req.Header.Set(authpkg.FederationHeaderNonce, nonce)
	req.Header.Set(authpkg.FederationHeaderSignature, authpkg.SignFederation(secret, canonical))
	return nil
}

// federationRequestTargetURL 返回出站请求的 peer 基地址（scheme://host），
// 与 --federation-peers / --federation-peer-secrets 中的 peerURL 精确匹配。
func federationRequestTargetURL(req *http.Request) string {
	if req == nil || req.URL == nil {
		return ""
	}
	if req.URL.Scheme != "" && req.URL.Host != "" {
		return req.URL.Scheme + "://" + req.URL.Host
	}
	return strings.TrimRight(req.URL.String(), "/")
}

// newFederationNonce 生成 16 字节随机 nonce（hex 编码，32 字符）。
// 每个签名请求必须使用独立 nonce，peer 侧 NonceCache 据此拒绝重放。
func newFederationNonce() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

// federationVerifiedKey 标记当前请求已通过联邦验签。
// 同一请求可能被 handler 与 requireProd/requireTenantContext 多次调用验签，
// 而 NonceCache 的 nonce 只能消费一次；用 request context 标记确保每个请求只验一次。
type federationVerifiedKey struct{}

// federationInternalSubrequestKey 标记由联邦 handler 内部构造的子请求
// （executeFederationDeviceOp 复用本地 handler）。子请求路径由入口白名单校验覆盖，
// requireProd 不再重复校验，避免要求运维把每个内部端点都写进入站白名单。
type federationInternalSubrequestKey struct{}

// verifyFederationRequest 校验入站请求的联邦签名（实现在 pkg/auth，controlplane 不再内联 canonical）。
// 仅当请求携带 X-Federation-Forwarded=1 时才验签；未携带则返回 nil（普通网关注入路径）。
//
// 密钥选择（与出站签名对称）：
//   - 携带 X-Federation-Peer-ID 且 per-peer 配置命中该 peerID：接受该 peer 任一 secret
//     （Secrets[0] 为当前签名密钥，其余为轮换期旧密钥）；
//   - 头缺失或 peerID 未知：回退全局 FederationSecret（旧配置兼容）。
//
// 验签覆盖 method/path/ts/nonce/身份头/sha256(body)，并强制执行时间窗与 nonce 防重放；
// 验签读取 body 后以 NopCloser 复原，下游 handler（decodeJSONBody）可继续读取。
// 失败原因（密钥缺失/签名不符/时间戳超窗/nonce 重放）可用 errors.Is 判断，
// ErrFederationReplay 由调用方映射为 403。
func (s *Server) verifyFederationRequest(r *http.Request) error {
	if r.Header.Get(authpkg.FederationHeaderForwarded) != "1" {
		return nil // 非联邦转发请求，跳过（走网关注入逻辑）
	}
	if r.Context().Value(federationVerifiedKey{}) != nil {
		return nil // 本请求已验签，避免重复消费 nonce
	}
	peerID := r.Header.Get(authpkg.FederationHeaderPeerID)
	candidates := s.federationVerificationSecrets(peerID)
	if len(candidates) == 0 {
		if peerID != "" {
			return fmt.Errorf("federation request from peer %q received but no matching secret configured (--federation-peer-secrets/--federation-secret)", peerID)
		}
		return fmt.Errorf("federation request received but --federation-secret not configured")
	}
	var bodyBytes []byte
	if r.Body != nil {
		b, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
		if err != nil {
			return fmt.Errorf("read federation request body: %w", err)
		}
		if int64(len(b)) > maxBodyBytes {
			return fmt.Errorf("federation request body exceeds %d bytes", maxBodyBytes)
		}
		bodyBytes = b
		r.Body = io.NopCloser(bytes.NewReader(b))
	}
	if err := authpkg.VerifyFederationSignatureAny(
		candidates,
		s.federationMaxSkew(),
		r.Method,
		r.URL.Path,
		r.Header,
		bodyBytes,
		s.federationNonces(),
		time.Now(),
	); err != nil {
		return err
	}
	// 标记已验签（*r 与原请求同一对象，下游调用可见）。
	*r = *r.WithContext(context.WithValue(r.Context(), federationVerifiedKey{}, true))
	return nil
}

// federationVerificationSecrets 按 peerID 解析验签候选密钥：
// 命中 per-peer 配置时返回该 peer 全部 secret（轮换），否则回退全局共享密钥。
func (s *Server) federationVerificationSecrets(peerID string) [][]byte {
	if s.cfg == nil {
		return nil
	}
	if peerID != "" {
		if resolver := s.federationPeerResolver(); resolver != nil {
			if secrets := resolver.SecretsForPeerID(peerID); len(secrets) > 0 {
				out := make([][]byte, 0, len(secrets))
				for _, secret := range secrets {
					out = append(out, []byte(secret))
				}
				return out
			}
		}
	}
	if s.cfg.FederationSecret == "" {
		return nil
	}
	return [][]byte{[]byte(s.cfg.FederationSecret)}
}

// federationPeerResolver 返回按 cfg.FederationPeerSecrets 构造的只读解析器（含缓存）。
// 解析失败视为未配置（config.Validate 已在启动期 fail-fast），回退全局密钥。
func (s *Server) federationPeerResolver() *authpkg.FederationPeerResolver {
	if s.cfg == nil || len(s.cfg.FederationPeerSecrets) == 0 {
		return nil
	}
	key := strings.Join(s.cfg.FederationPeerSecrets, "\x00")
	federationPeerResolverMu.Lock()
	defer federationPeerResolverMu.Unlock()
	if federationPeerResolverVal != nil && federationPeerResolverKey == key {
		return federationPeerResolverVal
	}
	resolver, err := authpkg.ParseFederationPeerResolver(s.cfg.FederationPeerSecrets)
	if err != nil {
		return nil
	}
	federationPeerResolverVal = resolver
	federationPeerResolverKey = key
	return resolver
}

// federationAllowedPaths 返回生效的入站路径前缀白名单（配置为空时使用默认值）。
func (s *Server) federationAllowedPaths() []string {
	if s.cfg != nil && len(s.cfg.FederationAllowedPaths) > 0 {
		return s.cfg.FederationAllowedPaths
	}
	return defaultFederationAllowedPaths
}

// federationPathAllowed 判断请求路径是否命中入站白名单前缀。
// path.Clean 消除 ".." 等绕过（如 /api/v1/tasks/../users），非法/空前缀直接忽略。
func (s *Server) federationPathAllowed(requestPath string) bool {
	cleaned := path.Clean("/" + requestPath)
	for _, prefix := range s.federationAllowedPaths() {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" || !strings.HasPrefix(prefix, "/") {
			continue
		}
		if strings.HasPrefix(cleaned, prefix) {
			return true
		}
	}
	return false
}

// federationMaxSkew 返回配置的签名时间窗（默认 ±300s）。
func (s *Server) federationMaxSkew() time.Duration {
	if s.cfg != nil && s.cfg.FederationMaxSkewSeconds > 0 {
		return time.Duration(s.cfg.FederationMaxSkewSeconds) * time.Second
	}
	return authpkg.DefaultFederationMaxSkew
}

// federationNonces 返回进程级 NonceCache；TTL 默认 2×maxSkew（10m），
// 可由 FederationNonceTTLSeconds 覆盖。保证 nonce 在签名仍有效的整个窗口内不被清理。
func (s *Server) federationNonces() *authpkg.NonceCache {
	ttl := 2 * s.federationMaxSkew()
	if s.cfg != nil && s.cfg.FederationNonceTTLSeconds > 0 {
		ttl = time.Duration(s.cfg.FederationNonceTTLSeconds) * time.Second
	}
	federationNonceMu.Lock()
	defer federationNonceMu.Unlock()
	if federationNoncesVal == nil || federationNonceTTL != ttl {
		federationNoncesVal = authpkg.NewNonceCache(ttl)
		federationNonceTTL = ttl
	}
	return federationNoncesVal
}

// FederatedDevice 聚合后的单台设备视图（本地 + peer 统一格式）。
type FederatedDevice struct {
	DeviceInfo proto.DeviceInfo `json:"deviceInfo"`
	Source     string           `json:"source"`     // "local" 或 peer URL
	SourceType string           `json:"sourceType"` // "local" | "peer"
}

// FederatedDevicesResp 联邦设备聚合响应（支持分页+搜索）。
type FederatedDevicesResp struct {
	Data     []FederatedDevice      `json:"data"`     // 聚合后分页的设备列表
	Total    int                    `json:"total"`    // 总设备数
	Page     int                    `json:"page"`     // 当前页
	PageSize int                    `json:"pageSize"` // 每页大小
	HasMore  bool                   `json:"hasMore"`  // 是否有更多
	Local    []proto.DeviceInfo     `json:"local"`    // 本地设备（未分页，用于 peer 分布统计）
	Peers    map[string]interface{} `json:"peers"`    // 各 peer 设备及状态
	Search   string                 `json:"search"`   // 回显搜索关键词
}

// FederatedDevices 聚合本地 + 所有 peer 的设备视图，支持分页+搜索。
// page/pageSize：page 从 1 开始，0 表示不分页（向后兼容）。
// search：按 agentID/hostname/IP 子串模糊匹配（不区分大小写）。
// 容错：peer 不可达时跳过该 peer，最终返回可用部分。
func (f *FederationManager) FederatedDevices(ctx context.Context, tenantID string, page, pageSize int, search string) FederatedDevicesResp {
	// 本地设备：聚合所有 segment 的设备列表。
	localSegments := f.localStore.Snapshot(ctx, tenantID)
	localDevices := make([]proto.DeviceInfo, 0)
	for _, devs := range localSegments {
		localDevices = append(localDevices, devs...)
	}

	// 并发获取各 peer 设备。
	type peerResult struct {
		url  string
		devs map[string][]proto.DeviceInfo
		err  error
	}
	peerCh := make(chan peerResult, len(f.peers))
	for _, p := range f.peers {
		go func(peerURL string) {
			devs, err := f.fetchPeerDevices(ctx, peerURL, tenantID)
			peerCh <- peerResult{url: peerURL, devs: devs, err: err}
		}(p)
	}
	peerResults := make(map[string]interface{}, len(f.peers))
	allPeerDevices := make([]proto.DeviceInfo, 0)
	for i := 0; i < len(f.peers); i++ {
		pr := <-peerCh
		if pr.err != nil {
			peerResults[pr.url] = map[string]interface{}{
				"devices": ([]proto.DeviceInfo)(nil),
				"error":   pr.err.Error(),
			}
			continue
		}
		peerDevs := make([]proto.DeviceInfo, 0)
		for _, devs := range pr.devs {
			peerDevs = append(peerDevs, devs...)
		}
		allPeerDevices = append(allPeerDevices, peerDevs...)
		peerResults[pr.url] = map[string]interface{}{
			"devices": peerDevs,
			"error":   "",
		}
	}

	// 合并本地 + peer 设备。
	allDevices := make([]FederatedDevice, 0, len(localDevices)+len(allPeerDevices))
	for _, d := range localDevices {
		allDevices = append(allDevices, FederatedDevice{
			DeviceInfo: d,
			Source:     "local",
			SourceType: "local",
		})
	}
	for _, d := range allPeerDevices {
		// 找出该设备来自哪个 peer（简单策略：按 agentID 前缀或设备数分布，这里标记为 peer 聚合）
		allDevices = append(allDevices, FederatedDevice{
			DeviceInfo: d,
			Source:     "peer",
			SourceType: "peer",
		})
	}

	// 按 search 过滤（agentID/hostname/IP 子串，不区分大小写）。
	searchLower := strings.ToLower(search)
	filtered := make([]FederatedDevice, 0, len(allDevices))
	for _, d := range allDevices {
		if searchLower == "" ||
			strings.Contains(strings.ToLower(d.DeviceInfo.AgentID), searchLower) ||
			strings.Contains(strings.ToLower(d.DeviceInfo.Hostname), searchLower) ||
			strings.Contains(strings.ToLower(d.DeviceInfo.IP), searchLower) ||
			strings.Contains(strings.ToLower(d.DeviceInfo.DeviceID), searchLower) {
			filtered = append(filtered, d)
		}
	}

	total := len(filtered)

	// 分页。
	var paged []FederatedDevice
	if page > 0 && pageSize > 0 {
		start := (page - 1) * pageSize
		if start >= total {
			start = total
		}
		end := start + pageSize
		if end > total {
			end = total
		}
		paged = filtered[start:end]
	} else {
		paged = filtered
	}

	return FederatedDevicesResp{
		Data:     paged,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		HasMore:  page > 0 && pageSize > 0 && (page*pageSize) < total,
		Local:    localDevices,
		Peers:    peerResults,
		Search:   search,
	}
}

// fetchPeerDevices 从单个 peer 拉取设备视图（GET <peer>/api/v1/devices）。
// peer 侧 handleDevices 返回 segment -> []DeviceInfo 的 map，本方法原样返回。
func (f *FederationManager) fetchPeerDevices(ctx context.Context, peerURL, tenantID string) (map[string][]proto.DeviceInfo, error) {
	endpoint := strings.TrimRight(peerURL, "/") + "/api/v1/devices"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	// 透传租户头（若本地 requireAuth，peer 侧也需 identity 头鉴权）。
	if tenantID != "" {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	// 对身份头做 HMAC 签名（GET 无 body，传 nil），peer 侧验签防伪造与重放。
	if err := f.signFederationRequest(req, nil); err != nil {
		return nil, err
	}
	resp, err := f.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("peer %s unreachable: %w", peerURL, err)
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, fmt.Errorf("read peer %s devices: %w", peerURL, readErr)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("peer %s status=%d body=%s", peerURL, resp.StatusCode, string(respBody))
	}
	var out map[string][]proto.DeviceInfo
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, fmt.Errorf("decode peer %s devices: %w", peerURL, err)
	}
	return out, nil
}

// --- HTTP handlers（在 federation.go 中定义，避免膨胀 server.go） ---

// handleFederationPeers 处理 GET /api/v1/federation/peers：返回 peer 列表 + 在线状态。
// 响应示例：[{"url":"http://peer1:8080","online":true},{"url":"http://peer2:8080","online":false}]
func (s *Server) handleFederationPeers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if s.fed == nil {
		// 联邦未启用：返回 404（路由层应已不注册，此处兜底防御）。
		http.NotFound(w, r)
		return
	}
	if _, ok := s.requireTenantContext(w, r); !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "federation:read"); !ok {
		return
	}
	paginate.WriteJSON(w, http.StatusOK, s.fed.Peers())
}

// handleFederationForwardTask 处理 POST /api/v1/federation/forward/task：转发任务到指定 peer。
// 请求体：{ "peerURL": "http://peer1:8080", "task": { "agentID": "...", "type": "shell", "command": "..." } }
// 调用 ForwardTask 把 task 转发到 peerURL，返回 peer 侧创建的完整 Task（含分配的 TaskID）。
func (s *Server) handleFederationForwardTask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if s.fed == nil {
		http.NotFound(w, r)
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "federation:write"); !ok {
		return
	}
	var body struct {
		PeerURL string     `json:"peerURL"`
		Task    proto.Task `json:"task"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	if body.PeerURL == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "peerURL is required"})
		return
	}
	// 安全校验：peerURL 必须在配置的 peers 列表中，防止 SSRF（攻击者借联邦转发探内网其他服务）。
	if !s.fed.isKnownPeer(body.PeerURL) {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "peerURL not in configured federation peers"})
		return
	}
	if body.Task.AgentID == "" || body.Task.Command == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "task.agentID and task.command are required"})
		return
	}
	if body.Task.Type == "" {
		body.Task.Type = "shell"
	}
	// 透传当前请求的 identity 头给 peer，让 peer 侧按其网关鉴权逻辑处理租户归属。
	created, err := s.fed.ForwardTask(r.Context(), body.PeerURL, body.Task, r.Header)
	if err != nil {
		logx.Error(r.Context(), "联邦任务转发失败", err, "peer", body.PeerURL, "agentID", body.Task.AgentID)
		paginate.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream peer request failed"})
		return
	}
	// 本地审计留痕（等保三级：跨网段操作必须可追溯）。
	// 携带 ctx 的 trace_id，使审计日志与链路追踪关联。
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID,
		UserID:   actx.UserID,
		Action:   "federation_forward_task",
		Target:   created.TaskID,
		Detail:   sanitizeAuditDetail("forwarded to " + opsSQLString(body.PeerURL) + ", agentID=" + opsSQLString(body.Task.AgentID)),
	})
	paginate.WriteJSON(w, http.StatusCreated, created)
}

// handleFederationDevices 处理 GET /api/v1/federation/devices：聚合本地 + 所有 peer 的设备视图。
// 查询参数 ?tenant 可选（requireAuth 时强制取自身租户）；?page=?pageSize=?search 支持分页+搜索。
// 返回 { "data": [...], "total": N, "page": 1, "pageSize": 20, "hasMore": bool, "local": [...], "peers": {...} }。
func (s *Server) handleFederationDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if s.fed == nil {
		http.NotFound(w, r)
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "federation:read"); !ok {
		return
	}
	tenant := r.URL.Query().Get("tenant")
	if s.requireAuth {
		tenant = actx.TenantID // 强制租户隔离，忽略客户端伪造
	}
	page, pageSize := paginate.ParsePagination(r.URL.Query())
	search := r.URL.Query().Get("search")
	paginate.WriteJSON(w, http.StatusOK, s.fed.FederatedDevices(r.Context(), tenant, page, pageSize, search))
}

// isKnownPeer 判断 url 是否在配置的 peers 列表中（SSRF 防护）。
// 用精确匹配（含 scheme 与 host:port），不允通配符或子串。
func (f *FederationManager) isKnownPeer(url string) bool {
	for _, p := range f.peers {
		if p == url {
			return true
		}
	}
	return false
}

// --- 联邦任务状态查询 ---

// handleFederationTaskRouting 分派 /api/v1/federation/tasks/{taskID}：
//   - GET /api/v1/federation/tasks/{taskID}?peerURL=... 查询转发任务在 peer 的执行结果。
func (s *Server) handleFederationTaskRouting(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if s.fed == nil {
		http.NotFound(w, r)
		return
	}
	actx, ok := s.requireTenantContext(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireProd(w, r, "federation:read"); !ok {
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/federation/tasks/")
	if rest == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "taskID is required"})
		return
	}
	taskID := strings.SplitN(rest, "/", 2)[0]
	if taskID == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "taskID is required"})
		return
	}
	peerURL := r.URL.Query().Get("peerURL")
	if peerURL == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "peerURL is required"})
		return
	}
	// 安全校验：peerURL 必须在配置的 peers 列表中。
	if !s.fed.isKnownPeer(peerURL) {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "peerURL not in configured federation peers"})
		return
	}
	// 透传租户头，让 peer 侧按其网关鉴权。
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet,
		strings.TrimRight(peerURL, "/")+"/api/v1/tasks/"+taskID+"/result", nil) // #nosec G704 -- peerURL exact-matched against operator-configured peers by isKnownPeer above; not arbitrary request input.
	if err != nil {
		writeInternalError(r.Context(), w, "federation.forwardTaskResult", err)
		return
	}
	if actx.TenantID != "" {
		req.Header.Set("X-Tenant-ID", actx.TenantID)
	}
	if err := s.fed.signFederationRequest(req, nil); err != nil {
		writeInternalError(r.Context(), w, "federation.forwardTaskResult.sign", err)
		return
	}
	resp, err := s.fed.httpClient.Do(req) // #nosec G704 -- target peerURL allowlisted by isKnownPeer above; only peer base URLs from operator config.
	if err != nil {
		logx.Error(r.Context(), "联邦任务状态查询失败", err, "peer", peerURL, "taskID", taskID)
		paginate.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream peer request failed"})
		return
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "read peer response: " + readErr.Error()})
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		paginate.WriteJSON(w, http.StatusBadGateway, map[string]string{"error": fmt.Sprintf("peer %s rejected: status=%d", peerURL, resp.StatusCode)})
		return
	}
	// 透传 peer 返回的任务结果 JSON。
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(respBody)
}
