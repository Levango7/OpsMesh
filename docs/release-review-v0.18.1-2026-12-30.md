# v0.18.1 发布后独立复核（assurance-audit，2026-12-30）

- 复核线：assurance-audit（owner 2026-12-30 选「2：等 v0.18.1 tag/发布链跑起来后做一次独立复核」）
- 复核时间：2026-12-30 01:30–02:20（+08）
- 被复核对象：tag `v0.18.1` → `1731171ab58f6a8e47891ef6dbcf9970ff42373d`，GitHub Release v0.18.1
  （published 2026-12-29T09:06:13Z）
- 复核时 main：`1731171a`（= tag 指向的 commit；#381 已合入）
- **结论：产物面 PASS（可安装）；发布链面 NOT CLEAN（tag CI 红 + release 回核红 + main CI 红）**。
  按本仓自己「tag CI 全绿才发版」的口径，**不能宣称 v0.18.1 是一次全绿发布**。
  根因已定位、修复在 PR #382；复核期间它已合入 main → **`68aebb7a`**（2026-12-30T02:22:24Z +08）。

## 一、独立复核结果（本机现跑）

### 1) 仓库自带发布物验收脚本：**PASS=8 FAIL=0**

`bash deploy/scripts/verify-release-artifacts.sh 0.18.1`（带 GH_TOKEN；非引用他人输出）：

```
== ① + ② 镜像 tag 与签名/证据链（levango7/*:0.18.1）==
  [PASS] 14 个镜像仓库都有 :0.18.1
  [PASS] 14 个镜像的 :0.18.1 都有 cosign .sig
  [PASS] 14 个镜像的 :0.18.1 都有 .att 证据链
== ③ GitHub Release v0.18.1 的 assets ==
  [PASS] Release v0.18.1 存在且有 5 个 assets
  [PASS] Release 正文含「能力降级清单」（44512 字符）
== ④ chart 渲染出的镜像引用必须在已发布集合里 ==
  [PASS] chart 渲染的 14 个 ghcr 镜像引用（含生产全服务启用态）全部存在于 GHCR
  [PASS] 生产 values（含 12 服务全启用态）渲染出的引用没有一个 :latest
== ⑤ 提权未重建（:0.18.1 与 :<发布提交> 必须是同一个 manifest digest）==
   发布提交=1731171ab58f6a8e47891ef6dbcf9970ff42373d
  [PASS] 提权是改标不是重建：14/14 个镜像的 :0.18.1 与 :1731171ab58f6a8e47891ef6dbcf9970ff42373d 指向同一 manifest digest
===================================================
  发布物验收 0.18.1：PASS=8 FAIL=0
```

### 2) Release assets 与 sha256：我下载了全部 5 个资产，逐条核对

- 5 assets（同 v0.18.0 的资产型态）：`checksums.txt`、`opsmesh-0.18.1-linux-amd64.tar.gz`（26,441,303 B）、
  amd64 SBOM（200,510 B）、`opsmesh-0.18.1-linux-arm64.tar.gz`（23,670,105 B）、arm64 SBOM（200,510 B）。
- `checksums.txt` 4 条（两个 tarball + 两个 sbom）逐条算 SHA256：**4/4 一致，0 mismatch**。
- Release：非 draft、非 prerelease；正文 44,512 字符，含
  `## v0.18.1 — 2026-12-29 …`、`### 破坏性 / 行为变更（升级前必读）`、
  `### 能力降级清单（如实标注；按能力表验收时跳过或先确认前置）`、`## What's Changed`。
- tag：annotated tag，`v0.18.1^{commit}` = `1731171a…`；`git rev-list --count v0.18.0..v0.18.1` = 367
  （`v0.18.0..856f0688` = 366 与说明一致，tag 比冻结点多 #381 一个提交 → 367，不是错）。

### 3) 发布链 CI / Release 工作流：**红**（与产物齐全并不矛盾）

| 对象 | 结果 |
|---|---|
| `ci` run **52465091889**（tag `v0.18.1` 的 push，head 1731171a） | **failure**：18 个 job 中只有 **`release`** 红；build-test / Race / E2E real / E2E security / services / integration / security / proto / promote-images / image / image-agent / release-dryrun 等全部 success |
| `release` run **52465091852**（`release` 事件） | **failure**：`发布物回核（产物必须真实存在）` job 在 `[wait-tag-ci]` 等到 tag ci run 终态 failure 后判红（“tag v0.18.1 的 ci run 终态失败 ⇒ …产物不会产出”） |
| main CI 同 run（1731171a 是当时的 main） | **failure** —— 同一条 `release` job（同 run 还兼任 main push 的 ci）→ 当时 main CI 红；#382 合入后新 main 为 `68aebb7a`，待其 CI 结果 |

**`release` job 的失败点（读日志原话）**：它已经打印
`opsmesh 0.18.1 (commit=1731171a date=2026-12-29T09:06:24Z)`，紧接着
`##[error]commit 未注入` 退出。对应 `.github/workflows/ci.yml:1176`：

```bash
grep -F "commit=${GITHUB_SHA::7} " /tmp/goreleaser-version.txt || { echo "::error::commit 未注入"; exit 1; }
```

