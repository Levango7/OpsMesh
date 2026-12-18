# OpsMesh AI 能力设计文档

> 版本：v1.0 · 编制日期：2026-08-17 · 基线：MVP + M2 演进 + Phase 1 异常检测引擎落地
>
> 本文档面向产品经理、架构师、算法工程师、研发工程师与运维实施工程师，描述 OpsMesh 平台所有与 AI/ML 相关能力的设计蓝图。已实现能力以 `internal/alertengine/anomaly.go` 等源码为基线，规划能力以 `docs/product-roadmap.md` Phase 2~5 为输入源。文档不重复 API 字段细节（详见 `api-reference.md`），不重复数据库表结构（详见 `database-design.md`），而聚焦于**算法选型、数据流、模型生命周期、与现有系统集成方式、安全约束与性能成本**。

---

## 文档说明

### 目的与范围

本文档为 OpsMesh 平台 AI 能力的统一设计视图，覆盖以下 14 类能力的设计目标、算法选型、数据流、配置项、集成方式与实现状态：

1. 异常检测引擎（Phase 1 已实现）
2. 智能告警（降噪、根因推荐、优先级预测、抑制规则自动生成）
3. 根因分析（RCA）
4. 容量预测
5. 智能运维助手（AIOps Copilot）
6. 智能编排
7. 日志智能分析
8. 模型管理
9. 数据管道
10. AI 安全与治理
11. 性能与成本
12. 集成架构
13. 路线图
14. 附录（配置项汇总、API 端点汇总、参考文献）

不在本文档范围：纯规则驱动的告警引擎（`alertengine.Engine`）、CMDB 拓扑采集、部署编排 DAG 引擎本身的设计（详见 `feature-design.md`）。但本文档会描述 AI 能力如何**消费**这些既有能力产出的数据。

### 设计原则

1. **零依赖优先**：所有 AI 能力在 `--store=memory` 模式下须可独立运行，无外部模型服务依赖；模型推理须可在进程内完成（嵌入式模型）或经 gRPC 调用旁路模型服务（可插拔）。
2. **可解释性硬约束**：所有 AI 决策（异常判定、根因推荐、容量预测、剧本生成）须产出**人读解释**与**置信度**，禁止黑盒决策直接触发生产变更。
3. **人在回路**（Human-in-the-loop）：AI 推荐类能力（根因推荐、剧本生成、扩容建议）默认仅产出**建议**，须人工确认后经审批流执行；仅"读类"能力（异常检测、容量预测、日志聚类）允许自动触发告警/标记。
4. **失败兜底**：AI 能力故障（模型不可用、推理超时、数据缺失）须**降级**而非拖垮主流程；异常检测引擎不可用时回退到纯阈值规则引擎。
5. **租户隔离**：所有 AI 模型、训练数据、推理结果按 `X-Tenant-ID` 行级隔离；模型可按租户私有化训练或共享预训练模型。
6. **审计 100% 留痕**：所有 AI 决策（含"未触发"的负样本）经 `AuditEvent` 落 `audit_log` 表，含模型版本、输入特征、输出结果、置信度、耗时。
7. **可插拔算法**：检测器、预测器、推荐器均按 Go interface 编程，按 flag 切换实现（统计方法 / 机器学习 / 深度学习），便于 A/B 测试与渐进式增强。
8. **资源限额**：AI 推理须受 `rlimit` 约束（CPU/内存/时长），单次推理超时由 `context.WithTimeout` 中止，避免拖垮控制面。

### 术语对照

表：术语对照表

| 术语 | 全称 | 含义 |
|------|------|------|
| AI | Artificial Intelligence | 人工智能，本文档泛指所有非纯规则驱动的智能能力 |
| ML | Machine Learning | 机器学习，含统计学习与深度学习 |
| AIOps | Artificial Intelligence for IT Operations | 智能运维，Gartner 定义的 IT 运维智能化范畴 |
| RCA | Root Cause Analysis | 根因分析，自动定位故障根因 |
| Z-Score | Standard Score | 标准分数，`(x - μ) / σ`，衡量偏离基线的标准差倍数 |
| EWMA | Exponentially Weighted Moving Average | 指数加权移动平均，对近期数据加权更高 |
| IQR | Interquartile Range | 四分位距，`Q3 - Q1`，鲁棒异常检测 |
| Isolation Forest | — | 孤立森林，基于随机划分的无监督异常检测算法 |
| LOF | Local Outlier Factor | 局部异常因子，基于密度的异常检测算法 |
| ARIMA | AutoRegressive Integrated Moving Average | 自回归积分滑动平均，经典时序预测模型 |
| Prophet | — | Facebook 开源的加法模型时序预测工具 |
| LSTM | Long Short-Term Memory | 长短期记忆网络，适合长序列预测的 RNN 变体 |
| Drain3 | — | 在线日志解析算法，将日志聚类为模板 |
| SOP | Standard Operating Procedure | 标准作业流程，运维知识库中的剧本化经验 |
| CMDB | Configuration Management Database | 配置管理数据库，存放 CI 与拓扑关系 |
| CI | Configuration Item | 配置项，CMDB 中的最小管理单元 |
| DAG | Directed Acyclic Graph | 有向无环图，作业编排的工作流模型 |
| RT | Inference Latency | 推理延迟，模型单次推理耗时 |
| SLA | Service Level Agreement | 服务水平协议，含可用性/延迟/吞吐目标 |
| MLOps | ML Operations | 机器学习运维，模型生命周期管理 |
| A/B Test | — | 对照实验，对比两个模型版本线上效果 |
| RAG | Retrieval-Augmented Generation | 检索增强生成，LLM + 知识库检索的混合架构 |

---

## AI 能力总览

### AI 能力矩阵

表：OpsMesh AI 能力矩阵表

| 编号 | 能力名称 | 描述 | 当前状态 | 技术方案 | 依赖组件 |
|------|----------|------|----------|----------|----------|
| AI-01 | 异常检测引擎 | 自动学习指标基线，检测异常模式 | ✅ 已实现（Phase 1） | Z-Score + EWMA（滑动窗口统计）；Isolation Forest（`isolation_forest.go` #260）与 LOF（`lof.go`）算法核已落地，并经 `BatchAnomalyScorer`（`batch_scorer.go` #262）对滚动窗口批量重评产出候选异常建议（不改变 `Evaluate` 告警触发行为）；多变量 Isolation Forest 经 `ScoreMultiIsolationForest`（#271）按 device 跨指标向量窗口批量重评 | `alertengine.AnomalyEngine`、`alertengine.BatchAnomalyScorer`、`store.DeviceMetrics` |
| AI-02 | 告警降噪 | 基于相似度的告警聚合去重 | 🟡 部分实现 | 标签分组聚合（`Aggregator`，已接入）+ 相似度密度聚类核（`aiops.ClusterAlerts` DBSCAN，#253）与相似度去重（`alertengine.SimilarDeduplicator`）已接入：`GET /api/v1/alerts` 查询面候选标注（`aiCluster` 只增字段，aiops Enabled 门控，2026-12-18；不改触发/通知行为） | `alertengine.Aggregator`、`internal/aiops` |
| AI-03 | 告警根因推荐 | 基于拓扑关联的根因推断 | 🟡 部分实现 | 拓扑最短路径 + 贝叶斯方向（`aiops.RankRootCauses` 算法核，#244）已接入：incident-svc 查询面（`GET /api/v1/incidents[/]`）候选标注（`ai_candidates.rootCauses` 只增字段，aiops Enabled 门控，2026-12-18）；**cmdb 拓扑在 incident-svc 不可达**（独立微服务未接线 `cmdb.CiStore`），图输入暂为 nil，如实标注 `rootCauseAvailable=false` 并注明缺口（`incidentCausalGraph` 为唯一扩展点）——不改 incident 创建/分级/根因判定行为 | `cmdb`、`incident-svc` |
| AI-04 | 告警优先级预测 | 基于历史数据预测告警优先级 | 🟡 部分实现 | 逻辑回归 / 特征权重（`aiops.PredictPriority` 算法核，#236）已接入：incident-svc 查询面候选标注（`predictedPriority`/`score`/`confidence`/`basis` 只增字段，aiops Enabled 门控，2026-12-18）；单条历史记录由 incident 自带字段组装（严重度按固定映射表 critical→critical / high·medium→warning / low·info→info 折算 + `AlertIDs` 计数，缺证据特征置 0），**不写真实 Severity 字段** | `incident-svc`、`internal/aiops` |
| AI-05 | 告警抑制规则自动生成 | 从历史告警学习抑制规则 | 🟡 部分实现 | 频繁项集挖掘 + 关联规则（`alertengine.GenerateInhibitRules` 算法核，#237）已接入：评估循环采样历史 + `POST/GET /api/v1/alert-inhibit-candidates[/generate]` 产出待人工确认候选（内存 registry，Status 恒 `candidate` 不生效，aiops Enabled 门控，2026-12-18；规则生效仍走 `--inhibit-rules-file` 人工路径） | `alertengine.Inhibitor`、`store.Alert` |
| AI-06 | 根因分析（RCA） | 自动定位故障根因 | 🟡 部分实现 | 拓扑/日志/指标/变更四源加权融合（`aiops.FuseEvidence` 算法核，#249）已接入：incident-svc 查询面候选标注（`fusedRootCauses` 只增字段，aiops Enabled 门控，2026-12-18）；证据源覆盖：**仅 metric 源**（候选 = incident `DeviceIDs`，分值 = 累计告警数归一化封顶 50），topology/log/change 在 incident-svc 不可得（cmdb/logstore 未接线），`evidenceCoverage` 如实标注缺源、不硬造假数据 | `incident-svc`、`internal/aiops` |
| AI-07 | 容量预测 | 预测资源容量需求 | 🟡 部分实现 | 线性回归趋势外推（#228 `aiops.CapacityForecaster` 纯函数核：预测值+95% 预测区间+置信度+依据）已接入：`GET /api/v1/ai/capacity-forecast?device=&metric=&range=&horizon=` 只读候选端点（controlplane，aiops Enabled 门控才注册，2026-12-18）——吃 `store.DeviceMetricsHistory` 现有环形缓冲，纯只读不改存储，产出仅作容量规划候选参考、不触发自动扩容/任务下发；ARIMA/Prophet/LSTM 仍规划 | `internal/aiops`、`store.DeviceMetrics`、`store.Quota` |
| AI-08 | AIOps Copilot | 自然语言交互式运维 | 🔴 规划中（Phase 4） | LLM + RAG + 意图识别 | `cmdb`、`alertengine`、`orchestration` |
| AI-09 | 智能编排 | 自动生成运维剧本 | 🟡 部分实现 | 约束求解 + 验证纯核（`aiops.ValidatePlaybook`/`SolvePlaybook`，#280）+ 剧本可行性门禁（`aiops.GateRemediationPlan`，#299，已接入控制面下发路径）；LLM 剧本生成 + 知识图谱仍规划 | `internal/aiops`、`internal/controlplane` |
| AI-10 | 日志智能分析 | 自动发现日志异常模式 | 🟡 部分实现 | Drain3 日志解析（`logstore.Drain3Parser` 算法核，#238）已接入：`GET /api/v1/logs` 查询面返回前对**本页结果**跑模板归一，响应副本附 `aiTemplate`（omitempty 只增字段，`OPSMESH_AIOPS_ENABLED` 门控，2026-12-18）——不改检索命中/返回条数/存储（Append 忽略客户端自报 aiTemplate）；模板归一每次请求即席计算、无跨请求状态；异常模板提取仍规划 | `logstore` |
| AI-11 | 模型管理 | 模型全生命周期管理 | 🟡 部分实现 | 评估指标核（`aiops.MetricsFromConfusionMatrix`/Welch/Mann-Whitney/RMSE/MAPE，#251）已接入（降级面）：`GET /api/v1/ai/model-eval-candidates?device=&metric=` 只读候选端点（controlplane，aiops Enabled 门控，2026-12-18）——当前注册表仅含引擎内置确定性模型 `capacity-forecast-linear-v1`，用 `DeviceMetricsHistory` 做滚动起点回测（expanding window，前 2/3 训练）产出候选 RMSE/MAPE；LLM 模型注册中心（Gateway 无公开 provider/模型枚举面，且 LLM 评估需标注数据与真实推理）+ A/B 测试框架仍规划，就绪前不评估 LLM、数据不足时如实标注 `evaluated=false` 不硬造指标 | `store` |
| AI-12 | 数据管道 | AI 数据采集与特征工程 | 🟡 部分实现 | 时序特征工程核（`aiops.ExtractSeriesFeatures`/`RollingStats`/`TrendSlope`/`SeasonalityPeriod` 等，#246）已接入（降级面）：`GET /api/v1/ai/metric-features?device=&metric=&window=` 只读候选端点（controlplane，aiops Enabled 门控，2026-12-18）——把 `DeviceMetricsHistory` 喂特征工程核即时产出特征向量（**特征库待建，当前为即席计算**，每次请求即时提取、不落特征库，如实标注于响应 note）；时序库 + 特征库仍规划 | `store`、`logstore` |
| AI-13 | AI 安全与治理 | 模型安全、可解释性、合规 | 🟡 部分实现 | 可解释性纯核（`aiops.Explain*`/`EvaluateFairness`，#284）部分接入：`ExplainPlaybook` 经 #299 接入下发提案详情；`ExplainAnomaly` 经 #308 接入异常判定告警消息（`evaluateAnomalyForDevice` 触发时附「；AI 解释：」人读理由）；其余解释器与公平性评估为独立纯核未接入；对抗防护 + 审计 + 合规仍规划 | `internal/aiops`、`internal/controlplane`、`store.Audit` |
| AI-14 | 性能与成本优化 | 推理延迟、资源、成本控制 | 🔴 规划中（Phase 5） | 量化 + 剪枝 + 缓存 | — |

