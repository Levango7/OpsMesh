// federation.go 提供 device-svc 的联邦入站设备操作端点（TD-60 device federation 下沉）。
//
// 背景：device 域切流前，设备域独有的联邦设备操作（retire/provision/metrics/system/netsec/
// cmdb-discover）只在 controlplane 的 federation_device.go 里执行；device-svc 没有等价物。
// 切到 device-svc 后，peer 转发的设备操作必须由设备域权威（device-svc）执行。
//
// 设计：
//   - 线协议（路径、op 白名单、payload、netsec capability 映射）复用 pkg/federation 单一权威；
//   - 验签 / nonce 防重放 / per-peer 密钥解析复用 pkg/auth（与 controlplane 逐字同协议）；
//   - 入站仅接受带 X-Federation-Forwarded=1 且 HMAC 验签通过的 peer 请求（fail-closed）；
//     未配置任何密钥时恒 403 "federation not configured"；
//   - 执行复用本包已有 gateway handler（子请求 + 捕获响应，不复制业务逻辑）：
//     retire → handleDeviceDetail(DELETE)；provision/metrics/system → 对应 handle*；
//     netsec → handleNetSec；cmdb-discover 仍是 controlplane CMDB 采集器职责，显式 501。
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	authpkg "github.com/Levango7/OpsMesh/pkg/auth"
	federationpkg "github.com/Levango7/OpsMesh/pkg/federation"
	"github.com/Levango7/OpsMesh/pkg/netsec"

	"github.com/Levango7/OpsMesh/internal/logx"
)

// maxFederationBodyBytes 联邦入站请求体上限（与 controlplane 的 maxBodyBytes 同值：1 MiB）。
const maxFederationBodyBytes = 1 << 20

// federationState 是 device-svc 进程级联邦入站验签状态。
type federationState struct {
	secret   string
	resolver *authpkg.FederationPeerResolver
	nonces   *authpkg.NonceCache
	maxSkew  time.Duration
}

// FederationConfig 联邦入站配置（由 main 从 pkg/config 注入）。
type FederationConfig struct {
	Secret      string
	PeerSecrets []string
	MaxSkew     time.Duration
	NonceTTL    time.Duration
}

// SetFederation 注入联邦入站验签配置；Secret 与 PeerSecrets 均为空时置为未配置（端点 fail-closed）。
func (g *Gateway) SetFederation(cfg FederationConfig) {
	maxSkew := cfg.MaxSkew
	if maxSkew <= 0 {
		maxSkew = authpkg.DefaultFederationMaxSkew
	}
	nonceTTL := cfg.NonceTTL
	if nonceTTL <= 0 {
		nonceTTL = 2 * maxSkew
	}
	var resolver *authpkg.FederationPeerResolver
	if len(cfg.PeerSecrets) > 0 {
		r, err := authpkg.ParseFederationPeerResolver(cfg.PeerSecrets)
		if err != nil {
			logx.Warn(context.Background(), "device-svc: 联邦 peer 密钥解析失败（仅回退全局密钥验签）", "error", err.Error())
		} else {
			resolver = r
		}
	}
	if cfg.Secret == "" && resolver == nil {
		g.fed = nil
		return
	}
	g.fed = &federationState{
		secret:   cfg.Secret,
		resolver: resolver,
		nonces:   authpkg.NewNonceCache(nonceTTL),
		maxSkew:  maxSkew,
	}
}

// RegisterFederationRoutes 注册联邦入站路由（自验 HMAC，不套 requireTenant JWT 中间件）。
func (g *Gateway) RegisterFederationRoutes(mux *http.ServeMux) {
	mux.HandleFunc(federationpkg.DeviceOpPath, g.handleFederationForwardDeviceOp)
}

