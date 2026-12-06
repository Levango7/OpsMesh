package model

import "testing"

// TestRecommendationAssessAndKnowledgeCuratePermissionPoints 守护
// ADR 2026-11-30-ai-change-contract §4A 第 4 条强制的人工分权权限点：
// recommendation:assess 与 knowledge:curate 必须存在于目录，且仅 admin
// 持有（Provider service identity 不得写最终评估或发布知识）。
func TestRecommendationAssessAndKnowledgeCuratePermissionPoints(t *testing.T) {
	want := map[string]string{
		"recommendation:assess": "提交 AI 建议的人工评估",
		"knowledge:curate":      "发布/回退候选知识",
	}

	specs := map[string]string{}
	for _, ps := range PermSpecs {
		specs[ps.Name] = ps.Desc
	}
	for name, desc := range want {
		got, ok := specs[name]
		if !ok {
			t.Fatalf("权限点 %s 未在 PermSpecs 目录定义", name)
		}
		if got != desc {
			t.Fatalf("权限点 %s 描述 = %q，want %q", name, got, desc)
		}
	}

	roles := RolePermissions()
	admin := toSet(roles["admin"])
	for name := range want {
		if !admin[name] {
			t.Fatalf("admin 必须持有 %s（目录已定义但派生丢失）", name)
		}
	}
	for role := range map[string]bool{"operator": true, "viewer": true} {
		perms := toSet(roles[role])
		for name := range want {
			if perms[name] {
				t.Fatalf("%s 不得持有 %s：该权限点仅 admin（Provider service identity 不得写最终评估/发布知识）", role, name)
			}
		}
	}
}

func toSet(perms []string) map[string]bool {
	out := make(map[string]bool, len(perms))
	for _, p := range perms {
		out[p] = true
	}
	return out
}
