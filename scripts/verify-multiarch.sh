#!/usr/bin/env bash
# verify-multiarch.sh —— A1 多架构交叉编译校验（标书准入 A1，2026-12-18）。
#
# 用途：把 A1 构建矩阵（linux/amd64 + linux/arm64，主二进制 + services/ 各服务）
#       真实交叉编译一遍，并用 `go version -m` 核对每个产物的 GOOS/GOARCH/CGO_ENABLED，
#       证明「make multiarch / Dockerfile* TARGETARCH / .goreleaser.yml 矩阵」宣称的
#       双架构产物是可复现的——不依赖 `file` 命令，纯 go tool 判据（可离线审计）。
#
# 前提：bash + go 工具链；模块依赖已在本机模块缓存（make backend / services-build
#       跑过一次即满足）。全程不联网：交叉编译只读缓存，无 go get / GOPROXY 网络访问。
# 耗时：约 1-3 分钟（18 模块 × 2 架构增量编译；模块缓存冷时更久）。
#
# 用法:
#   bash scripts/verify-multiarch.sh                 # 编译 + 校验（产物落 dist/multiarch/）
#   bash scripts/verify-multiarch.sh --check-only    # 只校验既有产物（不再编译）
#   bash scripts/verify-multiarch.sh --out DIR       # 自定义产物目录（默认 dist/multiarch）
#
# 退出码: 0 = 全部产物双架构校验通过（末行打印 PASS 汇总）
#         1 = 编译失败或任一产物 GOOS/GOARCH/CGO_ENABLED 不符（判红）
#         2 = 用法错
#
# 与构建面的对应关系（单一事实源）：
#   - Makefile:      make multiarch / make verify-multiarch（本脚本）
#   - .goreleaser.yml: builds[0].goarch = [amd64, arm64]（release job 调用）
#   - Dockerfile*：  buildx --platform linux/amd64,linux/arm64（GOARCH=${TARGETARCH}）
#   不从任何一方「抄清单」：本脚本按 services/*/cmd/<svc> 目录实况枚举，新服务自动纳入。

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
OUT_DIR="${REPO_ROOT}/dist/multiarch"
CHECK_ONLY=0

while [ "$#" -gt 0 ]; do
    case "$1" in
        --check-only) CHECK_ONLY=1; shift ;;
        --out) OUT_DIR="${2:-}"; shift 2 ;;
        -h|--help) sed -n '2,26p' "$0"; exit 0 ;;
        *) echo "red 未知参数：$1（可用：--check-only / --out DIR / --help）" >&2; exit 2 ;;
    esac
done
[ -n "${OUT_DIR}" ] || { echo "red --out 需要目录参数" >&2; exit 2; }

command -v go >/dev/null 2>&1 || { echo "red 缺工具 go" >&2; exit 1; }
command -v sed >/dev/null 2>&1 || { echo "red 缺工具 sed" >&2; exit 1; }

ARCHES=(amd64 arm64)

# ---- 1. 枚举产物面：主二进制 + services/ 带 cmd/<svc> 入口的子模块 ---------------
# 与 Makefile services-build-multiarch 同一判据（目录实况，非手抄清单）。
TARGETS=()   # 形如 "build_dir|binary_name"；build_dir 内必须存在 ./cmd/<binary_name>
TARGETS+=(".|opsmesh")
for d in "${REPO_ROOT}"/services/*/; do
    svc="$(basename "${d}")"
    [ -d "${d}/cmd/${svc}" ] || continue
    TARGETS+=("services/${svc}|${svc}")
done
echo "ok   产物面：主二进制 opsmesh + services $(( ${#TARGETS[@]} - 1 )) 个（共 ${#TARGETS[@]} × ${#ARCHES[@]} 产物）"

# ---- 2. 交叉编译 -------------------------------------------------------------------
if [ "${CHECK_ONLY}" = "0" ]; then
    cd "${REPO_ROOT}"
    for arch in "${ARCHES[@]}"; do
        for t in "${TARGETS[@]}"; do
            build_dir="${t%%|*}"; bin="${t##*|}"
            echo "     build linux/${arch} ${bin}"
            ( cd "${REPO_ROOT}/${build_dir}" \
                && CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" \
                   go build -trimpath -o "${OUT_DIR}/linux-${arch}/${bin}" "./cmd/$(basename "${bin}")" ) \
                || { echo "red 交叉编译失败：linux/${arch} ${bin}" >&2; exit 1; }
        done
    done
else
    echo "ok   --check-only：跳过编译，只校验 ${OUT_DIR} 下既有产物"
fi

# ---- 3. go version -m 判据 ----------------------------------------------------------
# `go version -m` 对 main 包产物输出 build settings 行：`<tab>build<tab>GOARCH=arm64` 等。
# 二进制被 -trimpath/-ldflags 改过不影响这些行；非 Go 二进制/产物缺 settings 即判红。
# Go 1.18+ 起该信息随构建写入（本仓 go 1.26，恒有）。
pass=0; fail=0
for arch in "${ARCHES[@]}"; do
    for t in "${TARGETS[@]}"; do
        bin="${t##*|}"
        path="${OUT_DIR}/linux-${arch}/${bin}"
        if [ ! -s "${path}" ]; then
            echo "red  ${path} 不存在或为空（判红）" >&2
            fail=$((fail + 1)); continue
        fi
        m="$(go version -m "${path}" 2>/dev/null || true)"
        ok=1
        printf '%s' "${m}" | grep -Eq $'\tbuild\tGOOS=linux$'          || ok=0
        printf '%s' "${m}" | grep -Eq $'\tbuild\tGOARCH='"${arch}"'$'  || ok=0
        printf '%s' "${m}" | grep -Eq $'\tbuild\tCGO_ENABLED=0$'       || ok=0
        if [ "${ok}" = "1" ]; then
            echo "ok   ${path}  GOOS=linux GOARCH=${arch} CGO_ENABLED=0"
            pass=$((pass + 1))
        else
            echo "red  ${path}  go version -m 判据不符（应为 linux/${arch}/CGO_ENABLED=0）" >&2
            fail=$((fail + 1))
        fi
    done
done

echo "verify-multiarch: PASS=${pass} FAIL=${fail}"
[ "${fail}" = "0" ] || exit 1
