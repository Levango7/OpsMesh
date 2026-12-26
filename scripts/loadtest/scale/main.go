// scalegen — OpsMesh 规模压测「数据生成 + HTTP 读数」工具（C-5 / F1 规模化压测证据）。
//
// 它把原来只能手搓的三件事做成一条可复现命令：
//  1. 经真实 gRPC 注册通道（agent.GRPCClient，JSON codec）注册 N 个模拟 agent
//     → 控制面 MemoryStore.Register 会为每个 agent 落一条 managed 设备（dev-<agentID>）；
//  2. 可选：经 HTTP POST /api/v1/tasks 创建 M 个任务（挂到已注册 agent 上）；
//  3. 以 VU 并发跑 HTTP 读面（healthz/readyz/devices/tasks/agents），输出
//     p50/p95/p99、RPS、错误率与（可选）控制面进程 CPU/内存采样。
//
// 用法（配合 scripts/loadtest/scale/run-scale.sh，或手工对已起的 demo 控制面）：
//
//	go run ./scripts/loadtest/scale \
//	  -base http://127.0.0.1:18080 -grpc-port 19090 \
//	  -devices 1000 -tasks 1000 -vus 20 -duration 30s \
//	  -pid 12345 -out /tmp/scale-1000.json
//
// 身份：控制面以 --demo=true --trust-gateway-headers 启动时，带
// X-Tenant-ID + X-User-Id 头即被信任为网关注入身份（与 smoke 脚本同一做法）。
// 不适用于生产/无网关部署；本工具定位是「本地/CI 可复现的规模证据生成器」。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/v3/process"

	"github.com/Levango7/OpsMesh/internal/agent"
	"github.com/Levango7/OpsMesh/internal/proto"
)

type endpoint struct {
	name string
	path string
	auth bool
}

type epStat struct {
	count  int
	errors int
	durs   []time.Duration
	status map[int]int
}

func (s *epStat) add(d time.Duration, code int, netErr bool) {
	s.count++
	s.durs = append(s.durs, d)
	if netErr {
		s.errors++
		return
	}
	s.status[code]++
	if code >= 400 {
		s.errors++
	}
}

type epSummary struct {
	Endpoint  string         `json:"endpoint"`
	Count     int            `json:"count"`
	RPS       float64        `json:"rps"`
	P50Ms     float64        `json:"p50_ms"`
	P95Ms     float64        `json:"p95_ms"`
	P99Ms     float64        `json:"p99_ms"`
	Errors    int            `json:"errors"`
	ErrorRate float64        `json:"error_rate"`
	Status    map[string]int `json:"status_histogram"`
}

type procStat struct {
	PID       int     `json:"pid"`
	Samples   int     `json:"samples"`
	AvgCPUPct float64 `json:"avg_cpu_pct"`
	MaxCPUPct float64 `json:"max_cpu_pct"`
	AvgRSSMB  float64 `json:"avg_rss_mb"`
	MaxRSSMB  float64 `json:"max_rss_mb"`
}

type result struct {
	StartedAt       string      `json:"started_at"`
	Base            string      `json:"base"`
	GRPCPort        int         `json:"grpc_port"`
	SeedDevices     int         `json:"seed_devices"`
	DevicesOK       int         `json:"seed_devices_ok"`
	DevicesFailed   int         `json:"seed_devices_failed"`
	RegisterSeconds float64     `json:"register_seconds"`
	SeedTasks       int         `json:"seed_tasks"`
	TasksOK         int         `json:"seed_tasks_ok"`
	TasksFailed     int         `json:"seed_tasks_failed"`
	TaskSeedSeconds float64     `json:"seed_tasks_seconds"`
	VUs             int         `json:"vus"`
	DurationSec     float64     `json:"duration_seconds"`
	Overall         epSummary   `json:"overall"`
	Endpoints       []epSummary `json:"endpoints"`
	Proc            *procStat   `json:"controlplane_process,omitempty"`
	Notes           string      `json:"notes,omitempty"`
}

func percentile(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return float64(sorted[idx].Microseconds()) / 1000.0
}

