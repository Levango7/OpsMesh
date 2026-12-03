package secretcrypto

import (
	"bytes"
	"strings"
	"testing"
)

// TestDecrypt_RejectsNonCanonicalBase64 锁定 Strict 解码：同一密文的非规范
// base64 变体（trailing padding bits 非零）必须硬失败，不能被当成合法密文
// 进入后续长度/GCM 分支。
func TestDecrypt_RejectsNonCanonicalBase64(t *testing.T) {
	key := bytes.Repeat([]byte{0x11}, 32)
	// "QR=="：R=010001，末尾 4 个 padding bits 非零；非 Strict 解码会接受。
	_, _, err := Decrypt(key, Prefix+"QR==")
	if err == nil {
		t.Fatal("非规范 base64 变体应被拒绝")
	}
	if !strings.Contains(err.Error(), "base64") {
		t.Fatalf("应在 base64 解码阶段失败，实际错误: %v", err)
	}
}

// TestDecrypt_StrictStillRoundTrips 是反向钉：Strict 不得误伤正常编码输出。
func TestDecrypt_StrictStillRoundTrips(t *testing.T) {
	key := bytes.Repeat([]byte{0x22}, 32)
	ciphertext, err := Encrypt(key, "top-secret")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	plaintext, legacy, err := Decrypt(key, ciphertext)
	if err != nil {
		t.Fatalf("Decrypt 正常密文失败: %v", err)
	}
	if legacy || plaintext != "top-secret" {
		t.Fatalf("round-trip = %q legacy=%v, want top-secret/false", plaintext, legacy)
	}
}
