package controlplane

import (
	"crypto/rsa"
	"net/http"
	"sync"

	"github.com/Levango7/OpsMesh/internal/authctx"
)

// gatewayPublicKeyCache 缓存 --jwt-public-key 指向的 PEM 公钥。
// key=文件路径；value=*rsa.PublicKey 或 error（解析失败也缓存，避免每请求重复读盘/报错）。
// 公钥轮转需重启进程重新加载——与 config 启动期加载语义一致。
var gatewayPublicKeyCache sync.Map

func loadGatewayPublicKey(path string) (*rsa.PublicKey, error) {
	if v, ok := gatewayPublicKeyCache.Load(path); ok {
		switch x := v.(type) {
		case *rsa.PublicKey:
			return x, nil
		case error:
			return nil, x
		}
	}
	pub, err := authctx.LoadJWTPublicKey(path)
	if err != nil {
		gatewayPublicKeyCache.Store(path, err)
		return nil, err
	}
	gatewayPublicKeyCache.Store(path, pub)
	return pub, nil
}

// gatewayTenantFromBearer 在配置了 --jwt-public-key 时，用 RS256 验签网关 token，
// 并且**只采信 tenant_id**。
//
// 为什么只取租户（产品决策 docs/ai-product-decision.md §1 / §4.4）：
//   - 用户身份、角色、审批权一律来自本地 RBAC（store.GetUser / requireProd），
//     不让网关 token 的 sub / roles 成为第二套用户体系与提权面；
//   - 与 requireTenantContext 既有的「X-Tenant-ID 头 + 凭证交叉校验」同构：
//     本函数只负责填充 tokenTenant 这个既有槽位，验签失败即视为没有可验证凭证。
//
// 未配置公钥、公钥不可读、签名无效、iss 不匹配：一律返回空串，不放宽任何权限。
func (s *Server) gatewayTenantFromBearer(r *http.Request) string {
	if s == nil || s.cfg == nil || s.cfg.JWTPublicKey == "" {
		return ""
	}
	pub, err := loadGatewayPublicKey(s.cfg.JWTPublicKey)
	if err != nil {
		return ""
	}
	c, err := authctx.FromJWT(r.Header, pub, s.cfg.JWTIssuer)
	if err != nil {
		return ""
	}
	return c.TenantID
}
