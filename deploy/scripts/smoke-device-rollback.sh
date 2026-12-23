#!/usr/bin/env bash
# smoke-device-rollback.sh — S5 device Go/No-Go P4：device 域回退演练（真进程）。
#
# 机制（见 docs/td60-device-cutover-runbook.md 与 internal/controlplane/svcproxy/proxy.go）：
#   - device 域切流是「双轨前缀代理」：/api/v1/device-svc/* → device-svc /api/v1/*，
#     由 svcproxy.DeviceExtras 规则驱动，开关是停用列表 OPSMESH_SERVICE_PROXY。
#   - OPSMESH_SERVICE_PROXY 不含 device（空/all）⇒ 代理生效，前缀请求转发 device-svc；
#   - 回退 = 把 device 加入 OPSMESH_SERVICE_PROXY 并重启控制面 ⇒ DeviceExtras 不再注册
#     （前缀 404，不再代理），本地 /api/v1/devices 由控制面实现继续服务（≤5min 门槛）。
#
# 本脚本实测：
#   ① 代理启用（OPSMESH_SERVICE_PROXY=""）：GET /api/v1/device-svc/devices → 200（经 device-svc）
#   ② 回退（OPSMESH_SERVICE_PROXY=device + 重启控制面）：
#        - 前缀 /api/v1/device-svc/devices → 404（不再代理）
#        - 本地 /api/v1/devices → 200（本地实现正常）
#        - 记录回退耗时（杀旧进程后 → 重启就绪并抽验完成），断言 ≤ 300000ms（5min）
#
# 用法：bash deploy/scripts/smoke-device-rollback.sh   （约 1-2 分钟；需 go、curl）
# 端口：CP 19780/19781/19782；device-svc 19700/19701
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="${TMPDIR:-/tmp}/opsmesh-device-rollback-smoke"
EXE=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) EXE=".exe";; esac
CPBIN="$OUT/device-rollback-cp$EXE"
DSBIN="$OUT/device-rollback-ds$EXE"
CP=http://127.0.0.1:19780
DS=http://127.0.0.1:19700
SECRET="smoke-shared-hmac-secret-device-rollback-0123456789"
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
purge_cp(){
  [ -n "${CP_PID:-}" ] && kill_pid "$CP_PID"
  if command -v taskkill >/dev/null 2>&1; then
    MSYS_NO_PATHCONV=1 taskkill /IM "device-rollback-cp$EXE" /F >/dev/null 2>&1 || true
  else
    pkill -f "device-rollback-cp$EXE" >/dev/null 2>&1 || true
  fi
}
purge(){
  purge_cp
  [ -n "${DS_PID:-}" ] && kill_pid "$DS_PID"
  if command -v taskkill >/dev/null 2>&1; then
    MSYS_NO_PATHCONV=1 taskkill /IM "device-rollback-ds$EXE" /F >/dev/null 2>&1 || true
  else
    pkill -f "device-rollback-ds$EXE" >/dev/null 2>&1 || true
  fi
}
trap purge EXIT

wait_ds_up(){
  local n=0 c
  while [ "$n" -lt 20 ]; do
    c=$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 "$DS/health" 2>/dev/null || true)
    [ "$c" = "200" ] && return 0
    sleep 1; n=$((n + 1))
  done
  return 1
}
wait_cp_up(){
  local n=0 c
  while [ "$n" -lt 60 ]; do
    c=$(curl -s -o /dev/null -w '%{http_code}' --max-time 2 "$CP/healthz" 2>/dev/null || true)
    [ "$c" = "200" ] && return 0
    sleep 0.5; n=$((n + 1))
  done
  return 1
}
start_cp(){
  OPSMESH_JWT_SECRET="$SECRET" OPSMESH_HTTP_TLS=off DEVICE_SVC_URL="$DS" OPSMESH_SERVICE_PROXY="${1:-}" \
  "$CPBIN" --http-port 19780 --grpc-port 19781 --metrics-port 19782 \
    --store memory --demo=true --trust-gateway-headers >> "$OUT/cp.log" 2>&1 &
  CP_PID=$!
}

echo "== 构建（controlplane + device-svc）=="
(cd "$ROOT" && go build -o "$CPBIN" ./cmd/opsmesh) || { echo "build controlplane failed"; exit 1; }
(cd "$ROOT/services/device-svc" && go build -o "$DSBIN" ./cmd/device-svc) || { echo "build device-svc failed"; exit 1; }

echo "== 0. 清理并起 device-svc（memory，开发态空 secret=信任代理注入的租户头）=="
purge; sleep 1
DEVICE_SVC_HTTP_PORT=19700 DEVICE_SVC_GRPC_PORT=19701 DEVICE_SVC_STORE_TYPE=memory \
  DEVICE_SVC_ALLOW_INSECURE_DEV_SECRET=true \
  "$DSBIN" > "$OUT/devicesvc.log" 2>&1 &
DS_PID=$!
wait_ds_up 25 || { no "device-svc 未就绪"; tail -8 "$OUT/devicesvc.log"; exit 2; }
ok "device-svc 就绪（19700）"

echo "== 1. 代理启用（OPSMESH_SERVICE_PROXY=\"\"）=="
start_cp ""
wait_cp_up || { no "控制面未就绪（启用）"; tail -10 "$OUT/cp.log"; exit 2; }
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' -H 'X-User-Id: u-admin' "$CP/api/v1/device-svc/devices")
if [ "$c" = "200" ]; then ok "代理启用：GET /api/v1/device-svc/devices 200（经 device-svc）"; else no "代理启用应 200，实得 $c"; tail -4 "$OUT/cp.log"; fi

echo "== 2. 回退：OPSMESH_SERVICE_PROXY=device + 重启控制面（P4 计时）=="
purge_cp; sleep 1
T0=$(date +%s%3N 2>/dev/null || date +%s000)
start_cp "device"
if wait_cp_up; then ok "回退后控制面就绪"; else no "回退后控制面未就绪"; tail -10 "$OUT/cp.log"; fi
RC=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' -H 'X-User-Id: u-admin' "$CP/api/v1/device-svc/devices")
LC=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' -H 'X-User-Id: u-admin' "$CP/api/v1/devices")
T1=$(date +%s%3N 2>/dev/null || date +%s000)
RB_MS=$((T1 - T0))
if [ "$RC" = "404" ]; then ok "回退后 /api/v1/device-svc/devices 404（代理停用，不再转发）"; else no "回退后代理前缀应 404，实得 $RC"; fi
if [ "$LC" = "200" ]; then ok "回退后本地 /api/v1/devices 200（本地实现正常服务）"; else no "回退后本地 /api/v1/devices 应 200，实得 $LC"; fi
if [ "$RB_MS" -le 300000 ]; then ok "回退耗时 ${RB_MS}ms（≤5min 门槛；含控制面重启+就绪+抽验）"; else no "回退耗时 ${RB_MS}ms 超过 5min"; fi

echo
echo "==================================================="
echo "  device 回退演练：PASS=$PASS  FAIL=$FAIL  ROLLBACK_MS=$RB_MS"
echo "==================================================="
[ "$FAIL" -eq 0 ]
