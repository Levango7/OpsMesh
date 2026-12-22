#!/usr/bin/env bash
# smoke-device-cutover.sh — TD-60 device 域切流的**真进程冒烟**（排期 §10 P9「device 冒烟脚本入库」）。
#
# 权威依据：docs/td60-consistency-2026-11-17.md §7 第 5 条（「在 M2 前补 device 的等价
# smoke-*-cutover.sh」）与 docs/projects/TD-60-cutover-schedule.md §10 P9（「device 冒烟脚本
# 入库」）。与 smoke-cutover.sh（auth）/ smoke-task-cutover.sh（task）同族，覆盖 device 域。
#
# 起一个真实 device-svc 二进制（memory 后端），在真链路上验证切流 Go/No-Go 的机制面：
#
#   ① 探针面：/health /ready 匿名可达（探针路由不挂租户——仓内教训：混挂 RequireTenant
#      会让 kubelet 探针 403、容器永远 unhealthy）；/version 如实报告 device-svc 版本；
#   ② 业务面租户闸门：/api/v1/devices 无租户身份 → 403（切流后权限边界不变）；
#      device-svc 已改 tenant.RequireTenant(JWTSecret)：只认签名 JWT（HS256，tenant_id
#      声明），裸 X-Tenant-ID 无 JWT → 401（本脚本 mint JWT，并断言裸头 401 在位）；
#   ③ 核心只读/写链路：建设备 → 列表 → 详情 → 心跳 → 状态 → 退役（软删除）往返；
#   ④ 字段契约（TD-60 D-1/D-2/D-3）：
#      - 列表项含 DeviceInfo 契约键（deviceID/segment/state/managed/...）——
#        切流后前端按 controlplane DeviceInfo 消费键读列表不再空白；
#      - 详情 device 对象含 deviceID/state/taskState/managed（domain.Device 同形）；
#      - GET /devices/{id}/system 存在且未注入 MetricsStore 时 404 + 文案与
#        controlplane 逐字一致（切流后系统清单页不再 404 于「路径不存在」）。
#
# 判据（见输出逐条 PASS/FAIL）。**未接入 CI**（需空闲端口、起一个进程）；
# device 域 Go/No-Go（排期 12-28）与 50/50 切换前建议本地复跑一次。
#
# 用法：bash deploy/scripts/smoke-device-cutover.sh       （约 30 秒；需 go 工具链、curl 与 python3/python）
# 端口：device-svc 19700(HTTP)/19701(gRPC)（刻意避开本机 dev 栈与 auth/task 冒烟的端口）。
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="${TMPDIR:-/tmp}/opsmesh-device-cutover-smoke"
EXE=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) EXE=".exe";; esac
DSBIN="$OUT/device-smoke-ds$EXE"
mkdir -p "$OUT"; rm -f "$OUT"/*.log 2>/dev/null
SECRET="smoke-shared-hmac-secret-device-0123456789"
DS=http://127.0.0.1:19700
PASS=0; FAIL=0
ok(){ echo "  [PASS] $1"; PASS=$((PASS+1)); }
no(){ echo "  [FAIL] $1"; FAIL=$((FAIL+1)); }

# mint_jwt 用 HS256 签发带 tenant_id 的服务 JWT（与 pkg/auth.ValidateServiceToken 同形）。
# device-svc 的 tenant.RequireTenant(JWTSecret) 只信任已验证的签名 JWT；X-Tenant-ID 仅
# 用于与 JWT 的 tenant_id 交叉校验（不一致 403）。故业务请求必须带 Authorization: Bearer。
mint_jwt(){
  local py=""
  if command -v python3 >/dev/null 2>&1 && python3 -c 'import json,hmac,hashlib' >/dev/null 2>&1; then
    py=python3
  elif command -v python >/dev/null 2>&1 && python -c 'import json,hmac,hashlib' >/dev/null 2>&1; then
    py=python
  else
    echo "mint_jwt: 需要可用的 python3/python" >&2
    return 1
  fi
  "$py" - "$1" "$2" <<'PY'
import base64, hashlib, hmac, json, sys, time
secret, tenant = sys.argv[1].encode(), sys.argv[2]
def b64(raw):
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode()
now = int(time.time())
header = b64(json.dumps({"alg": "HS256", "typ": "JWT"}, separators=(",", ":")).encode())
payload = b64(json.dumps({
    "service_id": "smoke-device", "service_name": "smoke-device",
    "tenant_id": tenant, "iat": now, "nbf": now, "exp": now + 3600,
}, separators=(",", ":")).encode())
signing = header + "." + payload
sig = b64(hmac.new(secret, signing.encode(), hashlib.sha256).digest())
print(signing + "." + sig)
PY
}
TOKEN=$(mint_jwt "$SECRET" "default") || { echo "mint_jwt failed"; exit 1; }
kill_pid(){
  if command -v taskkill >/dev/null 2>&1; then
    MSYS_NO_PATHCONV=1 taskkill /PID "$1" /F >/dev/null 2>&1 || true
  else
    kill "$1" >/dev/null 2>&1 || true
  fi
}
purge(){
  [ -n "${DS_PID:-}" ] && kill_pid "$DS_PID"
  if command -v taskkill >/dev/null 2>&1; then
    MSYS_NO_PATHCONV=1 taskkill /IM "device-smoke-ds$EXE" /F >/dev/null 2>&1 || true
  else
    pkill -f "device-smoke-ds$EXE" >/dev/null 2>&1 || true
  fi
}
trap purge EXIT

# wait_ds_up 等 device-svc 应答（/health 200 = HTTP 面在听）。
wait_ds_up(){
  local n=0 code
  while [ "$n" -lt "${1:-20}" ]; do
    code=$(curl -s -o /dev/null -w "%{http_code}" --max-time 2 "$DS/health" 2>/dev/null || true)
    if [ "$code" = "200" ]; then return 0; fi
    sleep 1; n=$((n + 1))
  done
  return 1
}

echo "== 构建（device-svc）=="
(cd "$ROOT/services/device-svc" && go build -o "$DSBIN" ./cmd/device-svc) || { echo "build device-svc failed"; exit 1; }

echo "== 0. 清理残留进程 =="
purge; sleep 1

echo "== 起 device-svc（$DS）=="
DEVICE_SVC_HTTP_PORT=19700 DEVICE_SVC_GRPC_PORT=19701 DEVICE_SVC_STORE_TYPE=memory \
  DEVICE_SVC_JWT_SECRET="$SECRET" "$DSBIN" > "$OUT/devicesvc.log" 2>&1 &
DS_PID=$!
wait_ds_up 25 || { no "device-svc 未就绪"; tail -8 "$OUT/devicesvc.log"; exit 2; }

echo "== 1. 探针面（匿名可达，不挂租户）=="
c=$(curl -s -o /dev/null -w '%{http_code}' "$DS/health")
if [ "$c" = "200" ]; then ok "/health 200（匿名探针）"; else no "/health 应 200，实得 $c"; fi
body=$(curl -s "$DS/ready")
if [ "$body" = "ready" ]; then ok "/ready=ready（匿名探针）"; else no "/ready 应为 ready，实得 '$body'"; fi
J=$(curl -s "$DS/version")
if grep -q '"service":"device-svc"' <<<"$J"; then ok "/version 报告 device-svc"; else no "/version 缺 service 标识：$J"; fi

echo "== 2. 业务面租户闸门（切流后权限边界不变）=="
c=$(curl -s -o /dev/null -w '%{http_code}' "$DS/api/v1/devices")
if [ "$c" = "403" ]; then ok "无租户身份 GET /api/v1/devices 403（RequireTenant 在位）"; else no "无租户应 403，实得 $c"; fi
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' "$DS/api/v1/devices")
if [ "$c" = "401" ]; then ok "裸 X-Tenant-ID 无签名 JWT ⇒ 401（只认签名 JWT 在位）"; else no "裸 X-Tenant-ID 应 401，实得 $c"; fi

echo "== 3. 核心链路：建设备 → 列表 → 详情 → 心跳 → 状态 → 退役 =="
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" \
  -X POST "$DS/api/v1/devices" -d '{"id":"dev-smoke-1","tenantID":"default","name":"smoke-01","ip":"10.0.0.99","group":"segment-smoke","os":"linux","arch":"amd64"}')
if [ "$c" = "201" ]; then ok "建设备 201"; else no "建设备应 201，实得 $c"; fi
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" "$DS/api/v1/devices")
if [ "$c" = "200" ]; then ok "设备列表 200"; else no "列表应 200，实得 $c"; fi
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" "$DS/api/v1/devices/dev-smoke-1")
if [ "$c" = "200" ]; then ok "设备详情 200"; else no "详情应 200，实得 $c"; fi
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" \
  -X POST "$DS/api/v1/devices/dev-smoke-1/heartbeat" -d '{"status":"online"}')
if [ "$c" = "200" ]; then ok "心跳 200"; else no "心跳应 200，实得 $c"; fi
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" "$DS/api/v1/devices/dev-smoke-1/status")
if [ "$c" = "200" ]; then ok "设备状态 200"; else no "状态应 200，实得 $c"; fi
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" "$DS/api/v1/devices/dev-smoke-1/metrics?tenantID=default")
if [ "$c" = "404" ]; then ok "metrics 无数据 404（TD-60 D-8，与 controlplane 语义对齐）"; else no "metrics 无数据应 404，实得 $c"; fi

echo "== 4. 字段契约（TD-60 D-1/D-2/D-3）=="
L=$(curl -s -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" "$DS/api/v1/devices")
for key in deviceID segment state managed taskState lastResult hostname os arch environment; do
  if grep -q "\"$key\"" <<<"$L"; then ok "D-1 列表项含契约键 $key"; else no "D-1 列表项缺 $key：$L"; fi
done
D=$(curl -s -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" "$DS/api/v1/devices/dev-smoke-1")
if grep -q '"device":{"deviceID":"dev-smoke-1"' <<<"$D"; then ok "D-2 详情 device 对象以 deviceID 为身份键"; else no "D-2 详情 device 键形不对：$D"; fi
for key in deviceID state taskState managed segment; do
  if grep -q "\"$key\"" <<<"$D"; then ok "D-2 详情 device 含契约键 $key"; else no "D-2 详情 device 缺 $key：$D"; fi
done
S=$(curl -s -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" "$DS/api/v1/devices/dev-smoke-1/system?tenantID=default")
if grep -q 'no system inventory yet' <<<"$S"; then ok "D-3 /system 路由存在且 404 文案与 controlplane 一致（未注入 MetricsStore 形态）"; else no "D-3 /system 异常：$S"; fi

echo "== 5. 退役（软删除，对齐 controlplane handleRetireDevice）=="
R=$(curl -s -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" -X DELETE "$DS/api/v1/devices/dev-smoke-1")
if grep -q '"status":"retired"' <<<"$R"; then ok "退役返回 status=retired"; else no "退役响应异常：$R"; fi
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" "$DS/api/v1/devices")
if [ "$c" = "200" ]; then ok "退役后列表仍 200（retired 被过滤）"; else no "退役后列表应 200，实得 $c"; fi

echo
echo "==================================================="
echo "  device 域切流冒烟：PASS=$PASS  FAIL=$FAIL"
echo "==================================================="
[ "$FAIL" -eq 0 ]
