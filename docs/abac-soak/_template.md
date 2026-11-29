# ABAC M4 Soak 日报 — D<n> — <YYYY-MM-DD>

- 阶段/池：<D0-D8 staging shadow | D9-D13 prod-edge-a enforce>
- cohort：<n>/40 enforce，<m> shadow；agent 构建：<version/commit>
- 统计窗口：<UTC start> – <UTC end>；数据源：soak-report.py + 控制面访问日志 + agent 日志

| 指标 | 当日值 | 门槛 | 结论 |
|---|---|---|---|
| Bundle 304 占比 |  | ≥99% | PASS/HOLD/FAIL |
| Bundle 200/401/503 计数 |  | 200 仅在变更；401/503=0 |  |
| 签名校验失败 |  | 0 |  |
| Decision accepted / failed |  | failed 仅重启窗口 |  |
| Decision dropped 率 |  | <0.1% |  |
| 上传滞后 p95（在线） |  | ≤30s |  |
| 上传滞后 p95（离线，参考） |  | 单列 |  |
| Fixture 分歧 |  | 0 |  |
| Live 分歧（100 样本）/覆盖率 |  | 0 / ≥95% |  |
| ABAC 归因任务失败率 |  | <0.1% |  |
| 无法解释的 deny |  | 0 |  |
| ABAC 相关 error 日志 |  | 无法解释=0 |  |
| 回滚演练 TTR（D7） |  | ≤5 分钟 |  |

## 事件与处置
- <无 / 事件、时间、影响、处置、回滚与否>

## 签字
- 值班 SRE（记录/初签）：
- ABAC 模块 owner（复核）：
- 项目 owner（D8 / D13 必签）：

## Bundle 统计（控制面访问日志）
- GET /api/v1/agent/abac-bundle：200= / 304= / 401= / 403= / 503=
- 稳态 304 占比 = 304 / (200 + 304)：
- distinct bundle_id（当日每 agent）：

## TTR（回滚演练）
- T0（指令下发）：<UTC>
- T1（最后一台恢复）：<UTC>
- TTR = T1 - T0：≤5 分钟
- 失败设备：<无 / 列表>
- 恢复验证：cohort 不再出现 `abac denied:`；任务恢复执行；2 个上报周期后无新决策行

## 回滚记录
- 是否触发回滚：<否 / 是，动作、时间、验证>
- 回滚杠杆：kill switch → mode=off → 缩小 selector → 策略内容回退
- 处置结果：<...>
