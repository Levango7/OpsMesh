# coord-gate.py — 协作板门禁脚本（v2）
# 解析 docs/CLAIMS.md + docs/INBOX-*.md，把「当前状态」块回写进 docs/COORDINATION-BOARD.md。
# 退出码：0 干净 / 1 有未决项（issue/conflict/blocked）/ 2 结构错误。无三方依赖。
#
# 行为不变量（改判据前先想明白）：
# - 同 scope 存活 CLAIM 只许一个（逐字或规范化元素集合相同）；DISPATCH 含 scope 时视为一次性 CLAIM（有效期到 ddl）。
# - 闭环事件 = RELEASE/DONE/TAKEOVER/LANDED，均须带 scope=；与 CLAIM 的 scope 逐字一致、
#   或闭包**全覆盖**认领元素（元素相等或闭包为认领的祖先目录——DONE 用目录粒度关文件粒度
#   CLAIM 即此路径）才销号（候选唯一才销；部分覆盖/闭包更窄/元素空缺均不销）。
# - CLAIM 过期无闭环 ⇒ issue；DISPATCH 过 ddl 无 STATUS/DONE ⇒ issue。
# - BLOCKED 未销号 ⇒ issue（lead 用 [NOTE] 或新 [DISPATCH] 裁定后由执行线 [STATUS] 销）。
# - 旧档案 docs/INBOX-ZCODE.md / docs/INBOX-LEVANGO.md 照常解析（历史行重放闭环）。
# - 严格校验（STRICT_FROM=2026-12-27T00:00:00Z 之后的事件；更早条目 grandfather 按旧口径）：
#     * CLAIM 必须带合法 ttl（1h..24h）；时间戳必须可解析；
#     * DONE 必须带 commit=（7-40 位小写 hex）、commit 须为 HEAD 祖先（git 仓库内）、
#       且 from 与 CLAIM 的 from 一致；任一不满足则不销号并报 issue。
#   （2026-12-27 评估报告行动项：账本 commit/ttl/from 此前可被纯文本任意填写绕过。）
# - 必须在仓库根目录运行；读写目标固定为 docs/ 下的字面相对路径，realpath 不越界。

import re, sys, glob, datetime, os, subprocess

CWD = os.path.realpath(".")


def guard(rel):
    """字面相对路径 + realpath 校验：拒绝 '..'，拒绝越出当前目录。"""
    parts = rel.replace("\\", "/").split("/")
    if ".." in parts or os.path.isabs(rel):
        print("::error::非法路径 %s" % rel)
        sys.exit(2)
    real = os.path.realpath(rel)
    if not real.startswith(CWD + os.sep):
        print("::error::路径越界 %s" % rel)
        sys.exit(2)
    return real


DOC = guard("docs/COORDINATION-BOARD.md")
if not os.path.exists(DOC):
    print("::error::请在仓库根目录运行（找不到 docs/COORDINATION-BOARD.md）")
    sys.exit(2)

LOGS = [guard("docs/CLAIMS.md")]
for name in ["docs/INBOX-ZCODE.md", "docs/INBOX-LEVANGO.md", "docs/INBOX-KILO.md",
             "docs/INBOX-WORKBUDDY.md", "docs/INBOX-QODER.md"]:
    p = guard(name)
    if os.path.exists(p):
        LOGS.append(p)
_INBOX_DIR = os.path.realpath("docs")
for extra in sorted(glob.glob(os.path.join(_INBOX_DIR, "INBOX-*.md"))):
    if extra not in LOGS:
        LOGS.append(extra)

KINDS = "CLAIM|RELEASE|DONE|TAKEOVER|CONFLICT|DISPATCH|STATUS|BLOCKED|NOTE|ROLE|LANDED"
LINE = re.compile(r"^\[(%s)\]\s+(\S+)\s+(.*)$" % KINDS)


def norm(t):
    return t.replace("\ufeff", "").replace("\r\n", "\n").replace("\r", "\n")


def read(p):
    if not os.path.exists(p):
        return ""
    return norm(open(p, encoding="utf-8").read())


