#!/usr/bin/env bash
# smoke-task-cutover.sh — TD-60 task 域切流的**真进程冒烟**（runbook 的机制面证据）。
#
# 起两个真实二进制（控制面 --demo + task-svc，均为 memory 后端），在真链路上验证
# task 域的「整域开关（D）」与「增量开关（TASK_SVC_OWNS_NEW_TASKS）」的联合语义：
#
#   ① 基线（全默认）：两侧都能建任务——这正是切流要消掉的双写形态；
#   ② 增量开关打开：单建经根路由代理落到 task-svc（201）；批量下发/批量执行/灰度创建
#      同样经代理落到 task-svc（D-1 ①，2026-12-26 起纳入同一判据），不再有归属闸门 409；
#      而**读**（GET /api/v1/tasks）不受影响；
#   ③ 代理面：/api/v1/task-svc/tasks 经聚合层落到 task-svc（201），
#      且 /api/v1/admin/service-routing 如实报告 task 域的转发状态；
#   ④ 域停用（OPSMESH_SERVICE_PROXY=task）：停用列表只停 /api/v1/task-svc/* 别名
#      （404），不停主代理（任务根路由/批量/灰度仍经 taskSvcProxied 代理落到 task-svc）；
#      两个开关都打开时建任务入口仍 201、**不得** 409——否则单体"读得到任务、建不了任务"，
#      前端没有任何一条路可走（自伤式停摆）；
#   ⑤ 回退：增量开关关回 false 后本地建任务立即恢复（**无需重启**——判据读 env 在请求时）。
#   ⑥ P8/R2 agent gRPC E2E：真 agent 二进制（--mode=agent --task-svc-grpc-addr 指 task-svc gRPC）
#      领取并完成 shell 任务（task-svc 侧 status=done）；负向断言控制面本地 store 无此任务
#      （任务权威在 task-svc；控制面 --task-svc-agent-rpc 适配层同时开启，供旧 agent 经控制面转发）。
#
# 与 auth 域冒烟的差别（写清楚，避免照搬）：task 域**没有名册**——名册的键是用户名，
# 而"任务归谁"是**新任务**的全局决策（存量任务在某一侧的 tasks 表里，没有按请求路由的键）。
# 故 task 域切流 = 整域开关 + 增量开关；不存在 cutover-migrate/cutover-unroute 这类搬号 job。
#
# 判据（见输出逐条 PASS/FAIL）。**未接入 CI**（需两个空闲端口、起两个进程）；
# 切流批次执行前建议本地复跑一次。
#
# 用法：bash deploy/scripts/smoke-task-cutover.sh        （约 1 分钟；需 go 工具链与 curl）
# 端口：控制面 19680/19681/19682，task-svc 19690/19691（刻意避开本机 dev 栈与 auth 冒烟的端口）。
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="${TMPDIR:-/tmp}/opsmesh-task-cutover-smoke"
EXE=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) EXE=".exe";; esac
CPBIN="$OUT/task-smoke-cp$EXE"
TSBIN="$OUT/task-smoke-ts$EXE"
mkdir -p "$OUT"; rm -f "$OUT"/*.log 2>/dev/null
SECRET="smoke-shared-hmac-secret-task-0123456789"
CP=http://127.0.0.1:19680
TS=http://127.0.0.1:19690
PASS=0; FAIL=0
ok(){ echo "  [PASS] $1"; PASS=$((PASS+1)); }
no(){ echo "  [FAIL] $1"; FAIL=$((FAIL+1)); }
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
    MSYS_NO_PATHCONV=1 taskkill /IM "task-smoke-cp$EXE" /F >/dev/null 2>&1 || true
    MSYS_NO_PATHCONV=1 taskkill /IM "task-smoke-ts$EXE" /F >/dev/null 2>&1 || true
    MSYS_NO_PATHCONV=1 taskkill /IM "task-smoke-agent$EXE" /F >/dev/null 2>&1 || true
  else
    pkill -f "task-smoke-cp$EXE" >/dev/null 2>&1 || true
    pkill -f "task-smoke-ts$EXE" >/dev/null 2>&1 || true
    pkill -f "task-smoke-agent$EXE" >/dev/null 2>&1 || true
  fi
}
# purge_cp 只杀控制面——task-svc 全程存活（第 3/4/5 节只重启控制面翻转开关，
# 若连 task-svc 一起杀，控制面 gRPC 客户端 dial 打空留存根，根路由代理
# 的单建/读都会退化成存根行为，冒烟即失去"真进程"意义）。
purge_cp(){
  [ -n "${CP_PID:-}" ] && kill_pid "$CP_PID"
  if command -v taskkill >/dev/null 2>&1; then
    MSYS_NO_PATHCONV=1 taskkill /IM "task-smoke-cp$EXE" /F >/dev/null 2>&1 || true
  else
    pkill -f "task-smoke-cp$EXE" >/dev/null 2>&1 || true
  fi
}
trap purge EXIT

# wait_cp_up 等控制面应答（401 = 网关在听）。
wait_cp_up(){
  local n=0 code
  while [ "$n" -lt "${1:-20}" ]; do
    code=$(curl -s -o /dev/null -w "%{http_code}" --max-time 2 "$CP/api/v1/tasks" 2>/dev/null || true)
    if [ "$code" != "000" ] && [ -n "$code" ]; then return 0; fi
    sleep 1; n=$((n + 1))
  done
  return 1
}

echo "== 构建（控制面 + task-svc）=="
(cd "$ROOT" && go build -o "$CPBIN" ./cmd/opsmesh) || { echo "build cp failed"; exit 1; }
(cd "$ROOT/services/task-svc" && go build -o "$TSBIN" ./cmd/task-svc) || { echo "build task-svc failed"; exit 1; }

echo "== 0.0 清理残留进程 =="
purge; sleep 1

echo "== 起 task-svc（$TS）=="
TASK_SVC_HTTP_PORT=19690 TASK_SVC_GRPC_PORT=19691 TASK_SVC_STORE_TYPE=memory \
  TASK_SVC_JWT_SECRET="$SECRET" TASK_SVC_HTTP_GATEWAY_ENABLED=true \
  TASK_SVC_LEADER_MODE=stub "$TSBIN" > "$OUT/tasksvc.log" 2>&1 &
TS_PID=$!
sleep 2

echo "== 起控制面（$CP，--demo 播种 agent-demo-*）=="
# TASK_SVC_URL 指到本机 task-svc；OPSMESH_SERVICE_PROXY 默认空=全部转发。
# 增量开关先关（基线），第 2 节再开——判据读 env 在**请求时**，故无需重启即可翻转。
start_cp(){
  OPSMESH_JWT_SECRET="$SECRET" OPSMESH_HTTP_TLS=off TASK_SVC_URL="$TS" OPSMESH_TASK_SVC_GRPC_ADDR=127.0.0.1:19691 \
  TASK_SVC_PROXY_ENABLED=false TASK_SVC_OWNS_NEW_TASKS=false OPSMESH_SERVICE_PROXY="${1:-}" \
  OPSMESH_TASK_SVC_AGENT_RPC="${2:-false}" \
  "$CPBIN" --http-port 19680 --grpc-port 19681 --metrics-port 19682 \
    --store memory --demo=true --trust-gateway-headers >> "$OUT/cp.log" 2>&1 &
  CP_PID=$!
}
start_cp ""
wait_cp_up 25 || true

# create_local 打控制面本地建任务入口，打印状态码（-w）。
local_create(){ curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' \
  -H 'X-Tenant-ID: default' -H 'X-User-Id: u-admin' -X POST "$CP$1" -d "$2"; }
# create_ts 直接打 task-svc 的 HTTP 网关。
ts_create(){ curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' \
  -H 'X-Tenant-ID: default' -X POST "$TS/api/v1/tasks" -d "$1"; }
# ts_get 直读 task-svc 侧任务详情（归属验证用）。
ts_get(){ curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' "$TS/api/v1/tasks/$1"; }

echo "== 0. 双进程在听 =="
c=$(curl -s -o /dev/null -w '%{http_code}' "$TS/health")
if [ "$c" = "200" ]; then ok "task-svc 健康检查 200"; else no "task-svc 未就绪（$c）"; tail -5 "$OUT/tasksvc.log"; exit 2; fi
c=$(curl -s -o /dev/null -w '%{http_code}' "$CP/api/v1/tasks")
if [ "$c" != "000" ] && [ -n "$c" ]; then ok "控制面在听（任务列表 HTTP $c）"; else no "控制面未就绪"; tail -8 "$OUT/cp.log"; exit 2; fi

echo "== 1. 基线（全开关关）：两侧都能建任务 =="
c=$(local_create /api/v1/tasks '{"agentID":"agent-demo-1","type":"shell","command":"uname -a"}')
if [ "$c" = "201" ]; then ok "控制面本地建任务 201（基线）"; else no "基线本地建任务应 201，实得 $c"; fi
c=$(ts_create '{"agentID":"agent-demo-1","type":"shell","command":"uname -a"}')
if [ "$c" = "201" ]; then ok "task-svc 建任务 201（基线；双写形态成立）"; else no "基线 task-svc 建任务应 201，实得 $c"; fi

echo "== 2. 代理面：/api/v1/task-svc/tasks 经聚合层落到 task-svc =="
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' \
  -X POST "$CP/api/v1/task-svc/tasks" -d '{"agentID":"agent-demo-1","type":"shell","command":"uname -a"}')
if [ "$c" = "201" ]; then ok "代理前缀 /api/v1/task-svc/tasks 落到 task-svc（201）"; else no "代理前缀应 201，实得 $c"; fi
J=$(curl -s -H 'X-Tenant-ID: default' "$CP/api/v1/admin/service-routing")
if grep -q '"domain":"task"' <<<"$J"; then ok "service-routing 报告 task 域状态"; else no "service-routing 缺失 task 域"; fi

echo "== 3. 增量开关打开：单建与批量/灰度入口都经代理落到 task-svc（D-1 ①），读走代理 =="
# 判据读 env 在**请求时**，但已在运行的控制面进程不会继承脚本后来导出的变量——
# 故这里用重启把两个开关真正注入进程（生产上改 .env 后重启同理）。
# 设计语义（registerTaskRoutes + registerBatchCanaryRoutes）：总闸
# TASK_SVC_PROXY_ENABLED=true 时根路由 /api/v1/tasks 与批量/灰度路由
# （batch、batch-exec、canary——D-1 ① 2026-12-26 起纳入同一判据）一并注册为
# 代理 handler，经 task-svc HTTP 网关落到 task-svc；控制面代理层负责
# device→agent 解析与响应 deviceID 回映（task-svc 网关把 deviceIDs 元素直接当
# AgentId，agent 领取用 agentID）。故单建与批量/灰度都 201 落到 task-svc、
# 不再命中归属闸门 409；读路径（GET /api/v1/tasks）同样经根路由代理读 task-svc。
# 四入口共同守住"新任务不落在控制面本地 store"的不变式。
purge_cp; sleep 1
OPSMESH_JWT_SECRET="$SECRET" OPSMESH_HTTP_TLS=off TASK_SVC_URL="$TS" OPSMESH_TASK_SVC_GRPC_ADDR=127.0.0.1:19691 \
  TASK_SVC_PROXY_ENABLED=true TASK_SVC_OWNS_NEW_TASKS=true OPSMESH_SERVICE_PROXY="" \
  "$CPBIN" --http-port 19680 --grpc-port 19681 --metrics-port 19682 \
    --store memory --demo=true --trust-gateway-headers >> "$OUT/cp.log" 2>&1 &
CP_PID=$!
wait_cp_up 25 || true
c=$(local_create /api/v1/tasks '{"agentID":"agent-demo-1","type":"shell","command":"uname -a"}')
if [ "$c" = "201" ]; then ok "单建入口经根路由代理落到 task-svc（201，新任务归对侧持有）"; else no "单建入口应 201（代理），实得 $c"; fi
# 归属验证：直读 task-svc 侧取回刚建任务，确认它确实在对侧（而非控制面本地 store）
B=$(curl -s -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -X POST "$CP/api/v1/tasks" \
  -d '{"agentID":"agent-demo-1","type":"shell","command":"uname -a"}')
TID=$(grep -o '"taskID":"[^"]*"' <<<"$B" | head -1 | cut -d'"' -f4)
if [ -n "$TID" ] && [ "$(ts_get "$TID")" = "200" ]; then ok "task-svc 侧可取回 $TID（归属对侧确认）"; else no "归属验证失败：taskID=$TID ts_get=$(ts_get "$TID")"; fi
# 批量下发 /api/v1/tasks/batch：targets 是 agentID 列表（代理层解析后转 task-svc）。
B=$(curl -s -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -X POST "$CP/api/v1/tasks/batch" \
  -d '{"targets":["agent-demo-1"],"type":"shell","command":"uname -a"}')
c=$(local_create /api/v1/tasks/batch '{"targets":["agent-demo-1"],"type":"shell","command":"uname -a"}')
if [ "$c" = "201" ] && grep -q '"created":\[".' <<<"$B"; then ok "批量下发经代理落到 task-svc（201，created 非空）"; else no "批量下发应 201 且 created 非空，实得 $c：$B"; fi
# 批量执行 /api/v1/tasks/batch-exec：deviceIDs 由代理层解析为 agentID 再送 task-svc，响应回映原 deviceID。
B=$(curl -s -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -X POST "$CP/api/v1/tasks/batch-exec" \
  -d '{"deviceIDs":["dev-demo-01"],"taskType":"shell","command":"uname -a"}')
c=$(local_create /api/v1/tasks/batch-exec '{"deviceIDs":["dev-demo-01"],"taskType":"shell","command":"uname -a"}')
if [ "$c" = "201" ] && grep -q '"batchID":' <<<"$B" && grep -q '"deviceID":"dev-demo-01"' <<<"$B"; then ok "批量执行经代理落到 task-svc（201，batchID + deviceID 回映）"; else no "批量执行应 201 且回映 deviceID，实得 $c：$B"; fi
# 灰度创建 /api/v1/tasks/canary：需 strategy ∈ percentage/group/label（代理与本地校验同口径）。
B=$(curl -s -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -X POST "$CP/api/v1/tasks/canary" \
  -d '{"deviceIDs":["dev-demo-01"],"taskType":"shell","command":"uname -a","strategy":"percentage","percentage":50}')
c=$(local_create /api/v1/tasks/canary '{"deviceIDs":["dev-demo-01"],"taskType":"shell","command":"uname -a","strategy":"percentage","percentage":50}')
if [ "$c" = "201" ] && grep -q '"canaryID":' <<<"$B" && grep -q '"deviceIDs":\["dev-demo-01"\]' <<<"$B"; then ok "灰度创建经代理落到 task-svc（201，canaryID + deviceIDs 回映）"; else no "灰度创建应 201 且回映 deviceIDs，实得 $c：$B"; fi
# 代理校验与本地同口径：canary 缺 strategy → 400。
c=$(local_create /api/v1/tasks/canary '{"deviceIDs":["dev-demo-01"],"command":"uname -a"}')
if [ "$c" = "400" ]; then ok "灰度创建缺 strategy 被拒 400（代理校验与本地同口径）"; else no "灰度创建缺 strategy 应 400，实得 $c"; fi
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' "$CP/api/v1/tasks")
if [ "$c" = "200" ]; then ok "读路径不受归属闸门拦截（GET /api/v1/tasks 200，经根路由代理读 task-svc）"; else no "读路径应 200，实得 $c"; fi

echo "== 4. 域停用（OPSMESH_SERVICE_PROXY=task）：别名 404、主代理仍在、建任务入口不得 409 =="
purge_cp; sleep 1
# 域停用 + 两个开关都打开，重启生效（OPSMESH_SERVICE_PROXY 只在启动期读）。
OPSMESH_JWT_SECRET="$SECRET" OPSMESH_HTTP_TLS=off TASK_SVC_URL="$TS" OPSMESH_TASK_SVC_GRPC_ADDR=127.0.0.1:19691 \
  TASK_SVC_PROXY_ENABLED=true TASK_SVC_OWNS_NEW_TASKS=true OPSMESH_SERVICE_PROXY=task \
  "$CPBIN" --http-port 19680 --grpc-port 19681 --metrics-port 19682 \
    --store memory --demo=true --trust-gateway-headers >> "$OUT/cp.log" 2>&1 &
CP_PID=$!
wait_cp_up 25 || true
# 停用列表只作用于 svcproxy 别名（/api/v1/task-svc/*）：别名 404；主代理判据
# taskSvcProxied 只看 TASK_SVC_PROXY_ENABLED + 外部 task-svc，故根路由/批量/灰度
# 仍走代理落到 task-svc（D-1 ① 后批量/灰度代理 handler 不套 RouteTaskCreate 409 门，
# 归属闸门 409 只在本地 handler 上）。这里证明：域名停用后建任务入口仍 201、不 409。
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' "$CP/api/v1/task-svc/tasks")
if [ "$c" = "404" ]; then ok "域停用后 /api/v1/task-svc/* 别名 404（停用列表生效）"; else no "域停用后别名应 404，实得 $c"; fi
c=$(local_create /api/v1/tasks '{"agentID":"agent-demo-1","type":"shell","command":"uname -a"}')
if [ "$c" = "201" ]; then ok "域停用时单建 201（主代理仍落 task-svc，不被 409）"; else no "域停用时单建应 201（不得 409），实得 $c"; fi
B=$(curl -s -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -X POST "$CP/api/v1/tasks/batch" \
  -d '{"targets":["agent-demo-1"],"type":"shell","command":"uname -a"}')
c=$(local_create /api/v1/tasks/batch '{"targets":["agent-demo-1"],"type":"shell","command":"uname -a"}')
TID4=$(grep -o '"created":\["[^"]*"' <<<"$B" | head -1 | cut -d'"' -f4)
if [ "$c" = "201" ] && [ -n "$TID4" ] && [ "$(ts_get "$TID4")" = "200" ]; then ok "域停用时批量下发 201 且落 task-svc（主代理不受停用列表影响，不被 409）"; else no "域停用时批量下发应 201 且落 task-svc，实得 $c TID=$TID4"; fi

echo "== 5. 回退：总闸关回 false + 增量开关关回 false（重启）后本地可建 =="
purge_cp; sleep 1; start_cp ""; wait_cp_up 25 || true
c=$(local_create /api/v1/tasks '{"agentID":"agent-demo-1","type":"shell","command":"uname -a"}')
if [ "$c" = "201" ]; then ok "回退后本地建任务 201（总闸 + 增量开关均关）"; else no "回退后本地建任务应 201，实得 $c"; fi

echo "== 6. agent gRPC E2E（P8/R2：真 agent 经 task-svc gRPC 领取/上报；控制面 --task-svc-agent-rpc 适配层同时开启）=="
# 6a. 打开 agent gRPC 适配层开关重启控制面（默认 false=行为与切流前一致）。
#     注意：域仍走本地（TASK_SVC_PROXY_ENABLED=false）——验证的是 agent 数据面经
#     TaskRPC 适配层落到 task-svc，而不是靠 HTTP 根路由代理。
purge_cp; sleep 1; start_cp "" true; wait_cp_up 25 || true
# 6b. 起真 agent 二进制（独立 --data-dir，gRPC 显式指控制面 19681；与 sim-users 同法）。
AGBIN="$OUT/task-smoke-agent$EXE"
cp "$CPBIN" "$AGBIN"
AGDIR="$OUT/agent6"; rm -rf "$AGDIR"; mkdir -p "$AGDIR"
"$AGBIN" --mode=agent --control-addrs="127.0.0.1:19681" --task-svc-grpc-addr="127.0.0.1:19691" \
  --data-dir "$AGDIR" --addr 127.0.0.1 > "$OUT/agent6.log" 2>&1 &
AG_PID=$!
AG_ID=""
n=0
while [ "$n" -lt 15 ]; do
  if [ -f "$AGDIR/agent.id" ]; then AG_ID=$(cat "$AGDIR/agent.id"); [ -n "$AG_ID" ] && break; fi
  sleep 1; n=$((n + 1))
done
if [ -n "$AG_ID" ]; then ok "真 agent 启动并落盘身份 $AG_ID"; else no "agent 未生成 agent.id"; tail -5 "$OUT/agent6.log"; fi
# 等注册生效（控制面 agent 列表出现该 id；最多 10s）。
n=0
while [ "$n" -lt 10 ]; do
  # 不能写 `curl | grep -q`：pipefail 下 grep -q 命中即退出，curl 可能仍在校验和/
  # 尾块上被 SIGPIPE 打成 141，整条管道反而失败（shell_grep_gate 的禁用原因）。
  AG_LIST=$(curl -s -H 'X-Tenant-ID: default' "$CP/api/v1/agents" 2>/dev/null)
  grep -q "$AG_ID" <<<"$AG_LIST" && break
  sleep 1; n=$((n + 1))
done
# 6c. 在 task-svc 侧直接建一个 shell 任务给该 agent（任务权威侧）。
B=$(curl -s -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -X POST "$TS/api/v1/tasks" \
  -d "{\"agentID\":\"$AG_ID\",\"type\":\"shell\",\"command\":\"echo agent-e2e-ok\"}")
TID=$(grep -o '"taskID":"[^"]*"' <<<"$B" | head -1 | cut -d'"' -f4)
if [ -n "$TID" ]; then ok "task-svc 侧建任务 201（$TID）"; else no "task-svc 侧建任务失败：$B"; fi
# 6d. 等 agent 经控制面 gRPC PullTasks→适配层→task-svc ClaimTask 领取并 ReportResult：
#     task-svc 侧任务状态应变为 done（最多 25s）。
ST=""
n=0
while [ "$n" -lt 25 ]; do
  J=$(curl -s -H 'X-Tenant-ID: default' "$TS/api/v1/tasks/$TID" 2>/dev/null || true)
  ST=$(grep -o '"status":"[^"]*"' <<<"$J" | head -1 | cut -d'"' -f4)
  [ "$ST" = "done" ] && break
  sleep 1; n=$((n + 1))
done
if [ "$ST" = "done" ]; then ok "agent 经 task-svc gRPC 领取并完成上报（task-svc status=done）"; else no "任务未在 25s 内变为 done（status=$ST）"; tail -8 "$OUT/agent6.log"; fi
# 6e. 负向对照：控制面本地 store 不应存在该任务（根路由仍本地 404）——
#     证明任务权威在 task-svc（非本地 store 双写）。
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' "$CP/api/v1/tasks/$TID")
if [ "$c" = "404" ]; then ok "控制面本地 store 无此任务（404；任务权威在 task-svc）"; else no "控制面本地不应有该任务（期望 404，实得 $c）"; fi
kill_pid "$AG_PID" 2>/dev/null || true

echo
echo "==================================================="
echo "  task 域切流冒烟：PASS=$PASS  FAIL=$FAIL"
echo "==================================================="
[ "$FAIL" -eq 0 ]