状态图例：✅ 已实现 · 🟡 部分实现 · 🔴 规划中

> **接线边界（2026-12-13 核实；2026-12-18 增补 AI-02/AI-05 接入；同日增补 AI-03/AI-04/AI-06 接入 incident-svc；同日增补 AI-07/AI-10/AI-11/AI-12 候选面接入；2026-12-18 增补 AI-09 门禁接入 + AI-13 ExplainPlaybook/ExplainAnomaly 接入）**：AI-02 ~ AI-07、AI-10 ~ AI-12 的**纯函数算法核**均已落 main（PR #228/#236/#237/#238/#244/#246/#249/#251/#253/#260）。其中 AI-02/AI-05/AI-07/AI-10/AI-11/AI-12 已于 2026-12-18 以**候选建议语义**接入控制面/logstore，AI-03/AI-04/AI-06 已于同日以同语义接入 incident-svc 查询面（详见矩阵行），其余（AI-13 Explanation 部分解释器与公平性评估）仍为独立算法核，**未接入控制面派发/通知路径**——产出仅作候选建议，规则生效、任务下发、提案提交仍须人工确认或走既有审批链路。AI-02 接入点为 `GET /api/v1/alerts` 查询面返回前（`controlplane.annotateAlertNoiseCandidates`）：aiops Enabled 时对响应副本附加 `aiops.ClusterAlerts`（DBSCAN 密度聚类）+ `alertengine.SimilarDeduplicator`（相似度窗口判重）的候选标注（`proto.Alert.AICluster`，`omitempty` 只增字段，禁用路径响应逐字节不变）——不改变哪些告警被触发/抑制/推送。AI-05 接入点为 `POST/GET /api/v1/alert-inhibit-candidates[/generate]`：评估循环在 aiops Enabled 时把通过静默/抑制过滤的告警事件记入环形历史（append-only 采样），生成入口跑 `alertengine.GenerateInhibitRules` 产出落内存候选 registry（Status 恒 `candidate`，不进 `AlertInhibitor`，规则生效仍须人工写入 `--inhibit-rules-file`）。AI-03/AI-04/AI-06 接入点为 incident-svc 的 `GET /api/v1/incidents[/]` 查询面返回前（`handler.annotateIncidentAICandidates`）：`OPSMESH_AIOPS_ENABLED`（与控制面 `--aiops-enabled` 的 env 同名）时对响应副本附加候选标注（`models.Incident.AICandidates`，`omitempty` 只增字段，禁用路径响应逐字节不变）——不改变 incident 创建/分级（升级链）/状态机的任何既有行为。证据源覆盖：AI-03 的 cmdb CI 拓扑在 incident-svc 不可达，图输入暂为 nil 并以 `rootCauseAvailable=false` 如实标注（`incidentCausalGraph` 为接 cmdb 的唯一扩展点）；AI-04 由 incident 自带字段组装单条最小历史（严重度固定映射表折算 + `AlertIDs` 计数），预测只写候选字段、不写真实 Severity；AI-06 以 incident 自带字段组装最小证据集（仅 metric 源），`evidenceCoverage` 如实标注 topology/log/change 缺源、不硬造假数据。AI-01 的 `AnomalyEngine`（Z-Score/EWMA）已在控制面接线；Isolation Forest/LOF 核经 `BatchAnomalyScorer`（`AnomalyEngine.BatchScorer()` 惰性访问器，#262）按 (metric, device) 滚动窗口**批量重评**，产出仅作候选异常建议——`ScoreLOF`/`ScoreIsolationForest` 为批量语义，不适配流式 `detector` 接口，**不改变 `Evaluate` 的告警触发行为**。多变量 Isolation Forest（#271）按 device 维护跨指标特征向量窗口（`RecordMulti`/`MultiWindow`，特征序按指标名升序规范化，指标集合变更即报错），经 `ScoreMultiIsolationForest` 对整窗跑多维 `DetectIsolationForest`，捕捉单指标视角正常、多指标联合视角异常的样本——同为批量候选建议，**不改变 `Evaluate` 的告警触发行为**。AI-09 的约束求解/验证核（#280 `ValidatePlaybook`/`SolvePlaybook`）与剧本可行性门禁（#299 `GateRemediationPlan`）已接入控制面下发路径——下发提案前 fail-closed 校验（非法 DAG/危险命令/约束不可满足即拦截），可行则把确定性执行序与人读解释附进提案详情，但**不改变人工审批链路**（控制面结构上仍无绕过审批的直接下发路径）。AI-13 可解释性纯核（#284 `Explain*`/`EvaluateFairness`）部分接入：`ExplainPlaybook` 经 #299 接入下发提案详情，`ExplainAnomaly` 经 #308 接入异常判定告警消息（`evaluateAnomalyForDevice` 触发时附「；AI 解释：」人读理由）；其余解释器与公平性评估为独立纯核未接入。AI-07/AI-11/AI-12 接入点为控制面三个只读候选端点（`internal/controlplane/ai_capacity_candidates.go`，与既有 metrics 查询面同权限闸 `requireTenantContext`+`device:read`）：aiops Enabled 时才注册路由（未启用 404，既有响应面零交集），输入只有 `store.DeviceMetricsHistory` 既有环形缓冲读接口——不加表、不加存储、纯只读。AI-07 `GET /api/v1/ai/capacity-forecast` 跑 `aiops.CapacityForecaster`（OLS 外推+95% 预测区间+置信度+依据，metric 支持 cpu/memory/disk，range 与设备指标查询面同词汇，horizon 默认 24h 上限 90d），产出仅作容量规划候选参考、不触发自动扩容/任务下发；`capacity_ops.go` 的 forecast echo 占位**未被替换**（它是向 agent 下发脚本的任务派发路径，触碰会改任务下发边界——算法核替换留待该路径重构）。AI-11 `GET /api/v1/ai/model-eval-candidates` 为**降级面**：AI 网关 Gateway 无公开 provider/模型枚举访问器且 LLM 评估需标注数据与真实推理，故当前注册表仅含引擎内置确定性模型 `capacity-forecast-linear-v1`，用滚动起点回测（expanding window，前 2/3 训练）+ `aiops.RMSE`/`aiops.MAPE` 评估核产出候选指标；LLM 模型注册中心与 A/B 测试框架规划中，就绪前不评估 LLM，采样不足/时间戳未前进时如实标注 `evaluated=false` 并注明原因、不硬造指标。AI-12 `GET /api/v1/ai/metric-features` 为**降级面**：特征库待建（时序库/特征库规划中），当前把 `DeviceMetricsHistory` 喂 `aiops.ExtractSeriesFeatures` 即席计算特征向量（count/统计/趋势斜率/周期/滚动窗口/IQR 清洗）只读返回，响应 note 如实标注「特征库待建，当前为即席计算」，不落任何特征存储。AI-10 接入点为 logstore `GET /api/v1/logs` 查询面返回前（`logstore.Handler.annotateLogAICandidates`，开关由 controlplane 构造时经 `SetAIOpsEnabled(cfg.AIOpsEnabled)` 注入，与 aiops 引擎同一总开关）：启用时对**本页查询结果**（无跨请求状态）新建 Drain3 解析器逐条归一到候选模板，响应副本附 `aiTemplate`（`logstore.Entry.AITemplate`，omitempty 只增字段，禁用路径响应逐字节不变）——不改变检索命中、返回条数与存储（Append 强制清空客户端自报 aiTemplate，落库对象不含候选字段内容）。
### AI 能力架构图

图：OpsMesh AI 能力架构图

```text
                            ┌─────────────────────────────────────────┐
                            │           OpsMesh AI 能力总览            │
                            └────────────────┬────────────────────────┘
                                             │
            ┌────────────────────────────────┼────────────────────────────────┐
            │                                │                                │
   ┌────────▼─────────┐          ┌──────────▼──────────┐          ┌──────────▼──────────┐
   │   检测类能力      │          │    推荐类能力        │          │    生成类能力       │
   │ (自动触发告警)    │          │ (产出建议, 人工确认) │          │ (产出剧本, 审批执行) │
   └────────┬─────────┘          └──────────┬──────────┘          └──────────┬──────────┘
            │                                │                                │
   ┌────────▼─────────┐          ┌──────────▼──────────┐          ┌──────────▼──────────┐
   │ AI-01 异常检测    │          │ AI-03 根因推荐       │          │ AI-09 智能编排      │
   │ AI-10 日志分析    │          │ AI-04 优先级预测     │          │ AI-08 Copilot 剧本  │
   │ AI-07 容量预测    │          │ AI-06 RCA            │          │ AI-05 抑制规则生成  │
   │ AI-02 告警降噪    │          │ AI-08 Copilot 诊断   │          └─────────────────────┘
   └────────┬─────────┘          └──────────┬──────────┘
            │                                │
            └────────────────┬───────────────┘
                             │
                ┌────────────▼────────────┐
                │      模型管理层          │
                │ AI-11 模型注册中心       │
                │ AI-13 安全与治理         │
                │ AI-14 性能与成本         │
                └────────────┬────────────┘
                             │
                ┌────────────▼────────────┐
                │      数据管道层          │
                │ AI-12 数据采集/特征工程  │
                └────────────┬────────────┘
                             │
   ┌─────────────────────────▼─────────────────────────┐
   │              OpsMesh 既有能力底座                  │
   │  store · cmdb · logstore · orchestration · dag    │
   │  alertengine.Engine · Aggregator · Inhibitor      │
   └───────────────────────────────────────────────────┘
```

图：AI 能力与既有系统集成数据流

```text
   ┌──────────┐    指标      ┌──────────────────┐    异常告警    ┌──────────────┐
   │  Agent   │─────────────▶│  store.          │──────────────▶│ alertengine  │
   │ (纳管端) │              │  DeviceMetrics   │               │  .AnomalyEng │
   └──────────┘              └──────────────────┘               └──────┬───────┘
        │                            │                                  │
        │ 日志                       │ CMDB 拓扑                        │ AnomalyAlert
        ▼                            ▼                                  ▼
   ┌──────────┐              ┌──────────────────┐    规则评估    ┌──────────────┐
   │ logstore │              │  cmdb.CiStore    │◀──────────────│  AlertEvent  │
   │ (日志库) │              │  (配置项+关系)   │                │  (统一事件)  │
   └──────────┘              └──────────────────┘                └──────┬───────┘
        │                            │                                  │
        │ 日志聚类                    │ 拓扑查询                          │
        ▼                            ▼                                  ▼
   ┌──────────┐              ┌──────────────────┐    RCA 推荐    ┌──────────────┐
   │ AI-10    │              │  AI-06 RCA       │──────────────▶│  notify      │
   │ 日志分析 │              │  (根因分析)      │                │  (通知渠道)  │
   └──────────┘              └──────────────────┘                └──────────────┘
```

---

## 异常检测引擎

### 设计目标

异常检测引擎（AI-01）是 OpsMesh AI 能力的**第一块基石**，于 Phase 1 落地。其设计目标：

1. **自动学习指标基线**：无需人工配置阈值，引擎从指标流自动学习均值/方差/趋势，适应业务周期性波动。
2. **检测异常模式**：识别突然飙升、突然下跌、渐变漂移三类异常，区分**季节性波动**与**真实异常**。
3. **多指标覆盖**：当前覆盖 `cpu_usage`、`mem_usage`，规划扩展 `disk_usage`、`net_in`、`net_out`、`connection_count`、`request_latency_p99` 等。
4. **多租户隔离**：`AnomalyRule.TenantID` 用于规则过滤，与 `AlertRule.TenantID` 一致语义。
5. **自包含可复用**：`AnomalyEngine` 不依赖外部 store/server，可被控制面或 agent 复用（agent 端可做边缘异常检测，仅上报异常告警减少带宽）。
6. **降级安全**：`--anomaly-detection=false` 时引擎为 nil，评估流程跳过异常检测，回退到纯阈值规则引擎。

### 算法选型

异常检测引擎提供两种检测算法，由 `AnomalyRule.Detector` 字段切换：

#### 3.2.1 BaselineDetector（滑动窗口 + Z-Score）

表：BaselineDetector 算法说明

| 维度 | 说明 |
|------|------|
| 算法 | 维护滑动窗口（默认 100 点），计算均值 μ 与标准差 σ，用 Z-Score 检测异常 |
| 公式 | `IsAnomaly(x) = |x - μ| / σ > threshold`（默认 threshold=3.0 即 3σ，约 99.7% 置信区间） |
| 适用场景 | 稳定基线的偏离检测，如稳态服务的 CPU 使用率 |
| 优点 | 简单可解释、O(1) 增量更新、无超参调优负担 |
| 缺点 | 对突变敏感度低（窗口较大时新值影响被稀释）、不适应非平稳序列 |
| 窗口大小 | 默认 100，由 `--anomaly-window-size` 配置 |
| 标准差计算 | 总体标准差（n 而非 n-1），窗口数据视为完整总体 |
| 边界处理 | 窗口数据少于 2 个或 σ=0 时 `IsAnomaly` 恒返回 false |

