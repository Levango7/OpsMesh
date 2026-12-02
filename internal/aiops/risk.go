package aiops

// risk.go 确定性风险裁决器：AI 修复方案的**授权依据**只由这里的规则决定，
// 不由模型输出决定。
//
// 为什么要有这个文件（P0-0 / OPS-AI-P0-03）：
//
//	原实现把三个模型可写的字段当成了授权依据 ——
//	  plan.Safety.RiskLevel（low/medium/high）
//	  plan.Safety.RequiresConfirm（bool）
//	  req.AutoExecute（bool，来自请求体）
//	于是模型把 high 写成 low 就能把高危修复降级成"无需确认"，
//	而 req.AutoExecute=true 由调用方自带，等于"请求体即授权"。
//
//	本裁决器确立三条不可让步的规则：
//	  1. **模型等级只升不降**：最终等级 = max(确定性判定, 模型判定)。
//	     模型说 high 而确定性判 low → 仍按 high 处理（不丢信息）；
//	     模型说 low 而确定性判 high → 按 high 处理（模型无权降级）。
//	  2. **确定性规则只看命令本身**，不信任模型描述：命令内容、命令类型、
//	     目标数量、目标是否明确，全部由本文件的模式表判定。
//	  3. **AI 源动作一律进入审批**（ApprovalRequired 恒为 true）。这不在本文件
//	     判定，而是调用点强制 —— 因为"是否需要人批"是权限问题，不能交给规则
//	     表或模型；但**风险等级与拦截理由**由本文件提供，供审批人判断。
//
// 本文件不做的事：不决定"能不能执行"（那由审批人做）、不生成任务
//（那是调用点）、不做路由（LEVEE 路由是 P0-1 的事）。

import (
	"fmt"
	"strings"
)

// 风险等级（与 RemediationSafety.RiskLevel 同口径）。
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// normalizeRiskLevel 把缺失、空白和未知等级 fail-closed 为 high。
func normalizeRiskLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case RiskLow:
		return RiskLow
	case RiskMedium:
		return RiskMedium
	case RiskHigh:
		return RiskHigh
	default:
		return RiskHigh
	}
}

// riskRank 等级排序，供"只升不降"取最大值。
func riskRank(level string) int {
	switch normalizeRiskLevel(level) {
	case RiskHigh:
		return 3
	case RiskMedium:
		return 2
	default:
		return 1
	}
}

// maxRiskLevel 取两者中更高的等级，返回规范枚举而非原始模型文本。
func maxRiskLevel(a, b string) string {
	a = normalizeRiskLevel(a)
	b = normalizeRiskLevel(b)
	if riskRank(a) >= riskRank(b) {
		return a
	}
	return b
}

// destructiveCmdPatterns 破坏性/不可逆命令模式。
//
// 与 DangerousCmdPatterns 的区别：前者是**绝不允许**执行的（rm -rf /、
// fork bomb 等，直接丢弃命令）；后者是**高危但可人工审批后执行**的
// （systemctl stop、数据库 DROP 等）—— 区分二者是为了给出不同处置：
// 前者从命令列表中移除，后者保留但强制审批并写明理由。
var destructiveCmdPatterns = []struct {
	pattern string
	reason  string
}{
	{"rm -rf", "递归删除（rm -rf）"},
	{"rm -fr", "递归删除（rm -fr）"},
	{"mkfs", "格式化文件系统"},
	{"dd if=", "裸设备写入（dd）"},
	{"wipefs", "擦除文件系统"},
	{"iptables -f", "清空防火墙规则"},
	{"ip6tables -f", "清空防火墙规则"},
	{"systemctl stop", "停止系统服务"},
	{"systemctl disable", "禁用系统服务"},
	{"systemctl kill", "杀死系统服务"},
	{"service stop", "停止服务"},
	{"kill -9", "强制杀进程"},
	{"killall", "批量杀进程"},
	{"userdel", "删除用户"},
	{"groupdel", "删除用户组"},
	{"passwd ", "修改口令"},
	{"visudo", "修改 sudoers"},
	{"chown -r root", "批量提权"},
	{"chmod -r 777", "批量放开权限"},
	{"shutdown", "关机"},
	{"reboot", "重启主机"},
	{"docker rm -f", "强制删除容器"},
	{"kubectl delete", "删除 K8s 资源"},
	{"truncate table", "清空数据库表"},
	{"drop database", "删除数据库"},
	{"drop table", "删除数据库表"},
}

