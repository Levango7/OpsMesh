package discover

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestSweep_FindsListeningHost(t *testing.T) {
	// 在 127.0.0.1 上开一个临时监听，扫描 127.0.0.1/32 的该端口，期望被发现。
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer lis.Close()
	port := lis.Addr().(*net.TCPAddr).Port

	ips, err := Sweep(context.Background(), "127.0.0.1/32", []int{port}, 8, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	found := false
	for _, ip := range ips {
		if ip == "127.0.0.1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Sweep 未发现 127.0.0.1，得到 %v", ips)
	}
}

func TestSweep_BadCIDR(t *testing.T) {
	if _, err := Sweep(context.Background(), "not-a-cidr", nil, 4, time.Second); err == nil {
		t.Fatal("expected error for bad CIDR")
	}
}

func TestEnumerateIPv4_24ExcludesNetworkAndBroadcast(t *testing.T) {
	_, ipnet, err := net.ParseCIDR("10.30.0.0/24")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	ips, err := enumerateIPv4(ipnet)
	if err != nil {
		t.Fatalf("enumerateIPv4: %v", err)
	}
	if len(ips) != 254 {
		t.Fatalf("/24 应返回 254 个主机 IP（排除网络/广播），得到 %d", len(ips))
	}
	if got := ips[0].String(); got != "10.30.0.1" {
		t.Fatalf("首 IP = %s, 期望 10.30.0.1", got)
	}
	if got := ips[len(ips)-1].String(); got != "10.30.0.254" {
		t.Fatalf("尾 IP = %s, 期望 10.30.0.254", got)
	}
}

func TestEnumerateIPv4_31IncludesBoth(t *testing.T) {
	_, ipnet, err := net.ParseCIDR("10.30.0.0/31")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	ips, err := enumerateIPv4(ipnet)
	if err != nil {
		t.Fatalf("enumerateIPv4: %v", err)
	}
	if len(ips) != 2 {
		t.Fatalf("/31 应返回 2 个 IP（.0 与 .1，RFC 3021 点对点链路），得到 %d", len(ips))
	}
	if got := ips[0].String(); got != "10.30.0.0" {
		t.Fatalf("首 IP = %s, 期望 10.30.0.0", got)
	}
	if got := ips[1].String(); got != "10.30.0.1" {
		t.Fatalf("尾 IP = %s, 期望 10.30.0.1", got)
	}
}

func TestEnumerateIPv4_32ReturnsSingle(t *testing.T) {
	_, ipnet, err := net.ParseCIDR("10.30.0.7/32")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	ips, err := enumerateIPv4(ipnet)
	if err != nil {
		t.Fatalf("enumerateIPv4: %v", err)
	}
	if len(ips) != 1 {
		t.Fatalf("/32 应返回 1 个 IP，得到 %d", len(ips))
	}
	if got := ips[0].String(); got != "10.30.0.7" {
		t.Fatalf("IP = %s, 期望 10.30.0.7", got)
	}
}

func TestEnumerateIPv4_MaxHostsTruncation(t *testing.T) {
	// 不截断的基线：10.0.0.0/22 共 1024 个地址，skipNB(/22<=30) 时网络地址 .0
	// 消耗 count=1、广播地址 .255 消耗 count=1，主机输出 1022 个（≤ MaxHosts=1024），
	// 循环自然走完 h=start..end，不发生截断。
	_, ipnet22, err := net.ParseCIDR("10.0.0.0/22")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	ips22, err := enumerateIPv4(ipnet22)
	if err != nil {
		t.Fatalf("enumerateIPv4(/22): %v", err)
	}
	if len(ips22) != 1022 {
		t.Fatalf("/22 应返回 1022 个主机 IP（1024-网络-广播，不截断），得到 %d", len(ips22))
	}
	if got := ips22[len(ips22)-1].String(); got != "10.0.3.254" {
		t.Fatalf("/22 尾 IP = %s, 期望 10.0.3.254", got)
	}

	// 截断推导（10.0.0.0/21）：地址空间 2048 个，主机理论值 2046 > MaxHosts=1024。
	// 循环条件是 h <= end && count < MaxHosts，且 skipNB 分支对网络地址 continue 时
	// 也执行 count++，所以网络地址 10.0.0.0 吃掉第 1 个 count 名额（count: 0→1）。
	// 此后每个主机 IP 消耗 1 个 count：h=10.0.0.1 时 count=1<1024 进入并输出，
	// h=10.0.3.255（偏移 1023）进入前 count=1023<1024，输出后 count=1024，
	// 下一轮 h=10.0.4.0 时 count=1024 不满足 count<MaxHosts，循环终止。
	// 因此期望输出恰好 1023 个主机：10.0.0.1 .. 10.0.3.255；
	// 广播地址 10.0.7.255（偏移 2047）永远达不到，且输出数 1023 ≠ MaxHosts(1024)，
	// 差值正是被网络地址消耗掉的 1 个名额。
	_, ipnet21, err := net.ParseCIDR("10.0.0.0/21")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	ips21, err := enumerateIPv4(ipnet21)
	if err != nil {
		t.Fatalf("enumerateIPv4(/21): %v", err)
	}
	if len(ips21) != 1023 {
		t.Fatalf("/21 截断后应返回 1023 个主机 IP（MaxHosts=1024 减去网络地址消耗的 1 个 count），得到 %d", len(ips21))
	}
	if got := ips21[0].String(); got != "10.0.0.1" {
		t.Fatalf("/21 首 IP = %s, 期望 10.0.0.1", got)
	}
	if got := ips21[len(ips21)-1].String(); got != "10.0.3.255" {
		t.Fatalf("/21 尾 IP = %s, 期望 10.0.3.255", got)
	}
}

func TestEnumerateIPv4_RejectsIPv6(t *testing.T) {
	_, ipnet, err := net.ParseCIDR("2001:db8::/64")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	if _, err := enumerateIPv4(ipnet); err == nil {
		t.Fatal("IPv6 网段应返回错误，实际无错误")
	}
}

func TestSweep_DefaultsFallback(t *testing.T) {
	// 临时监听（复用现有测试的内联 net.Listen 模式）。
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer lis.Close()
	port := lis.Addr().(*net.TCPAddr).Port

	// ports 为空时走默认端口 [22,80,443,9090] 回退：验证不 panic、无错误。
	// 默认端口集合不包含临时端口，故不要求发现结果非空。
	if _, err := Sweep(context.Background(), "127.0.0.1/32", nil, 0, 0); err != nil {
		t.Fatalf("Sweep(空 ports 默认回退): %v", err)
	}

	// concurrency=0、timeout=0 时回退到默认并发 64 / 超时 800ms，
	// 仍应对 127.0.0.1/32 + 临时监听端口返回该 IP。
	ips, err := Sweep(context.Background(), "127.0.0.1/32", []int{port}, 0, 0)
	if err != nil {
		t.Fatalf("Sweep(默认并发/超时回退): %v", err)
	}
	found := false
	for _, ip := range ips {
		if ip == "127.0.0.1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("Sweep(默认并发/超时回退) 未发现 127.0.0.1，得到 %v", ips)
	}
}

func TestSweep_ContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// /24 提供足够多的候选主机，使循环内的 select 尽快命中已取消的 ctx.Done()
	// （select 在 Done 与 sem 就绪时随机选择，单主机时存在漏检概率）。
	_, err := Sweep(ctx, "10.99.0.0/24", []int{1}, 4, 50*time.Millisecond)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消 context 应返回 context.Canceled，得到 %v", err)
	}
}