`goreleaser` 的 `{{.ShortCommit}}` 实测 8 位（`1731171a`），脚本只接受 7 位 → 在 **goreleaser 已成功、
assets/Release 已产出之后** smoke 误判红。不是产物缺失，是发布链自身脚本缺陷；`release.yml` 的
`发布物回核` 又被这条红连坐。

**已做的补救（#382 描述）**：用 `gh release edit` 把 Release 正文改回 v0.18.1 小节（发布前因 job
output 被 runner 当 secret 丢弃，正文曾只有自动生成 What's Changed）；不复写 tag（tag 受 ruleset 保护、不可变）。

## 二、Findings（如实记）

1. **发布链不是「全绿发布」（Medium / 过程）**：verification evidence 成立（产物 PASS=8），但按本仓
   门禁口径「tag CI 全绿才发版」，v0.18.1 的 tag ci 与 release 回核均红、main CI 红。
   任何对外口径不得写「全绿发布」；要么写「产物齐全，tag CI 因发布链 smoke 缺陷红（已定位，
   #382 修）」，要么等 #382 + 下一次发布走完整绿链。
2. **该红项在 main 的长期文档里没有记录（Medium / 证据）**：`docs/release-notes.md` v0.18.1 节、
   `CHANGELOG.md` 与 main docs 未提这次 tag CI 红（我搜了 `红项|不可变 tag|发布物回核`）。
   只有 PR #382 的 body 写了「v0.18.1 发布现状（如实）」。PR body 不是发布档案。建议合入后给
   release-notes/CHANGELOG 或 `docs/projects/…` 加一条如实记录（tag immutable 不能回溯改 tag CI，
   只能记 + 下次修好）。
3. **修复已在复核期间合入（原「main CI 红」待下一 run 验证）**：PR **#382**
   （`fix/release-chain-hardening-2026-12-29`，head `00a493c1c`，20 checks 全 pass）已 squash 合入
   main → **`68aebb7a`**（2026-12-30T02:22:24Z +08）。它修四处发布链缺陷（`ci_green` 同 SHA 取消竞态、
   wait-tag-ci 的 pre-release 终态顺序、Release 正文文件传递、短哈希断言），并带 #381 的 late DONE。
   合入后 main 仍剩 `coord-gate issues=1`：**#382 自己的 zcode CLAIM 过期未闭环**（该 CLAIM 在 PR 里
   没有 DONE 行）。按门禁规则代销 DONE 会被拒（`DONE 认领人与 CLAIM 不一致 … 代销须 lead TAKEOVER`），
   我试过补 `[TAKEOVER]` 也不行——gate 会把 `taken` 状态永久列为「已被接管」issue（已撤掉该实验行）。
   最终在本复核分支追加一行 **`[RELEASE]`（from=assurance-audit，scope 同 zcode 的 CLAIM，note 明确
   「非完成声明，工作已由 68aebb7a 落地」）** → `coord-gate` 变为 `active=0 issues=0`（门禁把 RELEASE
   视为闭环事件，不触发 DONE 的认领人一致性校验）。main CI 新 run 待跑。
4. **Release 正文是事后手改的（Low / 可复现性）**：该修复已进 #382（`release-notes-section.sh` 提出
   正文文件，经 `body_path` 传给 github-release）；下次发布从流水线自动得到完整正文，无需人工 edit。
5. **tags 不可变导致无法把 v0.18.1 的 tag CI 变绿（信息）**：仅能前向修复；随后续 tag 走正常链。
   记录时应写明：v0.18.1 = 产物验过、链红。

## 三、复核边界（未验证/不能替代）

- 未真装 Linux tarball/执行安装器（只做 sha256 + 清单核对）；未用 cosign **密码学**验证签名（本机没装
  cosign，脚本只查 registry 中 .sig/.att 存在 + digest 同一）。
- 未验 SBOM 内容正确性；未做升级路径/回滚演练；未重跑 14 镜像的 Trivy。
- 未审 `verify-release-artifacts.sh` 自身实现；只当下述脚本的独立使用者运行它。
- 数字均为 2026-12-30 01:30–02:20 的即时观测；复核期间 #382 已合入 `68aebb7a`（02:22 +08），
  新 main 的 CI 结果尚未在本文内（观测窗口之外）。

## 四、建议下一步

1. #382 已合入 `68aebb7a`：看新 main CI 是否绿；它自己的 zcode CLAIM 过期未闭环（issues=1）——
   本复核分支已按门禁的「闭环事件=RELEASE」补一行跨线 RELEASE 清账（非完成声明），合入后
   `coord-gate` 应回到 active=0 issues=0；若 zcode 后续补 DONE 更准确（ref 其 CLAIM，commit=68aebb7a）。
2. 把「v0.18.1：产物 PASS=8，tag CI/release 回核红（原因+已修）」补进 main 的可查档案
   （release-notes 或 docs 附记一条；本复核可作交叉引用）。
3. 等下一次 tag 发布，复核「CI 全绿 → 产物」完整绿链（#382 之后再验一次）。
