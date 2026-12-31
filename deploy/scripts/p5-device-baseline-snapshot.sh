#!/usr/bin/env bash
# p5-device-baseline-snapshot.sh — TD-60 P5「device 域 7 日基线」采集器（可定时循环）。
#
# 用途：对可达的 staging（或本地桩）环境按固定间隔抓取 P5 指标快照：
#   - CP_BASE/metrics 原文（每次一份 .prom）
#   - DS_BASE/metrics 原文（配置了 DS_BASE 时；不可用则记 000，不失败）
#   - GET CP_BASE/api/v1/devices 的 HTTP 状态 / 耗时 / 设备条数
# 并把每次汇总追加到 OUT_DIR/p5-baseline.csv；7 个自然日后按
# docs/projects/p5-device-baseline-and-shadow-read-plan.md 归档到
# docs/projects/evidence/p5-device-baseline-<日期>/。
#
# 用法（示例：每小时一次，共 168 次 = 7 天）：
#   CP_BASE=https://staging.example.internal DS_BASE=https://staging.example.internal:18082 \
#   JWT_SECRET=... OUT_DIR=/var/lib/opsmesh/p5-baseline \
#   SAMPLES=168 INTERVAL_SEC=3600 bash deploy/scripts/p5-device-baseline-snapshot.sh
# 先短跑验证：
#   CP_BASE=http://127.0.0.1:8080 SAMPLES=3 INTERVAL_SEC=5 OUT_DIR=/tmp/p5-out \
#   bash deploy/scripts/p5-device-baseline-snapshot.sh
#
# 可配置环境变量：
#   CP_BASE      controlplane 基址（默认 http://127.0.0.1:8080）
#   DS_BASE      device-svc 基址（可空；空 = 不抓 device-svc metrics）
#   JWT_SECRET   控制面 HS256 共享密钥；给了就用 python 现签 service JWT 作 Bearer
#   TOKEN        直接指定的 Bearer token（优先于 JWT_SECRET；二者皆空则匿名请求）
#   TENANT_ID    签 JWT 时写入的 tenant_id（默认 default）
#   OUT_DIR      输出目录（默认 ./p5-baseline-out）
#   SAMPLES      采样次数（默认 1）
#   INTERVAL_SEC 采样间隔秒（默认 3600）
#   CURL_TIMEOUT 单次 curl 超时秒（默认 10）
#
# 依赖：bash / curl / awk；python3（或 python）仅在需要签 JWT 或统计 JSON 条数时使用。
# 未提供 python 时 devices_count 留空，其余列照常写入。
#
# 指标名来源（git grep -nE 'opsmesh_' internal/metrics）：
#   cp_5xx_count   = sum(opsmesh_http_requests_total{status=~"5xx"})
#   cp_429_count   = sum(opsmesh_http_requests_total{status="429"})
#   cp_leader      = opsmesh_leader_status（-1 未知 / 0 follower / 1 leader）
#   cp_stale_task  = 当前 metrics 注册表没有 stale task 专属序列；这里尝试读
#                    opsmesh_tasks_total{status="stale"}，不存在则留空。
#                    （邻近可用序列：opsmesh_task_reclaimed_total 为累计回收数、
#                      opsmesh_task_deadletter_size 为死信数，语义不等价，不代填）
#   cp_batch_count = 当前 metrics 注册表没有 batch 计数 Prometheus 序列；
#                    尝试读 opsmesh_batch_total / opsmesh_batches_total / opsmesh_batches，
#                    都不存在则留空（batch 计数需从看板/日志或 task-svc 侧补）。
# 解析不到的指标一律留空，不写 0 冒充数据。
set -u

CP_BASE="${CP_BASE:-http://127.0.0.1:8080}"
DS_BASE="${DS_BASE:-}"
JWT_SECRET="${JWT_SECRET:-}"
TOKEN="${TOKEN:-}"
TENANT_ID="${TENANT_ID:-default}"
OUT_DIR="${OUT_DIR:-./p5-baseline-out}"
SAMPLES="${SAMPLES:-1}"
INTERVAL_SEC="${INTERVAL_SEC:-3600}"
CURL_TIMEOUT="${CURL_TIMEOUT:-10}"

CP_BASE="${CP_BASE%/}"
DS_BASE="${DS_BASE%/}"