#### 3.2.2 EWMADetector（指数加权移动平均 + 方差）

表：EWMADetector 算法说明

| 维度 | 说明 |
|------|------|
| 算法 | 维护 EWMA 与 EWMA 方差，对近期数据加权更高，对突变敏感 |
| 递推公式 | `diff = x - ewma`；`ewma = ewma + α * diff`；`ewmaVar = (1-α) * (ewmaVar + α * diff²)` |
| 异常判定 | `IsAnomaly(x) = |x - ewma| / sqrt(ewmaVar) > threshold` |
| 适用场景 | 突变检测，如流量突然飙升、错误率突然上升 |
| 平滑系数 α | 默认 0.3，越大越敏感（新数据权重高），越小越平滑（历史权重高） |
| 优点 | 对突变敏感、内存占用 O(1)、适应非平稳序列 |
| 缺点 | 对渐进漂移不敏感、α 需调参 |
| 边界处理 | 未初始化或 ewmaVar=0 时 `IsAnomaly` 返回 false |

#### 3.2.3 规划算法（Phase 2+）

表：异常检测算法

| 算法 | 类型 | 适用场景 | 引入版本 |
|------|------|----------|----------|
| IQR | 统计方法 | 鲁棒异常检测，不受极端值影响 | Phase 2 |
| Isolation Forest | 机器学习 | 高维特征异常检测 | ✅ 算法核已落地（`isolation_forest.go` #260），经 `BatchAnomalyScorer` 接入 `AnomalyEngine` 域做批量候选评分（未接控制面派发） |
| LOF | 机器学习 | 基于密度的局部异常检测 | ✅ 算法核已落地（`lof.go`），经 `BatchAnomalyScorer` 接入 `AnomalyEngine` 域做批量候选评分（未接控制面派发） |
| STL 分解 | 统计方法 | 季节性分解 + 残差异常检测 | Phase 3 |
| Autoencoder | 深度学习 | 高维时序异常检测 | Phase 4 |

### 数据流

图：异常检测引擎数据流

```text
   ┌──────────────┐
   │  Agent 上报  │  Heartbeat 携带 DeviceMetrics
   └──────┬───────┘
          │ gRPC ReportResult
          ▼
   ┌──────────────┐
   │ store.       │  落库 device_metrics 表
   │ DeviceMetrics│
   └──────┬───────┘
          │ alertEngineLoop 周期触发（默认 30s）
          ▼
   ┌──────────────────────────────────────────┐
   │ evaluateAlertsOnce(ctx)                  │
   │   ├─ alertEngine.Evaluate(deviceID)      │  规则引擎评估
   │   └─ evaluateAnomalyForDevice(deviceID)  │  异常检测评估
   └────────────────────────┬─────────────────┘
                          │
                          ▼
   ┌──────────────────────────────────────────┐
   │ anomalyEngine.Evaluate(metric, device, v)│
   │   1. 匹配 AnomalyRule（按 metric+device）│
   │   2. detector.IsAnomaly(v)  ← 先判       │  基于历史基线判断
   │   3. detector.Add(v)        ← 后加       │  更新基线（无论是否异常）
   │   4. 异常时构造 AnomalyAlert             │
   └────────────────────────┬─────────────────┘
                          │ AnomalyAlert
                          ▼
   ┌──────────────────────────────────────────┐
   │ AlertEvent 转换                          │
   │   RuleID / Severity / Message / Labels   │
   └────────────────────────┬─────────────────┘
                          │ 进入统一告警链
                          ▼
   ┌──────────────────────────────────────────┐
   │ Silencer.IsSilenced → Inhibitor.IsInhibited │
   │   → Aggregator.Aggregate → notify        │
   └──────────────────────────────────────────┘
```

### 模型训练

异常检测引擎采用**在线学习**模式，无需离线训练：

表：模型训练策略

| 维度 | 说明 |
|------|------|
| 训练模式 | 在线学习（每条数据点实时更新统计量） |
| 增量更新 | `detector.Add(value)` 增量更新，O(1) 时间复杂度 |
| 冷启动 | 窗口数据少于 2 个时 `IsAnomaly` 恒返回 false，避免冷启动误报 |
| 模型版本 | 当前无显式版本管理，统计量随数据流自然演化 |
| 模型持久化 | 当前无持久化，控制面重启后基线从零学习（规划 Phase 2 引入快照持久化） |
| 概念漂移应对 | 滑动窗口自然淘汰旧数据（FIFO），适应概念漂移；EWMA 通过 α 控制遗忘速率 |

**先判后加**语义：`Evaluate` 先调用 `IsAnomaly`（基于历史基线判断），再调用 `Add`（更新基线）。这一顺序有意为之：

- 异常判定基于历史基线，不被当前值污染
- 避免 EWMA 检测器因 `Add` 拉高 ewma/ewmaVar 而稀释 Z-Score
- `Add` 始终执行（即使异常也更新基线），使持续异常时基线逐渐适应，避免持续告警风暴

### 配置项

表：异常检测引擎配置项

| Flag | 默认值 | 说明 |
|------|--------|------|
| `--anomaly-detection` | false | 启用异常检测引擎 |
| `--anomaly-window-size` | 100 | BaselineDetector 滑动窗口大小 |
| `--anomaly-threshold` | 3.0 | Z-Score 阈值（3σ ≈ 99.7% 置信区间） |
| `OPSMESH_ANOMALY_DETECTION` | — | 环境变量等价物 |
| `OPSMESH_ANOMALY_WINDOW_SIZE` | — | 环境变量等价物 |
| `OPSMESH_ANOMALY_THRESHOLD` | — | 环境变量等价物 |

表：AnomalyRule 字段说明

| 字段 | 类型 | 说明 |
|------|------|------|
| `ID` | string | 规则唯一 ID（租户内唯一） |
| `MetricName` | string | 指标名（如 `cpu_usage`、`mem_usage`） |
| `DeviceID` | string | 设备 ID，空表示对所有设备生效 |
| `Detector` | string | 检测器类型：`baseline` 或 `ewma` |
| `WindowSize` | int | baseline 窗口大小（Detector=`ewma` 时忽略） |
| `Threshold` | float64 | 异常阈值（Z-Score 或 EWMA Z-Score） |
| `Severity` | string | 告警级别：`critical` 或 `warning` |
| `TenantID` | string | 租户隔离 |

表：规划中的扩展配置项（Phase 2+）

| Flag | 默认值 | 说明 | 引入版本 |
|------|--------|------|----------|
| `--anomaly-min-samples` | 30 | 最小样本数，低于此值不评估（避免冷启动误报） | Phase 2 |
| `--anomaly-cooldown` | 5m | 告警冷却期，同一规则同一设备冷却期内不重复触发 | Phase 2 |
| `--anomaly-sensitivity` | medium | 敏感度预设：low/medium/high（映射到不同 threshold） | Phase 2 |
| `--anomaly-detectors` | baseline,ewma | 启用的检测器类型列表 | Phase 2 |
| `--anomaly-model-snapshot` | "" | 模型快照持久化路径（空=不持久化） | Phase 2 |

### 与 alertengine 的集成方式

异常检测引擎与既有 `alertengine` 的集成遵循"**统一事件、统一链路**"原则：

1. **统一事件类型**：`AnomalyAlert` 经 `evaluateAnomalyForDevice` 转换为 `AlertEvent`，与规则引擎产出的 `AlertEvent` 同构，进入同一告警链。
2. **统一告警链**：异常告警与规则告警合并后，统一经过 `Silencer.IsSilenced` → `Inhibitor.IsInhibited` → `Aggregator.Aggregate` → `notify` 链路处理。
3. **统一标签语义**：异常告警的 `Labels` 包含 `ruleID`/`deviceID`/`severity`/`metric`/`tenantID`，可供 `Inhibitor` 标签匹配（如"CPU 异常告警活跃时抑制 mem 异常告警"）。
4. **统一审计**：异常告警触发、抑制、静默均经 `AuditEvent` 落 `audit_log` 表。
5. **降级安全**：`anomalyEngine` 为 nil 时（`--anomaly-detection=false`），`evaluateAlertsOnce` 跳过异常检测，仅执行规则引擎评估。

代码示例：异常告警转换为 AlertEvent（Go）

```go
// evaluateAnomalyForDevice 对单台设备的指标调用 anomalyEngine.Evaluate。
// 异常时将 AnomalyAlert 转换为 AlertEvent，进入统一告警链。
func (s *Server) evaluateAnomalyForDevice(deviceID string) []*alertengine.AlertEvent {
    metrics := s.store.DeviceMetrics(deviceID)
    if metrics == nil {
        return nil
    }
    metricValues := map[string]float64{
        "cpu_usage": metrics.CPU.Usage,
        "mem_usage": metrics.Memory.Usage,
    }
    var events []*alertengine.AlertEvent
    for metricName, value := range metricValues {
        alert := s.anomalyEngine.Evaluate(metricName, deviceID, value)
        if alert == nil {
            continue
        }
        ev := &alertengine.AlertEvent{
            RuleID:   alert.RuleID,
            TenantID: "default",
            DeviceID: deviceID,
            Severity: alert.Severity,
            Message: fmt.Sprintf("异常检测触发：指标 %s=%.2f 偏离基线（均值=%.2f, 标准差=%.2f, Z-Score=%.2f）",
                alert.MetricName, alert.Value, alert.Mean, alert.StdDev, alert.ZScore),
            Labels: map[string]string{
                "ruleID":   alert.RuleID,
                "deviceID": deviceID,
                "severity": alert.Severity,
                "metric":   alert.MetricName,
                "tenantID": "default",
            },
            FiredAt: alert.Timestamp,
            Values:  map[string]float64{alert.MetricName: alert.Value},
        }
        events = append(events, ev)
    }
    return events
}
```

### 当前实现状态

表：异常检测引擎实现状态

| 维度 | 状态 | 说明 |
|------|------|------|
| 源码位置 | ✅ | `internal/alertengine/anomaly.go`（481 行） |
| BaselineDetector | ✅ | 滑动窗口 + Z-Score，已实现 |
| EWMADetector | ✅ | EWMA + 方差，已实现 |
| AnomalyEngine | ✅ | 多规则管理 + 评估，已实现 |
| 控制面集成 | ✅ | `server.go` 构造引擎，`server_alerts_m2.go` 评估流程 |
| 默认规则 | ✅ | 预置 `anomaly-cpu-usage-default`、`anomaly-mem-usage-default` |
| 配置项 | ✅ | 3 个 flag（`--anomaly-detection`/`--anomaly-window-size`/`--anomaly-threshold`） |
| 单元测试 | ✅ | `anomaly_test.go`（436 行）+ `engine_test.go` 补充测试 |
| 多租户隔离 | ✅ | `AnomalyRule.TenantID` 字段 |
| 设备级规则 | ✅ | `AnomalyRule.DeviceID` 空匹配所有设备 |
| 模型持久化 | 🔴 | 规划 Phase 2 引入快照持久化 |
| 多指标覆盖 | 🟡 | 当前仅 `cpu_usage`/`mem_usage`，规划扩展 |
| 高级算法 | 🟡 | Isolation Forest（`isolation_forest.go` #260）与 LOF（`lof.go`）算法核已落地，经 `BatchAnomalyScorer` 接入 `AnomalyEngine` 域做批量候选评分（未接控制面派发）；IQR 仍规划 |
| 季节性分解 | 🔴 | STL 分解规划 Phase 3 |

---

## 智能告警

### 设计目标

智能告警能力（AI-02 ~ AI-05）旨在解决传统阈值告警的三大痛点：

1. **告警风暴**：一次故障触发数百条告警，淹没根因告警 → AI-02 告警降噪
2. **根因难寻**：运维人员需人工排查告警关联 → AI-03 告警根因推荐
3. **优先级失真**：所有告警同等对待，重要告警被低优先级告警淹没 → AI-04 优先级预测
4. **抑制规则手工配置**：抑制规则需运维经验，配置不当导致漏报或误抑制 → AI-05 抑制规则自动生成

### 告警降噪

#### 4.2.1 当前实现：基于标签的分组聚合

当前 `alertengine.Aggregator` 已实现基于标签的分组聚合（属于规则驱动而非 AI 驱动）：

- 按 `groupBy` 指定的标签字段（如 `deviceID`/`severity`/`ruleID`）对事件分组
- 每组最多保留 `maxGroup` 条（默认 100），避免单次评估产出过多相似告警
- 用途：避免告警淹没通知渠道，按设备/严重度等维度归并展示

#### 4.2.2 基于相似度的告警聚合（算法核 #253 已落地；查询面候选标注已接入 2026-12-18）

