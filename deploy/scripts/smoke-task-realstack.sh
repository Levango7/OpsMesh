#!/usr/bin/env bash
# smoke-task-realstack.sh — TD-60 task 域 **真栈** Go/No-Go 证据（MySQL 8 + Redis 7）。
#
# 与 smoke-task-cutover.sh（memory 后端机制面）互补，本脚本验证履约排期 P1/P3/P4 的真实依赖面：
#   ① 真栈：MySQL 8 容器 + Redis 7 容器；task-svc TASK_SVC_STORE_TYPE=sql + 默认 mysql 选主
#      （TASK_SVC_LEADER_MODE=mysql，MySQLLeaseOps 自建 task_svc_leader_lease）；
#      controlplane --store mysql --mysql-dsn ... --redis-addr ... --session-store redis://127.0.0.1:16379
#      （启动自动迁移 46 个 migration（当前实测）；仅 --redis-addr 只覆盖 SSE 扇出，--session-store 才让会话/黑名单/限流走 Redis）;
#   ② leader=1：task-svc 日志「选主=mysql」+ MySQL task_svc_leader_lease 行（holder=go-nogo-1 且未过期）
#      + controlplane 日志「Task leader 客户端初始化成功」+ /metrics opsmesh_leader_status 1;
#   ③ 真栈任务流：controlplane 根路由（总闸开启）建任务 201 → task-svc 侧 200 → 重启 task-svc
#      后仍可取回（MySQL 持久化）→ 重启 controlplane 后仍可读（真栈持久化）;
#   ④ 回退计时（P4）：
#        - 增量开关热切（运行期 POST /api/v1/admin/service-routing/task-owning {"ownsNewTasks":false}，免重启）：
#          断言 toggle 200 + service-routing ownsNewTasks=false，记录耗时（应 ms 级）；注：D-1 ①
#          （2026-12-26）后代理模式下根路由/批量/灰度都走 task-svc，单关增量开关不撤流量；
#        - 硬回退（TASK_SVC_PROXY_ENABLED=false 切回本地，需重启）：根路由建任务恢复本地 201，记录耗时。
#
# 用法：bash deploy/scripts/smoke-task-realstack.sh   （约 2-4 分钟；需 docker、go、curl）
#   环境变量：SKIP_BUILD=1 复用 /tmp/opsmesh-task-cutover-smoke/task-smoke-{cp,ts}.exe（省编译）
# 端口：CP 19780/19781/19782；task-svc 19790/19791；MySQL 13306；Redis 16379
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="${TMPDIR:-/tmp}/opsmesh-task-realstack-smoke"
EXE=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) EXE=".exe";; esac
CPBIN="$OUT/task-realstack-cp$EXE"
TSBIN="$OUT/task-realstack-ts$EXE"
CP=http://127.0.0.1:19780
TS=http://127.0.0.1:19790
METRICS=http://127.0.0.1:19782/metrics
SECRET="smoke-shared-hmac-secret-realstack-0123456789"
MYSQL_NAME="opsmesh-realstack-mysql"
REDIS_NAME="opsmesh-realstack-redis"
DSN="opsmesh:opsmesh@tcp(127.0.0.1:13306)/opsmesh?parseTime=true"
LEASE="task-svc-go-nogo"
HOLDER="go-nogo-1"
PASS=0; FAIL=0
ok(){ echo "  [PASS] $1"; PASS=$((PASS+1)); }
no(){ echo "  [FAIL] $1"; FAIL=$((FAIL+1)); }
mkdir -p "$OUT"; rm -f "$OUT"/*.log 2>/dev/null

kill_pid(){
  if command -v taskkill >/dev/null 2>&1; then
    MSYS_NO_PATHCONV=1 taskkill /PID "$1" /F >/dev/null 2>&1 || true
  else
    kill "$1" >/dev/null 2>&1 || true
  fi
}
purge(){
  [ -n "${CP_PID:-}" ] && kill_pid "$CP_PID"
  [ -n "${TS_PID:-}" ] && kill_pid "$TS_PID"
  [ -n "${AG_PID:-}" ] && kill_pid "$AG_PID"
  if command -v taskkill >/dev/null 2>&1; then
    MSYS_NO_PATHCONV=1 taskkill /IM "task-realstack-cp$EXE" /F >/dev/null 2>&1 || true
    MSYS_NO_PATHCONV=1 taskkill /IM "task-realstack-ts$EXE" /F >/dev/null 2>&1 || true
    MSYS_NO_PATHCONV=1 taskkill /IM "task-realstack-agent$EXE" /F >/dev/null 2>&1 || true
  else
    pkill -f "task-realstack-cp$EXE" >/dev/null 2>&1 || true
    pkill -f "task-realstack-ts$EXE" >/dev/null 2>&1 || true
    pkill -f "task-realstack-agent$EXE" >/dev/null 2>&1 || true
  fi
  docker rm -f "$MYSQL_NAME" "$REDIS_NAME" >/dev/null 2>&1 || true
}
trap purge EXIT

wait_cp_up(){
  local n=0 code
  while [ "$n" -lt "${1:-40}" ]; do
    code=$(curl -s -o /dev/null -w "%{http_code}" --max-time 2 "$CP/api/v1/tasks" 2>/dev/null || true)
    if [ "$code" != "000" ] && [ -n "$code" ]; then return 0; fi
    sleep 1; n=$((n + 1))
  done
  return 1
}
wait_ts_up(){
  local n=0 code
  while [ "$n" -lt "${1:-20}" ]; do
    code=$(curl -s -o /dev/null -w "%{http_code}" --max-time 2 "$TS/health" 2>/dev/null || true)
    if [ "$code" = "200" ]; then return 0; fi
    sleep 1; n=$((n + 1))
  done
  return 1
}
local_post(){ curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' \
  -H 'X-Tenant-ID: default' -H 'X-User-Id: u-admin' -X POST "$CP$1" -d "$2"; }

echo "== 构建 / 复用二进制 =="
if [ "${SKIP_BUILD:-0}" = "1" ] && [ -f "${TMPDIR:-/tmp}/opsmesh-task-cutover-smoke/task-smoke-cp$EXE" ] && [ -f "${TMPDIR:-/tmp}/opsmesh-task-cutover-smoke/task-smoke-ts$EXE" ]; then
  cp "${TMPDIR:-/tmp}/opsmesh-task-cutover-smoke/task-smoke-cp$EXE" "$CPBIN"
  cp "${TMPDIR:-/tmp}/opsmesh-task-cutover-smoke/task-smoke-ts$EXE" "$TSBIN"
  echo "  (SKIP_BUILD=1 复用已编译的 cp/ts 二进制)"
else
  (cd "$ROOT" && go build -o "$CPBIN" ./cmd/opsmesh) || { echo "build cp failed"; exit 1; }
  (cd "$ROOT/services/task-svc" && go build -o "$TSBIN" ./cmd/task-svc) || { echo "build task-svc failed"; exit 1; }
fi

echo "== 0. 清理并起 MySQL 8 + Redis 7 容器 =="
purge; sleep 1
docker run -d --name "$MYSQL_NAME" -p 13306:3306 \
  -e MYSQL_ROOT_PASSWORD=rootpass -e MYSQL_DATABASE=opsmesh -e MYSQL_USER=opsmesh -e MYSQL_PASSWORD=opsmesh \
  mysql:8 >/dev/null || { echo "mysql container start failed"; exit 1; }
docker run -d --name "$REDIS_NAME" -p 16379:6379 redis:7-alpine >/dev/null || { echo "redis container start failed"; exit 1; }
n=0; MYOK=0
while [ "$n" -lt 60 ]; do
  if docker exec "$MYSQL_NAME" mysql -uroot -prootpass -N -B -e 'SELECT 1' >/dev/null 2>&1; then MYOK=1; break; fi
  sleep 1; n=$((n + 1))
done
if [ "$MYOK" = "1" ]; then ok "MySQL 8 容器就绪（13306）"; else no "MySQL 未就绪"; docker logs "$MYSQL_NAME" 2>&1 | tail -5; exit 2; fi
RP=$(docker exec "$REDIS_NAME" redis-cli ping 2>/dev/null | tr -d '\r')
if [ "$RP" = "PONG" ]; then ok "Redis 7 容器就绪（16379）"; else no "Redis 未就绪（$RP）"; exit 2; fi

echo "== 1. 起 task-svc（sql/mysql + MySQL LeaseOps 选主）=="
TASK_SVC_HTTP_PORT=19790 TASK_SVC_GRPC_PORT=19791 \
  TASK_SVC_STORE_TYPE=sql TASK_SVC_DSN="$DSN" \
  TASK_SVC_LEADER_MODE=mysql TASK_SVC_LEADER_LEASE="$LEASE" TASK_SVC_LEADER_HOLDER="$HOLDER" TASK_SVC_LEADER_TTL=15s \
  TASK_SVC_JWT_SECRET="$SECRET" TASK_SVC_HTTP_GATEWAY_ENABLED=true \
  "$TSBIN" > "$OUT/tasksvc.log" 2>&1 &
TS_PID=$!
wait_ts_up 25 || { no "task-svc 未就绪"; tail -10 "$OUT/tasksvc.log"; exit 2; }
if grep -q '选主=mysql' "$OUT/tasksvc.log"; then ok "task-svc 启用 MySQL 真选主（选主=mysql）"; else no "task-svc 日志未见 选主=mysql"; fi
LEASE_ROW=""; n=0
while [ "$n" -lt 15 ]; do
  LEASE_ROW=$(docker exec "$MYSQL_NAME" mysql -uopsmesh -popsmesh -N -B opsmesh -e \
    "SELECT holder_identity, (lease_until > NOW(3)) FROM task_svc_leader_lease WHERE lease_name='$LEASE';" 2>/dev/null | tr -d '\r' | head -1)
  [ "$LEASE_ROW" = "$HOLDER	1" ] && break
  sleep 1; n=$((n + 1))
done
if [ "$LEASE_ROW" = "$HOLDER	1" ]; then ok "MySQL task_svc_leader_lease 有有效租约：$HOLDER"; else no "leader 租约行不符（got [$LEASE_ROW]，want [$HOLDER<tab>1]）"; fi

echo "== 2. 起 controlplane（--store mysql + --redis-addr）=="
start_cp(){
  OPSMESH_JWT_SECRET="$SECRET" OPSMESH_HTTP_TLS=off TASK_SVC_URL="$TS" OPSMESH_TASK_SVC_GRPC_ADDR=127.0.0.1:19791 \
  TASK_SVC_PROXY_ENABLED="${1:-true}" TASK_SVC_OWNS_NEW_TASKS="${2:-true}" OPSMESH_SERVICE_PROXY="" \
  "$CPBIN" --http-port 19780 --grpc-port 19781 --metrics-port 19782 \
    --store mysql --mysql-dsn "$DSN" --redis-addr 127.0.0.1:16379 \
    --session-store redis://127.0.0.1:16379 \
    --demo=true --allow-insecure-store --trust-gateway-headers >> "$OUT/cp.log" 2>&1 &
  CP_PID=$!
}
purge_cp(){
  [ -n "${CP_PID:-}" ] && kill_pid "$CP_PID"
  if command -v taskkill >/dev/null 2>&1; then
    MSYS_NO_PATHCONV=1 taskkill /IM "task-realstack-cp$EXE" /F >/dev/null 2>&1 || true
  else
    pkill -f "task-realstack-cp$EXE" >/dev/null 2>&1 || true
  fi
}
start_cp true true
wait_cp_up 45 || { no "controlplane 未就绪（mysql 迁移可能失败）"; tail -15 "$OUT/cp.log"; exit 2; }
ok "controlplane --store mysql 就绪（migration 完成）"
if grep -q '会话状态后端=redis' "$OUT/cp.log"; then ok "controlplane 会话后端=Redis（--session-store 生效）"; else no "controlplane 会话状态后端未走 Redis"; fi
if grep -q 'Task leader 客户端初始化成功' "$OUT/cp.log"; then ok "controlplane 已连上 task-svc LeaderElectorService（日志确认）"; else no "controlplane 日志未见 Task leader 客户端初始化成功"; fi
LS=""; n=0
while [ "$n" -lt 25 ]; do
  LS=$(curl -s --max-time 2 "$METRICS" 2>/dev/null | grep -E '^opsmesh_leader_status ' | tail -1 | awk '{print $2}' | tr -d '\r')
  [ "$LS" = "1" ] && break
  sleep 1; n=$((n + 1))
done
if [ "$LS" = "1" ]; then ok "controlplane /metrics opsmesh_leader_status=1（经 task-svc 选主）"; else no "opsmesh_leader_status 未变为 1（got [$LS]）"; fi

# 真 agent 注册进 controlplane 的 MySQL store（mysql 模式下 --demo 不种 agent-demo-1；
# 硬回退的本地建任务校验 agent 存在，用真注册的 agent 才有 201）。
AGBIN="$OUT/task-realstack-agent$EXE"
cp "$CPBIN" "$AGBIN"
AGDIR="$OUT/agent"; rm -rf "$AGDIR"; mkdir -p "$AGDIR"
"$AGBIN" --mode=agent --control-addrs="127.0.0.1:19781" --data-dir "$AGDIR" --addr 127.0.0.1 > "$OUT/agent.log" 2>&1 &
AG_PID=$!
AG_ID=""; n=0
while [ "$n" -lt 15 ]; do
  if [ -f "$AGDIR/agent.id" ]; then AG_ID=$(cat "$AGDIR/agent.id"); [ -n "$AG_ID" ] && break; fi
  sleep 1; n=$((n + 1))
done
n=0
while [ "$n" -lt 10 ] && [ -n "$AG_ID" ]; do
  # 同 smoke-task-cutover.sh：pipefail 下 grep -q 命中即退，curl 可能仍在校验和/尾块上被 SIGPIPE 打成 141。
  AG_LIST=$(curl -s -H 'X-Tenant-ID: default' "$CP/api/v1/agents" 2>/dev/null)
  grep -q "$AG_ID" <<<"$AG_LIST" && break
  sleep 1; n=$((n + 1))
done
if [ -n "$AG_ID" ]; then ok "真 agent 注册进 MySQL store（$AG_ID）"; else no "agent 未生成/注册（agent.id 空）"; tail -5 "$OUT/agent.log"; fi

echo "== 3. 真栈任务流 + 重启持久化 =="
B=$(curl -s -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -X POST "$CP/api/v1/tasks" \
  -d '{"agentID":"agent-demo-1","type":"shell","command":"echo realstack-ok"}')
TID=$(grep -o '"taskID":"[^"]*"' <<<"$B" | head -1 | cut -d'"' -f4)
if [ -n "$TID" ]; then ok "真栈建任务成功（taskID=$TID；落 task-svc MySQL）"; else no "真栈建任务失败：$B"; fi
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' "$TS/api/v1/tasks/$TID")
if [ "$c" = "200" ]; then ok "task-svc 侧可取回任务（200）"; else no "task-svc 取回应 200，实得 $c"; fi
# 重启 task-svc：任务应仍在（MySQL 持久化，非内存）
kill_pid "$TS_PID" 2>/dev/null || true; sleep 1
TASK_SVC_HTTP_PORT=19790 TASK_SVC_GRPC_PORT=19791 \
  TASK_SVC_STORE_TYPE=sql TASK_SVC_DSN="$DSN" \
  TASK_SVC_LEADER_MODE=mysql TASK_SVC_LEADER_LEASE="$LEASE" TASK_SVC_LEADER_HOLDER="$HOLDER" TASK_SVC_LEADER_TTL=15s \
  TASK_SVC_JWT_SECRET="$SECRET" TASK_SVC_HTTP_GATEWAY_ENABLED=true \
  "$TSBIN" > "$OUT/tasksvc2.log" 2>&1 &
TS_PID=$!
wait_ts_up 25 || { no "task-svc 重启后未就绪"; tail -8 "$OUT/tasksvc2.log"; }
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' "$TS/api/v1/tasks/$TID")
if [ "$c" = "200" ]; then ok "task-svc 重启后任务仍可取回（MySQL 持久化 200）"; else no "task-svc 重启后取回应 200，实得 $c"; fi
# 重启 controlplane：仍应可经根路由读到（真栈持久化 + 重新初始化 gRPC 客户端）
purge_cp; sleep 1; start_cp true true; wait_cp_up 45 || true
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' "$CP/api/v1/tasks/$TID")
if [ "$c" = "200" ]; then ok "controlplane 重启后经根路由仍可读任务（200）"; else no "controlplane 重启后读任务应 200，实得 $c"; fi

echo "== 4. 回退计时（P4）=="
# 4a 软回退热切（运行期切换，不重启）：POST task-owning ownsNewTasks=false → Router 读 env 立即生效。
# 实测口径（D-1 ① 2026-12-26 后）：代理模式下根路由/批量/灰度均经 taskSvcProxied 代理落到
# task-svc，增量开关热切只改 env 与 service-routing 状态（本地 handler 归属闸门随之解除），
# 不再撤回代理流量——批量入口 toggle 前后都是代理 201，不能拿它当「恢复本地」的证据。
# 故此处断言 toggle 200 + service-routing 的 ownsNewTasks 翻为 false；要撤流量走 4b 硬回退。
T0=$(date +%s%3N 2>/dev/null || date +%s000)
TOG=$(curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' \
  -X POST "$CP/api/v1/admin/service-routing/task-owning" -d '{"ownsNewTasks":false}')
OWN=$(curl -s -H 'X-Tenant-ID: default' "$CP/api/v1/admin/service-routing" | grep -o '"ownsNewTasks":[a-z]*' | head -1)
T1=$(date +%s%3N 2>/dev/null || date +%s000)
SOFT_MS=$((T1 - T0))
if [ "$TOG" = "200" ] && [ "$OWN" = '"ownsNewTasks":false' ]; then ok "软回退热切（免重启）toggle=200 + service-routing ownsNewTasks=false（耗时 ${SOFT_MS}ms；注：D-1 ① 后代理模式不撤流量，撤流量见 4b 硬回退）"; else no "软回退热切失败（toggle=$TOG，ownsNewTasks=$OWN）"; fi
# 4b 硬回退：关闭总闸 TASK_SVC_PROXY_ENABLED=false → 根路由单建恢复本地 201。
purge_cp; sleep 1
T0=$(date +%s%3N 2>/dev/null || date +%s000)
start_cp false false
n=0; HC="000"; HBODY=""
while [ "$n" -lt 40 ]; do
  HRESP=$(curl -s -w '\n%{http_code}' -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -H 'X-User-Id: u-admin' \
    -X POST "$CP/api/v1/tasks" -d "{\"agentID\":\"$AG_ID\",\"type\":\"shell\",\"command\":\"uname -a\"}")
  HC="${HRESP##*$'\n'}"; HBODY="${HRESP%$'\n'*}"
  [ "$HC" = "201" ] && break
  sleep 0.5; n=$((n + 1))
done
T1=$(date +%s%3N 2>/dev/null || date +%s000)
HARD_MS=$((T1 - T0))
if [ "$HC" = "201" ]; then ok "硬回退（切回本地）根路由单建恢复本地 201（耗时 ${HARD_MS}ms，含进程重启）"; else no "硬回退根路由单建应 201，实得 $HC body=$HBODY"; fi
echo "  回退耗时记录：软回退=${SOFT_MS}ms（运行期热切免重启）  硬回退=${HARD_MS}ms（含控制面重启与 mysql store 初始化）"

echo
echo "==================================================="
echo "  task 真栈 Go/No-Go 冒烟：PASS=$PASS  FAIL=$FAIL"
echo "==================================================="
[ "$FAIL" -eq 0 ]
