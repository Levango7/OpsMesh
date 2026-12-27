package controlplane

// 生产模式强制任务审批（2026-12-27 评估报告 P0：「AI 正门强制审批、通用 tasks/batch
// 侧门可传 approvalRequired=false 免审」）。
//
// 策略：生产模式（--production / OPSMESH_PRODUCTION=true）下，所有经 HTTP 创建的任务
// （单建 / 批量下发 / 批量执行 / 灰度创建；本地与 task-svc 代理两条路径）一律
// ApprovalRequired=true——客户端只能把 true 升上去、不能把 false 降下来。
// 非生产（dev/demo/E2E）保持调用方自选，行为不变。
//
// 为什么不分类型白名单：当前任务类型 shell / service / file 都能改变主机状态
// （执行命令 / 操作系统服务 / 写文件），没有只读任务类型可豁免；未知类型按最保守
// 处理同样强制。将来若新增只读类型，再在此显式加入豁免表。
func (s *Server) taskApprovalRequired(requested bool) bool {
	if requested {
		return true
	}
	return s.cfg != nil && s.cfg.Production
}
