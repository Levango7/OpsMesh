#!/usr/bin/env bash
# smoke-device-realstack.sh — TD-60 device 域 **真栈** Go/No-Go 证据（MySQL 8 + Redis 7）。
#
# 与 smoke-device-cutover.sh（memory 后端机制面）互补，本脚本补齐 P3「device 等价冒烟」
# 的真栈缺口（docs/td60-s5-go-no-go-review-2026-12-28.md、s5-device-go-no-go-record §二）：
#   ① 真栈环境：MySQL 8 容器（13307，建库/用户 opsmesh）+ Redis 7 容器（16380）；
#      device-svc 以 DEVICE_SVC_STORE_TYPE=sql + DEVICE_SVC_DSN 起真进程（启动自动建表）。
#      注：device-svc 当前 main.go 不消费 DEVICE_SVC_REDIS_ADDR（Redis 客户端在 internal/cache
#      尚未接线），Redis 7 仅作真栈环境占位（与 task 真栈同构），数据面只落 MySQL；
#   ② 真栈差异断言：日志「MySQL store 已启用」+ MySQL devices 表确有设备行
#      + **重启 device-svc 后数据仍在**（建一台设备 → kill/重启 → GET 列表/详情仍可读到），
#      证明真正落 MySQL 而非 memory；
#   ③ 复用 smoke-device-cutover.sh 的机制面断言：
#        - 探针 /health /ready 匿名可达、/version 报告 device-svc；
#        - 无租户身份 403；裸 X-Tenant-ID 无签名 JWT 401；
#        - 建/列/详/心跳/状态/metrics 404/退役(status=retired) 往返；
#        - D-1/D-2/D-3 字段契约 /system 404 文案与 controlplane 一致。
#
# 用法：bash deploy/scripts/smoke-device-realstack.sh   （约 1-3 分钟；需 docker、go、curl、python3/python）
#   环境变量：MYSQL_IMAGE（默认 mysql:8）/ REDIS_IMAGE（默认 redis:7），
#             本地无镜像时 docker run 会自动拉取；拉取超时可覆盖为已有镜像（如 mysql:8.4 / redis:8-alpine）。
# 端口：MySQL 13307；Redis 16380；device-svc HTTP 19720 / gRPC 19721
#      （避开 dev 栈与 smoke-device-cutover.sh 19700/19701、smoke-task-realstack.sh 13306/16379/19780+）
set -u
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="${TMPDIR:-/tmp}/opsmesh-device-realstack-smoke"
EXE=""
case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) EXE=".exe";; esac
DSBIN="$OUT/device-realstack-ds$EXE"
DS=http://127.0.0.1:19720
SECRET="smoke-shared-hmac-secret-device-realstack-0123456789"
MYSQL_NAME="opsmesh-device-realstack-mysql"
REDIS_NAME="opsmesh-device-realstack-redis"
MYSQL_PORT=13307
REDIS_PORT=16380
MYSQL_IMAGE="${MYSQL_IMAGE:-mysql:8}"
REDIS_IMAGE="${REDIS_IMAGE:-redis:7}"
DSN="opsmesh:opsmesh@tcp(127.0.0.1:$MYSQL_PORT)/opsmesh?parseTime=true"
PASS=0; FAIL=0
START_TS=$(date +%s)
ok(){ echo "  [PASS] $1"; PASS=$((PASS+1)); }
no(){ echo "  [FAIL] $1"; FAIL=$((FAIL+1)); }
mkdir -p "$OUT"; rm -f "$OUT"/*.log 2>/dev/null

# mint_jwt 用 HS256 签发带 tenant_id 的服务 JWT（与 pkg/auth.ValidateServiceToken 同形）。
# device-svc 的 tenant.RequireTenant(JWTSecret) 只信任已验证的签名 JWT；业务请求必须带 Authorization: Bearer。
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
    MSYS_NO_PATHCONV=1 taskkill /IM "device-realstack-ds$EXE" /F >/dev/null 2>&1 || true
  else
    pkill -f "device-realstack-ds$EXE" >/dev/null 2>&1 || true
  fi
  docker rm -f "$MYSQL_NAME" "$REDIS_NAME" >/dev/null 2>&1 || true
}
trap purge EXIT

wait_ds_up(){
  local n=0 code
  while [ "$n" -lt "${1:-20}" ]; do
    code=$(curl -s -o /dev/null -w "%{http_code}" --max-time 2 "$DS/health" 2>/dev/null || true)
    if [ "$code" = "200" ]; then return 0; fi
    sleep 1; n=$((n + 1))
  done
  return 1
}

start_ds(){
  local logfile="$1"
  DEVICE_SVC_HTTP_PORT=19720 DEVICE_SVC_GRPC_PORT=19721 \
    DEVICE_SVC_STORE_TYPE=sql DEVICE_SVC_DSN="$DSN" \
    DEVICE_SVC_REDIS_ADDR="127.0.0.1:$REDIS_PORT" \
    DEVICE_SVC_JWT_SECRET="$SECRET" \
    "$DSBIN" >> "$logfile" 2>&1 &
  DS_PID=$!
}

mysql_scalar(){
  docker exec "$MYSQL_NAME" mysql -uopsmesh -popsmesh -N -B opsmesh -e "$1" 2>/dev/null | tr -d '\r' | head -1
}

echo "== 构建（device-svc）=="
(cd "$ROOT/services/device-svc" && go build -o "$DSBIN" ./cmd/device-svc) || { echo "build device-svc failed"; exit 1; }

echo "== 0. 清理并起 MySQL 8 + Redis 7 容器 =="
purge; sleep 1
docker run -d --name "$MYSQL_NAME" -p "$MYSQL_PORT:3306" \
  -e MYSQL_ROOT_PASSWORD=rootpass -e MYSQL_DATABASE=opsmesh -e MYSQL_USER=opsmesh -e MYSQL_PASSWORD=opsmesh \
  "$MYSQL_IMAGE" >/dev/null || { echo "mysql container start failed（镜像 $MYSQL_IMAGE 不可用？可用 MYSQL_IMAGE 覆盖）"; exit 1; }
docker run -d --name "$REDIS_NAME" -p "$REDIS_PORT:6379" "$REDIS_IMAGE" >/dev/null || { echo "redis container start failed（镜像 $REDIS_IMAGE 不可用？可用 REDIS_IMAGE 覆盖）"; exit 1; }
n=0; MYOK=0
while [ "$n" -lt 90 ]; do
  if docker exec "$MYSQL_NAME" mysql -uroot -prootpass -N -B -e 'SELECT 1' >/dev/null 2>&1; then MYOK=1; break; fi
  sleep 1; n=$((n + 1))
done
if [ "$MYOK" = "1" ]; then ok "MySQL 8 容器就绪（$MYSQL_PORT）"; else no "MySQL 未就绪"; docker logs "$MYSQL_NAME" 2>&1 | tail -5; exit 2; fi
RP=""
n=0
while [ "$n" -lt 20 ]; do
  RP=$(docker exec "$REDIS_NAME" redis-cli ping 2>/dev/null | tr -d '\r')
  [ "$RP" = "PONG" ] && break
  sleep 1; n=$((n + 1))
done
if [ "$RP" = "PONG" ]; then ok "Redis 7 容器就绪（$REDIS_PORT，仅作真栈环境占位；device-svc 数据面只落 MySQL）"; else no "Redis 未就绪（$RP）"; exit 2; fi

echo "== 起 device-svc（sql store + MySQL DSN）=="
start_ds "$OUT/devicesvc.log"
wait_ds_up 30 || { no "device-svc 未就绪"; tail -8 "$OUT/devicesvc.log"; exit 2; }
if grep -q 'MySQL store 已启用' "$OUT/devicesvc.log"; then ok "真栈日志确认：MySQL store 已启用（非 memory 回退）"; else no "device-svc 日志未见「MySQL store 已启用」"; tail -5 "$OUT/devicesvc.log"; fi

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
ROW=$(mysql_scalar "SELECT COUNT(*) FROM devices WHERE id='dev-smoke-1' AND tenant_id='default';")
if [ "$ROW" = "1" ]; then ok "真栈落地证据：MySQL devices 表存在 dev-smoke-1 行"; else no "MySQL devices 表未找到 dev-smoke-1（got [$ROW]）"; fi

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

echo "== 6. 真栈差异断言：重启 device-svc 后数据仍在（MySQL 持久化）=="
c=$(curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" \
  -X POST "$DS/api/v1/devices" -d '{"id":"dev-smoke-persist","tenantID":"default","name":"smoke-persist","ip":"10.0.0.100","group":"segment-smoke","os":"linux","arch":"amd64"}')
if [ "$c" = "201" ]; then ok "重启前建持久化设备 dev-smoke-persist 201"; else no "建设备应 201，实得 $c"; fi
ROW=$(mysql_scalar "SELECT COUNT(*) FROM devices WHERE id='dev-smoke-persist' AND tenant_id='default';")
if [ "$ROW" = "1" ]; then ok "MySQL devices 表已落 dev-smoke-persist 行（重启前）"; else no "MySQL 未落 dev-smoke-persist（got [$ROW]）"; fi
kill_pid "$DS_PID" 2>/dev/null || true; sleep 1
start_ds "$OUT/devicesvc2.log"
wait_ds_up 30 || { no "device-svc 重启后未就绪"; tail -8 "$OUT/devicesvc2.log"; }
if grep -q 'MySQL store 已启用' "$OUT/devicesvc2.log"; then ok "重启后再次确认 MySQL store 已启用"; else no "重启日志未见「MySQL store 已启用」"; fi
L2=$(curl -s -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" "$DS/api/v1/devices")
if grep -q '"dev-smoke-persist"' <<<"$L2"; then ok "重启后设备列表仍能读到 dev-smoke-persist（MySQL 持久化）"; else no "重启后列表丢失 dev-smoke-persist：$L2"; fi
D2=$(curl -s -H 'X-Tenant-ID: default' -H "Authorization: Bearer $TOKEN" "$DS/api/v1/devices/dev-smoke-persist")
if grep -q '"device":{"deviceID":"dev-smoke-persist"' <<<"$D2"; then ok "重启后设备详情仍能读到 dev-smoke-persist"; else no "重启后详情丢失 dev-smoke-persist：$D2"; fi

ELAPSED=$(( $(date +%s) - START_TS ))
echo
echo "==================================================="
echo "  device 域真栈 Go/No-Go 冒烟（MySQL 8 + Redis 7）：PASS=$PASS  FAIL=$FAIL  耗时 ${ELAPSED}s"
echo "==================================================="
[ "$FAIL" -eq 0 ]
