package controlplane

// marketplace.go 实现 Phase 6 插件市场 HTTP handler（CRUD + 安装/卸载 + 启停）。
//
// API 端点：
//   - GET    /api/v1/marketplace/plugins        列出插件
//   - POST   /api/v1/marketplace/plugins        注册插件
//   - GET    /api/v1/marketplace/plugins/{id}   插件详情
//   - DELETE /api/v1/marketplace/plugins/{id}   删除插件
//   - POST   /api/v1/marketplace/plugins/{id}/install    安装插件
//   - POST   /api/v1/marketplace/plugins/{id}/uninstall  卸载插件
//   - POST   /api/v1/marketplace/plugins/{id}/enable     启用插件
//   - POST   /api/v1/marketplace/plugins/{id}/disable    禁用插件
//
// ⚠️ 能力边界（2026-10-04 复核，务必如实告知使用者）：
//
// 本文件实现的是插件的**注册 / 下载 / 完整性校验 / 落盘 / 启停状态管理**，
// **没有运行时**——全仓不存在任何读取或加载 plugin.bin 的代码。含义是：
//
//   - Installed=true  → 插件文件已下载、校验通过并落盘到 data/plugins/<id>/
//   - Enabled=true    → 该插件被标记为"允许使用"（当前无消费者，故无实际效果）
//
// 即：安装成功**不代表插件会被执行**。补执行层是架构决策（Go plugin 机制在
// 跨版本/跨平台下极不可靠；WASM 运行时需引入较重依赖并重定义安全模型；或改为
// 独立进程 + RPC 契约），不属实现细节，须先定方案再动手。
//
// 在有执行层之前，本模块的真实定位是"插件资产的分发与生命周期管理"，
// 对外不应宣称"可安装并运行插件"。相关文档见 docs/product-design.md §5.2。

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/controlplane/paginate"

	"github.com/Levango7/OpsMesh/internal/proto"
	"github.com/Levango7/OpsMesh/internal/store"
)

// allowedPluginTypes 插件类型白名单（L1 输入校验）。
// 仅允许 data/logic/integration 三类，拒绝任意其他值防止下游分发逻辑误判。
var allowedPluginTypes = map[string]bool{
	"data":        true,
	"logic":       true,
	"integration": true,
}

// handleMarketplacePlugins 统一处理 /api/v1/marketplace/plugins。
func (s *Server) handleMarketplacePlugins(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleListPlugins(w, r)
	case http.MethodPost:
		s.handleCreatePlugin(w, r)
	default:
		paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

// handleListPlugins 处理 GET /api/v1/marketplace/plugins：列出插件。
func (s *Server) handleListPlugins(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requirePermission(w, r, "plugin:read"); !ok {
		return
	}
	plugins := s.store.ListPlugins(r.Context())
	paginate.WriteJSON(w, http.StatusOK, map[string]interface{}{"plugins": plugins})
}

// handleCreatePlugin 处理 POST /api/v1/marketplace/plugins：注册插件。
func (s *Server) handleCreatePlugin(w http.ResponseWriter, r *http.Request) {
	caller, ok := s.requirePermission(w, r, "plugin:write")
	if !ok {
		return
	}
	var body store.Plugin
	if err := decodeJSONBody(w, r, &body); err != nil {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return
	}
	if body.Name == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if body.Version == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "version is required"})
		return
	}
	// G703 路径穿越真修：插件 ID 由服务端生成（store.randPluginID：plugin-<hex32>）。
	// 此前 body.ID 透传进 filepath.Join("data","plugins",p.ID)——客户端可传 "../.."
	// 实现路径穿越写文件。强制忽略客户端 ID，杜绝穿越面。
	body.ID = ""
	// L1 输入校验：pluginType 白名单 {data,logic,integration}。
	if body.Type == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "type is required"})
		return
	}
	if !allowedPluginTypes[body.Type] {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid type: " + body.Type + " (want data|logic|integration)"})
		return
	}
	// L1 输入校验：downloadURL 仅允许 http/https scheme（防 file:// / ftp:// 等不安全协议）。
	// 空URL允许（插件可能内嵌无外链下载）；非空时强制 scheme 白名单。
	if body.DownloadURL != "" {
		u, err := url.Parse(body.DownloadURL)
		if err != nil || u.Scheme == "" {
			paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid downloadURL: parse failed"})
			return
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid downloadURL scheme: " + u.Scheme + " (want http|https)"})
			return
		}
	}
	created := s.store.CreatePlugin(r.Context(), &body)
	if created == nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "create plugin failed"})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "plugin_create", Target: created.ID, Detail: sanitizeAuditDetail("name=" + created.Name),
	})
	paginate.WriteJSON(w, http.StatusCreated, created)
}