func summarize(name string, st *epStat, elapsed time.Duration) epSummary {
	out := epSummary{Endpoint: name, Status: map[string]int{}}
	if st == nil || st.count == 0 {
		return out
	}
	out.Count = st.count
	out.Errors = st.errors
	if elapsed > 0 {
		out.RPS = float64(st.count) / elapsed.Seconds()
	}
	out.ErrorRate = float64(st.errors) / float64(st.count)
	sorted := append([]time.Duration(nil), st.durs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	out.P50Ms = percentile(sorted, 50)
	out.P95Ms = percentile(sorted, 95)
	out.P99Ms = percentile(sorted, 99)
	for code, n := range st.status {
		// 历史结构里 status 由 map[int]int 转字符串键（JSON 友好）。
		out.Status[fmt.Sprintf("%d", code)] = n
	}
	return out
}

type seedResult struct {
	ok      int64
	failed  int64
	elapsed time.Duration
}

func seedDevices(ctx context.Context, host string, grpcPort, n int, tenant string, workers int) (seedResult, error) {
	var res seedResult
	if n <= 0 {
		return res, nil
	}
	client, err := agent.NewGRPCClient([]string{host}, "", "", "", grpcPort)
	if err != nil {
		return res, fmt.Errorf("grpc client: %w", err)
	}
	defer client.Close()

	jobs := make(chan int)
	var wg sync.WaitGroup
	start := time.Now()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				id := fmt.Sprintf("scale-agent-%05d", i)
				_, rerr := client.Register(ctx, &proto.AgentInfo{
					AgentID:  id,
					Hostname: fmt.Sprintf("scale-host-%05d", i),
					Segment:  "seg-scale",
					TenantID: tenant,
					Status:   "online",
					OS:       "linux",
					Arch:     "amd64",
				})
				if rerr != nil {
					atomic.AddInt64(&res.failed, 1)
					continue
				}
				atomic.AddInt64(&res.ok, 1)
			}
		}()
	}
	for i := 0; i < n; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	res.elapsed = time.Since(start)
	return res, nil
}

func seedTasks(ctx context.Context, base string, n int, devices int, tenant, user string, workers int) (seedResult, error) {
	var res seedResult
	if n <= 0 {
		return res, nil
	}
	client := &http.Client{Timeout: 10 * time.Second}
	jobs := make(chan int)
	var wg sync.WaitGroup
	start := time.Now()
	// 目标 agent：有注册的 scale agent 就轮询它们；否则退回 demo 预置的 agent-demo-1。
	agentID := func(i int) string {
		if devices <= 0 {
			return "agent-demo-1"
		}
		return fmt.Sprintf("scale-agent-%05d", i%devices)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				body := fmt.Sprintf(`{"agentID":%q,"type":"shell","command":"echo scale-load"}`, agentID(i))
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/tasks", strings.NewReader(body))
				if err != nil {
					atomic.AddInt64(&res.failed, 1)
					continue
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Tenant-ID", tenant)
				req.Header.Set("X-User-Id", user)
				resp, err := client.Do(req)
				if err != nil {
					atomic.AddInt64(&res.failed, 1)
					continue
				}
				_, copyErr := io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if copyErr != nil || resp.StatusCode != http.StatusCreated {
					atomic.AddInt64(&res.failed, 1)
					continue
				}
				atomic.AddInt64(&res.ok, 1)
			}
		}()
	}
	for i := 0; i < n; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	res.elapsed = time.Since(start)
	return res, nil
}

func sampleProc(ctx context.Context, pid int, out **procStat) {
	if pid <= 0 || pid > math.MaxInt32 {
		return
	}
	p, err := process.NewProcess(int32(pid)) // #nosec G115 -- 上方已校验 pid <= MaxInt32
	if err != nil {
		return
	}
	// 首次 CPUPercent 需要基线；忽略首样本（失败也无妨，ticker 里会重试）。
	if _, cerr := p.CPUPercent(); cerr != nil {
		_ = cerr
	}
	st := &procStat{PID: pid}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			if st.Samples > 0 {
				st.AvgCPUPct /= float64(st.Samples)
				st.AvgRSSMB /= float64(st.Samples)
			}
			*out = st
			return
		case <-t.C:
			cpu, cerr := p.CPUPercent()
			mem, merr := p.MemoryInfo()
			if cerr != nil && merr != nil {
				continue
			}
			st.Samples++
			if cerr == nil {
				st.AvgCPUPct += cpu
				if cpu > st.MaxCPUPct {
					st.MaxCPUPct = cpu
				}
			}
			if merr == nil && mem != nil {
				rss := float64(mem.RSS) / (1024 * 1024)
				st.AvgRSSMB += rss
				if rss > st.MaxRSSMB {
					st.MaxRSSMB = rss
				}
			}
		}
	}
}

