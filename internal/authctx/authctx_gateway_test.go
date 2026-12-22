package authctx

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// signGatewayHeader 按网关侧方案给身份头加 HMAC 签名（与 authctx.go 头注释的 payload 一致）。
func signGatewayHeader(secret, tenant, user, roles string, ts int64) http.Header {
	h := http.Header{}
	h.Set(hdrTenant, tenant)
	h.Set(hdrUser, user)
	h.Set(hdrRoles, roles)
	tsStr := strconv.FormatInt(ts, 10)
	h.Set(hdrGatewayTS, tsStr)
	payload := tenant + "|" + user + "|" + roles + "|" + tsStr
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	h.Set(hdrGatewaySig, hex.EncodeToString(mac.Sum(nil)))
	return h
}

const gwSecret = "test-gateway-secret"

func gwCfg(maxSkew time.Duration) JWTConfig {
	return JWTConfig{GatewaySecret: gwSecret, GatewayMaxSkew: maxSkew}
}

func TestGatewaySignatureFreshness(t *testing.T) {
	now := time.Now().Unix()

	t.Run("fresh timestamp accepted", func(t *testing.T) {
		h := signGatewayHeader(gwSecret, "t1", "u1", "admin", now)
		c, err := FromRequest(h, gwCfg(0))
		if err != nil {
			t.Fatalf("新鲜时间戳应通过: %v", err)
		}
		if c.TenantID != "t1" || c.UserID != "u1" {
			t.Fatalf("身份提取错误: %+v", c)
		}
	})

	t.Run("stale timestamp rejected (replay window)", func(t *testing.T) {
		h := signGatewayHeader(gwSecret, "t1", "u1", "admin", now-3600)
		_, err := FromRequest(h, gwCfg(0))
		if err == nil || !strings.Contains(err.Error(), "超出允许偏差") {
			t.Fatalf("过期时间戳应被拒，得到 err=%v", err)
		}
	})

	t.Run("future timestamp beyond skew rejected", func(t *testing.T) {
		h := signGatewayHeader(gwSecret, "t1", "u1", "admin", now+3600)
		_, err := FromRequest(h, gwCfg(0))
		if err == nil || !strings.Contains(err.Error(), "超出允许偏差") {
			t.Fatalf("超前时间戳应被拒，得到 err=%v", err)
		}
	})

	t.Run("non-numeric timestamp rejected", func(t *testing.T) {
		h := signGatewayHeader(gwSecret, "t1", "u1", "admin", now)
		// 把 ts 改成非数字并重签（签名本身有效，但时间戳格式非法）→ 应报时间戳非法。
		h.Set(hdrGatewayTS, "not-a-number")
		mac := hmac.New(sha256.New, []byte(gwSecret))
		mac.Write([]byte("t1|u1|admin|not-a-number"))
		h.Set(hdrGatewaySig, hex.EncodeToString(mac.Sum(nil)))
		_, err := FromRequest(h, gwCfg(0))
		if err == nil || !strings.Contains(err.Error(), "时间戳非法") {
			t.Fatalf("非数字时间戳应被拒，得到 err=%v", err)
		}
	})

	t.Run("custom max skew honored", func(t *testing.T) {
		h := signGatewayHeader(gwSecret, "t1", "u1", "admin", now-60)
		// 默认窗口 5 分钟：60s 前 → 通过。
		if _, err := FromRequest(h, gwCfg(0)); err != nil {
			t.Fatalf("默认窗口下 60s 前应通过: %v", err)
		}
		// 自定义窗口 30s：60s 前 → 拒绝。
		_, err := FromRequest(h, gwCfg(30*time.Second))
		if err == nil || !strings.Contains(err.Error(), "超出允许偏差") {
			t.Fatalf("30s 窗口下 60s 前应被拒，得到 err=%v", err)
		}
	})

	t.Run("tampered identity still rejected before timestamp", func(t *testing.T) {
		h := signGatewayHeader(gwSecret, "t1", "u1", "admin", now-3600)
		h.Set(hdrTenant, "t2") // 改租户不改签名 → 签名不匹配
		_, err := FromRequest(h, gwCfg(0))
		if err == nil || !strings.Contains(err.Error(), "签名校验失败") {
			t.Fatalf("篡改身份头应报签名校验失败，得到 err=%v", err)
		}
	})
}
