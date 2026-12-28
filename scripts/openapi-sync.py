#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""openapi-sync.py —— 从 controlplane 路由注册同步 docs/api/openapi.yaml 覆盖。

背景（2026-12-27 评估报告行动项「openapi 499 缺口」）：
docs/api/openapi.yaml 长期停在 12-11 快照（178 paths），而 internal/controlplane 实际注册
660+ 条 API 路由 → 约 490 条已上线路由不在契约文档里。人工逐条补写不现实；本脚本把
「已注册但未入 spec」的路由按统一模板补成最小诚实条目（path/method/tag/summary/
operationId/标准错误响应），既有人工手写条目一律不动（append-only）。

用法（stdlib only，无第三方依赖）：
  python3 scripts/openapi-sync.py            # 只报告缺口（与 --check 同义）
  python3 scripts/openapi-sync.py --check    # 有缺口退出码 1（CI 门禁 / 本地复核）
  python3 scripts/openapi-sync.py --write    # 追加缺失条目与所需 tag 定义

路由口径（与 docs/p5-delivery-hardening-checklist.md 的「controlplane 已注册 API 路由」一致）：
  扫描 internal/controlplane/*.go 非测试源码里的 mux.HandleFunc / mux.Handle 注册：
  - 字符串字面量路径；
  - `for _, t := range []string{...}` 循环内 `"前缀"+tt+"/后缀"` 动态路径按循环值展开。
  方法从 handler 函数体里的 http.MethodXxx 推断；推断不出时按路径形态兜底
  （前缀路由 /xxx/ → GET；其余 → POST，并在 description 里注明自动补全）。
"""

from __future__ import annotations

import glob
import os
import re
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SPEC = os.path.join(ROOT, "docs", "api", "openapi.yaml")
CP_DIR = os.path.join(ROOT, "internal", "controlplane")

FUNC_RE = re.compile(r"^func \(s \*Server\) (\w+)\(", re.M)
HTTP_METHOD_RE = re.compile(r"http\.Method([A-Za-z]+)")
ROUTE_CALL_RE = re.compile(r"(?:HandleFunc|\.Handle)\(")

# 路径首段 → 既有 tag 归并（未列出的首段直接作为新 tag）。
TAG_ALIASES = {
    "db": "databases",
    "mongo": "databases",
    "tsdb": "databases",
    "olap": "databases",
    "graph": "databases",
    "vector": "databases",
    "search": "databases",
    "cache": "databases",
    "middleware": "middleware",
    "storage": "storage",
    "network": "network",
    "netsec": "network",
    "dns": "network",
    "ntp": "network",
    "lb": "network",
    "ssh-trust": "network",
    "security": "security",
    "abac": "security",
    "monitor": "monitoring",
    "os": "system",
    "docker": "system",
    "container": "system",
    "hardware": "system",
    "virt": "system",
    "kernel": "system",
    "webcontainer": "system",
    "ai": "aiops",
    "gpu": "aiops",
    "script": "scripts",
    "alert-inhibit-candidates": "alert-rules",
    "deploy": "deploys",
    "harbor": "deploys",
    "env": "config",
    "fileshare": "storage",
    "data": "data",
    "governance": "data",
    "etl": "data",
    "lakehouse": "data",
    "cicd": "automation",
    "ansible": "automation",
}


def _parse_go_args(s: str, start: int):
    """从 '(' 之后的位置起解析顶层逗号分隔参数，返回 (args, 结束位置)。"""
    depth = 0
    args = []
    cur = []
    i = start
    instr = None
    while i < len(s):
        c = s[i]
        if instr:
            cur.append(c)
            if instr == '"' and c == "\\" and i + 1 < len(s):
                cur.append(s[i + 1])
                i += 2
                continue
            if c == instr:
                instr = None
        elif c in '`"':
            instr = c
            cur.append(c)
        elif c in "([{":
            depth += 1
            cur.append(c)
        elif c in ")]}":
            if depth == 0 and c == ")":
                args.append("".join(cur).strip())
                break
            depth -= 1
            cur.append(c)
        elif c == "," and depth == 0:
            args.append("".join(cur).strip())
            cur = []
        else:
            cur.append(c)
        i += 1
    return args, i


def _handler_comments(files):
    """handler 函数名 → 紧邻其上的 doc 注释（单行/多行合并）。"""
    out = {}
    for fn in files:
        lines = open(fn, encoding="utf-8").read().splitlines()
        for idx, line in enumerate(lines):
            m = re.match(r"^func \(s \*Server\) (\w+)\(", line)
            if not m:
                continue
            j = idx - 1
            while j >= 0 and lines[j].strip().startswith("//"):
                j -= 1
            doc = " ".join(x.strip().lstrip("/").strip() for x in lines[j + 1 : idx] if x.strip() != "//")
            out[m.group(1)] = doc.strip()
    return out


def scan_routes():
    """返回 {path: set(handler|None)}（仅 controlplane 顶层包，与 ~665 口径一致）。"""
    files = sorted(f for f in glob.glob(os.path.join(CP_DIR, "*.go")) if not f.endswith("_test.go"))
    bodies = {}
    func_re = re.compile(r"^func \(s \*Server\) (\w+)\(", re.M)
    for fn in files:
        txt = open(fn, encoding="utf-8").read()
        marks = [(m.start(), m.group(1)) for m in func_re.finditer(txt)]
        for i, (st, name) in enumerate(marks):
            en = marks[i + 1][0] if i + 1 < len(marks) else len(txt)
            bodies[name] = txt[st:en]
    routes = {}
    for fn in files:
        txt = open(fn, encoding="utf-8").read()
        for m in ROUTE_CALL_RE.finditer(txt):
            args, _ = _parse_go_args(txt, m.end())
            if len(args) < 2:
                continue
            a0, a1 = args[0], args[1]
            paths = []
            lit = re.fullmatch(r'"([^"]*)"', a0)
            if lit:
                if lit.group(1).startswith("/"):
                    paths = [lit.group(1)]
            else:
                mm = re.fullmatch(r'"([^"]*)"\s*\+\s*(\w+)\s*\+\s*"([^"]*)"', a0)
                if mm:
                    pre, var, suf = mm.group(1), mm.group(2), mm.group(3)
                    before = txt[: m.start()]
                    loops = list(
                        re.finditer(
                            r"for\s+_,\s*" + re.escape(var) + r"\s*:=\s*range\s*\[\]string\{([^}]*)\}",
                            before,
                        )
                    )
                    if loops:
                        vals = re.findall(r'"([^"]*)"', loops[-1].group(1))
                        paths = [pre + v + suf for v in vals]
            if not paths:
                continue
            hm = re.search(r"s\.(handle\w+)", a1)
            handler = hm.group(1) if hm else None
            for p in paths:
                routes.setdefault(p, set()).add(handler)
    return files, bodies, routes


def methods_for(handler, bodies, depth=0, seen=None):
    """从 handler 函数体推断 HTTP 方法（http.MethodXxx）；无直接引用时跟随
    `s.handleY(...)` 委托（≤3 层，防循环）——大量 *_ops handler 是
    `s.handleX(w, r, "type")` 薄壳，真正的方法判定在公共 handleX 里。"""
    if not handler or handler not in bodies:
        return set()
    body = bodies[handler]
    direct = {m.group(1) for m in HTTP_METHOD_RE.finditer(body)}
    if direct or depth >= 3:
        return direct
    seen = set(seen or ())
    if handler in seen:
        return set()
    seen.add(handler)
    out = set()
    for m in re.finditer(r"s\.(handle\w+)\(", body):
        callee = m.group(1)
        if callee == handler:
            continue
        out |= methods_for(callee, bodies, depth + 1, seen)
    return out


def tag_for(path):
    segs = [s for s in path.split("/") if s]
    first = segs[2] if len(segs) > 2 and segs[0] == "api" and segs[1] == "v1" else (segs[0] if segs else "root")
    return TAG_ALIASES.get(first, first)


EXISTING_PATH_RE = re.compile(r"^  (/[^\s:]*):\s*$", re.M)
EXISTING_OPID_RE = re.compile(r"^\s+operationId:\s*(\S+)\s*$", re.M)


def read_spec():
    txt = open(SPEC, encoding="utf-8").read()
    paths = set(EXISTING_PATH_RE.findall(txt))
    opids = set(EXISTING_OPID_RE.findall(txt))
    tags = set(re.findall(r"^  - name:\s*([A-Za-z0-9_.-]+)\s*$", txt.split("\npaths:\n")[0], re.M))
    return txt, paths, opids, tags


def slug(path):
    s = path.strip("/").replace("/", "-").replace("{", "").replace("}", "")
    s = re.sub(r"[^A-Za-z0-9_-]", "-", s)
    return s


# 少量路由注册在子包 mux（deploy/orchestration）或静态资源上，源码扫描不到
# http.MethodXxx 线索——按人工核对过的确定性集合列出（避免逐条猜）。
METHOD_OVERRIDES = {
    "/": {"GET"},
    "/assets/": {"GET"},
    "/debug/pprof/": {"GET"},
    "/api/v1/deploys": {"GET", "POST"},
    "/api/v1/deploys/": {"GET", "POST", "PUT", "DELETE"},
    "/api/v1/workflows": {"GET", "POST"},
    "/api/v1/workflows/": {"GET", "POST", "PUT", "DELETE"},
}


def build_entries(missing, routes, bodies, comments, opids):
    """为缺失路径生成 YAML 文本片段；返回 (snippet_lines, new_tags, stats)。"""
    lines = []
    new_tags = set()
    stats = {"unknown_method": [], "no_handler": []}
    used_opids = set(opids)
    for p in sorted(missing):
        handlers = sorted(h for h in routes[p] if h)
        ms = set(METHOD_OVERRIDES.get(p, set()))
        for h in handlers:
            ms |= methods_for(h, bodies)
        if not ms:
            # 注释里常写明「处理 GET /api/v1/...」或「处理 POST/DELETE /api/...」——最后的源码级线索
            for h in handlers:
                cm = re.search(
                    r"\b((?:GET|POST|PUT|DELETE|PATCH)(?:\s*/\s*(?:GET|POST|PUT|DELETE|PATCH))*)\s+/",
                    comments.get(h, ""),
                )
                if cm:
                    ms = {x.strip() for x in cm.group(1).split("/")}
                    break
        if not ms:
            if p.endswith("/"):
                ms = {"GET"}
            else:
                ms = {"POST"}
            stats["unknown_method"].append(p)
        if not handlers:
            stats["no_handler"].append(p)

        tag = tag_for(p)
        new_tags.add(tag)

        # summary：优先取 handler 注释首句（去掉开头的 handler 名）；无注释时用 handler 名兜底。
        summary = ""
        for h in handlers:
            doc = comments.get(h, "")
            if doc:
                text = doc
                if text.startswith(h + " "):
                    text = text[len(h) + 1 :].strip()
                summary = re.split(r"[。\n]", text)[0].strip()
                break
        if not summary:
            summary = f"{handlers[0] if handlers else slug(p)} 接口（自动补全，未人工细化）"
        summary = summary[:120]

        lines.append("  # openapi-sync: auto-generated（路由覆盖补全；人工细化后可去掉本行）")
        lines.append(f"  {p}:")
        for method in sorted(ms, key=lambda x: ["GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"].index(x) if x in ("GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS") else 99):
            base = handlers[0] if handlers else "route_" + slug(p).replace("-", "_")
            opid = base if method == "GET" or len(ms) == 1 else f"{base}_{method.lower()}"
            if opid in used_opids:
                opid = f"{opid}_{slug(p).replace('-', '_')}"[:80]
            n = 2
            while opid in used_opids:
                opid = f"{opid}_{n}"
                n += 1
            used_opids.add(opid)
            desc = "自动补全条目（openapi-sync.py）：来自路由注册扫描，响应 schema 未人工细化。"
            if p.endswith("/"):
                desc += " 前缀/子路径路由，handler 内部按方法与子路径分派。"
            lines.append(f"    {method.lower()}:")
            lines.append(f"      tags: [{tag}]")
            lines.append(f"      summary: {yaml_scalar(summary)}")
            lines.append(f"      description: {yaml_scalar(desc)}")
            lines.append(f"      operationId: {opid}")
            lines.append("      responses:")
            lines.append("        '200':")
            lines.append("          description: 成功（响应体以 handler 实现为准）")
            lines.append("        '400':")
            lines.append("          $ref: '#/components/responses/BadRequest'")
            lines.append("        '401':")
            lines.append("          $ref: '#/components/responses/Unauthorized'")
            lines.append("        '403':")
            lines.append("          $ref: '#/components/responses/Forbidden'")
    return lines, new_tags, stats