// handleMarketplacePluginRouting 分派 /api/v1/marketplace/plugins/{id} 子路径。
func (s *Server) handleMarketplacePluginRouting(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/marketplace/plugins/")
	if rest == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "plugin id required"})
		return
	}
	parts := strings.SplitN(rest, "/", 2)
	id := parts[0]
	if id == "" {
		paginate.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "plugin id required"})
		return
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			s.handleGetPlugin(w, r, id)
		case http.MethodDelete:
			s.handleDeletePlugin(w, r, id)
		default:
			paginate.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
		return
	}
	action := parts[1]
	switch action {
	case "install":
		s.handleInstallPlugin(w, r, id)
	case "uninstall":
		s.handleUninstallPlugin(w, r, id)
	case "enable":
		s.handleEnablePlugin(w, r, id)
	case "disable":
		s.handleDisablePlugin(w, r, id)
	default:
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "unknown sub-path: " + action})
	}
}

// handleGetPlugin 处理 GET /api/v1/marketplace/plugins/{id}。
func (s *Server) handleGetPlugin(w http.ResponseWriter, r *http.Request, id string) {
	if _, ok := s.requirePermission(w, r, "plugin:read"); !ok {
		return
	}
	p, ok := s.store.GetPlugin(r.Context(), id)
	if !ok || p == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "plugin not found"})
		return
	}
	paginate.WriteJSON(w, http.StatusOK, p)
}

// handleDeletePlugin 处理 DELETE /api/v1/marketplace/plugins/{id}。
func (s *Server) handleDeletePlugin(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "plugin:write")
	if !ok {
		return
	}
	// 插件为平台级资源，tenantID 传 default 保持兼容。
	if !s.store.DeletePlugin(r.Context(), id, "default") {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "plugin not found"})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "plugin_delete", Target: id, Detail: "",
	})
	paginate.WriteJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleInstallPlugin 处理 POST /api/v1/marketplace/plugins/{id}/install。
func (s *Server) handleInstallPlugin(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "plugin:write")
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
	p, ok := s.store.GetPlugin(r.Context(), id)
	if !ok || p == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "plugin not found"})
		return
	}
	if p.Installed {
		paginate.WriteJSON(w, http.StatusOK, p)
		return
	}

	// 真实安装：下载插件→校验 SHA256→保存到插件目录。
	if p.DownloadURL != "" {
		if err := downloadAndVerifyPlugin(p); err != nil {
			writeInternalError(r.Context(), w, "marketplace.plugin.install", err)
			return
		}
	}

	p.Installed = true
	p.Enabled = true
	// 语义澄清（勿误读为"插件已生效"）：此处只把插件标记为已落盘且允许使用。
	// 本文件无执行层——全仓无任何代码加载 plugin.bin，故 Enabled 暂无消费者。
	// 详见文件头「能力边界」说明。补执行层属架构决策，未定方案前不擅自实现。
	updated, ok := s.store.UpdatePlugin(r.Context(), p)
	if !ok || updated == nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "install plugin failed"})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: caller.ID, Action: "plugin_install", Target: id, Detail: "",
	})
	paginate.WriteJSON(w, http.StatusOK, updated)
}

// handleUninstallPlugin 处理 POST /api/v1/marketplace/plugins/{id}/uninstall。
func (s *Server) handleUninstallPlugin(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "plugin:write")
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
	p, ok := s.store.GetPlugin(r.Context(), id)
	if !ok || p == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "plugin not found"})
		return
	}
	if !p.Installed {
		paginate.WriteJSON(w, http.StatusOK, p)
		return
	}

	// 真实卸载：删除插件文件。
	if p.DownloadURL != "" {
		if err := removePluginFiles(p); err != nil {
			writeInternalError(r.Context(), w, "marketplace.plugin.remove", err)
			return
		}
	}

	p.Installed = false
	p.Enabled = false
	updated, ok := s.store.UpdatePlugin(r.Context(), p)
	if !ok || updated == nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "uninstall plugin failed"})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: actx.TenantID, UserID: caller.ID, Action: "plugin_uninstall", Target: id, Detail: "",
	})
	paginate.WriteJSON(w, http.StatusOK, updated)
}

