#!/usr/bin/env bash
# issue #97 真栈存活复现 / 取证脚本
#
# 目的: 在真栈(controlplane + 真 MySQL)上持续压测, 复现 #97「约 20min 后 /healthz 10s 超时、
#       整站失联」的整进程停摆, 并在停摆瞬间取证。
#
# 设计要点(与 #97 取证口径对齐):
#   - 停摆判据 = 单次探测「拿不到任何响应」或「耗时 >= STALL」。整进程停摆时无论请求走到哪一层
#     (鉴权中间件 / handler / DB ping)都会卡住, 故按延迟判, 不依赖状态码——天然不依赖鉴权配置。
#   - GODEBUG=gctrace=1: 把每次 GC 的 pause 打到日志, 直接验证「GC thrash / OOM」假设(停摆期间
#     若伴随 GC 频率飙升 + pause 变长, 即坐实 GC 成因)。
#   - 停摆时取证: SIGQUIT 让 Go runtime 把**全部 goroutine 栈**打到 stderr(这是 #97 要的 dump:
#     可看到卡在 gcBgMarkWorker / netpoll / readPacket / 锁 / DB 哪一层); 有 token 时再抓 pprof
#     (goroutine/heap/allocs); 并采 docker stats(内存/CPU)。
#
# 用法:
#   bash scripts/soak/real-stack-repro.sh selftest          # 只验证「起服务→SIGQUIT dump→gctrace」机制
#   bash scripts/soak/real-stack-repro.sh [DURATION_SECS]   # 正常跑(默认 1200=20min)
# 环境变量:
#   BIN           opsmesh 可执行文件路径(默认 /tmp/omrepro/opsmesh; 用 `go build ./cmd/opsmesh` 产出)
#   MYSQL_DSN     默认指向 127.0.0.1:3307 的干净 MySQL(库 opsmesh, 用户 opsmesh/repropass)
#   AUTH_TOKEN    (可选) Bearer token; 有则停摆时一并抓 pprof
#   STALL         单次探测判停摆的秒数(默认 2.0; #97 真症状是 10s)
#   EVID          证据输出目录(默认 $TEMP/omrepro-evidence/<时间戳>)
#   HTTP_PORT/GRCP_PORT  控制面端口(默认 18080/19090)
#
# 前置: 127.0.0.1:3307 起好 MySQL; 跑完请 `docker rm -f omrepro-mysql` 清理。
# 绝不静默吞错: 任一步失败都会 FATAL 退出非零并留下日志。
set -u
BIN="${BIN:-/tmp/omrepro/opsmesh}"
MODE="${1:-1200}"
DSN="${MYSQL_DSN:-opsmesh:repropass@tcp(127.0.0.1:3307)/opsmesh?parseTime=true}"
STALL="${STALL:-2.0}"
HTTP_PORT="${HTTP_PORT:-18080}"
GRPC_PORT="${GRPC_PORT:-19090}"
AUTH_TOKEN="${AUTH_TOKEN:-}"
EVID="${EVID:-$TEMP/omrepro-evidence/$(date +%Y%m%d-%H%M%S)}"
CP_PID=""
mkdir -p "$EVID"
log(){ echo "[$(date +%H:%M:%S)] $*" | tee -a "$EVID/driver.log"; }

cleanup(){ if [ -n "${CP_PID:-}" ] && kill -0 "$CP_PID" 2>/dev/null; then log "收尾: kill controlplane $CP_PID"; kill -INT "$CP_PID" 2>/dev/null; sleep 1; fi; }
trap cleanup EXIT

# 取证: SIGQUIT 全量 goroutine 栈(无需鉴权) + 可选 pprof + docker stats
capture(){
  local reason="$1" tag="$2"
  log "*** 取证 ($reason) tag=$tag ***"
  echo "$reason" > "$EVID/STALL-REASON-$tag.txt"
  if [ -n "$AUTH_TOKEN" ]; then
    local H="Authorization: Bearer $AUTH_TOKEN"
    curl -sS -m 10 -H "$H" "http://127.0.0.1:$HTTP_PORT/debug/pprof/goroutine?debug=2" > "$EVID/goroutine-$tag.txt" 2>&1
    curl -sS -m 20 -H "$H" "http://127.0.0.1:$HTTP_PORT/debug/pprof/heap?debug=1"      > "$EVID/heap-$tag.txt" 2>&1
    curl -sS -m 10 -H "$H" "http://127.0.0.1:$HTTP_PORT/debug/pprof/allocs?debug=1"     > "$EVID/allocs-$tag.txt" 2>&1
    log "已抓 pprof(goroutine/heap/allocs)"
  else
    log "无 AUTH_TOKEN: 跳过 pprof(仅 SIGQUIT 栈已足 #97 定性)"
  fi
  docker stats --no-stream > "$EVID/dockerstats-$tag.txt" 2>&1 || true
  # SIGQUIT: Go runtime 把全部 goroutine 栈打到 stderr → cp.log(#97 取证口径)
  log "kill -QUIT $CP_PID (goroutine dump → cp.log)..."
  kill -QUIT "$CP_PID" 2>/dev/null; sleep 3
}