> 实现状态（2026-12-12 核实；2026-12-18 更新接线状态）：`aiops.ClusterAlerts`（DBSCAN 密度聚类）+ `AlertSimilarity`/`AlertSimilarityWeighted`（文本归一化 Levenshtein + 标签 Jaccard + 指标值欧氏核加权）已落 main（PR #253）。**已接入（候选语义，2026-12-18）**：`GET /api/v1/alerts` 返回前，aiops Enabled 时对响应副本运行聚类与 `alertengine.SimilarDeduplicator` 窗口判重，输出以 `AlertGroup{Representative, Related[], SimilarityScore}` 投影为 `proto.Alert.AICluster`（`omitempty` 只增字段）候选标注；未接入 `alertengine.Aggregator` 聚合判定与通知路径本身——**不改变哪些告警被触发/抑制/推送**，标注仅供人工降噪决策与前端展示。未启用（`--aiops-enabled=false`，默认）时响应逐字节与既有行为一致。

表：基于相似度的告警聚合算法

| 维度 | 说明 |
|------|------|
| 输入 | 同一时间窗口内的告警事件列表（含 Message/Labels/Values） |
| 相似度计算 | 文本相似度（Levenshtein/余弦）+ 标签相似度（Jaccard）+ 指标值相似度（欧氏距离） |
| 聚合策略 | DBSCAN 密度聚类，相似度 ≥ 阈值的告警归为同组 |
| 代表选择 | 每组选最早触发 / 严重度最高的告警作为代表，其余作为关联告警 |
| 输出 | `AlertGroup{ Representative, Related[], SimilarityScore }` |
| 配置项 | `--alert-dedup-similarity-threshold`（默认 0.8）、`--alert-dedup-window`（默认 5m） |

图：告警降噪数据流

```text
   ┌────────────────┐
   │ 原始告警事件流  │  一次评估产出 N 条 AlertEvent
   └───────┬────────┘
           │
           ▼
   ┌────────────────────────┐
   │ 时间窗口分桶            │  按 --alert-dedup-window 分桶
   └───────┬────────────────┘
           │
           ▼
   ┌────────────────────────┐
   │ 相似度矩阵计算          │  文本 + 标签 + 指标值
   └───────┬────────────────┘
           │
           ▼
   ┌────────────────────────┐
   │ DBSCAN 聚类             │  相似度 ≥ 阈值归为同组
   └───────┬────────────────┘
           │
           ▼
   ┌────────────────────────┐
   │ 代表告警 + 关联告警列表  │  输出 AlertGroup
   └───────┬────────────────┘
           │
           ▼
   ┌────────────────────────┐
   │ 通知渠道（仅推送代表）  │  关联告警在 UI 展开
   └────────────────────────┘
```

### 告警根因推荐

#### 4.3.1 设计目标

当告警发生时，自动基于 CMDB 拓扑关联推断**最可能的根因告警**，避免运维人员人工排查。

#### 4.3.2 方法论

表：根因推荐方法论

| 方法 | 说明 | 数据来源 |
|------|------|----------|
| 拓扑最短路径 | 在 CMDB 拓扑图上，找到告警设备到其他告警设备的最短路径，路径起点为候选根因 | `cmdb.CiStore` 关系图 |
| 贝叶斯网络 | 基于历史告警因果关系统计 P(原因告警 \| 派生告警)，选概率最高的为根因 | `store.Alert` 历史告警 |
| 变更关联 | 告警发生前 30 分钟内有变更操作的设备优先作为根因候选 | `store.Audit` 变更记录 |
| 时序优先 | 最早触发的告警优先作为根因候选（朴素启发式） | `AlertEvent.FiredAt` |

#### 4.3.3 推荐流程

图：告警根因推荐流程

```text
   ┌────────────────┐
   │ 告警事件触发    │
   └───────┬────────┘
           │
           ▼
   ┌────────────────────────┐
   │ 收集同窗口告警集合      │  ±5 分钟内的所有告警
   └───────┬────────────────┘
           │
           ▼
   ┌────────────────────────┐
   │ 构建 CMDB 拓扑子图      │  仅含告警设备及其上下游
   └───────┬────────────────┘
           │
           ▼
   ┌────────────────────────┐
   │ 多策略评分              │
   │   ├─ 拓扑最短路径得分   │
   │   ├─ 贝叶斯概率得分     │
   │   ├─ 变更关联加分       │
   │   └─ 时序优先加分       │
   └───────┬────────────────┘
           │
           ▼
   ┌────────────────────────┐
   │ 排序 + Top-K 推荐       │  默认 Top-3，含置信度
   └───────┬────────────────┘
           │
           ▼
   ┌────────────────────────┐
   │ 写入 Alert.RootCause    │  供 UI 展示 + 人工确认
   └────────────────────────┘
```

### 告警优先级预测

#### 4.4.1 设计目标

传统告警系统优先级由规则静态配置，无法反映**实际业务影响**。AI-04 旨在基于历史数据预测告警的真实优先级。

#### 4.4.2 特征工程

表：优先级预测特征

| 特征类别 | 特征名 | 说明 |
|----------|--------|------|
| 告警属性 | `severity` | 规则配置的原始严重度 |
| 告警属性 | `metric` | 触发告警的指标名 |
| 告警属性 | `zscore` | 异常偏离程度 |
| 设备属性 | `device_role` | 设备角色（web/db/cache/lb 等，来自 CMDB） |
| 设备属性 | `device_tier` | 设备层级（核心/边缘，来自 CMDB） |
| 设备属性 | `business_service` | 关联业务服务（来自 CMDB 拓扑） |
| 历史统计 | `historical_ack_rate` | 该规则历史确认率 |
| 历史统计 | `historical_resolve_time` | 该规则历史平均恢复时长 |
| 历史统计 | `historical_false_positive_rate` | 该规则历史误报率 |
| 上下文 | `concurrent_alert_count` | 同窗口并发告警数 |
| 上下文 | `recent_change_count` | 近 30 分钟变更数 |

#### 4.4.3 模型选型

表：优先级预测模型对比

| 模型 | 优点 | 缺点 | 选型 |
|------|------|------|------|
| 逻辑回归 | 简单可解释、推理快 | 线性假设、特征工程依赖高 | ✅ Phase 2 首选 |
| GBDT (LightGBM) | 非线性、特征重要性可解释 | 需离线训练、模型文件较大 | 🟡 Phase 3 候选 |
| 深度学习 | 自动特征学习 | 黑盒、需大量数据、推理慢 | 🔴 暂不考虑 |

### 告警抑制规则自动生成

#### 4.5.1 设计目标

当前 `alertengine.Inhibitor` 的抑制规则需运维人员手工配置（`--inhibit-rules-file`），AI-05 旨在从历史告警数据自动学习抑制规则。

> 接线状态（2026-12-18）：算法核 `alertengine.GenerateInhibitRules`（PR #237）已以**候选语义**接入——`POST /api/v1/alert-inhibit-candidates/generate`（aiops Enabled 门控）用评估循环采样的告警事件历史挖掘候选规则，落内存 registry（Status 恒 `candidate`，**不自动生效、不进 `AlertInhibitor`**）；`GET /api/v1/alert-inhibit-candidates` 按租户列举。规则生效仍须人工确认后写入 `--inhibit-rules-file` 走既有生效路径（人在回路）。

#### 4.5.2 算法

表：抑制规则自动生成算法

| 步骤 | 算法 | 说明 |
|------|------|------|
| 1 | 频繁项集挖掘 | 用 FP-Growth 挖掘历史告警中频繁共现的告警对（支持度 ≥ 阈值） |
| 2 | 关联规则生成 | 从频繁项集生成关联规则 `A → B`（置信度 ≥ 阈值） |
| 3 | 因果方向判定 | 用时序优先 + 拓扑上下游判定 `A` 是 `B` 的根因（而非反之） |
| 4 | 规则转换 | 转换为 `InhibitRule{SourceMatch, TargetMatch, Equal}` 格式 |
| 5 | 人工审核 | 生成的规则进入审批队列，运维确认后生效（人在回路） |

#### 4.5.3 配置项

表：抑制规则自动生成配置项

| Flag | 默认值 | 说明 |
|------|--------|------|
| `--inhibit-auto-generate` | false | 启用抑制规则自动生成 |
| `--inhibit-min-support` | 0.1 | 频繁项集最小支持度 |
| `--inhibit-min-confidence` | 0.8 | 关联规则最小置信度 |
| `--inhibit-learning-window` | 168h | 学习窗口（默认 7 天历史告警） |
| `--inhibit-auto-apply` | false | 是否自动应用（false=需人工审核） |

### 与 CMDB 拓扑的联动

智能告警能力（AI-03 根因推荐、AI-05 抑制规则生成）强依赖 CMDB 拓扑数据：

表：智能告警与 CMDB 联动

| 能力 | CMDB 数据 | 调用方式 |
|------|-----------|----------|
| AI-03 根因推荐 | CI 关系图（依赖/包含/连接关系） | `cmdb.CiStore.QueryRelations(ciID)` |
| AI-04 优先级预测 | CI 属性（role/tier/business_service） | `cmdb.CiStore.GetCI(ciID)` |
| AI-05 抑制规则生成 | CI 关系图（用于因果方向判定） | `cmdb.CiStore.QueryRelations(ciID)` |

CMDB 拓扑变更（CI 创建/删除/关系变更）时，须通知智能告警模块**失效缓存**：

- 根因推荐的拓扑子图缓存失效
- 抑制规则的因果方向判定缓存失效

---

## 根因分析（RCA）

### 设计目标

根因分析（AI-06）旨在**自动定位故障根因**，从告警触发到根因推荐在 30 秒内完成。RCA 不替代人工排查，而是为运维人员提供**候选根因 + 证据链 + 推荐处置方案**，将平均故障恢复时间（MTTR）从小时级降到分钟级。

### 方法论

RCA 采用**多源关联 + 综合排序**方法论，融合四类证据：

表：RCA 证据源

| 证据源 | 说明 | 权重 | 数据来源 |
|--------|------|------|----------|
| 拓扑分析 | 在 CMDB 拓扑图上定位故障传播路径 | 0.3 | `cmdb.CiStore` |
| 日志关联 | 故障设备近 5 分钟 ERROR 日志的关键词提取 | 0.25 | `logstore.Search` |
| 指标异常关联 | 故障设备及相关设备的异常指标（异常检测引擎产出） | 0.25 | `alertengine.AnomalyEngine` |
| 变更关联 | 故障前 30 分钟内的变更操作（部署/配置/扩缩容） | 0.2 | `store.Audit` |

### RCA 工作流

图：RCA 工作流

```text
   ┌──────────────────┐
   │ 故障检测          │  告警触发 / 人工触发 / SLO 违规
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 影响面分析        │  基于 CMDB 拓扑确定受影响业务/设备
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────────────────────────┐
   │ 多源证据收集                          │
   │   ├─ 拓扑分析：故障传播路径           │
   │   ├─ 日志关联：ERROR 日志关键词       │
   │   ├─ 指标异常：异常指标列表           │
   │   └─ 变更关联：近 30 分钟变更         │
   └─────────┬────────────────────────────┘
             │
             ▼
   ┌──────────────────┐
   │ 候选根因生成      │  四类证据各自产出候选根因列表
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 综合排序          │  加权评分 + 去重 + Top-K
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 推荐处置方案      │  基于根因类型匹配 SOP 剧本
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ RCA 报告生成      │  含证据链 + 置信度 + 推荐
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 人工确认 / 自动   │  人在回路：人工确认后执行剧本
   │ 执行诊断剧本      │  或自动执行（仅读类剧本）
   └──────────────────┘
```

### 与编排引擎的联动

RCA 推荐处置方案后，可联动 `orchestration` DAG 引擎自动执行诊断剧本：

表：RCA 与编排引擎联动

| 联动场景 | 触发条件 | 执行方式 |
|----------|----------|----------|
| 自动诊断 | 根因置信度 ≥ 0.9 且剧本为仅读类（如 `ping`/`top`/`netstat`） | 自动执行，无需人工确认 |
| 推荐诊断 | 根因置信度 < 0.9 或剧本含写操作 | 推荐剧本，人工确认后执行 |
| 自动自愈 | 根因置信度 ≥ 0.95 且剧本为预定义安全自愈剧本 | 自动执行，含灰度 + 回滚 |
| 人工诊断 | 运维人员主动触发 | RCA 提供候选剧本列表，运维选择执行 |

### RCA 报告模板

表：RCA 报告字段

| 字段 | 类型 | 说明 |
|------|------|------|
| `rca_id` | string | RCA 报告唯一 ID |
| `triggered_at` | time | 触发时刻 |
| `triggered_by` | string | 触发源（告警 ID / 人工 / SLO） |
| `impact_scope` | []CI | 受影响 CI 列表 |
| `root_cause_candidates` | []RootCause | 候选根因列表（含置信度 + 证据链） |
| `recommended_actions` | []Action | 推荐处置方案（含剧本 ID + 风险等级） |
| `evidence_chains` | []EvidenceChain | 证据链（拓扑/日志/指标/变更） |
| `confidence` | float64 | 综合置信度 |
| `report` | string | 人读报告（Markdown） |
| `status` | string | `pending`/`confirmed`/`auto_resolved`/`false_alarm` |

代码示例：RCA 报告结构（Go）

