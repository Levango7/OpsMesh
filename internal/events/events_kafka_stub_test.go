//go:build !kafka

package events

import "testing"

// TestBusKinds_KafkaStubFailFast 验证默认构建（无 -tags kafka）下 newKafkaBus
// stub 返回 nil：显式选择 kafka 时，无论 brokers/topic 是否为空都必须报错，
// 而不是静默降级为 NoopBus（2026-11-17 审计建议「明确报错而非 NoopBus」收尾）。
// -tags kafka 构建下真实构造器可用，成功路径由 events_wal_wiring_test.go 钉死。
func TestBusKinds_KafkaStubFailFast(t *testing.T) {
	if _, err := New("kafka", "", ""); err == nil {
		t.Fatal("kafka with empty brokers/topic must fail fast, not silently degrade to NoopBus")
	}
	if _, err := New("kafka", "localhost:9092", "test-topic"); err == nil {
		t.Fatal("default build must not silently downgrade an explicit kafka config to NoopBus")
	}
}
