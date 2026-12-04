package model

import (
	"os"
	"strings"
	"testing"
)

// TestAIOpsWritePermissionMatchesProposalOnlySemantics 守护权限目录与 P0-0 后的
// 真实语义一致：aiops:write 不得再宣称“自动执行”，AI 只产出提案/预检。
//
// 背景：POST /api/v1/aiops/execute 早已从“下发任务”改为预检（ExecuteRemediation
// 传 autoExecute=true 会返回 ErrAutoExecuteRemoved）。若权限描述仍写“自动执行”，
// 管理端会向运营展示一个不存在的能力，属于声明真实性缺口。
func TestAIOpsWritePermissionMatchesProposalOnlySemantics(t *testing.T) {
	raw, err := os.ReadFile("perm.go")
	if err != nil {
		t.Fatalf("读取 perm.go 失败：%v", err)
	}
	source := string(raw)

	if strings.Contains(source, "触发 AIOps 根因分析/修复方案生成/自动执行") {
		t.Fatal("aiops:write 描述仍宣称自动执行，与 P0-0 提案语义冲突")
	}
	if !strings.Contains(source, "触发 AIOps 根因分析/修复方案生成/提案预检") {
		t.Fatal("aiops:write 描述未同步为提案预检语义")
	}

	var write *PermSpec
	for i := range PermSpecs {
		if PermSpecs[i].Group == "aiops" && PermSpecs[i].Name == "aiops:write" {
			write = &PermSpecs[i]
			break
		}
	}
	if write == nil {
		t.Fatal("aiops:write 不在 PermSpecs 目录")
	}
	if strings.Contains(write.Desc, "自动执行") {
		t.Fatalf("aiops:write 运行时描述仍宣称自动执行：%q", write.Desc)
	}
	if !strings.Contains(write.Desc, "提案预检") {
		t.Fatalf("aiops:write 运行时描述未体现提案预检：%q", write.Desc)
	}
}