func runLoad(ctx context.Context, base string, eps []endpoint, vus int, duration, think time.Duration, tenant, user string) (map[string]*epStat, time.Duration) {
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        vus * 2,
			MaxIdleConnsPerHost: vus * 2,
			IdleConnTimeout:     90 * time.Second,
		},
	}
	stats := make(map[string]*epStat, len(eps)+1)
	for _, ep := range eps {
		stats[ep.name] = &epStat{status: map[int]int{}}
	}
	stats["overall"] = &epStat{status: map[int]int{}}

	runCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	start := time.Now()
	// 每个 VU 各自持有本地 epStat（与 loadgen.go 同构：worker 局部统计、结束后 merge），
	// 避免多 goroutine 并发写同一 map（fatal error: concurrent map writes）。
	local := make([]map[string]*epStat, vus)
	var wg sync.WaitGroup
	for v := 0; v < vus; v++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			per := make(map[string]*epStat, len(eps)+1)
			for _, ep := range eps {
				per[ep.name] = &epStat{status: map[int]int{}}
			}
			per["overall"] = &epStat{status: map[int]int{}}
			for runCtx.Err() == nil {
				for _, ep := range eps {
					if runCtx.Err() != nil {
						break
					}
					d, code, netErr := doGet(runCtx, client, base, ep, tenant, user)
					if runCtx.Err() != nil {
						break
					}
					per[ep.name].add(d, code, netErr)
					per["overall"].add(d, code, netErr)
				}
				if think > 0 {
					timer := time.NewTimer(think)
					select {
					case <-runCtx.Done():
						timer.Stop()
						local[idx] = per
						return
					case <-timer.C:
					}
				}
			}
			local[idx] = per
		}(v)
	}
	wg.Wait()
	for _, per := range local {
		for name, src := range per {
			dst := stats[name]
			if dst == nil {
				dst = &epStat{status: map[int]int{}}
				stats[name] = dst
			}
			dst.count += src.count
			dst.errors += src.errors
			dst.durs = append(dst.durs, src.durs...)
			for code, n := range src.status {
				dst.status[code] += n
			}
		}
	}
	return stats, time.Since(start)
}

func doGet(ctx context.Context, client *http.Client, base string, ep endpoint, tenant, user string) (time.Duration, int, bool) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+ep.path, nil)
	if err != nil {
		return 0, 0, true
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	if ep.auth {
		req.Header.Set("X-Tenant-ID", tenant)
		req.Header.Set("X-User-Id", user)
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return time.Since(start), 0, true
	}
	_, copyErr := io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	d := time.Since(start)
	if copyErr != nil {
		return d, resp.StatusCode, true
	}
	return d, resp.StatusCode, false
}

