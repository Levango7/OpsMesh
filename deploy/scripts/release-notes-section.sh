#!/usr/bin/env bash
# release-notes-section.sh —— 从 docs/release-notes.md 提取指定 tag 的发布说明小节。
#
# 单一实现：release_notes_check（校验）与 github-release（写 Release 正文）都调用本脚本，
# 避免两处 awk 漂移（此前注释强调"单一提取逻辑"却把同一段 awk 内联在 job 里）。
# 2026-12-29 起不再经 GitHub Actions job output 传递正文（runner 对长文本会报
# 「Skip output 'body' since it may contain secret.」而丢弃，v0.18.1 首发实测）。
#
# 用法: bash deploy/scripts/release-notes-section.sh <tag，如 v0.18.1> <输出文件>
# 退出码: 0 已写出非空小节；1 文件缺失或无该 tag 小节；2 参数错。
set -euo pipefail

TAG="${1:-}"
OUT="${2:-}"
if [ -z "$TAG" ] || [ -z "$OUT" ]; then
    echo "用法: $0 <tag，如 v0.18.1> <输出文件>" >&2
    exit 2
fi
if [ ! -f docs/release-notes.md ]; then
    echo "仓库内缺 docs/release-notes.md（须在仓库根目录运行）" >&2
    exit 1
fi

# 口径：从「## <tag>」（行首精确匹配，tag 后接空格或行尾）开始，到下一个「## 」行前结束。
# 小节内允许 ### / #### 子标题与普通正文。
awk -v t="## ${TAG}" '
  index($0, t " ") == 1 || $0 == t { found = 1 }
  found && /^## / && index($0, t " ") != 1 && $0 != t { exit }
  found { print }
' docs/release-notes.md > "$OUT"

if [ ! -s "$OUT" ]; then
    echo "docs/release-notes.md 里没有 ${TAG} 的小节（提取结果为空）" >&2
    exit 1
fi
