// soak_test.go — controlplane 长跑存活与 goroutine 泄漏回归（issue #97）。
//
// 背景（issue #97）：真栈 E2E 下 controlplane 运行约 20min 后 /healthz 10s 超时、整站失联，
// 随后宿主机 Docker 引擎自身 502。代码层根因分析（见 issue 评论）指向「整进程停摆」
// （GC thrash / OOM / CPU 饥饿），而非某个 handler 逻辑缺陷。现有单测覆盖不了
// 「20min 真实心跳 + 轮询 + SSE + DB 往返」的组合，故补两条长跑回归：
//
//  1. TestControlPlane_SurvivalHealthz       — 持续探测 /healthz，断言整窗内永不 stall；
//  2. TestControlPlane_SSESoak_NoGoroutineLeak — 反复建立/断开 SSE 长连接，断言 goroutine 不累积。
//
// 触发判据（对齐 #97 取证口径）：
//   - 任意一次 /healthz 超过 stallBudget（2s）即判为「进程/HTTP 路径停摆」，失败并 dump 全部
//     goroutine 栈（对应「kill -QUIT」取证：可看到是卡在锁、netpoll 还是 runtime）。
//   - goroutine 数随时间单调累积（每 200 连接抽样一次，超基线+slack）即判为泄漏，失败并 dump。
//
// 时长：默认 120s（PR 冒烟）；夜间 schedule / 手动 workflow_dispatch 设
// OPSMESH_SOAK_DURATION=20m 复现真实 20min 窗口（见 .github/workflows/soak.yml）。
package controlplane

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// soakDefaultDuration 为未显式配置时的 soak 窗口（PR 冒烟用，足够暴露快速 stall/泄漏）。
const soakDefaultDuration = 120 * time.Second

// soakMaxDuration 上限，防止误配 OPSMESH_SOAK_DURATION 把 CI 挂死。
const soakMaxDuration = 30 * time.Minute

// soakStallBudget 单次 /healthz 允许的最大耗时。超过即视为停摆（#97 症状是 10s）。
const soakStallBudget = 2 * time.Second

// soakGoroutineSlack SSE churn 允许的 goroutine 净增长（容忍 runtime/httptest 抖动）。
const soakGoroutineSlack = 40

// soakDuration 解析 OPSMESH_SOAK_DURATION（如 "20m"），缺省/非法回退默认值，超上限截断。
func soakDuration() time.Duration {
	raw := strings.TrimSpace(os.Getenv("OPSMESH_SOAK_DURATION"))
	if raw == "" {
		// 未显式开启：返回 0，两个长跑用例随之 t.Skip，不进常规 build-test/cp_race。
		// 原因：build-test 与 cp_race 都会跑 `go test ./...`，而 soak 在 -race 下要几分钟，
		// 会挤占整个 controlplane 包的 -timeout 预算（曾把 TestNewServerClientsNonNil 的
		// localhost:1 拨号推到 15m 超时）。长跑回归只在 soak.yml（PR 冒烟/夜间）显式设置该变量时跑。
		return 0
	}
	if d, err := time.ParseDuration(raw); err == nil {
		if d > soakMaxDuration {
			return soakMaxDuration
		}
		if d < 5*time.Second {
			return 5 * time.Second
		}
		return d
	}
	return soakDefaultDuration
}

// dumpAllGoroutines 抓取全部 goroutine 栈（可增长缓冲），供 stall/泄漏时取证。
func dumpAllGoroutines() string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return string(buf[:n])
		}
		buf = make([]byte, 2*len(buf))
	}
}

