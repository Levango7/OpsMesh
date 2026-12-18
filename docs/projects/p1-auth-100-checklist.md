# P1 Auth 100% Execution Checklist — 2026-11-30

> **2026-12-17 状态注记**：auth 100% 切流执行**从未发生**，本清单所有条目保持未勾。
> 前置条件未满足，至少包括：① 批次 A（单用户试切）后的 3 个工作日双轨观察窗未执行、无「continue」签署记录；② OTP 投递渠道未拍板、凭证文件交接流程未落实；③ 回滚演练（`cutover-unroute` 软/硬回退实测）与 7 天双轨基线冻结未完成。
> 执行窗口与排期以 `docs/projects/TD-60-cutover-schedule.md` 为准，重新启动前须先过 §1 前置门禁。

> Owner: auth owner · Date: 2026-11-30 (Monday) · Scope doc: `docs/projects/p1-auth-100-checklist.md`
> Claim: `[CLAIM] 2026-11-29T21:00:00Z from=kilo ttl=8h scope=docs/projects/p1-auth-100-checklist.md`

## 0. References

- Runbook: `docs/td60-auth-cutover-runbook.md` (rollback §3, rollback criteria §5)
- Consistency gate: `scripts/td60-consistency.py` (baseline `scripts/td60-consistency-baseline.json`)
- Coordination gate: `scripts/coord-gate.py`
- Schedule: `docs/projects/TD-60-cutover-schedule.md` §5 (2026-11-30 row)
- Delivery schedule: `docs/projects/delivery-schedule-2026-11-19.md` (auth 100% row)
- r2 rehearsal report: `docs/auth-dualstack-rehearsal-2026-11-19-r2.md`

## 1. Prerequisites (all must be green before writing roster)

- [ ] r2 9 gates G1-G9 PASS (see `docs/auth-dualstack-rehearsal-2026-11-19-r2.md` §2)
- [ ] OTP delivery path verified: `cutover-migrate` emits per-user OTP to `--credentials-out` (0600); delivery channel to user confirmed; file deleted after handoff
- [ ] Redis session store enabled: `AUTH_SVC_SESSION_STORE_ENABLED=true`, `AUTH_SVC_REDIS_ADDR` reachable, `redis-cli PING` = PONG; revoke verified (G7)
- [ ] 7-day baseline frozen since 2026-11-19 (login failure rate, 5xx, 429, p95 latency recorded per tenant)
- [ ] Rollback drill executed: `cutover-unroute --users ... --dry-run` then live run on a test user; soft rollback effective within 20-23s; hard rollback (empty roster + restart) within 4-6s
- [ ] Batch A (2026-11-25 one non-admin user) passed 3-workday observation; sign-off "continue" recorded
- [ ] `AUTH_SVC_PROXY_ENABLED=true` on controlplane; roster loader reports `count=<batch>` with no `admin` entry

## 2. Roster steps (remaining users + incremental ownership)

- [ ] Export remaining (non-admin, non-batch-A) active users list; exclude `admin` (reserved; never in roster)
- [ ] Run `cutover-migrate --users <remaining>` with `--force-change` and `--credentials-out <secure-path>`; verify `新建 N · 收编 0 · 失败 0`
- [ ] Append migrated users to `AUTH_CUTOVER_ROSTER_FILE`; loader reports `count=<total>`; no `admin` line
- [ ] Hand off OTPs via secure channel; delete credentials file; record handoff timestamp
- [ ] Set `AUTH_SVC_OWNS_NEW_ACCOUNTS=true` in compose/env; restart controlplane
- [ ] Verify `GET /api/v1/admin/service-routing` shows auth owned by auth-svc
- [ ] Verify `POST /api/v1/users` returns 409 with auth-svc guidance when ownership flag is true
- [ ] Run `scripts/td60-consistency.py` (with baseline) — no new unbaselined P0

## 3. Hourly observations and metrics (2026-11-30 ~ 2026-12-04, 5 workdays)

Record every hour during business hours (at minimum once per hour at peak):

- [ ] Login success / failure count and failure rate vs baseline (+0.5pp threshold)
- [ ] HTTP 5xx on auth endpoints (target 0)
- [ ] 429 count and whether sustained > 5 min
- [ ] p95 login latency
- [ ] Refresh success rate; session revoke correctness
- [ ] Route log: roster users routed to auth-svc; admin stays local (0 admin route lines)
- [ ] Log observation entry with timestamp + operator initials in evidence artifact

Rollback triggers (any hit => stop batch, rollback per §4): failure rate +0.5pp; sustained 5xx; 429 > 5 min; tenant isolation breach; data mismatch on list/detail/count.

## 4. Rollback commands and verification

Soft rollback (preferred, per-user/batch):

```bash
opsmesh cutover-unroute --users <user1,user2,...> --dry-run \
  --roster-file "$AUTH_CUTOVER_ROSTER_FILE" --auth-svc-url http://auth-svc:8100 \
  --auth-svc-admin-password '***'
# then execute (remove --dry-run); effective within 20-23s
opsmesh cutover-unroute --users <user1,user2,...> \
  --roster-file "$AUTH_CUTOVER_ROSTER_FILE" --auth-svc-url http://auth-svc:8100 \
  --auth-svc-admin-password '***'
```

Hard rollback (domain-level):

```bash
# set AUTH_CUTOVER_ROSTER_FILE= (empty) in compose; restart controlplane
# roster empty => all login back to local controlplane
```

Verification after rollback:

- [ ] Roster file shows `# cutover-unroute <time> removed=N` audit line
- [ ] Affected users can log in with original local password (local shape body with `token`)
- [ ] `/me` returns local-validated session; no half-dead state after one full round-trip
- [ ] Notify affected users "re-login once"; no re-cut within 24h
- [ ] Record rollback reason + root cause + remediation before any re-cut

## 5. Evidence artifacts and sign-off

Artifacts to collect (store under `docs/projects/evidence/p1-auth-100-2026-11-30/` or attached):

- [ ] r2 gate report reference + G1-G9 PASS confirmation
- [ ] Roster file before/after diff (no admin entry)
- [ ] `cutover-migrate` output (新建/收编/失败 counts)
- [ ] Credentials file deletion confirmation (no secret retained)
- [ ] Hourly observation log (5 workdays)
- [ ] Metrics snapshot: baseline vs post-cutover (failure rate, 5xx, 429, p95)
- [ ] Consistency gate output (`scripts/td60-consistency.py`)
- [ ] Coordination gate output (`scripts/coord-gate.py`): issues=0 conflict=0 blocked=0
- [ ] Rollback drill record (if executed during window)

Sign-off:

- [ ] Auth owner: ____________________  date: __________
- [ ] Observer / on-call: _____________  date: __________
- [ ] Project owner (final): ___________  date: __________

## 6. Post-completion

- [ ] If 5 workdays stable with zero rollback triggers: proceed to old-impl removal (2026-12-07) per schedule §5
- [ ] Update `docs/tech-debt.md` TD-60 row (requires owner explicit approval; coordination line only)
- [ ] Release claim on `docs/projects/p1-auth-100-checklist.md` scope via `[RELEASE]`/`[DONE]` in `docs/CLAIMS.md`
