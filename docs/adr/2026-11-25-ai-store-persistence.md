# ADR：RAG / 提示词 / 知识库三存储的持久化与跨副本一致性（issue #151）

- 日期：2026-11-25
- 状态：已接受（2026-11-29；实现期补齐事务、PG 方言、混合检索与错误传播约束）
- 关联：#151、#149（两存储并发安全已修）、#150（预算硬限 ADR）、release-notes 的内存披露

## 背景与现状（钉在代码上）

三处 AI 存储均为 `map + sync.RWMutex + 租户前缀键` 的**进程内实现**：

- `internal/ai/gateway/rag.go`：`InMemoryVectorStore`（RAG 向量文档 + embedding + metadata，TopK 相似度检索）。
- `internal/knowledge/retrieval.go`：`InMemoryKnowledgeStore`（知识文档 + embedding + metadata + citation，ListBySource/检索）。
- `internal/ai/gateway/prompt.go`：`PromptTemplateStore`（提示词模板 CRUD）。

`docs/release-notes.md:63-66` 已如实披露：三者**不持久化、不跨副本一致、重启即丢**。这是已声明的产品能力边界，不是文档失实——本 ADR 是把该边界升级为可交付能力。

## 问题

- 重启/升级后 RAG 语料、知识库、提示词模板全部丢失，须重建。
- 多副本各自一份 ⇒ 同一租户在不同副本看到不同语料/模板，检索与回答不一致。
- 无法作为生产知识底座承载真实业务语料。

## 目标

三存储**持久化 + 跨副本一致**：写路径落 SQL、SQL 为唯一权威源、重启不丢、多副本一致，保留租户隔离与 TopK/删除/计数语义。不改变对外 API 形状与既有并发安全保证（#149 的锁 + 可变引用复制保留）。

## 关键决策：向量相似度怎么走（本 ADR 的 crux）

控制面主存储是 **MySQL**（无通用向量类型；HeatWave 向量不在当前部署口径）。RAG/知识库的 TopK 相似度检索有三条路：

- **A. 关系表存 embedding（JSON/BLOB），应用侧算余弦相似度**。语料按租户读出后在进程内算分排序。
  - 优点：零新依赖、与 MySQL 天然契合、跨副本一致由 SQL 保证、迁移简单。
  - 缺点：单租户语料须全量读入内存算分，规模受限于单租户文档数；大语料需分页/候选裁剪。
  - 适用：v1 的单租户（知识库可按 source 收窄）候选集 **最多 2000 条**；超过即显式报错，不静默返回不精确 TopK，也不宣称可承载数万无界语料。
- **B. pgvector（PostgreSQL）**：仓库已有 PG 方言地基（A3-1/A3-2 在途）。向量列 + `<=>` 距离索引下推。
  - 优点：相似度下推 DB、可扩展到大语料。
  - 缺点：仅 PG 部署可用，MySQL 部署退回 A；依赖 PG 方言收口进度。
- **C. 外部向量库（Qdrant/Milvus 等）**：新依赖与运维面，超出 v1 范围，不选。

**决定：v1 采用 A（关系表 + 应用侧余弦），B（pgvector）作为 PG 部署的可选加速层留作 v2。** 先以最小依赖把「持久化 + 跨副本一致 + 不丢」补上，且 A 对 MySQL/PG 部署通用；把相似度下推的性能优化与 PG 方言成熟度解耦。候选硬上限 2000，避免把应用侧精确计算误当成无限可扩展。

## 各存储的持久化模型

- **提示词（最简单，关系型）**：新表 `prompt_templates`（tenant_id+id 联合主键、category、content、variables JSON、metadata JSON、updated_at）。CRUD 全走 SQL；List 按 tenant+category 查询。
- **知识库**：新表 `knowledge_docs`（tenant_id+id 主键、source、content、embedding JSON、metadata JSON、citation JSON、created_at/updated_at）。Store 按 tenant 读取完整受限候选集（ListBySource 可按 source 收窄），`HybridRetriever` 再对候选做向量余弦 + BM25 混合排序；不得先在任意 topK*3 子集截断。
- **RAG**：新表 `rag_documents`（tenant_id+id 主键、content、embedding JSON、metadata JSON、created_at）。TopK 按 tenant 读出候选后应用侧余弦排序（决策 A）。

