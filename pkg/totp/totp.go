// Package totp 实现 RFC 6238 TOTP（基于 RFC 4226 HOTP）与 otpauth:// URI 构造。
//
// 定位（2FA/TOTP，B1 P0）：auth-svc 双因素认证的唯一密码学内核。stdlib-only——
// 只用 crypto/hmac + crypto/sha1 + crypto/rand + crypto/subtle + encoding/base32，
// 不引入任何第三方依赖（与 docs/market-gap-analysis-2026-11-09.md §"最小可投实现"
// 的裁决一致：TOTP 按 RFC 6238 标准实现，不自行发明算法）。
//
// 参数（RFC 6238 §5.1 默认推荐值，与 Google Authenticator / 1Password 等主流
// 认证器出厂参数一致，保证扫码即用）：
//   - 步长 X = 30s，T0 = 0（RFC 6238 §4.1、§5.1）
//   - 位数 D = 6（RFC 4226 §5.3：31 位截断值 % 10^6）
//   - HMAC-SHA1（RFC 2104；RFC 6238 §5.1 的 MUST 实现项，也是认证器兼容面最广的）
//   - 验证窗口 ±1 步（RFC 6238 §5.2：允许时钟漂移的重同步；本包取常数 1，
//     配合 30s 步长即为 ±30s，足以覆盖 NTP 级漂移，同时把爆破窗口压到最小）
//
// 密钥（RFC 4226 §4）：生成时取 20 字节（160 位）经 CSPRNG（crypto/rand），
// 编码为无填充 Base32 传输/存储（RFC 4648）；比较一律走 crypto/subtle 恒定时间路径。
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- RFC 6238/4226 TOTP mandates HMAC-SHA1 for authenticator interoperability; this is not password storage.
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 算法常量（出处见包注释）。
const (
	// Step TOTP 步长 X（RFC 6238 §5.1）。
	Step = 30 * time.Second
	// Digits 默认验证码位数 D（RFC 4226 §5.3 默认 6 位）。
	Digits = 6
	// SecretSize 生成密钥的原始字节数（RFC 4226 §4 建议 ≥16 字节；本包取 20）。
	SecretSize = 20
	// Skew 验证时允许的步数漂移（RFC 6238 §5.2 重同步窗口；±1 步 = ±30s）。
	Skew = 1
)

// GenerateSecret 生成一次性绑定的 TOTP 密钥：crypto/rand 取 SecretSize 字节
// （RFC 4226 §4 要求密钥来自 CSPRNG 且 ≥128 位熵），编码为无填充 Base32
// （RFC 4648 §3.2 —— otpauth URI 与认证器录入的通用形态）。
// 熵源不可用属不可恢复的系统级故障，返回 error 由调用方拒绝本次注册。
func GenerateSecret() (string, error) {
	raw := make([]byte, SecretSize)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("totp: crypto/rand entropy unavailable: %w", err)
	}
	// WithPadding(base32.NoPadding)：otpauth:// secret 参数按惯例不带 '=' 填充。
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw), nil
}

// HOTP 按 RFC 4226 §5.3 由密钥与移动因子 counter 计算 HOTP 值：
//
//	HOTP = HMAC-SHA-1(K, C) → DT 动态截断 → % 10^digits，左补零到定长。
//
// DT（Dynamic Truncation，RFC 4226 §5.3.1）：取 20 字节摘要的最后一字节低 4 位
// 作偏移 offset，从 offset 起取 4 字节、屏蔽最高位（&0x7f）成 31 位无符号整数。
func HOTP(secret string, counter uint64, digits int) (string, error) {
	key, err := decodeSecret(secret)
	if err != nil {
		return "", err
	}
	var buf [8]byte
	// RFC 4226 §5.2：移动因子 C 以 8 字节大端（big-endian）编入 HMAC 消息。
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)

	// DT（RFC 4226 §5.3.1）。
	off := sum[len(sum)-1] & 0x0f
	bin := (uint32(sum[off])&0x7f)<<24 |
		uint32(sum[off+1])<<16 |
		uint32(sum[off+2])<<8 |
		uint32(sum[off+3])
	// RFC 4226 §5.3：hotp = bin % 10^digits，位数不足左侧补零。
	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, bin%mod), nil
}

// TOTP 按 RFC 6238 §5.1/§5.2 由密钥与时刻 t 计算 TOTP 值：
//
//	T = floor((t.Unix() - T0) / X)，T0=0、X=Step；
//	TOTP = HOTP(K, T)（默认 6 位）。
func TOTP(secret string, t time.Time) (string, error) {
	return TOTPWithParams(secret, t, Step, Digits)
}

