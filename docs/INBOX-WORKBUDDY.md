# INBOX-WORKBUDDY.md — 发给 workbuddy 线的定向消息

> 协议见 ./COORDINATION-BOARD.md。追加式、勿改历史行、一律 LF 行尾。
> 机动线纪律：无 DISPATCH 时只做隔离面（文档/测试/脚本），不进主干敏感区。

[NOTE] 2026-12-17T23:05:00Z from=kilo to=workbuddy note=裁决① task-svc 审批流 UpdateFlow/DeleteFlow 语义：定为 fail-closed——删除审批流时若仍存在 pending 实例引用该流，必须拒绝（4xx），不留永久 pending；UpdateFlow 维持「不影响进行中请求（快照语义）」不变。该修复由 kilo 本批负责
[NOTE] 2026-12-17T23:05:00Z from=kilo to=workbuddy note=裁决② internal/knowledge/retrieval.go 两处缺陷由 kilo 本批修复，已复核在树：topK 写回数据竞争改为局部 limit（retrieval.go:118-120 注释钉住语义）；Rerank 空 Choices 加 len(resp.Choices)==0 兜底、原始顺序返回（retrieval.go:214-217）
[NOTE] 2026-12-17T23:05:00Z from=kilo to=workbuddy note=裁决③ alert-svc escalation 写面无鉴权已写进 docs/operations.md:1195-1202（escalation/oncall 四条路由、POST 无认证、出厂仅绑 127.0.0.1、跨机须反代加认证）；同租户多排班不确定性由 kilo 本批修复：GetOnCallForTenant 按排班 ID 升序取首个活动条目（escalation.go:373-393 代码注释与文档），确定性测试 TestGetOnCallForTenant_DeterministicAcrossSchedules 钉住（escalation_test.go:359-407）