// irreversibleDataPatterns 不可逆数据变更模式（无 WHERE 的写操作）。
var irreversibleDataPatterns = []struct {
	pattern string
	reason  string
}{
	{"delete from", "无 WHERE 的 DELETE"},
	{"update ", "UPDATE 语句"},
	{"truncate ", "TRUNCATE"},
	{"insert into", "INSERT 写入"},
	{"grant ", "权限变更"},
	{"revoke ", "权限回收"},
}

// RiskAssessment 确定性风险裁决结果。
type RiskAssessment struct {
	// Level 最终风险等级（low/medium/high），已按"只升不降"合并模型判定。
	Level string `json:"level"`
	// ApprovalRequired 是否必须经人工审批。**AI 源动作恒为 true**（见调用点）。
	ApprovalRequired bool `json:"approvalRequired"`
	// Reasons 裁决理由（中文，可直接展示给审批人）。
	Reasons []string `json:"reasons"`
	// BlockedCommands 被拦截、不得进入任何任务队列的命令（附原因）。
	BlockedCommands []BlockedCommand `json:"blockedCommands,omitempty"`
}

// BlockedCommand 被拦截的命令。
type BlockedCommand struct {
	CommandID string `json:"commandID"`
	AgentID   string `json:"agentID"`
	Command   string `json:"command"`
	Reason    string `json:"reason"`
}

