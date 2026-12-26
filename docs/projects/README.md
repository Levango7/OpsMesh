# OpsMesh 立项索引（docs/projects）

> 本目录存放**跨多批次、需要独立排期与验收**的项目的立项书（charter）。
> 单点技术债仍在 `docs/tech-debt.md` 登记；本索引不替代债务台账，只回答
> 「有哪些项目、谁负责、做到哪、还差多少」。

## 项目一览

| 项目 | 一句话定义 | 状态 | 负责人 | 工作量 | 立项书 |
|---|---|---|---|---|---|
| **TD-60** 域收敛 | 用整域开关 + 按增量切换，把 task / device / auth 从 controlplane 双份实现收敛到微服务，不搬历史数据 | **已排期**（2026-11-19 起，auth → task → device；阶段 2 进行中；2026-11-17 静态一致性审计 P0 5，已修 2、余 3 在 device） | 待定 | 22–32 人日（日历 8–9 周，含串行观察窗） | [TD-60 域收敛立项书](./TD-60-domain-convergence-charter.md) / [切流排期](./TD-60-cutover-schedule.md) / [交付日程](./delivery-schedule-2026-11-19.md) |
| **TD-66** API 网关数据面 | `/gw/` 最小反向代理升级为完整数据面（持久化、熔断、埋点、超时），或明确维持预览形态 | **已收口（T1，2026-12-22）**（MVP 已落地；T1 收口：多副本缓存周期刷新 / 延迟 histogram / 熔断状态 gauge / 响应体总超时 / `:noroute` 标签；T2 维持默认不启动） | kilo | MVP 已交付（约 2.5 人日）；T1 已收口 | [TD-66 网关数据面立项书](./TD-66-gateway-dataplane-charter.md) |
| **服务发现后端** | 在现有 `ServiceDiscovery` 接口后新增 etcd v3 / Consul 后端，补 TTL、健康语义、Watch 重连与后端开关 | **已收口（2026-12-21，M1–M4）**（etcd v3 / Consul 后端 + lease TTL/keepalive + Watch 重连退避 + LKG + 共享 conformance 真实 etcd/Consul 通过；agent 接线与后台 Watch 刷新；compose profile） | kilo | 11–18 人日（已交付） | [服务发现后端立项书](./discovery-backends-charter.md) |
| **ABAC** 设备侧决策引擎 | 以服务端 ABAC 评估器为唯一权威语义源，为设备侧增加签名策略包 + 本地评估 + 决策审计回传；不替代 RBAC 强制层 | **已收口/归档（2026-12-24，本阶段不启动）**：M1–M4 机制完成（M4 默认 off、kill switch 保留、四道回滚杠杆）；7 天 soak + 选择器 shadow→enforce 放量计划**已归档不启动**，生产放量未开始；S7 缩比预演已降级为单测级回归（非 D7 验收证据）。状态唯一源见 [M4 Soak 计划](./abac-m4-soak-plan.md) 头部 | 待定 | 25–37 人日（M0 已完成，M1–M4 约 23–34 人日） | [立项书](./abac-device-engine-charter.md) / [M1 规格](./abac-device-engine-m1-bundle-spec.md) / [M4 Soak 计划](./abac-m4-soak-plan.md) |
| **PG 高级运维** | PostgreSQL 扩展生命周期、MVCC/bloat 诊断与维护、分区/FDW/复制槽/逻辑复制、HA 工具、监控与 PostGIS | **已收口（2026-12-22 复核：M1–M4 全部落地）**（8 个 `db_pg_*_ops.go` handler、9 条路由 `db_ops.go:636-645`，测试全绿；§7 四项 owner 决策随实现追认） | kilo | 10–16 人日（已交付） | [立项书](./pg-advanced-ops-charter.md) |

> TD-66 立项书由另一条工作线交付；本索引只做登记与链接，不复制其正文。
> 若文件名调整，只需同步本表，不改其他项目。

## 状态口径

| 状态 | 含义 |
|---|---|
| **待批准** | 立项书已写出，等待 owner 对范围、依赖或排期拍板；未开始施工 |
| **已立项** | owner 已批准，已有明确的里程碑与验收口径；可以排期施工 |
| **已排期** | owner 已拍板开始日期、逐阶段门禁与回滚点；未到开工日不施工，切换按排期执行 |
| **进行中** | 已有批次在施工，里程碑有实际进度 |
| **已收口** | 验收标准全部满足，债务台账对应行已关闭 |

## 阅读顺序

1. 先看本表的「状态」与「工作量」，判断是否与当前交付目标冲突。
2. 再看立项书的 §2（证据）与 §4（非目标），确认没有把「已收敛」重复计债、也没有悄悄扩大范围。
3. 最后看 §6（DoD）与 §8（回滚）：没有可执行验收与回滚方案的项目不进入排期。

## 关联文档

- `docs/tech-debt.md` —— 债务登记与状态行（TD-60 / TD-66 等）
- `docs/projects/delivery-schedule-2026-11-19.md` —— 2026-11-19 → 2027-01-20 逐日交付日程（TD-60 三域切流 + ABAC M4 放量、每日/每周固定动作、缓冲日与 6 个签字点）
- `docs/adr/2026-11-15-scale-decisions.md` —— 限流、SSE、分页、读写分离四项决策；新项目不得与之冲突
- `docs/COORDINATION-BOARD.md` —— 多 agent 线协作协议；动文件前先按 `AGENTS.md` 在 `docs/CLAIMS.md` 认领
- `docs/td60-*.md` —— TD-60 的切流决策单、runbook、一致性报告与契约对账