func main() {
	base := flag.String("base", "http://127.0.0.1:18080", "控制面 HTTP base URL")
	grpcHost := flag.String("grpc-host", "127.0.0.1", "控制面 gRPC host（注册通道）")
	grpcPort := flag.Int("grpc-port", 19090, "控制面 gRPC port")
	devices := flag.Int("devices", 0, "经 gRPC Register 注册的模拟 agent 数（0=不造）")
	tasks := flag.Int("tasks", 0, "经 HTTP POST /api/v1/tasks 创建的任务数（0=不造）")
	vus := flag.Int("vus", 20, "HTTP 读面并发 VU 数")
	duration := flag.Duration("duration", 30*time.Second, "HTTP 读面持续时长")
	think := flag.Duration("think", 0, "每个 VU 每轮 sweep(5 端点) 后的停顿；0=不节流（受控制面 tenant-rate-limit 1000rps 约束会 429）")
	tenant := flag.String("tenant", "default", "X-Tenant-ID")
	user := flag.String("user", "u-admin", "X-User-Id（--trust-gateway-headers 模式）")
	pid := flag.Int("pid", 0, "控制面进程 PID（可选：采集 CPU/内存）")
	seedWorkers := flag.Int("seed-workers", 16, "seed 阶段并发")
	outPath := flag.String("out", "", "JSON 结果输出路径（可选）")
	flag.Parse()

	if *vus <= 0 || *duration <= 0 {
		fmt.Fprintln(os.Stderr, "scale: -vus 与 -duration 必须为正")
		os.Exit(2)
	}
	baseURL := strings.TrimRight(*base, "/")
	res := result{
		StartedAt:   time.Now().UTC().Format(time.RFC3339),
		Base:        baseURL,
		GRPCPort:    *grpcPort,
		VUs:         *vus,
		DurationSec: duration.Seconds(),
	}
	res.SeedDevices = *devices
	res.SeedTasks = *tasks

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1) 设备（gRPC Register）。
	if *devices > 0 {
		sr, err := seedDevices(ctx, *grpcHost, *grpcPort, *devices, *tenant, *seedWorkers)
		if err != nil {
			fmt.Fprintf(os.Stderr, "scale: seed devices 失败: %v\n", err)
			os.Exit(1)
		}
		res.DevicesOK = int(sr.ok)
		res.DevicesFailed = int(sr.failed)
		res.RegisterSeconds = sr.elapsed.Seconds()
		fmt.Printf("seed devices: ok=%d failed=%d (%.2fs)\n", sr.ok, sr.failed, sr.elapsed.Seconds())
	}

	// 2) 任务（HTTP 创建）。
	if *tasks > 0 {
		tr, err := seedTasks(ctx, baseURL, *tasks, *devices, *tenant, *user, *seedWorkers)
		if err != nil {
			fmt.Fprintf(os.Stderr, "scale: seed tasks 失败: %v\n", err)
			os.Exit(1)
		}
		res.TasksOK = int(tr.ok)
		res.TasksFailed = int(tr.failed)
		res.TaskSeedSeconds = tr.elapsed.Seconds()
		fmt.Printf("seed tasks: ok=%d failed=%d (%.2fs)\n", tr.ok, tr.failed, tr.elapsed.Seconds())
	}

	// 3) 读面压测。
	eps := []endpoint{
		{name: "healthz", path: "/healthz"},
		{name: "readyz", path: "/readyz"},
		{name: "devices", path: "/api/v1/devices?page=1&pageSize=20", auth: true},
		{name: "tasks", path: "/api/v1/tasks?page=1&pageSize=20", auth: true},
		{name: "agents", path: "/api/v1/agents?page=1&pageSize=20", auth: true},
	}

	var procRes *procStat
	var procWG sync.WaitGroup
	procCtx, procCancel := context.WithCancel(ctx)
	if *pid > 0 {
		procWG.Add(1)
		go func() {
			defer procWG.Done()
			sampleProc(procCtx, *pid, &procRes)
		}()
	}

	stats, elapsed := runLoad(ctx, baseURL, eps, *vus, *duration, *think, *tenant, *user)
	procCancel()
	if *pid > 0 {
		procWG.Wait()
		if procRes != nil {
			res.Proc = procRes
		}
	}

	res.Overall = summarize("overall", stats["overall"], elapsed)
	for _, ep := range eps {
		res.Endpoints = append(res.Endpoints, summarize(ep.name, stats[ep.name], elapsed))
	}
	res.Notes = "单机 controlplane --store=memory --demo --trust-gateway-headers；devices 经 gRPC Register 注册；非生产环境/非 SQL 后端"

	// 文本摘要（便于贴日志/报告）。
	fmt.Printf("\n%-10s %8s %10s %9s %9s %9s %9s\n", "endpoint", "count", "rps", "p50ms", "p95ms", "p99ms", "err")
	for _, s := range append([]epSummary{res.Overall}, res.Endpoints...) {
		fmt.Printf("%-10s %8d %10.1f %9.2f %9.2f %9.2f %8.2f%%\n",
			s.Endpoint, s.Count, s.RPS, s.P50Ms, s.P95Ms, s.P99Ms, s.ErrorRate*100)
	}
	if res.Proc != nil {
		fmt.Printf("controlplane proc: pid=%d cpu avg=%.1f%% max=%.1f%% rss avg=%.1fMB max=%.1fMB (samples=%d)\n",
			res.Proc.PID, res.Proc.AvgCPUPct, res.Proc.MaxCPUPct, res.Proc.AvgRSSMB, res.Proc.MaxRSSMB, res.Proc.Samples)
	}

	if *outPath != "" {
		data, merr := json.MarshalIndent(res, "", "  ")
		if merr != nil {
			fmt.Fprintf(os.Stderr, "scale: marshal json: %v\n", merr)
			os.Exit(1)
		}
		if werr := os.WriteFile(*outPath, data, 0o600); werr != nil {
			fmt.Fprintf(os.Stderr, "scale: write out: %v\n", werr)
			os.Exit(1)
		}
		fmt.Printf("json 结果写入 %s\n", *outPath)
	}
}