// AssessPlan 对修复方案做确定性风险裁决。
//
// 参数：
//   - plan：待裁决的修复方案（可含模型给的 Safety，仅用于"只升不降"的上取）
//   - maxCommands：单方案命令数上限（<=0 取 defaultMaxPlanCommands）
//
// 返回值中的 BlockedCommands 是**必须从命令列表中移除**的命令；
// 调用点在创建任务前必须剔除它们（否则等于把危险命令送进审批队列，
// 审批人一眼没看就点了通过，风险从"自动执行"降级为"人被诱导"，并不消失）。
func AssessPlan(plan *RemediationPlan, maxCommands int) RiskAssessment {
	if maxCommands <= 0 {
		maxCommands = defaultMaxPlanCommands
	}
	res := RiskAssessment{Level: RiskLow, ApprovalRequired: true, Reasons: []string{}}

	if plan == nil {
		res.Reasons = append(res.Reasons, "无修复方案")
		return res
	}

	// 1) 逐条命令判定：拦截绝不允许的，标记高危但可审批的。
	targets := map[string]bool{}
	for i := range plan.Commands {
		cmd := plan.Commands[i]
		cmdID := fmt.Sprintf("cmd-%d", i)
		lower := strings.ToLower(cmd.Command)

		// 1a) 绝不允许执行：直接拦截。
		if IsDangerousCommand(cmd.Command) {
			res.BlockedCommands = append(res.BlockedCommands, BlockedCommand{
				CommandID: cmdID, AgentID: cmd.AgentID, Command: cmd.Command,
				Reason: "命中危险命令清单（禁止执行）",
			})
			res.Level = maxRiskLevel(res.Level, RiskHigh)
			res.Reasons = append(res.Reasons, fmt.Sprintf("%s 命中危险命令清单，已拦截", cmdID))
			continue
		}
		if reason, hit := matchPatterns(lower, destructiveCmdPatterns); hit {
			res.Level = maxRiskLevel(res.Level, RiskHigh)
			res.Reasons = append(res.Reasons, fmt.Sprintf("%s %s（高危，需人工审批）", cmdID, reason))
		}
		if reason, hit := matchPatterns(lower, irreversibleDataPatterns); hit {
			res.Level = maxRiskLevel(res.Level, RiskMedium)
			res.Reasons = append(res.Reasons, fmt.Sprintf("%s %s（数据变更，需人工审批）", cmdID, reason))
		}
		// 目标为空 ⇒ 无法在审批时核对影响面。
		if strings.TrimSpace(cmd.AgentID) == "" {
			res.Level = maxRiskLevel(res.Level, RiskMedium)
			res.Reasons = append(res.Reasons, fmt.Sprintf("%s 未指定目标设备，审批人无法核对影响面", cmdID))
		}
		targets[cmd.AgentID] = true
	}

	// 2) 规模判定：命令越多、目标越散，越需要人看。
	if len(plan.Commands) > maxCommands {
		res.Level = maxRiskLevel(res.Level, RiskMedium)
		res.Reasons = append(res.Reasons, fmt.Sprintf("命令数 %d 超过单方案上限 %d，建议拆分",
			len(plan.Commands), maxCommands))
	}
	if len(targets) > 1 {
		res.Level = maxRiskLevel(res.Level, RiskMedium)
		res.Reasons = append(res.Reasons, fmt.Sprintf("方案涉及 %d 台设备，跨设备批量变更需人工审批", len(targets)))
	}

	// 3) 模型等级只升不降：模型说 high 不能被确定性判定降掉，
	//    模型说 low 也不能把确定性判定的高危降掉。
	modelLevel := plan.Safety.RiskLevel
	if riskRank(modelLevel) > riskRank(res.Level) {
		res.Level = maxRiskLevel(res.Level, modelLevel)
		res.Reasons = append(res.Reasons,
			fmt.Sprintf("模型给出的风险等级 %s 高于确定性判定，按更高者处理", strings.ToLower(modelLevel)))
	}
	if plan.Safety.RequiresConfirm && riskRank(res.Level) < riskRank(RiskMedium) {
		res.Level = maxRiskLevel(res.Level, RiskMedium)
		res.Reasons = append(res.Reasons, "模型要求人工确认，按更高等级处理")
	}

	if len(res.Reasons) == 0 {
		res.Reasons = append(res.Reasons, "确定性规则未发现高危特征（仍需人工审批）")
	}
	return res
}

// defaultMaxPlanCommands 单方案命令数上限（超过即提示拆分）。
const defaultMaxPlanCommands = 5

// matchPatterns 在小写命令文本里匹配模式表，返回首个命中的理由。
func matchPatterns(lowerCmd string, patterns []struct {
	pattern string
	reason  string
}) (string, bool) {
	for _, p := range patterns {
		if strings.Contains(lowerCmd, p.pattern) {
			return p.reason, true
		}
	}
	return "", false
}

// FilterBlockedCommands 从方案中剔除被拦截的命令，返回保留的命令与被拦截明细。
//
// 调用点**必须**在创建任务前调用：只把命令标记为"高危"而仍然送进任务队列，
// 等于把风险从"自动执行"换成"诱导人工点击"，并没有真正止血。
func FilterBlockedCommands(plan *RemediationPlan) (kept []RemediationCommand, blocked []BlockedCommand) {
	if plan == nil {
		return nil, nil
	}
	assessment := AssessPlan(plan, defaultMaxPlanCommands)
	if len(assessment.BlockedCommands) == 0 {
		return plan.Commands, nil
	}
	blockedByID := map[string]bool{}
	for _, b := range assessment.BlockedCommands {
		blockedByID[b.CommandID] = true
	}
	for i := range plan.Commands {
		if blockedByID[fmt.Sprintf("cmd-%d", i)] {
			continue
		}
		kept = append(kept, plan.Commands[i])
	}
	return kept, assessment.BlockedCommands
}