```go
// RCARootCause 根因候选。
type RCARootCause struct {
    CIID       string         // 候选根因 CI
    CIName     string         // CI 名称
    Reason     string         // 根因类型（如 "host_down"/"config_change"/"deploy_failed"）
    Confidence float64        // 置信度 [0, 1]
    Evidence   []Evidence     // 证据列表
    Source     string         // 证据源（topology/log/metric/change）
}

// RCAReport RCA 报告。
type RCAReport struct {
    RCAID              string
    TriggeredAt        time.Time
    TriggeredBy        string
    ImpactScope        []string         // 受影响 CI ID 列表
    RootCauseCandidates []RCARootCause  // 按置信度降序
    RecommendedActions []RCAAction      // 推荐处置方案
    Confidence         float64          // 综合置信度
    Report             string           // 人读 Markdown 报告
    Status             string           // pending/confirmed/auto_resolved/false_alarm
}
```

---

## 容量预测

### 设计目标

容量预测（AI-07）旨在基于历史指标数据**预测未来资源容量需求**，提前预警容量瓶颈并给出扩容建议。预测粒度：

- 短期预测：未来 1~7 天，用于容量预警
- 中期预测：未来 7~30 天，用于扩容规划
- 长期预测：未来 30~90 天，用于预算规划

### 算法

表：容量预测算法对比

| 算法 | 类型 | 优点 | 缺点 | 适用场景 | 引入版本 |
|------|------|------|------|----------|----------|
| 线性回归 | 统计 | 简单可解释、推理快 | 仅适合线性增长 | 稳定增长场景 | Phase 3 |
| ARIMA | 统计 | 适合平稳时序、可解释 | 需差分平稳化、不适应多季节性 | 短期预测 | Phase 3 |
| Prophet | 统计 | 自动处理季节性/节假日、可解释 | 需 Python 依赖、推理较慢 | 中长期预测 | Phase 3 |
| LSTM | 深度学习 | 适合长序列、多变量 | 黑盒、需大量数据、推理慢 | 长期预测 | Phase 4 |
| Hybrid | 混合 | 集成多模型、按场景切换 | 复杂度高 | 全场景 | Phase 4 |

### 预测维度

表：容量预测维度

| 维度 | 指标 | 预测目标 | 预警阈值 |
|------|------|----------|----------|
| CPU | `cpu_usage` | 未来 7 天峰值 | ≥ 80% 持续 1h |
| 内存 | `mem_usage` | 未来 7 天峰值 | ≥ 85% 持续 1h |
| 磁盘 | `disk_usage` | 未来 30 天耗尽时间 | ≥ 90% 或耗尽 ≤ 7 天 |
| 网络 | `net_in`/`net_out` | 未来 7 天峰值 | ≥ 带宽 80% |
| 连接数 | `connection_count` | 未来 7 天峰值 | ≥ 最大连接数 80% |
| 业务指标 | `request_qps`/`active_users` | 未来 7 天峰值 | 由业务 SLO 定义 |

### 预警阈值与扩容建议

图：容量预测预警流程

```text
   ┌──────────────────┐
   │ 历史指标数据      │  过去 90 天 DeviceMetrics
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 多模型预测        │  ARIMA + Prophet + LSTM
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 预测结果融合      │  加权平均 + 置信区间
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 阈值判定          │  预测值 ≥ 预警阈值？
   └─────────┬────────┘
             │ 是
             ▼
   ┌──────────────────┐
   │ 扩容建议生成      │  基于当前配额 + 预测缺口
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 容量预警告警      │  进入告警链 + 推荐扩容剧本
   └──────────────────┘
```

### 与配额系统的联动

容量预测与 `QuotaManager`（多租户资源配额）联动：

- 预测资源需求超出当前配额时，提前预警租户管理员
- 扩容建议含**目标配额值**，经审批后由 `QuotaManager` 调整配额
- 配额调整触发 `orchestration` 扩容剧本（如 K8s HPA 调整、新设备纳管）

表：容量预测与配额联动

| 联动场景 | 触发条件 | 执行方式 |
|----------|----------|----------|
| 配额预警 | 预测 7 天内资源需求 > 当前配额 × 80% | 通知租户管理员 |
| 扩容建议 | 预测 7 天内资源需求 > 当前配额 | 生成扩容建议（含目标配额） |
| 自动扩容 | 预测置信度 ≥ 0.9 且启用自动扩容 | 经审批后调整配额 + 触发扩容剧本 |

---

## 智能运维助手（AIOps Copilot）

### 设计目标

AIOps Copilot（AI-08）旨在提供**自然语言交互式运维**能力，运维人员可用自然语言提问、诊断、操作，降低运维门槛。设计目标：

1. **自然语言查询**：将自然语言转为结构化查询（如"昨天有哪些告警"→ `/api/v1/alerts?since=...`）
2. **智能诊断**：基于自然语言描述触发 RCA，返回根因推荐 + 处置建议
3. **操作建议**：基于自然语言请求推荐运维剧本（如"扩容 web 服务"→ 推荐 K8s HPA 调整剧本）
4. **剧本生成**：基于自然语言描述生成运维剧本（如"每天凌晨清理日志"→ 生成 cron + 清理剧本）

### 能力清单

表：AIOps Copilot 能力清单

| 能力 | 输入 | 输出 | 风险等级 | 执行方式 |
|------|------|------|----------|----------|
| 自然语言查询 | 自然语言问题 | 结构化查询结果 | 只读 | 自动执行 |
| 智能诊断 | 自然语言故障描述 | RCA 报告 + 处置建议 | 只读 | 自动执行 |
| 操作建议 | 自然语言操作请求 | 推荐剧本列表 | 只读 | 自动执行（仅推荐） |
| 剧本生成 | 自然语言剧本描述 | 运维剧本（DAG） | 写操作 | 人工确认后保存 |
| 自然语言操作 | 自然语言操作指令 | 执行结果 | 写操作 | 人工确认后执行 |

### 架构设计

图：AIOps Copilot 架构

```text
   ┌──────────────────┐
   │ 用户自然语言输入  │  "昨天 web-01 为什么慢"
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 意图识别 (LLM)    │  分类：query/diagnose/operate/generate
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 实体抽取 (LLM)    │  提取：时间/设备/指标/操作
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 知识检索 (RAG)    │  从 CMDB/告警/变更/SOP 检索上下文
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 动作规划 (LLM)    │  生成动作序列（查询/诊断/剧本）
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 动作执行          │  调用现有 API / RCA / orchestration
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 结果展示 (LLM)    │  将结构化结果转为自然语言回复
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 安全审计          │  全程留痕 audit_log
   └──────────────────┘
```

### 知识库

表：AIOps Copilot 知识库

| 知识源 | 内容 | 检索方式 | 更新频率 |
|--------|------|----------|----------|
| CMDB | CI 属性 + 拓扑关系 | 向量检索 + 图查询 | 实时（变更触发） |
| 历史告警 | 告警事件 + 处置记录 | 向量检索 | 实时 |
| 历史变更 | 变更记录 + 结果 | 向量检索 | 实时 |
| 运维 SOP | 标准作业流程文档 | 向量检索 + 关键词 | 人工维护 |
| 剧本库 | orchestration 剧本 | 向量检索 | 实时 |
| API 文档 | OpenAPI 规范 | 向量检索 | 版本变更时 |
| 历史对话 | 用户历史对话 | 向量检索 | 实时 |

### 安全约束

表：AIOps Copilot 安全约束

| 约束 | 说明 |
|------|------|
| 人工确认 | 写操作（剧本生成/执行、配置变更）须人工确认 |
| 操作审计 | 全程留痕 `audit_log`，含输入/输出/LLM 调用/动作序列 |
| 权限控制 | 基于 RBAC，用户仅能操作其权限范围内的资源 |
| 回滚机制 | 写操作须有回滚剧本，执行失败自动回滚 |
| 速率限制 | 单用户每分钟最多 20 次请求，防止 LLM 滥用 |
| 敏感数据脱敏 | LLM 输入/输出脱敏（如密码/密钥/PII） |
| Prompt 注入防护 | 用户输入经 sanitize，防止 prompt 注入攻击 |
| 模型隔离 | 多租户模型隔离，私有化部署支持租户私有 LLM |

### 与现有 API 的集成

AIOps Copilot 通过**调用现有 REST/gRPC API** 执行动作，不绕过既有权限/审计/限流：

表：AIOps Copilot 与现有 API 集成

| 意图 | 调用 API | 风险等级 |
|------|----------|----------|
| 查询设备 | `GET /api/v1/devices` | 只读 |
| 查询告警 | `GET /api/v1/alerts` | 只读 |
| 查询日志 | `GET /api/v1/logs/search` | 只读 |
| 触发 RCA | `POST /api/v1/rca/trigger` | 只读 |
| 执行剧本 | `POST /api/v1/orchestration/runs` | 写操作（需确认） |
| 创建剧本 | `POST /api/v1/orchestration/playbooks` | 写操作（需确认） |
| 扩容 | `POST /api/v1/k8s/clusters/{id}/scale` | 写操作（需确认） |

---

## 智能编排

### 设计目标

智能编排（AI-09）旨在**自动生成运维剧本**，将运维经验沉淀为可复用的 DAG 剧本。设计目标：

1. **降低运维门槛**：运维人员用自然语言描述需求，AI 生成可执行剧本
2. **沉淀运维经验**：从历史操作中学习常见运维模式，形成剧本模板
3. **安全合规**：生成的剧本经风险评估 + 人工审批 + 灰度执行

### 场景

表：智能编排场景

| 场景 | 触发方式 | 剧本示例 | 风险等级 |
|------|----------|----------|----------|
| 故障自愈 | RCA 触发（置信度 ≥ 0.95） | 重启服务 → 检查健康 → 通知 | 中 |
| 容量扩缩 | 容量预测触发 | 检查当前容量 → 扩容 → 验证 | 中 |
| 配置漂移修复 | 定期巡检发现漂移 | 拉取标准配置 → 下发 → 重启 → 验证 | 高 |
| 安全合规修复 | 合规扫描发现违规 | 修复配置 → 验证 → 报告 | 高 |
| 日志清理 | 定时触发 | 检查磁盘 → 清理旧日志 → 验证 | 低 |
| 证书续期 | 证书到期预警 | 备份 → 续期 → 重启 → 验证 | 高 |

### 剧本生成

图：智能编排剧本生成流程

```text
   ┌──────────────────┐
   │ 自然语言需求      │  "扩容 web 服务到 5 副本"
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 知识图谱检索      │  检索类似场景的历史剧本
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 历史操作学习      │  从 audit_log 学习常见操作序列
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 约束求解          │  生成满足安全/合规/资源约束的 DAG
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ LLM 剧本生成      │  生成 DAG 节点 + 边 + 参数
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 剧本验证          │  DAG 合法性 + 参数校验 + 静态分析
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 风险评估          │  评估剧本风险等级
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 人工审批          │  高风险剧本需人工审批
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 灰度执行          │  先在 1 台设备执行 → 验证 → 全量
   └──────────────────┘
```

### 安全门禁

表：智能编排安全门禁

| 门禁 | 说明 | 默认策略 |
|------|------|----------|
| 风险评估 | 评估剧本风险等级（低/中/高/极高） | 高风险需审批 |
| 人工审批 | 高风险剧本需人工审批后执行 | 启用 |
| 灰度执行 | 先在 1 台设备执行，验证后全量 | 启用 |
| 回滚机制 | 剧本须含回滚节点，执行失败自动回滚 | 强制 |
| 超时保护 | 每个节点有超时，超时自动中止 | 默认 30 分钟 |
| 资源限额 | 剧本执行受 rlimit 约束（CPU/内存） | 启用 |
| 变更窗口 | 高风险剧本仅在变更窗口内执行 | 启用 |
| 审批人 | 高风险剧本需指定审批人 | 强制 |

### 与 orchestration DAG 引擎的集成

智能编排生成的剧本最终通过既有 `orchestration` DAG 引擎执行：

表：智能编排与 orchestration 集成

| 集成点 | 说明 |
|--------|------|
| 剧本保存 | 生成的剧本保存到 `orchestration.Playbook` 表 |
| 剧本执行 | 调用 `orchestration.RunPlaybook` 触发执行 |
| 执行监控 | 通过 `orchestration.GetRunStatus` 监控执行状态 |
| 回滚 | 失败时调用 `orchestration.Rollback` 回滚 |
| 审计 | 全程经 `store.Audit` 留痕 |

---

## 日志智能分析

### 设计目标

日志智能分析（AI-10）旨在**自动发现日志异常模式**，从海量日志中提取有价值的信息。设计目标：

1. **日志聚类**：将相似日志归为同一模板，减少日志量
2. **异常模板提取**：识别异常日志模板（ERROR/Exception/Timeout 等）
3. **日志分类**：自动分类日志（正常/警告/错误/调试）
4. **日志关联**：跨设备/跨时间关联日志，发现故障传播链

### 能力

表：日志智能分析能力

| 能力 | 说明 | 输出 |
|------|------|------|
| 日志聚类 | 将相似日志归为同一模板 | `LogTemplate{ template, count, examples }` |
| 异常模板提取 | 识别异常日志模板 | `AnomalyTemplate{ template, severity, score }` |
| 日志分类 | 自动分类日志 | `LogCategory{ category, confidence }` |
| 日志关联 | 跨设备/跨时间关联 | `LogCorrelation{ source, target, relation }` |
| 日志异常检测 | 检测日志量异常（突增/突降） | `LogAnomaly{ template, type, score }` |
| 日志根因提取 | 从 ERROR 日志提取根因关键词 | `RootCauseKeywords{ keywords, confidence }` |