// TestControlPlane_SurvivalHealthz 在 soakDuration 窗口内持续探测 /healthz 与 /readyz，
// 断言整个窗口内服务始终可响应（任意一次超过 stallBudget 即判停摆并 dump goroutine）。
//
// 用 newTestServer（MemoryStore，pingStore 对内存存储恒可用）隔离出「进程/HTTP 路径」层：
// 不依赖外部 MySQL，专注捕捉 goroutine/锁/调度层面的停摆（#97 最一致的成因）。
func TestControlPlane_SurvivalHealthz(t *testing.T) {
	window := soakDuration()
	if window <= 0 {
		t.Skip("soak regression runs only when OPSMESH_SOAK_DURATION is set (see .github/workflows/soak.yml)")
	}
	s := newTestServer()
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/readyz", s.handleReadyz)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	deadline := time.Now().Add(window)
	var (
		iter   int64
		maxLat time.Duration
	)
	t.Logf("survival soak: window=%v budget/request=%v", window, soakStallBudget)

	for time.Now().Before(deadline) {
		iter++
		start := time.Now()
		resp, err := http.Get(ts.URL + "/healthz")
		if err != nil {
			t.Fatalf("iter %d: /healthz GET 失败: %v\n%s", iter, err, dumpAllGoroutines())
		}
		lat := time.Since(start)
		if lat > maxLat {
			maxLat = lat
		}
		// 读尽 body 并关闭，避免连接堆积拖慢后续探测（httptest 单连接复用）。
		buf := make([]byte, 256)
		_, _ = resp.Body.Read(buf)
		resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("iter %d: /healthz 返回 %d（期望 200），疑似停摆\n%s", iter, resp.StatusCode, dumpAllGoroutines())
		}
		if lat > soakStallBudget {
			t.Fatalf("iter %d: /healthz stall 耗时 %v 超过 %v 预算——进程/HTTP 路径停摆（#97 症状）\n%s",
				iter, lat, soakStallBudget, dumpAllGoroutines())
		}
		time.Sleep(100 * time.Millisecond)
	}

	t.Logf("survival soak OK: window=%v 探测=%d 最大延迟=%v 结束时 goroutine=%d",
		window, iter, maxLat, runtime.NumGoroutine())
}

// TestControlPlane_SSESoak_NoGoroutineLeak 反复建立/断开 SSE 长连接，断言 goroutine 数不随时间累积。
//
// SSE 是 controlplane 的「每连接一 goroutine + 15s 心跳 ticker」面（见 sse.go），是
// #97「goroutine 泄漏/死锁」形态的首要嫌疑。断开时 handler 依赖 r.Context().Done() → defer
// unsubscribe + heartbeat.Stop() 收尾；本用例守住该收尾路径：连接 churn 后 goroutine 必须回落。
func TestControlPlane_SSESoak_NoGoroutineLeak(t *testing.T) {
	if soakDuration() <= 0 {
		t.Skip("soak regression runs only when OPSMESH_SOAK_DURATION is set (see .github/workflows/soak.yml)")
	}
	s := newTestServer()
	// newTestServer 不初始化事件总线字段（默认零值）：eventSubs 是 nil map，
	// subscribeEvents 向 nil map 赋值会 panic。生产构造器会初始化它，这里白盒补齐。
	s.eventSubs = make(map[chan SSEEvent]struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/events/stream", s.handleEventsStream)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// 基线：warm-up churn 后 GC + 沉降，取多次采样的最大值，降低抖动误报。
	for i := 0; i < 50; i++ {
		churnSSE(t, ts.URL)
	}
	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	const total = 2000
	const sampleEvery = 200
	t.Logf("SSE soak: total=%d baseline goroutine=%d slack=%d", total, baseline, soakGoroutineSlack)

	for i := 0; i < total; i++ {
		churnSSE(t, ts.URL)
		if i%sampleEvery == sampleEvery-1 {
			runtime.GC()
			time.Sleep(50 * time.Millisecond)
			n := runtime.NumGoroutine()
			if n > baseline+soakGoroutineSlack {
				t.Fatalf("iter %d: goroutine 累积 baseline=%d now=%d（+%d，超 slack %d）——SSE 泄漏（#97 形态）\n%s",
					i, baseline, n, n-baseline, soakGoroutineSlack, dumpAllGoroutines())
			}
		}
	}

	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	t.Logf("SSE soak OK: churn=%d goroutine baseline=%d → end=%d", total, baseline, runtime.NumGoroutine())
}

// churnSSE 打开一条 SSE 连接、读到 hello 帧、随即关闭（触发服务端 ctx.Done 收尾）。
func churnSSE(t *testing.T, baseURL string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseURL+"/api/v1/events/stream", nil)
	if err != nil {
		t.Fatalf("SSE 构造请求失败: %v", err)
	}
	req.Header.Set("X-Tenant-ID", "t1")
	req.Close = true // 读完即关，连接不进空闲池，避免客户端侧 goroutine 滞留
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("SSE 建立失败: %v\n%s", err, dumpAllGoroutines())
	}
	defer resp.Body.Close()
	// 读掉 hello 握手帧（"event: hello\n" + "data: {}\n"），确保服务端已进入订阅循环。
	br := bufio.NewReader(resp.Body)
	br.ReadString('\n')
	br.ReadString('\n')
	// resp.Body.Close()（defer）→ 服务端 r.Context() 取消 → SSE loop 返回、unsubscribe、heartbeat.Stop()。
}