command -v curl >/dev/null 2>&1 || { echo "p5-baseline: 需要 curl" >&2; exit 2; }
command -v awk >/dev/null 2>&1 || { echo "p5-baseline: 需要 awk" >&2; exit 2; }
case "$SAMPLES" in ''|*[!0-9]*) echo "SAMPLES 必须是非负整数: $SAMPLES" >&2; exit 2;; esac
case "$INTERVAL_SEC" in ''|*[!0-9]*) echo "INTERVAL_SEC 必须是非负整数: $INTERVAL_SEC" >&2; exit 2;; esac
[ "$SAMPLES" -ge 1 ] || { echo "SAMPLES 必须 >= 1" >&2; exit 2; }

mkdir -p "$OUT_DIR/metrics" || exit 2
CSV="$OUT_DIR/p5-baseline.csv"
if [ ! -f "$CSV" ]; then
  echo "timestamp_utc,cp_http_status,devices_count,devices_http_status,devices_latency_ms,ds_http_status,cp_5xx_count,cp_429_count,cp_leader,cp_stale_task,cp_batch_count" > "$CSV"
fi

PY=""
if command -v python3 >/dev/null 2>&1 && python3 -c 'import json,hmac,hashlib' >/dev/null 2>&1; then
  PY="python3"
elif command -v python >/dev/null 2>&1 && python -c 'import json,hmac,hashlib' >/dev/null 2>&1; then
  PY="python"
fi

# mint_jwt 用 HS256 签发与 pkg/auth.GenerateServiceToken 同形的服务 JWT。
mint_jwt() {
  [ -n "$PY" ] || return 0
  "$PY" - "$JWT_SECRET" "$TENANT_ID" <<'PY'
import base64, hashlib, hmac, json, sys
secret, tenant = sys.argv[1].encode(), sys.argv[2]
def b64(raw):
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode()
def enc(obj):
    return b64(json.dumps(obj, separators=(",", ":"), sort_keys=True).encode())
now = int(__import__("time").time())
header = enc({"alg": "HS256", "typ": "JWT"})
payload = enc({
    "sub": "p5-baseline-snapshot",
    "exp": now + 3600,
    "iat": now,
    "nbf": now,
    "service_id": "p5-baseline-snapshot",
    "service_name": "p5-baseline-snapshot",
    "tenant_id": tenant,
    "permissions": ["device:read"],
})
signing = (header + "." + payload).encode()
sig = b64(hmac.new(secret, signing, hashlib.sha256).digest())
print(header + "." + payload + "." + sig)
PY
}

# json_device_count 从 /api/v1/devices 响应体提取条数；无 python 时留空。
json_device_count() {
  local file="$1"
  [ -n "$PY" ] || return 0
  "$PY" - "$file" <<'PY'
import json, sys
try:
    with open(sys.argv[1], "r", encoding="utf-8") as f:
        data = json.load(f)
except Exception:
    sys.exit(0)
if isinstance(data, list):
    print(len(data)); sys.exit(0)
if isinstance(data, dict):
    for key in ("devices", "items", "data", "list"):
        v = data.get(key)
        if isinstance(v, list):
            print(len(v)); sys.exit(0)
    # controlplane ?? {segment: [devices]} ?? map ?????? value ? list ?????
    if data and all(isinstance(v, list) for v in data.values()):
        print(sum(len(v) for v in data.values())); sys.exit(0)
    if isinstance(data.get("total"), int):
        print(data["total"])
PY
}