### 算法

表：日志智能分析算法

| 算法 | 用途 | 说明 | 引入版本 |
|------|------|------|----------|
| Drain3 | 日志解析 | 在线日志解析，将日志聚类为模板 | ✅ 算法核已落地（`logstore.Drain3Parser` #238），未接入 logstore 既有 ES/倒排索引面 |
| TF-IDF + 余弦相似度 | 日志聚类 | 离线日志聚类 | Phase 3 |
| BERT | 日志分类 | 预训练 BERT 分类日志 | Phase 4 |
| Isolation Forest | 日志异常检测 | 检测日志量异常 | ✅ 算法核已落地（`isolation_forest.go` #260），经 `BatchAnomalyScorer` 可批量评分，未接入日志量异常检测路径 |
| 关联规则挖掘 | 日志关联 | 挖掘跨设备日志关联 | Phase 3 |
| LLM | 根因提取 | 从 ERROR 日志提取根因 | Phase 4 |

### 与 logstore 的集成

日志智能分析与既有 `logstore` 集成，复用其查询/存储能力：

表：日志智能分析与 logstore 集成

| 集成点 | 说明 |
|--------|------|
| 日志读取 | 从 `logstore.Search` 读取原始日志 |
| 模板存储 | 解析后的模板存入 `logstore` 或独立 `log_template` 表 |
| 异常模板告警 | 异常模板触发告警，进入 `alertengine` 告警链 |
| 日志关联 | 跨设备日志关联用于 RCA 证据源 |
| 查询增强 | `logstore.Search` 支持按模板查询 |

图：日志智能分析数据流

```text
   ┌──────────────────┐
   │ logstore 原始日志 │  来自 Loki/ES/Memory
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ Drain3 日志解析    │  在线聚类为模板
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 模板存储          │  存入 log_template 表
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────────────────────────┐
   │ 异常检测                              │
   │   ├─ 异常模板提取（关键词匹配）       │
   │   ├─ 日志量异常检测（IsolationForest）│
   │   └─ 日志分类（BERT）                │
   └─────────┬────────────────────────────┘
             │
             ▼
   ┌──────────────────┐
   │ 异常告警          │  进入 alertengine 告警链
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ RCA 证据源        │  供 RCA 日志关联使用
   └──────────────────┘
```

---

## 模型管理

### 模型注册中心

模型注册中心（AI-11）管理所有 AI 模型的元数据，提供模型发现、版本控制、 lineage 追踪。

表：模型注册中心字段

| 字段 | 类型 | 说明 |
|------|------|------|
| `model_id` | string | 模型唯一 ID |
| `name` | string | 模型名称 |
| `version` | string | 语义化版本（如 `v1.2.3`） |
| `type` | string | 模型类型（anomaly/prediction/classification/llm） |
| `algorithm` | string | 算法（zscore/ewma/arima/prophet/lstm/bert/gpt） |
| `training_data` | string | 训练数据集 URI |
| `training_params` | JSON | 训练超参 |
| `metrics` | JSON | 评估指标（accuracy/recall/precision/f1/latency） |
| `artifact_uri` | string | 模型文件 URI |
| `status` | string | `training`/`validated`/`deployed`/`deprecated`/`retired` |
| `created_at` | time | 创建时间 |
| `created_by` | string | 创建人 |
| `tenant_id` | string | 租户 ID（共享模型为 `shared`） |

### 模型生命周期

图：模型生命周期状态机

```text
   ┌──────────┐    训练完成    ┌──────────┐    验证通过    ┌──────────┐
   │ training │──────────────▶│ validated│──────────────▶│ deployed │
   └──────────┘               └──────────┘               └──────────┘
        │                          │                          │
        │ 训练失败                  │ 验证失败                  │ 性能退化
        ▼                          ▼                          ▼
   ┌──────────┐               ┌──────────┐               ┌──────────┐
   │  failed  │               │ rejected │               │deprecated│
   └──────────┘               └──────────┘               └──────────┘
                                                              │
                                                              │ 完全退役
                                                              ▼
                                                         ┌──────────┐
                                                         │  retired  │
                                                         └──────────┘
```

表：模型生命周期阶段

| 阶段 | 说明 | 触发条件 |
|------|------|----------|
| training | 训练中 | 训练任务启动 |
| validated | 验证通过 | 评估指标达标 |
| deployed | 已部署 | 通过 A/B 测试或人工审批 |
| deprecated | 已弃用 | 性能退化或新版本上线 |
| retired | 已退役 | 不再使用 |
| failed | 训练失败 | 训练异常 |
| rejected | 验证拒绝 | 评估指标不达标 |

### 模型评估

表：模型评估指标

| 指标 | 公式 | 适用场景 |
|------|------|----------|
| 准确率 (Accuracy) | `(TP + TN) / (TP + TN + FP + FN)` | 分类任务 |
| 召回率 (Recall) | `TP / (TP + FN)` | 异常检测（重视漏报） |
| 精确率 (Precision) | `TP / (TP + FP)` | 异常检测（重视误报） |
| F1 | `2 * P * R / (P + R)` | 综合评价 |
| 误报率 (FPR) | `FP / (FP + TN)` | 异常检测（运维关注） |
| 漏报率 (FNR) | `FN / (FN + TP)` | 异常检测（运维关注） |
| 推理延迟 (Latency) | P50/P95/P99 | 实时性要求 |
| MAPE | `mean(|actual - predicted| / actual)` | 预测任务 |
| RMSE | `sqrt(mean((actual - predicted)²))` | 预测任务 |

### A/B 测试框架

表：A/B 测试框架设计

| 维度 | 说明 |
|------|------|
| 实验设计 | 流量分桶（按 deviceID hash 分桶），对照组用旧模型，实验组用新模型 |
| 评估指标 | 业务指标（MTTR/误报率/用户满意度）+ 模型指标（准确率/延迟） |
| 显著性检验 | t 检验 / Mann-Whitney U 检验，p < 0.05 视为显著 |
| 自动决策 | 实验组显著优于对照组 → 自动晋升；否则 → 保持旧模型 |
| 实验时长 | 默认 7 天，覆盖业务周期 |
| 流量比例 | 默认 10% 流量给实验组 |

图：A/B 测试流程

```text
   ┌──────────────────┐
   │ 新模型训练完成    │
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 创建 A/B 实验     │  对照组=旧模型, 实验组=新模型
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 流量分桶          │  按 deviceID hash 分桶
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 并行推理 + 收集   │  收集两组预测结果 + 业务指标
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 显著性检验        │  t 检验, p < 0.05
   └─────────┬────────┘
             │
             ▼
   ┌──────────────────┐
   │ 自动决策          │  实验组优 → 晋升; 否则 → 保持
   └──────────────────┘
```

---

## 数据管道

### 数据采集

表：AI 数据采集源

| 数据源 | 采集方式 | 频率 | 用途 |
|--------|----------|------|------|
| 指标 | `store.DeviceMetrics` | 实时（agent 心跳） | 异常检测/容量预测 |
| 日志 | `logstore.Search` | 实时 | 日志分析/RCA |
| 告警 | `store.Alert` | 实时 | 告警降噪/根因推荐 |
| 变更 | `store.Audit` | 实时 | RCA/变更关联 |
| CMDB | `cmdb.CiStore` | 实时 | 拓扑分析/根因推荐 |
| 历史告警 | `store.Alert` | 离线（批量） | 抑制规则学习/优先级预测 |
| 历史变更 | `store.Audit` | 离线（批量） | 关联规则挖掘 |
| 运维 SOP | 文档库 | 人工维护 | AIOps Copilot 知识库 |

### 数据预处理

表：数据预处理步骤

| 步骤 | 说明 | 算法 |
|------|------|------|
| 数据清洗 | 去除缺失值/异常值/重复值 | IQR + 3σ |
| 归一化 | 将不同量纲指标归一到 [0, 1] | Min-Max / Z-Score |
| 特征工程 | 提取时序特征（趋势/季节性/周期性） | STL 分解 / 滑动统计 |
| 特征选择 | 选择相关性高的特征 | 相关性分析 / PCA |
| 数据增强 | 时序数据增强（加噪/平移/缩放） | 数据增强 |
| 平衡采样 | 类别不平衡处理（异常样本少） | SMOTE / 欠采样 |

### 数据存储

表：AI 数据存储分层

| 存储层 | 用途 | 实现 | 保留期 |
|--------|------|------|--------|
| 时序库 | 原始指标存储 | Prometheus / VictoriaMetrics | 90 天 |
| 特征库 | 特征存储与检索 | Feast / Redis | 30 天 |
| 模型库 | 模型文件存储 | MinIO / 本地文件系统 | 永久 |
| 训练数据 | 离线训练数据 | Parquet / CSV | 1 年 |
| 实验数据 | A/B 测试数据 | MySQL | 6 个月 |

### 数据质量

表：数据质量指标

| 维度 | 指标 | 目标 |
|------|------|------|
| 完整性 | 非空率 | ≥ 99% |
| 一致性 | 跨源一致率 | ≥ 95% |
| 时效性 | 数据延迟 | ≤ 30s |
| 准确性 | 异常值率 | ≤ 1% |
| 唯一性 | 重复率 | ≤ 0.1% |
| 可用性 | 数据可用率 | ≥ 99.9% |

---

## AI 安全与治理

### 模型安全

表：模型安全防护

| 威胁 | 防护措施 | 说明 |
|------|----------|------|
| 对抗样本 | 输入 sanitize + 异常检测 | 检测输入是否为对抗样本 |
| 模型窃取 | 速率限制 + 输出扰动 | 限制单用户查询频率，输出加噪声 |
| 数据投毒 | 训练数据校验 + 异常检测 | 训练前校验数据来源 |
| 模型逆向 | 模型加密 + 安全部署 | 模型文件加密存储 |
| Prompt 注入 | 输入 sanitize + 关键词过滤 | 防止 LLM prompt 注入 |

### 数据安全

表：数据安全防护

| 维度 | 防护措施 | 说明 |
|------|----------|------|
| 训练数据脱敏 | PII/密钥/密码脱敏 | 训练前去除敏感信息 |
| 推理数据加密 | TLS + 字段级加密 | 推理输入/输出加密 |
| 数据访问控制 | RBAC + 租户隔离 | 按角色/租户限制数据访问 |
| 数据 lineage | 数据血缘追踪 | 记录数据来源/变换/使用 |
| 数据保留 | 按合规要求保留 | GDPR/等保合规 |

### 可解释性

表：可解释性要求

| 能力 | 解释要求 | 实现方式 |
|------|----------|----------|
| 异常检测 | 解释为何判定异常 | 输出 Z-Score/均值/标准差 |
| 根因推荐 | 解释为何推荐此根因 | 输出证据链 + 置信度 |
| 优先级预测 | 解释为何此优先级 | 输出特征重要性 |
| 容量预测 | 解释预测依据 | 输出历史趋势 + 预测区间 |
| 剧本生成 | 解释剧本逻辑 | 输出 DAG + 节点说明 |
| LLM 决策 | 解释 LLM 推理 | 输出 prompt + 思维链 |

### 公平性

表：公平性约束

| 维度 | 说明 | 检测方式 |
|------|------|----------|
| 设备公平 | 不因设备角色/层级歧视 | 分组评估指标差异 |
| 租户公平 | 不因租户等级歧视 | 分组评估指标差异 |
| 时间公平 | 不因时间窗口歧视 | 分时段评估指标差异 |
| 告警公平 | 不因告警来源歧视 | 分组评估指标差异 |

### 合规

表：AI 合规要求

| 合规框架 | 要求 | 实现方式 |
|----------|------|----------|
| 等保 2.0 | 安全审计 + 数据保护 | 全程审计 + 数据加密 |
| GDPR | 数据主体权利 + 数据保护 | 数据脱敏 + 删除权 |
| ISO 27001 | 信息安全管理 | 安全治理框架 |
| 企业内控 | 操作审计 + 权限控制 | RBAC + 审计日志 |

---

## 性能与成本

### 推理延迟目标

表：推理延迟目标

| 能力 | 实时目标 | 批量目标 | 说明 |
|------|----------|----------|------|
| 异常检测 | < 10ms | < 100ms | Z-Score/EWMA O(1) 推理 |
| 告警降噪 | < 50ms | < 1s | DBSCAN 聚类 |
| 根因推荐 | < 500ms | < 5s | 拓扑查询 + 评分 |
| 优先级预测 | < 50ms | < 1s | 逻辑回归推理 |
| 容量预测 | — | < 5s | ARIMA/Prophet 推理 |
| 日志聚类 | — | < 30s | Drain3 在线聚类 |
| AIOps Copilot | < 2s | < 10s | LLM 推理 + RAG 检索 |
| 剧本生成 | < 5s | < 30s | LLM 推理 + 约束求解 |

### 资源消耗估算

表：AI 能力资源消耗估算

| 能力 | CPU | 内存 | GPU | 说明 |
|------|-----|------|-----|------|
| 异常检测 | 0.1 核 | 50MB | — | O(1) 推理 |
| 告警降噪 | 0.5 核 | 200MB | — | DBSCAN |
| 根因推荐 | 1 核 | 500MB | — | 拓扑查询 |
| 优先级预测 | 0.2 核 | 100MB | — | 逻辑回归 |
| 容量预测 | 1 核 | 1GB | — | ARIMA/Prophet |
| 日志聚类 | 2 核 | 2GB | — | Drain3 |
| AIOps Copilot | 2 核 | 4GB | 可选 | LLM 推理 |
| 剧本生成 | 4 核 | 8GB | 可选 | LLM + 约束求解 |