// downloadAndVerifyPlugin 下载插件并校验 SHA256。
func downloadAndVerifyPlugin(p *store.Plugin) error {
	// SSRF 校验：拒绝私网地址。
	if err := ValidateWebhookURL(p.DownloadURL, false); err != nil {
		return fmt.Errorf("download URL rejected: %w", err)
	}

	// 下载。使用带 SSRF 防护的出网 client：上面的 ValidateWebhookURL 是"此刻"的判断，
	// 而 DNS 记录在下载前可能已变更（rebinding），且默认 http.Client 会跟随重定向
	// ——"校验通过的外网 URL"返回 302 → 169.254.169.254 即可打到云元数据。
	// newEgressClient 在建连时逐 IP 复检、且对每一跳重定向重新校验。
	client := newEgressClient(5*time.Minute, false)
	resp, err := client.Get(p.DownloadURL) // #nosec G704 -- DownloadURL passes ValidateWebhookURL (private-IP/metadata block) above; newEgressClient re-checks resolved IPs and every redirect hop.
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, 100<<20))
	if err != nil {
		return fmt.Errorf("read download: %w", err)
	}

	// 校验 SHA256。
	if p.Checksum != "" {
		sum := sha256.Sum256(data)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), p.Checksum) {
			return fmt.Errorf("checksum mismatch: expected %s, got %s", p.Checksum, hex.EncodeToString(sum[:]))
		}
	}

	// 保存到插件目录。
	// G703 豁免（#nosec）：p.ID 已在 handler 侧强制清空（marketplace 创建处 body.ID=""），
	// 仅由 store.randPluginID 服务端生成（"plugin-"+32hex 或时间戳兜底），无客户端可控
	// 路径段；gosec 跨函数污点分析无法推断该保证，行内豁免并留理由。
	pluginDir := filepath.Join("data", "plugins", p.ID)  // #nosec G703 -- p.ID 服务端生成见 randPluginID
	if err := os.MkdirAll(pluginDir, 0755); err != nil { // #nosec G703 -- 同上
		return fmt.Errorf("create plugin dir: %w", err)
	}
	pluginFile := filepath.Join(pluginDir, "plugin.bin")
	// 0600：插件二进制仅服务进程自身读取（最小权限），非共享资源。
	if err := os.WriteFile(pluginFile, data, 0600); err != nil { // #nosec G703 -- 同上
		return fmt.Errorf("write plugin file: %w", err)
	}
	return nil
}

// removePluginFiles 删除插件文件。
func removePluginFiles(p *store.Plugin) error {
	// G703 豁免同上：p.ID 服务端生成，非客户端可控。
	pluginDir := filepath.Join("data", "plugins", p.ID) // #nosec G703 -- 同上
	if err := os.RemoveAll(pluginDir); err != nil {     // #nosec G703 -- 同上
		return fmt.Errorf("remove plugin dir: %w", err)
	}
	return nil
}

// handleEnablePlugin 处理 POST /api/v1/marketplace/plugins/{id}/enable。
func (s *Server) handleEnablePlugin(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "plugin:write")
	if !ok {
		return
	}
	p, ok := s.store.GetPlugin(r.Context(), id)
	if !ok || p == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "plugin not found"})
		return
	}
	p.Enabled = true
	updated, ok := s.store.UpdatePlugin(r.Context(), p)
	if !ok || updated == nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "enable plugin failed"})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "plugin_enable", Target: id, Detail: "",
	})
	paginate.WriteJSON(w, http.StatusOK, updated)
}

// handleDisablePlugin 处理 POST /api/v1/marketplace/plugins/{id}/disable。
func (s *Server) handleDisablePlugin(w http.ResponseWriter, r *http.Request, id string) {
	caller, ok := s.requirePermission(w, r, "plugin:write")
	if !ok {
		return
	}
	p, ok := s.store.GetPlugin(r.Context(), id)
	if !ok || p == nil {
		paginate.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "plugin not found"})
		return
	}
	p.Enabled = false
	updated, ok := s.store.UpdatePlugin(r.Context(), p)
	if !ok || updated == nil {
		paginate.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "disable plugin failed"})
		return
	}
	s.audit(r.Context(), &proto.AuditEvent{
		TenantID: "default", UserID: caller.ID, Action: "plugin_disable", Target: id, Detail: "",
	})
	paginate.WriteJSON(w, http.StatusOK, updated)
}