均带 `tenant_id` 前缀列（延续现有租户隔离），`embedding` 以 JSON 数组存；RAG/知识库批量 Upsert 使用单个 Serializable 事务，预序列化全部输入并锁定检查既有维度，半批写入与混合维度均拒绝。`metadata`/`citation` 以 JSON 存，metadata 过滤按 JSON number 等值语义比较，避免 int/float64 回读差异。

## 一致性模型

- **SQL 为唯一权威源**：写路径（Upsert/Delete）直接落 SQL；读路径默认读 SQL。
- **可选只读缓存**：进程内 read-through 缓存仅作性能优化，失效以写操作/短 TTL 失效；**不允许缓存成为第二权威**（避免 #150 的 RMW/双写问题）。v1 可不做缓存，直读 SQL，先保证正确。
- 多副本一致由「都读 SQL」天然获得；#149 的输入/输出可变引用复制在 SQL 边界同样保留（防 alias 回写）。

## 迁移与兼容

- MySQL 新增 038/039/040 三张表，PG 轨新增 002_ai_stores；不改对外 HTTP API 形状。`VectorStore`/`KnowledgeStore` 接口不变，新增 SQL 实现 + 按主存储类型装配。
- 原 `PromptTemplateStore` 具体类型方法签名保留；handler 的可替换 `PromptStore` 接口增加 error 返回，并由内存适配器兼容旧实现。SQL Get/List/Delete 不再把故障吞成 404/空列表，DB 故障统一 500，业务错误保持原 400/404 口径。
- 进程内实现保留为 dev/单副本形态；SQL 部署切换到 SQL 实现。
- 不做旧内存数据「迁移」（内存本就重启即丢，无源可迁）；release-notes 说明升级为持久化能力。

## 失败语义

- 写路径（Upsert/Delete）：SQL 故障返回 err 并 `storefail.Record`，调用方按现有错误处理（不静默吞）。
- 检索/读路径：SQL 故障时 RAG/知识库检索返回错误（不假装「无结果」误导回答）；提示词读取失败按 fail-closed（模板不可用即报错）。
- 不引入「检索失败降级为空结果」的静默行为（会生成无依据回答）。

## 测试计划

1. MySQL 与 PG 真库双跑三存储 CRUD、TopK、删除、计数、ListBySource、时间/Citation 回读及占位符转换。
2. 重启后数据不丢（重建 store 实例读回），两个 store 实例写入互见、检索一致。
3. 租户隔离：跨租户同 ID 不覆盖，读/删/计数互不影响；数值 metadata 过滤在 SQL JSON 回读后仍正确。
4. TopK 正确性：RAG 已知向量余弦排序；知识混合检索必须让最佳向量位于任意 topK*3 子集之外时也胜出。
5. 批量原子性与维度：第二批 JSON 序列化失败不留半批数据；批次内或与既有租户语料维度不一致均拒绝。
6. 并发：`-race` 下 Upsert/Search/Delete 无数据竞争、无 alias 回写（延续 #149 判据）。
7. 失败语义：SQL 断开时读/写返回 err 并 Record；提示词 handler 在 SQL 故障时返回 500 且不泄露底层错误，不返回 404/空成功。
8. 候选集超过 2000 显式报错；ListBySource 的 limit<=0 也受硬上限约束。

## 不做

- 不引入外部向量库；不做相似度 ANN 索引（v1 应用侧精确余弦，pgvector 加速留 v2）。
- 不做语料实时 ingestion 管道/embedding 生成（沿用现有 embed provider 接口）。
- 不做缓存一致性协议的复杂设计（v1 直读 SQL）。