### 模型压缩

表：模型压缩技术

| 技术 | 说明 | 适用模型 | 压缩比 | 精度损失 |
|------|------|----------|--------|----------|
| 量化 | INT8/INT4 量化 | 深度学习模型 | 4x~8x | < 1% |
| 剪枝 | 去除冗余权重 | 深度学习模型 | 2x~5x | < 2% |
| 蒸馏 | 小模型学大模型 | 深度学习模型 | 10x | < 3% |
| 早期退出 | 简单样本提前退出 | 深度学习模型 | 2x | < 1% |
| 模型缓存 | 热点模型常驻内存 | 所有 | — | — |

### 成本优化

表：成本优化策略

| 策略 | 说明 | 节省比例 |
|------|------|----------|
| 模型缓存 | 热点模型常驻内存，避免重复加载 | 50% |
| 批处理 | 单个用户请求合并推理 | 30% |
| 按需加载 | 冷模型按需加载，LSU 淘汰 | 40% |
| 模型蒸馏 | 用小模型替代大模型 | 80% |
| 量化 | INT8 量化降低推理成本 | 50% |
| 边缘部署 | Agent 端异常检测，仅上报异常 | 70% |
| 采样推理 | 非关键场景采样推理 | 90% |

---

## 集成架构

### 与现有系统的集成点图

图：AI 能力与现有系统集成点

```text
   ┌─────────────────────────────────────────────────────────────┐
   │                    OpsMesh 控制面                            │
   │                                                             │
   │  ┌─────────────┐  ┌─────────────┐  ┌─────────────┐         │
   │  │ AI-01 异常   │  │ AI-06 RCA   │  │ AI-08 Copilot│         │
   │  │ 检测引擎     │  │             │  │             │         │
   │  └──────┬──────┘  └──────┬──────┘  └──────┬──────┘         │
   │         │                │                │                 │
   │  ┌──────▼──────┐  ┌──────▼──────┐  ┌──────▼──────┐         │
   │  │ alertengine │  │ cmdb        │  │ orchestr.   │         │
   │  │ .AnomalyEng │  │ .CiStore    │  │ .Playbook   │         │
   │  └──────┬──────┘  └──────┬──────┘  └──────┬──────┘         │
   │         │                │                │                 │
   │  ┌──────▼─────────────────────────────────▼──────┐         │
   │  │              store (Memory/SQL)                │         │
   │  │  DeviceMetrics · Alert · Audit · Quota        │         │
   │  └──────┬─────────────────────────────────┬──────┘         │
   │         │                                 │                 │
   │  ┌──────▼──────┐                   ┌──────▼──────┐         │
   │  │ logstore    │                   │ dag         │         │
   │  │ (Loki/ES)   │                   │ (DAG 引擎)  │         │
   │  └─────────────┘                   └─────────────┘         │
   │                                                             │
   └─────────────────────────────────────────────────────────────┘
                              │
                              │ gRPC
                              ▼
   ┌─────────────────────────────────────────────────────────────┐
   │                    Agent 集群                                │
   │  (边缘异常检测, 仅上报异常告警减少带宽)                      │
   └─────────────────────────────────────────────────────────────┘
```

### API 设计

表：AI 能力 REST API 端点

| 方法 | 路径 | 说明 | 风险等级 |
|------|------|------|----------|
| GET | `/api/v1/anomaly/rules` | 列出异常检测规则 | 只读 |
| POST | `/api/v1/anomaly/rules` | 创建异常检测规则 | 写操作 |
| DELETE | `/api/v1/anomaly/rules/{id}` | 删除异常检测规则 | 写操作 |
| GET | `/api/v1/anomaly/stats` | 异常检测统计 | 只读 |
| POST | `/api/v1/rca/trigger` | 触发 RCA | 只读 |
| GET | `/api/v1/rca/reports/{id}` | 获取 RCA 报告 | 只读 |
| GET | `/api/v1/capacity/forecast` | 容量预测 | 只读 |
| POST | `/api/v1/copilot/query` | AIOps Copilot 查询 | 只读 |
| POST | `/api/v1/copilot/operate` | AIOps Copilot 操作 | 写操作（需确认） |
| POST | `/api/v1/playbooks/generate` | 智能生成剧本 | 写操作（需确认） |
| GET | `/api/v1/models` | 列出模型 | 只读 |
| GET | `/api/v1/models/{id}` | 获取模型详情 | 只读 |
| POST | `/api/v1/models/{id}/deploy` | 部署模型 | 写操作（需审批） |
| POST | `/api/v1/abtests` | 创建 A/B 测试 | 写操作 |
| GET | `/api/v1/abtests/{id}` | 获取 A/B 测试结果 | 只读 |

表：AI 能力 gRPC 接口

| 服务 | 方法 | 说明 |
|------|------|------|
| `AnomalyService` | `Evaluate` | 评估指标异常（供 agent 调用） |
| `RCAService` | `Trigger` | 触发 RCA |
| `ModelService` | `GetModel` | 获取模型 |
| `ModelService` | `DeployModel` | 部署模型 |

### 事件驱动

表：AI 事件总线事件

| 事件 | 说明 | 生产者 | 消费者 |
|------|------|--------|--------|
| `anomaly.detected` | 异常检测触发 | `AnomalyEngine` | `alertengine`、`rca` |
| `rca.completed` | RCA 完成 | `RCAEngine` | `notify`、`copilot` |
| `capacity.warning` | 容量预警 | `CapacityForecaster` | `alertengine`、`quota` |
| `model.deployed` | 模型部署 | `ModelRegistry` | 所有 AI 模块 |
| `model.deprecated` | 模型弃用 | `ModelRegistry` | 所有 AI 模块 |
| `abtest.completed` | A/B 测试完成 | `ABTestFramework` | `ModelRegistry` |
| `log.anomaly` | 日志异常 | `LogAnalyzer` | `alertengine`、`rca` |

### 配置管理

表：AI 相关 flag 汇总

| Flag | 默认值 | 说明 | 引入版本 |
|------|--------|------|----------|
| `--anomaly-detection` | false | 启用异常检测 | Phase 1 ✅ |
| `--anomaly-window-size` | 100 | 异常检测窗口大小 | Phase 1 ✅ |
| `--anomaly-threshold` | 3.0 | 异常检测阈值 | Phase 1 ✅ |
| `--inhibit-rules-file` | "" | 抑制规则文件 | Phase 1 ✅ |
| `--inhibit-auto-generate` | false | 自动生成抑制规则 | Phase 2 |
| `--rca-enabled` | false | 启用 RCA | Phase 2 |
| `--rca-timeout` | 30s | RCA 超时 | Phase 2 |
| `--capacity-forecast-enabled` | false | 启用容量预测 | Phase 3 |
| `--capacity-forecast-horizon` | 168h | 预测时长 | Phase 3 |
| `--copilot-enabled` | false | 启用 AIOps Copilot | Phase 4 |
| `--copilot-llm-endpoint` | "" | LLM 服务地址 | Phase 4 |
| `--copilot-max-tokens` | 4096 | LLM 最大 token | Phase 4 |
| `--log-analysis-enabled` | false | 启用日志分析 | Phase 3 |
| `--log-analysis-algorithm` | drain3 | 日志聚类算法 | Phase 3 |
| `--model-registry-enabled` | false | 启用模型注册中心 | Phase 5 |
| `--abtest-enabled` | false | 启用 A/B 测试 | Phase 5 |
| `--ai-safety-audit` | true | AI 安全审计 | Phase 5 |
| `--ai-explainability` | true | AI 可解释性 | Phase 5 |

---

## 路线图

### Phase 1（已完成）

表：Phase 1 已完成能力

| 能力 | 状态 | 源码 | 完成时间 |
|------|------|------|----------|
| 异常检测引擎 | ✅ 已完成 | `internal/alertengine/anomaly.go` | 2026-08 |
| BaselineDetector | ✅ 已完成 | `anomaly.go:43-149` | 2026-08 |
| EWMADetector | ✅ 已完成 | `anomaly.go:155-239` | 2026-08 |
| AnomalyEngine | ✅ 已完成 | `anomaly.go:283-481` | 2026-08 |
| 控制面集成 | ✅ 已完成 | `server.go:466-497`、`server_alerts_m2.go:672-777` | 2026-08 |
| 默认规则预置 | ✅ 已完成 | `server.go:475-494` | 2026-08 |
| 配置项 | ✅ 已完成 | `config.go:310-312`、`config.go:472-474` | 2026-08 |
| 单元测试 | ✅ 已完成 | `anomaly_test.go`（436 行） | 2026-08 |

### Phase 2（规划中）

表：Phase 2 规划能力

| 能力 | 优先级 | 预计工期 | 依赖 |
|------|--------|----------|------|
| 智能告警降噪（基于相似度） | 高 | 3 周 | `alertengine.Aggregator` |
| 告警根因推荐 | 高 | 4 周 | `cmdb`、`alertengine` |
| 告警优先级预测 | 中 | 3 周 | `store.Alert`、`store.Audit` |
| 告警抑制规则自动生成 | 中 | 3 周 | `alertengine.Inhibitor` |
| 根因分析（RCA） | 高 | 6 周 | `cmdb`、`logstore`、`orchestration` |
| 异常检测增强 | 中 | 2 周 | IQR / Isolation Forest |
| 模型快照持久化 | 低 | 1 周 | `store` |

### Phase 3（规划中）

表：Phase 3 规划能力

| 能力 | 优先级 | 预计工期 | 依赖 |
|------|--------|----------|------|
| 容量预测 | 高 | 6 周 | `store.DeviceMetrics`、`store.Quota` |
| 日志智能分析 | 高 | 6 周 | `logstore` |
| 数据管道 | 中 | 4 周 | `store`、`logstore` |
| 高级异常检测算法 | 中 | 4 周 | LOF / STL 分解 |
| Prophet 集成 | 中 | 2 周 | Python 依赖 |

### Phase 4（规划中）

表：Phase 4 规划能力

| 能力 | 优先级 | 预计工期 | 依赖 |
|------|--------|----------|------|
| AIOps Copilot | 高 | 12 周 | LLM、`cmdb`、`orchestration` |
| 智能编排 | 高 | 8 周 | `orchestration`、`dag`、LLM |
| LSTM 容量预测 | 中 | 4 周 | 深度学习框架 |
| BERT 日志分类 | 中 | 4 周 | 预训练模型 |

### Phase 5（规划中）

表：Phase 5 规划能力

| 能力 | 优先级 | 预计工期 | 依赖 |
|------|--------|----------|------|
| 模型注册中心 | 高 | 6 周 | `store` |
| A/B 测试框架 | 高 | 4 周 | 模型注册中心 |
| AI 安全与治理 | 高 | 6 周 | 全部 AI 模块 |
| 性能与成本优化 | 中 | 4 周 | 模型压缩 |
| 模型可解释性 | 中 | 4 周 | 全部 AI 模块 |

图：AI 能力路线图

```text
   Phase 1 ✅          Phase 2            Phase 3            Phase 4            Phase 5
   2026-08             2026-Q4            2027-Q1            2027-Q2            2027-Q3
   ─────────────────────────────────────────────────────────────────────────────────────▶
   异常检测引擎        智能告警降噪        容量预测            AIOps Copilot      模型注册中心
                       告警根因推荐        日志智能分析        智能编排            A/B 测试框架
                       告警优先级预测      数据管道            LSTM 预测          AI 安全治理
                       抑制规则生成        高级异常检测        BERT 日志分类      性能成本优化
                       RCA                Prophet 集成
                       异常检测增强
```

---

## 附录

### 附录 A：AI 相关配置项汇总

表：AI 相关配置项完整汇总

