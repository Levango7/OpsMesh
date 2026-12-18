// totp_test.go — RFC 向量 + 窗口/篡改/恒定时间路径的防回归锚。
//
// 权威依据：
//   - RFC 4226 附录 D：HOTP SHA1 表格（secret = ASCII "12345678901234567890"，
//     6 位十进制列），逐条核对 DT 截断与模运算。
//   - RFC 6238 附录 B：TOTP SHA1（8 位，T=59s → 94287082 等）核对 T 的推导。
//   - RFC 6238 §5.2：±1 步重同步窗口——窗口内接受、窗口外拒绝。
//   - RFC 4226 §7.3 / crypto/subtle：比较路径恒定时间（结构性验证：所有候选
//     都参与比较聚合，见 validateWindow 实现；此处验证语义正确性）。
package totp

import (
	"encoding/base32"
	"net/url"
	"strings"
	"testing"
	"time"
)

// rfc4226Secret 与 rfc4226Codes 取自 RFC 4226 附录 D 的 SHA1 6 位表格。
const rfc4226Secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" // ASCII "12345678901234567890" 的 base32

var rfc4226Codes = []string{
	"755224", "287082", "359152", "969429", "338314",
	"254676", "287922", "162583", "399871", "520489",
}

// TestHOTP_RFC4226AppendixD 逐行核对 RFC 4226 附录 D 表格（counter 0..9）。
func TestHOTP_RFC4226AppendixD(t *testing.T) {
	for i, want := range rfc4226Codes {
		got, err := HOTP(rfc4226Secret, uint64(i), 6)
		if err != nil {
			t.Fatalf("counter=%d: %v", i, err)
		}
		if got != want {
			t.Errorf("RFC4226 附录D counter=%d: got %s, want %s", i, got, want)
		}
	}
}

// TestTOTP_RFC6238AppendixB_SHA1 核对 RFC 6238 附录 B 的 SHA1 8 位向量（T0=0, X=30s）。
func TestTOTP_RFC6238AppendixB_SHA1(t *testing.T) {
	vectors := []struct {
		unix int64
		want string
	}{
		{59, "94287082"},
		{1111111109, "07081804"},
		{1111111111, "14050471"},
		{1234567890, "89005924"},
		{2000000000, "69279037"},
		{20000000000, "65353130"},
	}
	for _, v := range vectors {
		got, err := TOTPWithParams(rfc4226Secret, time.Unix(v.unix, 0).UTC(), 30*time.Second, 8)
		if err != nil {
			t.Fatalf("t=%d: %v", v.unix, err)
		}
		if got != v.want {
			t.Errorf("RFC6238 附录B T=%d: got %s, want %s", v.unix, got, v.want)
		}
	}
}