# parse_metric 读取镜像文本中的数值；解析不到输出空串。
metric_5xx() {
  awk '
    /^opsmesh_http_requests_total\{/ && /status="5[0-9][0-9]"/ {
      if (match($0, / [0-9]+$/)) { v = substr($0, RSTART + 1); sum += v }
    }
    END { print sum + 0 }
  ' "$1" 2>/dev/null
}
metric_429() {
  awk '
    /^opsmesh_http_requests_total\{/ && /status="429"/ {
      if (match($0, / [0-9]+$/)) { v = substr($0, RSTART + 1); sum += v }
    }
    END { print sum + 0 }
  ' "$1" 2>/dev/null
}
metric_leader() {
  awk '
    /^opsmesh_leader_status[ \t]/ { print $2; exit }
  ' "$1" 2>/dev/null
}
metric_task_status() {
  awk -v st="$2" '
    $0 ~ ("^opsmesh_tasks_total\\{status=\"" st "\"\\}") {
      if (match($0, / [0-9]+$/)) { print substr($0, RSTART + 1); exit }
    }
  ' "$1" 2>/dev/null
}
metric_first_series() {
  local file="$1"; shift
  for name in "$@"; do
    awk -v n="$name" '
      $0 ~ ("^" n "[{ \t]") {
        if (match($0, / [0-9]+$/)) { print substr($0, RSTART + 1); exit }
      }
    ' "$file" 2>/dev/null | head -n 1 | awk 'NF { print; exit }'
  done
}

devices_http_status=""
devices_count=""
devices_latency_ms=""
cp_http_status=""
cp_5xx_count=""
cp_429_count=""
cp_leader=""
cp_stale_task=""
cp_batch_count=""
ds_http_status=""

for i in $(seq 1 "$SAMPLES"); do
  ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  stamp="$(date -u +%Y%m%dT%H%M%SZ)-$i"
  cp_metrics="$OUT_DIR/metrics/cp-$stamp.prom"
  ds_metrics="$OUT_DIR/metrics/ds-$stamp.prom"
  dev_body="$OUT_DIR/metrics/devices-$stamp.json"

  cp_http_status="$(curl -sS -m "$CURL_TIMEOUT" -o "$cp_metrics" -w '%{http_code}' "$CP_BASE/metrics" 2>/dev/null || true)"
  [ -n "$cp_http_status" ] || cp_http_status="000"

  if [ -n "$DS_BASE" ]; then
    ds_http_status="$(curl -sS -m "$CURL_TIMEOUT" -o "$ds_metrics" -w '%{http_code}' "$DS_BASE/metrics" 2>/dev/null || true)"
    [ -n "$ds_http_status" ] || ds_http_status="000"
    if [ "$ds_http_status" = "000" ] || [ "$ds_http_status" = "404" ]; then
      rm -f "$ds_metrics" 2>/dev/null
    fi
  fi

  auth_token="$TOKEN"
  if [ -z "$auth_token" ] && [ -n "$JWT_SECRET" ]; then
    auth_token="$(mint_jwt | tr -d '\r\n')"
  fi
  if [ -n "$auth_token" ]; then
    dev_out="$(curl -sS -m "$CURL_TIMEOUT" -o "$dev_body" -w '%{http_code} %{time_total}' \
      -H "Authorization: Bearer $auth_token" "$CP_BASE/api/v1/devices" 2>/dev/null || true)"
  else
    dev_out="$(curl -sS -m "$CURL_TIMEOUT" -o "$dev_body" -w '%{http_code} %{time_total}' \
      "$CP_BASE/api/v1/devices" 2>/dev/null || true)"
  fi
  devices_http_status="${dev_out%% *}"
  dev_time="${dev_out#* }"
  [ -n "$devices_http_status" ] || devices_http_status="000"
  if [ -n "$dev_time" ] && [ "$dev_time" != "$dev_out" ]; then
    devices_latency_ms="$(awk -v t="$dev_time" 'BEGIN { printf "%.1f", t * 1000 }')"
  else
    devices_latency_ms=""
  fi
  devices_count="$(json_device_count "$dev_body" | tr -d '\r\n')"

  if [ "$cp_http_status" = "200" ] && [ -s "$cp_metrics" ]; then
    cp_5xx_count="$(metric_5xx "$cp_metrics")"
    cp_429_count="$(metric_429 "$cp_metrics")"
    cp_leader="$(metric_leader "$cp_metrics")"
    cp_stale_task="$(metric_task_status "$cp_metrics" stale)"
    cp_batch_count="$(metric_first_series "$cp_metrics" opsmesh_batch_total opsmesh_batches_total opsmesh_batches)"
  else
    cp_5xx_count=""; cp_429_count=""; cp_leader=""; cp_stale_task=""; cp_batch_count=""
  fi

  echo "$ts,$cp_http_status,$devices_count,$devices_http_status,$devices_latency_ms,$ds_http_status,$cp_5xx_count,$cp_429_count,$cp_leader,$cp_stale_task,$cp_batch_count" >> "$CSV"
  echo "p5-baseline[$i/$SAMPLES] $ts cp=$cp_http_status devices=${devices_http_status}/${devices_count:-?} ds=${ds_http_status:-n/a} 5xx=${cp_5xx_count:-} 429=${cp_429_count:-} leader=${cp_leader:-}"

  if [ "$i" -lt "$SAMPLES" ] && [ "$INTERVAL_SEC" -gt 0 ]; then
    sleep "$INTERVAL_SEC"
  fi
done

echo "p5-baseline: 完成，CSV=$CSV，metrics 原文目录=$OUT_DIR/metrics"