def parse_ts(ts):
    try:
        return (
            datetime.datetime.strptime(ts, "%Y-%m-%dT%H:%M:%SZ")
            .replace(tzinfo=datetime.timezone.utc)
            .timestamp()
        )
    except Exception:
        return 0.0


def kv(blob):
    out = {}
    for tok in blob.split():
        if "=" in tok:
            k, v = tok.split("=", 1)
            out[k] = v
    return out


def scope_elems(s):
    """scope= 串 → 规范化元素列表（保序去重、去尾斜杠）。
    目录粒度写法（services/x/ 或 services/x）与文件粒度（services/x/y.go）因此可比。"""
    seen, out = set(), []
    for x in s.split(","):
        e = x.strip().rstrip("/")
        if e and e not in seen:
            seen.add(e)
            out.append(e)
    return out


def _covers(c, k):
    """闭环节点 c 是否覆盖认领节点 k：相等，或 c 是 k 的祖先目录。
    按路径段判（k.startswith(c + "/")），不做裸前缀——避免 services/a 命中 services/ab。"""
    if c == k:
        return True
    return k.startswith(c + "/")


def scope_covers(closure_scope, claim_scope):
    """闭环保全：认领 scope 的每个元素都必须被闭包 scope 的某元素覆盖
    （相等或闭包为认领的祖先目录）。方向不可反（闭包比认领窄不销）、
    空缺不销（DONE 漏登 CLAIM 里的元素，如 docs/CLAIMS.md，关不上）。"""
    cset = scope_elems(closure_scope)
    kset = scope_elems(claim_scope)
    if not cset or not kset:
        return False
    return all(any(_covers(c, k) for c in cset) for k in kset)


def ttl_hours(blob):
    m = re.search(r"ttl=(\d+)h", blob)
    return int(m.group(1)) if m else 0


# 严格校验生效时点：早于此刻的历史条目按旧口径放行（grandfather），此刻及以后的事件须满足
# 强化判据（2026-12-27 评估报告：账本 commit/ttl/from 可被任意文本绕过）。
STRICT_FROM = datetime.datetime(2026, 12, 27, 0, 0, 0, tzinfo=datetime.timezone.utc).timestamp()
HEX_COMMIT = re.compile(r"^[0-9a-f]{7,40}$")

_git_repo_state = None


def commit_is_ancestor(sha):
    """commit 是否为 HEAD 的祖先。返回 True/False；非 git 仓库（selftest 临时目录）返回 None=跳过。"""
    global _git_repo_state
    if _git_repo_state is None:
        try:
            r = subprocess.run(["git", "rev-parse", "--is-inside-work-tree"],
                               capture_output=True, text=True, timeout=10)
            _git_repo_state = (r.returncode == 0 and r.stdout.strip() == "true")
        except Exception:
            _git_repo_state = False
    if not _git_repo_state:
        return None
    try:
        r = subprocess.run(["git", "merge-base", "--is-ancestor", sha, "HEAD"],
                           capture_output=True, timeout=15)
        return r.returncode == 0
    except Exception:
        return False


NOW = datetime.datetime.now(datetime.timezone.utc).timestamp()

claims = {}        # scope -> {who, ts, ttl_h, state, src, ddl_ts, ddl, by}
conflicts = set()
tasks = {}         # task id -> {to, by, ddl, ddl_ts, state, note, ts}
blocked = {}       # task id -> reason
status_notes = {}  # task id -> (ts, note)
lead = "?"
strict_issues = []  # 严格校验问题（close/claim 处理阶段收集，渲染前并入 issues）

# 先收集全部事件，按时间戳全局重放——跨文件的动作必须按时序合并，
# 否则旧档案 INBOX-*（解析序靠后）里的过期 CLAIM 关不上 CLAIMS.md 里的 RELEASE。
events = []
for path in LOGS:
    for line in read(path).splitlines():
        m = LINE.match(line)
        if not m:
            continue
        kind, ts, blob = m.groups()
        events.append((parse_ts(ts), kind, ts, blob))
