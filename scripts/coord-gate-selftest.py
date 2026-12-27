# coord-gate-selftest.py — coord-gate scope 销号匹配的冒烟回归。
# 端到端：在临时目录铺 CLAIMS/INBOX/COORDINATION-BOARD，拷入被测脚本实跑，
# 断言退出码与 ISSUES 文本。无三方依赖。
#
# 覆盖判据（2026-12-12 修复批次引入的覆盖面匹配）：
#   ① 逐字相等                    → 销
#   ② 规范化元素集合相同（尾斜杠）  → 销
#   ③ 闭包目录粒度覆盖认领文件粒度  → 销（本轮主修：DONE 写目录、CLAIM 写文件）
#   ④ 闭包比认领窄（文件关目录）    → 不销（方向不可反）
#   ⑤ 闭包缺元素（漏登 docs/CLAIMS.md）→ 不销（空缺不销）
#   ⑥ 一个闭包覆盖面撞两条存活 CLAIM → 均不销（候选唯一才销）
#   ⑦ 重复认领：尾斜杠差异算同 scope → CONFLICT
#   ⑧ 正常过期无闭环                → issue（回归：匹配收紧没有放宽过期判据）
#   ⑨ 新 CLAIM 缺 ttl / ttl 越界    → issue（STRICT_FROM=2026-12-27 起）
#   ⑩ 新 DONE 缺 commit             → 不销号 + issue
#   ⑪ 新 DONE commit 非法格式       → 不销号 + issue
#   ⑫ 新 DONE from 与 CLAIM 不一致  → 不销号 + issue
#   ⑬ 历史 DONE（STRICT_FROM 之前）缺 commit / from 不一致仍可销号（grandfather）

import os
import re
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.realpath(__file__))
GATE = os.path.join(HERE, "coord-gate.py")

BOARD = """# 协作板

## 当前状态

```
（待门禁脚本首次回写）
```
"""


def run_case(name, claims_lines, expect_exit, expect_issue=None, expect_conflict=False,
             expect_active=None):
    tmp = tempfile.mkdtemp(prefix="coord-gate-selftest-")
    try:
        docs = os.path.join(tmp, "docs")
        os.makedirs(docs)
        with open(os.path.join(docs, "CLAIMS.md"), "w", encoding="utf-8") as f:
            f.write("# CLAIMS\n\n" + "\n".join(claims_lines) + "\n")
        with open(os.path.join(docs, "COORDINATION-BOARD.md"), "w", encoding="utf-8") as f:
            f.write(BOARD)
        shutil.copy(GATE, os.path.join(tmp, "coord-gate.py"))
        p = subprocess.run([sys.executable, "coord-gate.py"], cwd=tmp,
                           capture_output=True, text=True, timeout=60)
        board = open(os.path.join(docs, "COORDINATION-BOARD.md"), encoding="utf-8").read()
        # ACTIVE CLAIMS 段（ LEAD: 到下一个空行）——"未销号"断言用这一段，销了的不会在这。
        seg = board[board.find("LEAD:"):]
        seg = seg[:seg.find("\n\n")]
        ok = True
        if p.returncode != expect_exit:
            ok = False
        if expect_issue is not None and expect_issue not in board:
            ok = False
        if expect_issue is None and "ISSUES:" in board:
            ok = False
        if expect_conflict and "CONFLICT:" not in board:
            ok = False
        if not expect_conflict and "CONFLICT:" in board:
            ok = False
        for want in (expect_active or []):
            if want not in seg:
                ok = False
        print("%s %s (exit=%d%s)" % ("PASS" if ok else "FAIL", name, p.returncode,
                                     "" if ok else "\n--- board ---\n" + board[
                                         board.find("LEAD:"):board.find("```", board.find("LEAD:"))]
                                     + ("\n--- stderr ---\n" + p.stderr if p.stderr else "")))
        return ok
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


FUT = "2999-01-01T00:00:00Z"  # 远期时间戳：ttl 未过期，只测销号匹配


def claim(who, ttl, scope):
    return "[CLAIM] %s from=%s ttl=%sh scope=%s note=selftest" % (FUT, who, ttl, scope)


def closed(kind, scope, who="kilo", commit="deadbeef"):
    # 严格校验（2026-12-27+）要求 DONE 带合法 commit 且 from 与 CLAIM 一致。
    # selftest 临时目录不是 git 仓库 → 祖先校验自动跳过，只验格式与认领人一致。
    return "[%s] %s from=%s scope=%s commit=%s note=selftest" % (kind, FUT, who, scope, commit)