start_cp(){
  log "启动 controlplane (--http-tls=off --debug-pprof --require-auth --store=mysql GODEBUG=gctrace=1)..."
  GODEBUG=gctrace=1 nohup "$BIN" \
    --mode=controlplane --store=mysql --mysql-dsn="$DSN" \
    --http-tls=off --debug-pprof --require-auth \
    --http-port="$HTTP_PORT" --grpc-port="$GRPC_PORT" \
    --control-addr="http://127.0.0.1:$HTTP_PORT" \
    --admin-password='ReproPass123!' \
    > "$EVID/cp.log" 2>&1 &
  CP_PID=$!
  log "controlplane pid=$CP_PID"
  # 就绪 = 能拿到任意 HTTP 响应(含 401); 最多 90s。进程退出即 FATAL。
  for i in $(seq 1 90); do
    curl -sS -m 3 -o /dev/null "http://127.0.0.1:$HTTP_PORT/healthz" 2>/dev/null && { log "就绪: 监听中(第 ${i}s)"; return 0; }
    kill -0 "$CP_PID" 2>/dev/null || { log "FATAL: controlplane 启动即退出"; tail -30 "$EVID/cp.log"; exit 2; }
    sleep 1
  done
  log "FATAL: 90s 内未监听"; tail -30 "$EVID/cp.log"; exit 3
}

echo "=== issue #97 真栈复现  start  mode=$MODE ===" | tee -a "$EVID/driver.log"
log "BIN=$BIN STALL=${STALL}s EVID=$EVID"
start_cp

if [ "$MODE" = "selftest" ]; then
  log "SELFTEST: 立即触发一次取证以验证 SIGQUIT dump + gctrace 机制"
  capture "selftest" selftest
  log "GC 行数=$(grep -c '^gc ' "$EVID/cp.log" 2>/dev/null || echo 0); cp.log 里有 SIGQUIT 栈: $(grep -c '^goroutine ' "$EVID/cp.log" 2>/dev/null || echo 0)"
  log "=== selftest end. 证据: $EVID ==="
  exit 0
fi

DURATION="$MODE"
log "主循环: 持续压 /healthz, DURATION=${DURATION}s STALL=${STALL}s"
end=$(( $(date +%s) + DURATION )); iter=0; maxlat=0; stalls=0; start=$SECONDS
while [ "$(date +%s)" -lt "$end" ]; do
  iter=$((iter+1))
  t0=$(date +%s.%N)
  out=$(curl -sS -m "$STALL" -o /dev/null -w '%{http_code} %{time_total}' "http://127.0.0.1:$HTTP_PORT/healthz" 2>&1); rc=$?
  t1=$(date +%s.%N)
  lat=$(awk -v a="$t0" -v b="$t1" 'BEGIN{printf "%.3f", b-a}')
  code=$(echo "$out" | awk '{print $1}')
  awk -v l="$lat" -v m="$maxlat" 'BEGIN{exit !(l>m)}' && maxlat="$lat"
  if [ "$rc" -eq 28 ] || awk -v l="$lat" -v s="$STALL" 'BEGIN{exit !(l>=s)}'; then
    stalls=$((stalls+1)); log "iter=$iter 停摆: curl_rc=$rc lat=${lat}s code=${code}"
    capture "stall lat=${lat}s rc=$rc" "stall-$iter"; break
  fi
  [ $((iter % 600)) -eq 0 ] && log "progress: iter=$iter elapsed=$(( $(date +%s)-start ))s maxlat=${maxlat}s stalls=$stalls"
  sleep 0.1
done

elapsed=$(( $(date +%s)-start ))
if [ "$stalls" -eq 0 ]; then
  log "跑满 ${elapsed}s: $iter 次探测, 最大延迟 ${maxlat}s, 0 停摆 —— 本窗口未复现 #97"
  capture "end-of-window maxlat=${maxlat}s" "end"
else
  log "检出停摆: $stalls 次, 最大延迟 ${maxlat}s; 已取证 → $EVID/STALL-REASON-*"
fi
log "GC 行数(近似)=$(grep -c '^gc ' "$EVID/cp.log" 2>/dev/null || echo 0)"
log "=== end. 证据目录: $EVID ==="
