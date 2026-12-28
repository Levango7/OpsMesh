package gates

// tenant_empty_bypass_gate_test.go —— 空租户 fail-open 写法钉子（评估报告行动项）。
//
// 缺陷原型：`if actx.TenantID != "" && dev.TenantID != actx.TenantID { 403 }` 这类判定把
// 「调用方租户为空」当作「跳过归属校验」——一旦某条路径拿到空租户上下文（开放模式、
// 非 HTTP 执行器、新 handler 忘了走 requireTenantContext），跨租户隔离就整体失效。
// 正确写法是统一走 sameTenant / tenant.SameTenant / tenantguard.TenantSame（空租户归一
// default，fail-closed），不再手写 `TenantID != "" && ... != ...`。
//
// 判据：internal/controlplane/**（含 grpc）与 services/** 的非测试 Go 源码里，
// 不允许出现不含 sameTenant/TenantSame 的 `TenantID != "" &&` 行。
// 命中即说明新增/回退了 fail-open 写法，必须改用归一比较 helper。
//
// 自检（防门禁空转/误伤）：合成样例必须被抓到；带 helper 的写法与注释行不得误报。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tenantBypassViolations(files map[string]string) []string {
	var out []string
	for name, content := range files {
		for i, line := range strings.Split(content, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
			if !strings.Contains(trimmed, `TenantID != "" &&`) {
				continue
			}
			if strings.Contains(trimmed, "sameTenant") || strings.Contains(trimmed, "TenantSame") {
				continue
			}
			out = append(out, name+":"+itoa(i+1)+": "+trimmed)
		}
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestTenantBypassGateSelfCheck(t *testing.T) {
	sample := map[string]string{
		"bad.go":      "if actx.TenantID != \"\" && dev.TenantID != actx.TenantID {\n\treturn\n}\n",
		"good.go":     "if !sameTenant(actx.TenantID, dev.TenantID) {\n\treturn\n}\n",
		"comment.go":  "// 旧写法 actx.TenantID != \"\" && dev.TenantID != actx.TenantID 已废弃\n",
		"platform.go": "if claims.TenantID != \"\" && !sameTenant(claims.TenantID, tenant) {\n\treturn\n}\n",
	}
	v := tenantBypassViolations(sample)
	if len(v) != 1 || !strings.HasPrefix(v[0], "bad.go:") {
		t.Fatalf("自检失败：应恰好命中 bad.go 一行，实际 %v", v)
	}
}

func TestNoEmptyTenantBypassPattern(t *testing.T) {
	root := repoRoot(t)
	dirs := []string{
		filepath.Join(root, "internal", "controlplane"),
		filepath.Join(root, "services"),
	}
	files := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "vendor" || d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			raw, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			rel, _ := filepath.Rel(root, path)
			files[filepath.ToSlash(rel)] = string(raw)
			return nil
		})
		if err != nil {
			t.Fatalf("扫描 %s 失败: %v", dir, err)
		}
	}
	if len(files) < 100 {
		t.Fatalf("扫描面异常：只扫到 %d 个 Go 源文件（门禁不许空转）", len(files))
	}
	if _, ok := files["internal/controlplane/server_tasks.go"]; !ok {
		t.Fatal("扫描面缺少 internal/controlplane/server_tasks.go（仓库根判定或遍历有问题）")
	}
	violations := tenantBypassViolations(files)
	if len(violations) > 0 {
		t.Fatalf("发现空租户 fail-open 写法（改用 sameTenant/tenant.SameTenant/tenantguard.TenantSame）：\n%s",
			strings.Join(violations, "\n"))
	}
}