events.sort(key=lambda e: e[0])

for _, kind, ts, blob in events:
        f = kv(blob)
        who = f.get("from", "?")
        # scope 取 blob 中首次出现（合规行 scope= 恒在 note= 前；note 内游离
        # "scope=" 文本会被 kv() 后覆盖成空串，导致销号静默失效）。
        m_scope = re.search(r"\bscope=(\S+)", blob)
        scope = m_scope.group(1) if m_scope else ""
        task = f.get("task", "")
        t = parse_ts(ts)
        if t <= 0 and kind in ("CLAIM", "DONE"):
            strict_issues.append("时间戳非法（须 YYYY-MM-DDTHH:MM:SSZ）：%s" % ts)

        if kind == "ROLE":
            if "lead" in f:
                lead = f["lead"]
            continue
        if kind == "NOTE":
            continue

        if kind in ("CLAIM", "DISPATCH") and scope:
            if kind == "CLAIM" and t >= STRICT_FROM:
                tv = f.get("ttl", "")
                tm = re.fullmatch(r"(\d+)h", tv)
                if not tm or not (1 <= int(tm.group(1)) <= 24):
                    strict_issues.append("CLAIM ttl 缺失或越界（须 1h..24h）：scope=%s ttl=%r" % (scope, tv))
            ddl = f.get("ddl", "")
            record = {
                "who": who if kind == "CLAIM" else f.get("to", "?"),
                "ts": t,
                "ttl_h": ttl_hours(blob) if kind == "CLAIM" else 0,
                "state": "open",
                "src": kind,
                "ddl_ts": parse_ts(ddl) if ddl else 0.0,
                "ddl": ddl,
                "by": who,
            }
            # 同 scope 重复认领：逐字相等或规范化元素集合相同（尾斜杠差异不算两个 scope）。
            dup = None
            for s2, c2 in claims.items():
                if c2["state"] == "open" and (s2 == scope or scope_elems(s2) == scope_elems(scope)):
                    dup = s2
                    break
            if dup is not None:
                conflicts.add(dup)
            claims[scope] = record

        if kind in ("RELEASE", "DONE", "TAKEOVER", "LANDED") and scope:
            target = None
            if scope in claims:
                target = scope
            else:
                # 逐字配不上再按覆盖面兜底：闭包须**全覆盖**认领元素（元素相等或闭包为
                # 认领的祖先目录——DONE 用目录粒度关文件粒度 CLAIM 即此路径）；
                # 候选唯一才销。部分覆盖不销、闭包比认领窄不销、空缺不销
                # （DONE 漏登 CLAIM 里的元素如 docs/CLAIMS.md 关不上）。
                cands = [s for s, c in claims.items()
                         if c["state"] == "open" and scope_covers(scope, s)]
                if len(cands) == 1:
                    target = cands[0]
            if target is not None:
                close_ok = True
                if kind == "DONE" and t >= STRICT_FROM:
                    sha = f.get("commit", "")
                    claim_who = claims[target]["who"]
                    if not HEX_COMMIT.match(sha):
                        strict_issues.append(
                            "DONE commit 缺失或非法（须 7-40 位小写 hex）：scope=%s commit=%r" % (scope, sha))
                        close_ok = False
                    elif who != claim_who:
                        strict_issues.append(
                            "DONE 认领人与 CLAIM 不一致（%s != %s）：scope=%s（代销须 lead TAKEOVER）" % (who, claim_who, scope))
                        close_ok = False
                    else:
                        anc = commit_is_ancestor(sha)
                        if anc is False:
                            strict_issues.append(
                                "DONE commit 不是 HEAD 祖先（未合入或伪造）：%s scope=%s" % (sha, scope))
                            close_ok = False
                if close_ok:
                    claims[target]["state"] = "taken" if kind == "TAKEOVER" else "closed"

        if kind == "DISPATCH" and task:
            tasks[task] = {
                "to": f.get("to", "?"),
                "by": who,
                "ddl": f.get("ddl", ""),
                "ddl_ts": parse_ts(f.get("ddl", "")) if f.get("ddl") else 0.0,
                "state": "open",
                "note": f.get("note", "")[:60],
                "ts": t,
            }
        elif kind == "STATUS" and task:
            status_notes[task] = (t, f.get("note", "")[:60])
        elif kind == "BLOCKED" and task:
            blocked[task] = f.get("reason", "?")[:60]
            if task in tasks:
                tasks[task]["state"] = "blocked"
        elif kind in ("DONE", "RELEASE") and task:
            if task in tasks:
                tasks[task]["state"] = "done"
            blocked.pop(task, None)

