package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"testing"
)

// TestMainWiresCanaryStore 是接线守卫：main.go 必须把 CanaryStore 与其余四个 store
// 同源注入 Service（memory 模式 memStore / SQL 模式 MySQLStore）。
//
// 为什么值得钉：此前 main.go 只声明了「五个接口」的注释与四个变量，从未调用
// svc.SetCanaryStore ⇒ 生产 task-svc 的 canary API 恒 503 "canary store not available"。
// gateway 单测自己调了 SetCanaryStore 掩盖了缺口；D-1 ① 把
// POST /api/v1/tasks/canary 代理到 task-svc 后，真进程冒烟（smoke-task-cutover.sh §3）
// 才把它抓出来。用 AST 而非 grep：main.go 的注释里也会出现 SetCanaryStore 字样。
func TestMainWiresCanaryStore(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("读 main.go: %v", err)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", src, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}

	var argName string
	calls := 0
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "SetCanaryStore" {
			return true
		}
		calls++
		if len(call.Args) == 1 {
			if id, ok := call.Args[0].(*ast.Ident); ok {
				argName = id.Name
			}
		}
		return true
	})
	if calls != 1 {
		t.Fatalf("main.go 中 SetCanaryStore(...) 调用数 = %d，want 1（漏接则 canary API 恒 503）", calls)
	}
	if argName == "" {
		t.Fatalf("SetCanaryStore 的实参不是标识符，无法确认与其余 store 同源")
	}

	var declMem, sqlAssign bool
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ValueSpec:
			for i, name := range node.Names {
				if name.Name != argName || i >= len(node.Values) {
					continue
				}
				st, ok := node.Type.(*ast.SelectorExpr)
				if !ok || st.Sel.Name != "CanaryStore" {
					continue
				}
				if id, ok := node.Values[i].(*ast.Ident); ok && id.Name == "memStore" {
					declMem = true
				}
			}
		case *ast.AssignStmt:
			if len(node.Lhs) != len(node.Rhs) {
				return true
			}
			for i := range node.Lhs {
				lid, lok := node.Lhs[i].(*ast.Ident)
				rid, rok := node.Rhs[i].(*ast.Ident)
				if lok && rok && lid.Name == argName && rid.Name == "ms" {
					sqlAssign = true
				}
			}
		}
		return true
	})
	if !declMem {
		t.Fatalf("main.go 的 var 块未把 %q 声明为 store.CanaryStore = memStore（memory 模式须注入）", argName)
	}
	if !sqlAssign {
		t.Fatalf("main.go 的 SQL 分支未把 %q 重新赋值为 ms（SQL 模式须注入 MySQLStore）", argName)
	}
}