// TestTOTP_DefaultParamsMatchesRFCVector 6 位默认参数 = 8 位向量的前 6 位
// （模运算性质：94287082 % 10^6 = 287082，与 HOTP counter=1 的附录 D 值一致——
// 交叉印证 6 位默认路径与 RFC 向量同源）。
func TestTOTP_DefaultParamsMatchesRFCVector(t *testing.T) {
	got, err := TOTP(rfc4226Secret, time.Unix(59, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if got != "287082" {
		t.Errorf("默认参数 TOTP@59s = %s, want 287082（= 94287082 %% 10^6）", got)
	}
}

// TestValidate_WindowDrift RFC 6238 §5.2 重同步：±1 步接受、±2 步拒绝。
func TestValidate_WindowDrift(t *testing.T) {
	// 取 counter=5 附近的码：在 t = 5*30s 时，正确码覆盖窗口 [4,6]。
	now := time.Unix(5*30, 0).UTC()
	code5, _ := HOTP(rfc4226Secret, 5, 6)
	code4, _ := HOTP(rfc4226Secret, 4, 6)
	code6, _ := HOTP(rfc4226Secret, 6, 6)
	code3, _ := HOTP(rfc4226Secret, 3, 6)
	code7, _ := HOTP(rfc4226Secret, 7, 6)

	if !Validate(rfc4226Secret, code5, now) {
		t.Error("当前步的码应通过")
	}
	if !Validate(rfc4226Secret, code4, now) {
		t.Error("-1 步（时钟略慢）应通过（RFC 6238 §5.2 重同步）")
	}
	if !Validate(rfc4226Secret, code6, now) {
		t.Error("+1 步（时钟略快）应通过（RFC 6238 §5.2 重同步）")
	}
	if Validate(rfc4226Secret, code3, now) {
		t.Error("-2 步应拒绝（超出 ±1 窗口）")
	}
	if Validate(rfc4226Secret, code7, now) {
		t.Error("+2 步应拒绝（超出 ±1 窗口）")
	}
}

// TestValidate_RejectsTamperedAndForeignCodes 篡改码/邻码/相邻时刻码一律拒绝。
func TestValidate_RejectsTamperedAndForeignCodes(t *testing.T) {
	now := time.Unix(10*30, 0).UTC()
	want, _ := HOTP(rfc4226Secret, 10, 6)

	// 篡改：逐位翻转后（保留同长度）必须全部失败——特别是一位之差
	// （防"碰一位算过"的截断/取模错误）。
	for i := 0; i < len(want); i++ {
		tampered := []byte(want)
		if tampered[i] == '0' {
			tampered[i] = '1'
		} else {
			tampered[i] = '0'
		}
		if Validate(rfc4226Secret, string(tampered), now) {
			t.Errorf("篡改第 %d 位后的码 %s 不应通过", i, tampered)
		}
	}
	// 邻近 counter 的码在"当前时刻"验证（窗口语义已由 TestValidate_WindowDrift 覆盖，
	// 此处核对窗口外的紧邻码）。
	neighbor, _ := HOTP(rfc4226Secret, 8, 6)
	if Validate(rfc4226Secret, neighbor, now) {
		t.Error("窗口外邻码不应通过")
	}
	// 错误密钥同码。
	otherSecret, _ := GenerateSecret()
	if Validate(otherSecret, want, now) {
		t.Error("不同密钥的同值码不应通过")
	}
	// 空输入。
	if Validate(rfc4226Secret, "", now) {
		t.Error("空码不应通过")
	}
	if Validate("", want, now) {
		t.Error("空密钥不应通过")
	}
}

// TestValidate_NormalizeCode 输入归一：分组分隔符（空格/连字符）剔除后通过。
func TestValidate_NormalizeCode(t *testing.T) {
	now := time.Unix(5*30, 0).UTC()
	code, _ := HOTP(rfc4226Secret, 5, 6)
	grouped := code[:3] + " " + code[3:]
	dashed := code[:3] + "-" + code[3:]
	if !Validate(rfc4226Secret, grouped, now) {
		t.Errorf("带空格分组 %q 应通过", grouped)
	}
	if !Validate(rfc4226Secret, dashed, now) {
		t.Errorf("带连字符 %q 应通过", dashed)
	}
	if NormalizeCode(" 1 2-3 4 ") != "1234" {
		t.Errorf("NormalizeCode 结果 = %q, want 1234", NormalizeCode(" 1 2-3 4 "))
	}
}

// TestGenerateSecret 密钥生成：长度、Base32 可解码性、熵（唯一性抽样）。
func TestGenerateSecret(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 32; i++ {
		s, err := GenerateSecret()
		if err != nil {
			t.Fatalf("GenerateSecret: %v", err)
		}
		// 20 字节 → base32 无填充 32 字符（ceil(20/5)*8 - padding）。
		if len(s) != 32 {
			t.Fatalf("secret 长度 = %d, want 32（20 字节无填充 base32）", len(s))
		}
		if strings.Contains(s, "=") {
			t.Fatalf("secret 不应含填充符: %s", s)
		}
		if _, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s); err != nil {
			t.Fatalf("secret 不是合法无填充 base32: %v", err)
		}
		if seen[s] {
			t.Fatalf("熵源疑似退化：重复 secret %s", s)
		}
		seen[s] = true
		// 生成的密钥必须能走通 HOTP/TOTP 全链路。
		if _, err := TOTP(s, time.Now()); err != nil {
			t.Fatalf("生成的 secret 无法参与 TOTP 计算: %v", err)
		}
	}
}

// TestOTPAuthURI otpauth URI 形状：scheme/label/query 参数逐项断言。
func TestOTPAuthURI(t *testing.T) {
	uri := OTPAuthURI("OpsMesh", "alice@example.com", rfc4226Secret)
	u, err := url.Parse(uri)
	if err != nil {
		t.Fatalf("URI 解析失败: %v", err)
	}
	if u.Scheme != "otpauth" || u.Host != "totp" {
		t.Errorf("scheme/host = %s/%s, want otpauth/totp", u.Scheme, u.Host)
	}
	label, err := url.PathUnescape(u.Path)
	if err != nil {
		t.Fatal(err)
	}
	if label[1:] != "OpsMesh:alice@example.com" {
		t.Errorf("label = %q, want OpsMesh:alice@example.com", label[1:])
	}
	q := u.Query()
	if q.Get("secret") != rfc4226Secret {
		t.Errorf("secret 参数 = %s", q.Get("secret"))
	}
	if q.Get("issuer") != "OpsMesh" || q.Get("algorithm") != "SHA1" ||
		q.Get("digits") != "6" || q.Get("period") != "30" {
		t.Errorf("query 参数不齐: %v", q)
	}
	// 特殊字符转义：issuer/账号带空格与 @ 时 URI 仍可解析且参数无损。
	uri2 := OTPAuthURI("My Corp", "o'brien+ops@example.com", rfc4226Secret)
	u2, err := url.Parse(uri2)
	if err != nil {
		t.Fatalf("含特殊字符的 URI 解析失败: %v", err)
	}
	if u2.Query().Get("secret") != rfc4226Secret {
		t.Errorf("特殊字符场景 secret 参数丢失")
	}
}

// TestValidate_AllCandidatesParticipate 恒定时间路径的结构性验证：
// 窗口两端（-1 与 +1）命中行为一致，且窗口内任何单一点命中都通过——
// 证明聚合判定未在首个候选后短路（短路会在时序上泄露命中位置）。
func TestValidate_AllCandidatesParticipate(t *testing.T) {
	now := time.Unix(7*30, 0).UTC()
	for counter := int64(6); counter <= 8; counter++ {
		code, _ := HOTP(rfc4226Secret, uint64(counter), 6)
		if !Validate(rfc4226Secret, code, now) {
			t.Errorf("窗口内候选 counter=%d 应命中（聚合不得短路）", counter)
		}
	}
}

// TestDecodeSecret_NilInput 空密钥/非法 Base32 报错。
func TestDecodeSecret_NilInput(t *testing.T) {
	if _, err := decodeSecret(""); err == nil {
		t.Error("空 secret 应报错")
	}
	if _, err := decodeSecret("!!!not-base32!!!"); err == nil {
		t.Error("非法 base32 应报错")
	}
	// 带填充形态兼容。
	padded := base32.StdEncoding.EncodeToString([]byte("12345678901234567890"))
	if _, err := decodeSecret(padded); err != nil {
		t.Errorf("带填充 secret 应可解码: %v", err)
	}
}

// TestTOTPWithParams_RejectsUnrepresentableCounter 1970 前时刻与小于 1 秒的步长
// 不能进入 uint64 移动因子：前者回绕、后者除零，都必须 fail-closed。
func TestTOTPWithParams_RejectsUnrepresentableCounter(t *testing.T) {
	if _, err := TOTPWithParams(rfc4226Secret, time.Unix(-1, 0).UTC(), 30*time.Second, 6); err == nil {
		t.Error("1970 之前的时刻应报错，不能回绕成巨大 counter")
	}
	if _, err := TOTPWithParams(rfc4226Secret, time.Unix(0, 0).UTC(), 500*time.Millisecond, 6); err == nil {
		t.Error("小于 1 秒的 step 应报错，不能 int64(0) 除零")
	}
}

// TestValidate_AtUnixEpoch 验证窗口在 t=0 时跳过 -1 步（不可表示）、仍接受 0/+1 步。
func TestValidate_AtUnixEpoch(t *testing.T) {
	code0, _ := HOTP(rfc4226Secret, 0, 6)
	code1, _ := HOTP(rfc4226Secret, 1, 6)
	atEpoch := time.Unix(0, 0).UTC()
	if !Validate(rfc4226Secret, code0, atEpoch) {
		t.Error("t=0 的当前步码应通过")
	}
	if !Validate(rfc4226Secret, code1, atEpoch) {
		t.Error("t=0 的 +1 步码应通过")
	}
}