# --- 渲染状态块 ---

active, issues = [], []
issues.extend(strict_issues)
for scope, c in sorted(claims.items()):
    if c["state"] == "taken":
        issues.append("已被接管：%s（原认领 %s）" % (scope, c["who"]))
    elif c["state"] == "closed":
        continue
    elif c["src"] == "DISPATCH":
        if c["ddl_ts"] and NOW > c["ddl_ts"]:
            issues.append("DISPATCH 过 ddl 未闭环：%s <- %s（ddl %s）" % (scope, c["who"], c["ddl"] or "?"))
        else:
            active.append("  %-46s <- %s  (dispatch by %s, ddl %s)" % (scope, c["who"], c["by"], c["ddl"] or "-"))
    else:
        if c["ttl_h"] and c["ts"] and (NOW - c["ts"]) > c["ttl_h"] * 3600:
            issues.append("CLAIM 过期未闭环：%s（认领人 %s，ttl %dh）" % (scope, c["who"], c["ttl_h"]))
        else:
            active.append("  %-46s <- %s  (ttl=%dh by %s)" % (scope, c["who"], c["ttl_h"], c["by"]))

for s in list(conflicts):
    if claims.get(s, {}).get("state") != "open":
        conflicts.discard(s)

task_lines = []
for tid, k in sorted(tasks.items()):
    if k["state"] == "done":
        continue
    extra = ""
    if tid in status_notes:
        extra = " last='%s'" % status_notes[tid][1]
    task_lines.append("  %s <- %s  [%s] ddl=%s note=%s%s" % (tid, k["to"], k["state"], k["ddl"] or "-", k["note"], extra))
    if k["state"] == "open" and k["ddl_ts"] and NOW > k["ddl_ts"]:
        issues.append("任务过 ddl 未闭环：%s <- %s（ddl %s）" % (tid, k["to"], k["ddl"]))

for tid, reason in sorted(blocked.items()):
    issues.append("BLOCKED 未销号：%s（%s）" % (tid, reason))

block = ["LEAD: %s" % lead, "ACTIVE CLAIMS:"]
block.append("\n".join(active) if active else "  (无)")
block.append("")
block.append("TASKS:")
block.append("\n".join(task_lines) if task_lines else "  (无)")
if issues:
    block += ["", "ISSUES:"] + ["  " + i for i in issues]
if conflicts:
    block.append("")
    block.append("CONFLICT: 同 scope 重复认领：" + ", ".join(sorted(conflicts)))
block_txt = "\n".join(block)

doc = read(DOC)
m = re.search(r"```\nLEAD:.*?```", doc, re.S)
if not m:
    m = re.search(r"```\nACTIVE CLAIMS:.*?```", doc, re.S)
if not m:
    m = re.search(r"```\n（待门禁脚本首次回写）\n```", doc, re.S)
if not m:
    print("::error::docs/COORDINATION-BOARD.md 未找到状态块")
    sys.exit(2)
with open(DOC, "w", encoding="utf-8", newline="\n") as fh:
    fh.write(doc[: m.start()] + "```\n" + block_txt + "\n```" + doc[m.end():])

bad = len(issues) + len(conflicts) + len(blocked)
print(
    "coord-gate: lead=%s active=%d tasks=%d issues=%d conflict=%d blocked=%d"
    % (lead, len(active), len(task_lines), len(issues), len(conflicts), len(blocked))
)
sys.exit(1 if bad else 0)