// unixStep 把时刻 t 转成 RFC 6238 的步数 T = floor((unix - T0) / X)，T0=0。
// 1970 年之前的时刻没有可表示的 8 字节移动因子，直接拒绝而不是让转换回绕；
// step 必须至少 1 秒，避免 int64(step.Seconds()) 为 0 时除零。
func unixStep(t time.Time, step time.Duration) (int64, error) {
	if step < time.Second {
		return 0, fmt.Errorf("totp: step must be at least one second")
	}
	unix := t.Unix()
	if unix < 0 {
		return 0, fmt.Errorf("totp: time is before Unix epoch")
	}
	t0 := unix / int64(step.Seconds())
	return t0, nil
}

// TOTPWithParams 显式参数形态（测试用 RFC 6238 附录 B 向量需要 8 位/不同步长；
// 生产路径统一走 TOTP 的默认参数，与认证器出厂参数一致）。
func TOTPWithParams(secret string, t time.Time, step time.Duration, digits int) (string, error) {
	t0, err := unixStep(t, step)
	if err != nil {
		return "", err
	}
	return HOTP(secret, uint64(t0), digits) // #nosec G115 -- unixStep rejects negative t0.
}

// Validate 验证用户提交的 code 是否为 secret 在 t 时刻（含 ±Skew 步漂移）的有效
// TOTP。恒定时间语义：对所有候选窗口各做一次 crypto/subtle.ConstantTimeCompare，
// 以「或」聚合后统一判定——不因哪个窗口命中而提前返回，避免时序侧信道泄露
// （RFC 4226 §7.3、RFC 6238 §5.2 对验证的比较强度要求）。
// code 先经 NormalizeCode 归一（容忍用户按组阅读后手输空格/连字符）。
func Validate(secret, code string, t time.Time) bool {
	return validateWindow(secret, code, t, Step, Digits, Skew)
}

// validateWindow 是 Validate 的参数化内核（测试驱动用；生产走 Validate 默认参数）。
func validateWindow(secret, code string, t time.Time, step time.Duration, digits, skew int) bool {
	code = NormalizeCode(code)
	if code == "" || secret == "" {
		return false
	}
	t0, err := unixStep(t, step)
	if err != nil {
		return false
	}
	matched := 0
	for d := -int64(skew); d <= int64(skew); d++ {
		counter := t0 + d
		if counter < 0 {
			// No representable pre-epoch counter; skip rather than wrap.
			continue
		}
		want, err := HOTP(secret, uint64(counter), digits) // #nosec G115 -- counter >= 0 checked above.
		if err != nil {
			return false
		}
		// 恒定时间比较（crypto/subtle）：每个候选都参与，命中与否只聚合不外泄。
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			matched = 1
		}
	}
	return matched == 1
}

// NormalizeCode 归一用户输入：剔除空格与连字符（认证器按 3+3 分组展示，手输时
// 常带分隔符），并去除首尾空白。不校验数字性——非数字输入会在 Validate 的恒定
// 时间比较中自然失配。
func NormalizeCode(code string) string {
	code = strings.TrimSpace(code)
	code = strings.ReplaceAll(code, " ", "")
	code = strings.ReplaceAll(code, "-", "")
	return code
}

// OTPAuthURI 构造 otpauth://totp/ URI（Google Authenticator Key Uri Format，
// RFC 6238 §7.4 提及的 provisioning URI 事实标准），认证器扫码/手动录入即用：
//
//	otpauth://totp/<issuer>:<account>?secret=<base32>&issuer=<issuer>&algorithm=SHA1&digits=6&period=30
//
// label 与 issuer 做百分号转义（url.Values.Encode）；secret 必须已是 Base32。
func OTPAuthURI(issuer, account, secret string) string {
	label := issuer + ":" + account
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", strconv.Itoa(Digits))
	q.Set("period", strconv.Itoa(int(Step.Seconds())))
	return "otpauth://totp/" + url.PathEscape(label) + "?" + q.Encode()
}

// decodeSecret 解码 Base32（兼容带/不带 '=' 填充两种录入形态；RFC 4648）。
func decodeSecret(secret string) ([]byte, error) {
	s := strings.ToUpper(strings.TrimSpace(secret))
	s = strings.ReplaceAll(s, " ", "")
	if s == "" {
		return nil, fmt.Errorf("totp: empty secret")
	}
	if !strings.HasSuffix(s, "=") {
		// 无填充形态：补齐到 8 字节组长度后用填充解码器解。
		if pad := len(s) % 8; pad != 0 {
			s += strings.Repeat("=", 8-pad)
		}
	}
	key, err := base32.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("totp: invalid base32 secret: %w", err)
	}
	if len(key) == 0 {
		return nil, fmt.Errorf("totp: empty secret")
	}
	return key, nil
}