// candidateSecrets 按 peerID 解析验签候选密钥：
// 命中 per-peer 配置时返回该 peer 全部 secret（轮换），否则回退全局共享密钥。
func (st *federationState) candidateSecrets(peerID string) [][]byte {
	if peerID != "" && st.resolver != nil {
		if secrets := st.resolver.SecretsForPeerID(peerID); len(secrets) > 0 {
			out := make([][]byte, 0, len(secrets))
			for _, s := range secrets {
				out = append(out, []byte(s))
			}
			return out
		}
	}
	if st.secret == "" {
		return nil
	}
	return [][]byte{[]byte(st.secret)}
}

// peerOpAllowed 校验入站 peer 是否被允许调用指定设备操作。
// 命中 per-peer 配置且声明了 ;ops= 时按该列表限制；未配置条目或未声明 ops 时保持全局白名单语义。
func (st *federationState) peerOpAllowed(peerID, op string) bool {
	if peerID == "" || st.resolver == nil {
		return true
	}
	peer, ok := st.resolver.PeerForID(peerID)
	if !ok || len(peer.Ops) == 0 {
		return true
	}
	for _, allowed := range peer.Ops {
		if allowed == op {
			return true
		}
	}
	return false
}

// handleFederationForwardDeviceOp 处理 POST /api/v1/federation/forward/device-op（peer 入站）。
// 请求体与 controlplane 出站 ForwardDeviceOp 完全一致：{"op": "...", "payload": "<base64>"}。
func (g *Gateway) handleFederationForwardDeviceOp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if g.fed == nil {
		writeError(w, http.StatusForbidden, "federation not configured")
		return
	}
	if r.Header.Get(authpkg.FederationHeaderForwarded) != "1" {
		writeError(w, http.StatusUnauthorized, "federation signature required")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxFederationBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read request body: "+err.Error())
		return
	}
	if len(body) > maxFederationBodyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "request body exceeds 1 MiB limit")
		return
	}
	peerID := r.Header.Get(authpkg.FederationHeaderPeerID)
	candidates := g.fed.candidateSecrets(peerID)
	if len(candidates) == 0 {
		writeError(w, http.StatusForbidden, "no federation secret configured for peer")
		return
	}
	if err := authpkg.VerifyFederationSignatureAny(
		candidates,
		g.fed.maxSkew,
		r.Method,
		r.URL.Path,
		r.Header,
		body,
		g.fed.nonces,
		time.Now(),
	); err != nil {
		if errors.Is(err, authpkg.ErrFederationReplay) {
			writeError(w, http.StatusForbidden, "federation request replay")
			return
		}
		writeError(w, http.StatusUnauthorized, "invalid federation signature")
		return
	}
	var req struct {
		Op      string `json:"op"`
		Payload []byte `json:"payload"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if !federationpkg.IsAllowedDeviceOp(req.Op) {
		writeError(w, http.StatusBadRequest, "unsupported device op (allowed: "+federationpkg.DeviceOpNames()+")")
		return
	}
	if !g.fed.peerOpAllowed(peerID, req.Op) {
		logx.Warn(r.Context(), "device-svc: 联邦 peer 越权请求设备操作", "peer", peerID, "op", req.Op)
		writeError(w, http.StatusForbidden, "federation peer not allowed for this op")
		return
	}
	status, respBody := g.executeFederationDeviceOp(r, req.Op, req.Payload)
	if len(respBody) > 0 {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_, _ = w.Write(respBody)
}

// executeFederationDeviceOp 在 device-svc 本地执行 peer 转发的设备操作。
// 复用本包 gateway handler（子请求 + 捕获响应），不复制业务逻辑。
func (g *Gateway) executeFederationDeviceOp(r *http.Request, op string, payload []byte) (int, []byte) {
	var p federationpkg.DeviceOpPayload
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &p); err != nil {
			return http.StatusBadRequest, federationErrorBody("invalid payload: " + err.Error())
		}
	}
	tenantID := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
	rec := &federationRecorder{}
	withTenant := func() string {
		if tenantID == "" {
			return ""
		}
		q := url.Values{}
		q.Set("tenantID", tenantID)
		return q.Encode()
	}
	switch op {
	case "retire":
		if p.DeviceID == "" {
			return http.StatusBadRequest, federationErrorBody("payload.deviceID is required for retire")
		}
		sub := federationSubRequest(r, http.MethodDelete, "/api/v1/devices/"+url.PathEscape(p.DeviceID), "", nil)
		g.handleDeviceDetail(rec, sub)
	case "provision":
		if p.DeviceID == "" {
			return http.StatusBadRequest, federationErrorBody("payload.deviceID is required for provision")
		}
		sub := federationSubRequest(r, http.MethodPost, "/api/v1/devices/"+url.PathEscape(p.DeviceID)+"/provision", withTenant(), nil)
		g.handleDeviceProvision(rec, sub, p.DeviceID)
	case "metrics":
		if p.DeviceID == "" {
			return http.StatusBadRequest, federationErrorBody("payload.deviceID is required for metrics")
		}
		q := url.Values{}
		if tenantID != "" {
			q.Set("tenantID", tenantID)
		}
		if p.Range != "" {
			q.Set("range", p.Range)
		}
		sub := federationSubRequest(r, http.MethodGet, "/api/v1/devices/"+url.PathEscape(p.DeviceID)+"/metrics", q.Encode(), nil)
		g.handleDeviceMetrics(rec, sub, p.DeviceID)
	case "system":
		if p.DeviceID == "" {
			return http.StatusBadRequest, federationErrorBody("payload.deviceID is required for system")
		}
		sub := federationSubRequest(r, http.MethodGet, "/api/v1/devices/"+url.PathEscape(p.DeviceID)+"/system", withTenant(), nil)
		g.handleDeviceSystemInfo(rec, sub, p.DeviceID)
	case "netsec":
		capability, path, ok := federationpkg.NetSecCapability(p.Capability)
		if !ok {
			return http.StatusBadRequest, federationErrorBody("payload.capability must be one of ips|siem|honeypot|traffic|vpn|zerotrust")
		}
		if p.DeviceID == "" || p.Action == "" {
			return http.StatusBadRequest, federationErrorBody("payload.deviceID and payload.action are required for netsec")
		}
		netsecBody, err := json.Marshal(netsec.ActionRequest{DeviceID: p.DeviceID, Action: p.Action})
		if err != nil {
			return http.StatusInternalServerError, federationErrorBody("encode netsec request failed")
		}
		sub := federationSubRequest(r, http.MethodPost, "/api/v1/netsec/"+path, "", netsecBody)
		g.handleNetSec(rec, sub, capability)
	case "cmdb-discover":
		// CMDB 采集器属于 controlplane CMDB 域（依赖 controlplane store.Store 的跨域指标），
		// 不在 device-svc 复制；显式 501 优先于假装成功（与 netsec 未注入 dispatcher 同原则）。
		return http.StatusNotImplemented, federationErrorBody("cmdb-discover is not supported by device-svc: CMDB collector remains controlplane-side")
	default:
		return http.StatusBadRequest, federationErrorBody("unsupported device op")
	}
	return rec.result()
}

// federationSubRequest 构造与当前请求共享 context/身份头的子请求。
func federationSubRequest(r *http.Request, method, path, rawQuery string, body []byte) *http.Request {
	sub := r.Clone(r.Context())
	sub.Method = method
	sub.URL = &url.URL{Path: path, RawQuery: rawQuery}
	sub.RequestURI = ""
	if body != nil {
		sub.Body = io.NopCloser(bytes.NewReader(body))
		sub.ContentLength = int64(len(body))
		sub.Header.Set("Content-Type", "application/json")
	} else {
		sub.Body = http.NoBody
		sub.ContentLength = 0
	}
	return sub
}

// federationRecorder 捕获本地 handler 的响应（状态码 + body）。
type federationRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *federationRecorder) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *federationRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *federationRecorder) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(p)
}

func (w *federationRecorder) result() (int, []byte) {
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	return status, w.body.Bytes()
}

// federationErrorBody 生成 {"error": msg} 形态的错误 body。
func federationErrorBody(msg string) []byte {
	b, err := json.Marshal(map[string]string{"error": msg})
	if err != nil {
		return []byte(`{"error":"internal error"}`)
	}
	return b
}
