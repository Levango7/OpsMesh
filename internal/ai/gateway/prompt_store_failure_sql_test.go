package aigateway

import "testing"

func TestSQLPromptStoreClosedDBFailsClosed(t *testing.T) {
	st := newAITestSQLStore(t)
	ctx := tenantCtx("tenant-sql-prompt-down")
	ps := NewSQLPromptTemplateStore(st)
	if err := st.DB().Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ps.Get(ctx, "p1"); err == nil || ok {
		t.Fatalf("断库 Get 不得伪装成不存在: ok=%v err=%v", ok, err)
	}
	if _, err := ps.List(ctx, ""); err == nil {
		t.Fatal("断库 List 不得伪装成空列表")
	}
	if deleted, err := ps.Delete(ctx, "p1"); err == nil || deleted {
		t.Fatalf("断库 Delete 应失败: deleted=%v err=%v", deleted, err)
	}
	if _, err := ps.Create(ctx, &PromptTemplate{ID: "p1"}); err == nil {
		t.Fatal("断库 Create 应返回错误")
	}
	if _, err := ps.Update(ctx, "p1", "x", nil); err == nil {
		t.Fatal("断库 Update 应返回错误")
	}
}