def claim_no_ttl(who, scope):
    return "[CLAIM] %s from=%s scope=%s note=selftest" % (FUT, who, scope)


def done_raw(scope, who="kilo", commit="deadbeef", ts=FUT):
    parts = ["[DONE]", ts, "from=%s" % who, "scope=%s" % scope]
    if commit is not None:
        parts.append("commit=%s" % commit)
    parts.append("note=selftest")
    return " ".join(parts)


PAST = "2020-01-01T00:00:00Z"  # 远期过去：ttl 必然过期，专用于过期判据回归


def claim_past(who, ttl, scope):
    return "[CLAIM] %s from=%s ttl=%sh scope=%s note=selftest" % (PAST, who, ttl, scope)


CASES = [
    # (名称, CLAIMS 行, 期望退出码, 期望 issue 子串(None=必须无 issues), 期望有 CONFLICT,
    #  必须仍出现在 ACTIVE CLAIMS 段的条目（=未被销号）)
    ("① 逐字相等销号",
     [claim("kilo", 8, "a/b.go,c.go"), closed("DONE", "a/b.go,c.go")], 0, None, False, None),
    ("② 尾斜杠规范化销号",
     [claim("kilo", 8, "a/b/"), closed("DONE", "a/b")], 0, None, False, None),
    ("③ 闭包目录粒度覆盖文件粒度（主修场景）",
     [claim("kilo", 8, "services/svc/internal/a/a.go,services/svc/internal/b/b_test.go,docs/CLAIMS.md"),
      closed("DONE", "services/svc/internal/,docs/CLAIMS.md")], 0, None, False, None),
    ("④ 闭包比认领窄不销",
     [claim("kilo", 8, "services/svc/"), closed("DONE", "services/svc/internal/a/a.go")], 0, None,
     False, ["services/svc/"]),
    ("⑤ 闭包缺元素不销",
     [claim("kilo", 8, "services/svc/,docs/CLAIMS.md"), closed("DONE", "services/svc/")], 0, None,
     False, ["services/svc/,docs/CLAIMS.md"]),
    ("⑥ 一闭包撞两认领均不销（候选唯一）",
     [claim("kilo", 8, "services/x/a.go"), claim("qoder", 8, "services/x/b.go"),
      closed("DONE", "services/x/")], 0, None, False, ["services/x/a.go", "services/x/b.go"]),
    ("⑦ 尾斜杠差异算重复认领",
     [claim("kilo", 8, "services/x/"), claim("qoder", 8, "services/x")], 1, None, True, None),
    ("⑧ 过期无闭环报 issue（未放宽）",
     [claim_past("kilo", 8, "services/never/closed.go")], 1, "CLAIM 过期未闭环", False, None),
    ("⑨ 新 CLAIM 缺 ttl 报 issue",
     [claim_no_ttl("kilo", "services/x/a.go")], 1, "CLAIM ttl 缺失或越界", False, None),
    ("⑩ 新 DONE 缺 commit 不销号",
     [claim("kilo", 8, "services/y/a.go"), done_raw("services/y/a.go", commit=None)], 1,
     "DONE commit 缺失或非法", False, ["services/y/a.go"]),
    ("⑪ 新 DONE commit 非法格式不销号",
     [claim("kilo", 8, "services/y/b.go"), done_raw("services/y/b.go", commit="tree-verified")], 1,
     "DONE commit 缺失或非法", False, ["services/y/b.go"]),
    ("⑫ 新 DONE from 与 CLAIM 不一致不销号",
     [claim("kilo", 8, "services/y/c.go"), done_raw("services/y/c.go", who="qoder")], 1,
     "认领人与 CLAIM 不一致", False, ["services/y/c.go"]),
    ("⑬ 历史 DONE（grandfather）缺 commit/from 不一致仍可销号",
     ["[CLAIM] %s from=kilo ttl=8h scope=legacy/x.go note=selftest" % PAST,
      "[DONE] 2020-01-02T00:00:00Z from=x scope=legacy/x.go note=selftest"], 0, None, False, None),
]


def main():
    if not os.path.exists(GATE):
        print("::error::找不到被测脚本 %s" % GATE)
        return 2
    results = [run_case(n, c, e, i, cf, ea) for n, c, e, i, cf, ea in CASES]
    bad = results.count(False)
    print("coord-gate-selftest: %d/%d PASS" % (len(results) - bad, len(results)))
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())