def yaml_scalar(s):
    """安全输出 YAML 标量：含特殊字符/引号/冒号时用双引号并转义。"""
    if re.search(r'[:#\[\]{}&*!|>\'"%@`,]', s) or s.strip() != s or s == "":
        return '"' + s.replace("\\", "\\\\").replace('"', '\\"') + '"'
    return s


def main():
    args = sys.argv[1:]
    write = "--write" in args
    check = "--check" in args or not write
    files, bodies, routes = scan_routes()
    comments = _handler_comments(files)
    txt, paths, opids, tags = read_spec()
    missing = sorted(p for p in routes if p not in paths)
    print(f"openapi-sync: 已注册 {len(routes)} 条路径 / spec {len(paths)} 条 / 缺口 {len(missing)} 条")
    if not missing:
        return 0
    if not write:
        for p in missing[:20]:
            print("  missing:", p)
        if len(missing) > 20:
            print(f"  ...（其余 {len(missing) - 20} 条）")
        return 1 if check else 0

    snippet, new_tags, stats = build_entries(missing, routes, bodies, comments, opids)
    if stats["unknown_method"]:
        print(f"  note: {len(stats['unknown_method'])} 条路由方法未能从源码推断，按路径形态兜底（POST/前缀 GET）")
    if stats["no_handler"]:
        print(f"  note: {len(stats['no_handler'])} 条路由无 s.handleX handler（mux/闭包/包装器）")

    add_tags = sorted(t for t in new_tags if t not in tags)
    tag_lines = []
    for t in add_tags:
        tag_lines.append(f"  - name: {t}")
        tag_lines.append(f"    description: {t} 领域接口（openapi-sync 自动补全分组）")

    out = txt
    if tag_lines:
        # 插到 paths: 之前（tags 段末尾）
        marker = "\npaths:\n"
        assert marker in out, "openapi.yaml 缺少顶层 paths: 段"
        out = out.replace(marker, "\n" + "\n".join(tag_lines) + marker, 1)
    marker = "\ncomponents:\n"
    assert marker in out, "openapi.yaml 缺少顶层 components: 段"
    out = out.replace(marker, "\n" + "\n".join(snippet) + "\n" + marker, 1)
    open(SPEC, "w", encoding="utf-8", newline="\n").write(out)
    print(f"  wrote {len(missing)} paths, +{len(add_tags)} tags")
    return 0


if __name__ == "__main__":
    sys.exit(main())