| Flag | 默认值 | 环境变量 | 说明 | 引入版本 | 状态 |
|------|--------|----------|------|----------|------|
| `--anomaly-detection` | false | `OPSMESH_ANOMALY_DETECTION` | 启用异常检测 | Phase 1 | ✅ |
| `--anomaly-window-size` | 100 | `OPSMESH_ANOMALY_WINDOW_SIZE` | 异常检测窗口大小 | Phase 1 | ✅ |
| `--anomaly-threshold` | 3.0 | `OPSMESH_ANOMALY_THRESHOLD` | 异常检测阈值 | Phase 1 | ✅ |
| `--anomaly-min-samples` | 30 | `OPSMESH_ANOMALY_MIN_SAMPLES` | 最小样本数 | Phase 2 | 🔴 |
| `--anomaly-cooldown` | 5m | `OPSMESH_ANOMALY_COOLDOWN` | 告警冷却期 | Phase 2 | 🔴 |
| `--anomaly-sensitivity` | medium | `OPSMESH_ANOMALY_SENSITIVITY` | 敏感度预设 | Phase 2 | 🔴 |
| `--anomaly-detectors` | baseline,ewma | `OPSMESH_ANOMALY_DETECTORS` | 启用检测器 | Phase 2 | 🔴 |
| `--anomaly-model-snapshot` | "" | `OPSMESH_ANOMALY_MODEL_SNAPSHOT` | 模型快照路径 | Phase 2 | 🔴 |
| `--inhibit-rules-file` | "" | `OPSMESH_INHIBIT_RULES_FILE` | 抑制规则文件 | Phase 1 | ✅ |
| `--inhibit-auto-generate` | false | `OPSMESH_INHIBIT_AUTO_GENERATE` | 自动生成抑制规则 | Phase 2 | 🔴 |
| `--inhibit-min-support` | 0.1 | `OPSMESH_INHIBIT_MIN_SUPPORT` | 最小支持度 | Phase 2 | 🔴 |
| `--inhibit-min-confidence` | 0.8 | `OPSMESH_INHIBIT_MIN_CONFIDENCE` | 最小置信度 | Phase 2 | 🔴 |
| `--inhibit-learning-window` | 168h | `OPSMESH_INHIBIT_LEARNING_WINDOW` | 学习窗口 | Phase 2 | 🔴 |
| `--inhibit-auto-apply` | false | `OPSMESH_INHIBIT_AUTO_APPLY` | 自动应用 | Phase 2 | 🔴 |
| `--alert-dedup-similarity-threshold` | 0.8 | `OPSMESH_ALERT_DEDUP_SIM_THRESHOLD` | 相似度阈值 | Phase 2 | 🔴 |
| `--alert-dedup-window` | 5m | `OPSMESH_ALERT_DEDUP_WINDOW` | 去重窗口 | Phase 2 | 🔴 |
| `--rca-enabled` | false | `OPSMESH_RCA_ENABLED` | 启用 RCA | Phase 2 | 🔴 |
| `--rca-timeout` | 30s | `OPSMESH_RCA_TIMEOUT` | RCA 超时 | Phase 2 | 🔴 |
| `--rca-top-k` | 3 | `OPSMESH_RCA_TOP_K` | 根因推荐 Top-K | Phase 2 | 🔴 |
| `--rca-auto-diagnose-threshold` | 0.9 | `OPSMESH_RCA_AUTO_DIAGNOSE_THRESHOLD` | 自动诊断置信度阈值 | Phase 2 | 🔴 |
| `--capacity-forecast-enabled` | false | `OPSMESH_CAPACITY_FORECAST_ENABLED` | 启用容量预测 | Phase 3 | 🔴 |
| `--capacity-forecast-horizon` | 168h | `OPSMESH_CAPACITY_FORECAST_HORIZON` | 预测时长 | Phase 3 | 🔴 |
| `--capacity-forecast-algorithm` | arima | `OPSMESH_CAPACITY_FORECAST_ALGORITHM` | 预测算法 | Phase 3 | 🔴 |
| `--capacity-warning-threshold` | 0.8 | `OPSMESH_CAPACITY_WARNING_THRESHOLD` | 容量预警阈值 | Phase 3 | 🔴 |
| `--copilot-enabled` | false | `OPSMESH_COPILOT_ENABLED` | 启用 AIOps Copilot | Phase 4 | 🔴 |
| `--copilot-llm-endpoint` | "" | `OPSMESH_COPILOT_LLM_ENDPOINT` | LLM 服务地址 | Phase 4 | 🔴 |
| `--copilot-llm-model` | gpt-4 | `OPSMESH_COPILOT_LLM_MODEL` | LLM 模型 | Phase 4 | 🔴 |
| `--copilot-max-tokens` | 4096 | `OPSMESH_COPILOT_MAX_TOKENS` | LLM 最大 token | Phase 4 | 🔴 |
| `--copilot-rate-limit` | 20 | `OPSMESH_COPILOT_RATE_LIMIT` | 速率限制 | Phase 4 | 🔴 |
| `--copilot-timeout` | 30s | `OPSMESH_COPILOT_TIMEOUT` | Copilot 超时 | Phase 4 | 🔴 |
| `--log-analysis-enabled` | false | `OPSMESH_LOG_ANALYSIS_ENABLED` | 启用日志分析 | Phase 3 | 🔴 |
| `--log-analysis-algorithm` | drain3 | `OPSMESH_LOG_ANALYSIS_ALGORITHM` | 日志聚类算法 | Phase 3 | 🔴 |
| `--log-analysis-window` | 5m | `OPSMESH_LOG_ANALYSIS_WINDOW` | 分析窗口 | Phase 3 | 🔴 |
| `--log-anomaly-threshold` | 0.05 | `OPSMESH_LOG_ANOMALY_THRESHOLD` | 日志异常阈值 | Phase 3 | 🔴 |
| `--model-registry-enabled` | false | `OPSMESH_MODEL_REGISTRY_ENABLED` | 启用模型注册中心 | Phase 5 | 🔴 |
| `--model-registry-store` | file | `OPSMESH_MODEL_REGISTRY_STORE` | 模型存储后端 | Phase 5 | 🔴 |
| `--abtest-enabled` | false | `OPSMESH_ABTEST_ENABLED` | 启用 A/B 测试 | Phase 5 | 🔴 |
| `--abtest-default-traffic` | 0.1 | `OPSMESH_ABTEST_DEFAULT_TRAFFIC` | 默认实验流量 | Phase 5 | 🔴 |
| `--abtest-min-duration` | 168h | `OPSMESH_ABTEST_MIN_DURATION` | 最短实验时长 | Phase 5 | 🔴 |
| `--ai-safety-audit` | true | `OPSMESH_AI_SAFETY_AUDIT` | AI 安全审计 | Phase 5 | 🔴 |
| `--ai-explainability` | true | `OPSMESH_AI_EXPLAINABILITY` | AI 可解释性 | Phase 5 | 🔴 |
| `--ai-fairness-check` | true | `OPSMESH_AI_FAIRNESS_CHECK` | AI 公平性检查 | Phase 5 | 🔴 |
| `--ai-max-inference-latency` | 100ms | `OPSMESH_AI_MAX_INFERENCE_LATENCY` | 最大推理延迟 | Phase 5 | 🔴 |

### 附录 B：AI 相关 API 端点汇总

表：AI 相关 API 端点完整汇总

| 方法 | 路径 | 说明 | 引入版本 | 状态 |
|------|------|------|----------|------|
| GET | `/api/v1/anomaly/rules` | 列出异常检测规则 | Phase 1 | ✅ |
| GET | `/api/v1/anomaly/rules/{id}` | 获取异常检测规则 | Phase 1 | ✅ |
| POST | `/api/v1/anomaly/rules` | 创建异常检测规则 | Phase 1 | ✅ |
| DELETE | `/api/v1/anomaly/rules/{id}` | 删除异常检测规则 | Phase 1 | ✅ |
| GET | `/api/v1/anomaly/stats` | 异常检测统计 | Phase 1 | ✅ |
| GET | `/api/v1/anomaly/alerts` | 异常告警列表 | Phase 1 | ✅ |
| POST | `/api/v1/rca/trigger` | 触发 RCA | Phase 2 | 🔴 |
| GET | `/api/v1/rca/reports` | RCA 报告列表 | Phase 2 | 🔴 |
| GET | `/api/v1/rca/reports/{id}` | 获取 RCA 报告 | Phase 2 | 🔴 |
| POST | `/api/v1/rca/reports/{id}/confirm` | 确认 RCA 根因 | Phase 2 | 🔴 |
| POST | `/api/v1/rca/reports/{id}/execute` | 执行推荐剧本 | Phase 2 | 🔴 |
| GET | `/api/v1/capacity/forecast` | 容量预测 | Phase 3 | 🔴 |
| GET | `/api/v1/capacity/forecast/{deviceID}` | 单设备容量预测 | Phase 3 | 🔴 |
| GET | `/api/v1/capacity/recommendations` | 扩容建议 | Phase 3 | 🔴 |
| POST | `/api/v1/copilot/query` | AIOps Copilot 查询 | Phase 4 | 🔴 |
| POST | `/api/v1/copilot/operate` | AIOps Copilot 操作 | Phase 4 | 🔴 |
| GET | `/api/v1/copilot/history` | Copilot 历史对话 | Phase 4 | 🔴 |
| POST | `/api/v1/playbooks/generate` | 智能生成剧本 | Phase 4 | 🔴 |
| GET | `/api/v1/log-analysis/templates` | 日志模板列表 | Phase 3 | 🔴 |
| GET | `/api/v1/log-analysis/anomalies` | 日志异常列表 | Phase 3 | 🔴 |
| GET | `/api/v1/models` | 模型列表 | Phase 5 | 🔴 |
| GET | `/api/v1/models/{id}` | 模型详情 | Phase 5 | 🔴 |
| POST | `/api/v1/models` | 注册模型 | Phase 5 | 🔴 |
| POST | `/api/v1/models/{id}/deploy` | 部署模型 | Phase 5 | 🔴 |
| POST | `/api/v1/models/{id}/deprecate` | 弃用模型 | Phase 5 | 🔴 |
| GET | `/api/v1/models/{id}/metrics` | 模型评估指标 | Phase 5 | 🔴 |
| POST | `/api/v1/abtests` | 创建 A/B 测试 | Phase 5 | 🔴 |
| GET | `/api/v1/abtests` | A/B 测试列表 | Phase 5 | 🔴 |
| GET | `/api/v1/abtests/{id}` | A/B 测试详情 | Phase 5 | 🔴 |
| POST | `/api/v1/abtests/{id}/stop` | 停止 A/B 测试 | Phase 5 | 🔴 |

表：AI 相关 gRPC 接口完整汇总

| 服务 | 方法 | 说明 | 引入版本 |
|------|------|------|----------|
| `AnomalyService` | `Evaluate` | 评估指标异常 | Phase 1 |
| `AnomalyService` | `AddRule` | 添加异常检测规则 | Phase 1 |
| `AnomalyService` | `RemoveRule` | 删除异常检测规则 | Phase 1 |
| `RCAService` | `Trigger` | 触发 RCA | Phase 2 |
| `RCAService` | `GetReport` | 获取 RCA 报告 | Phase 2 |
| `CapacityService` | `Forecast` | 容量预测 | Phase 3 |
| `CopilotService` | `Query` | Copilot 查询 | Phase 4 |
| `CopilotService` | `Operate` | Copilot 操作 | Phase 4 |
| `LogAnalysisService` | `Cluster` | 日志聚类 | Phase 3 |
| `LogAnalysisService` | `DetectAnomaly` | 日志异常检测 | Phase 3 |
| `ModelService` | `GetModel` | 获取模型 | Phase 5 |
| `ModelService` | `DeployModel` | 部署模型 | Phase 5 |
| `ModelService` | `DeprecateModel` | 弃用模型 | Phase 5 |
| `ABTestService` | `Create` | 创建 A/B 测试 | Phase 5 |
| `ABTestService` | `GetResult` | 获取 A/B 测试结果 | Phase 5 |

### 附录 C：参考文献

表：参考文献

| 编号 | 文献 | 说明 |
|------|------|------|
| 1 | Gartner AIOps Platforms Guide | AIOps 定义与能力范畴 |
| 2 | OpsMesh `internal/alertengine/anomaly.go` | 异常检测引擎实现 |
| 3 | OpsMesh `internal/alertengine/engine.go` | 规则引擎实现 |
| 4 | OpsMesh `internal/alertengine/inhibitor.go` | 告警抑制器实现 |
| 5 | OpsMesh `internal/alertengine/aggregator.go` | 告警聚合器实现 |
| 6 | OpsMesh `docs/architecture.md` | 整体架构设计 |
| 7 | OpsMesh `docs/feature-design.md` | 功能设计文档 |
| 8 | OpsMesh `docs/product-roadmap.md` | 产品路线图 |
| 9 | "Isolation Forest" Liu et al. 2008 | 孤立森林算法 |
| 10 | "LOF" Breunig et al. 2000 | 局部异常因子算法 |
| 11 | "Drain3" He et al. 2017 | 在线日志解析算法 |
| 12 | "Prophet" Taylor & Letham 2018 | Prophet 时序预测 |
| 13 | Facebook Prophet 文档 | Prophet 使用指南 |
| 14 | "ARIMA" Box & Jenkins | ARIMA 时序模型 |
| 15 | "LSTM" Hochreiter & Schmidhuber 1997 | LSTM 网络 |
| 16 | "BERT" Devlin et al. 2018 | BERT 预训练模型 |
| 17 | "Retrieval-Augmented Generation" Lewis et al. 2020 | RAG 架构 |
| 18 | "LightGBM" Ke et al. 2017 | GBDT 实现 |
| 19 | OpsMesh `internal/config/config.go` | 配置项定义 |
| 20 | OpsMesh `internal/controlplane/server.go` | 控制面集成 |
| 21 | OpsMesh `internal/controlplane/server_alerts_m2.go` | 告警评估流程 |
| 22 | OpsMesh `internal/cmdb/` | CMDB 模块 |
| 23 | OpsMesh `internal/logstore/` | 日志存储模块 |
| 24 | OpsMesh `internal/orchestration/` | 编排引擎模块 |
| 25 | OpsMesh `internal/dag/` | DAG 引擎模块 |

---

## 文档变更记录

表：文档变更记录

| 版本 | 日期 | 变更内容 | 作者 |
|------|------|----------|------|
| v1.0 | 2026-08-17 | 初版，基于 Phase 1 异常检测引擎实现 + Phase 2~5 规划 | AI 设计文档工程师 |