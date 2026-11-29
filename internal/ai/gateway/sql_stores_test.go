package aigateway

import (
	"context"
	"os"
	"testing"

	"github.com/Levango7/OpsMesh/internal/store/sqlstore"
)

func newAITestSQLStore(t *testing.T) *sqlstore.SQLStore {
	t.Helper()
	dsn := os.Getenv("OPSMESH_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("OPSMESH_TEST_MYSQL_DSN not set; skipping AI SQL store integration test")
	}
	st, err := sqlstore.NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	return st
}

// TestSQLVectorAndPromptPersistence 验证 RAG 与提示词的 SQL 持久化、
// 重启/跨副本读回、租户隔离与 TopK 语义。
func TestSQLVectorAndPromptPersistence(t *testing.T) {
	st := newAITestSQLStore(t)
	ctx := context.Background()
	const tenant = "tenant-ai-sql"
	if _, err := st.DB().Exec(`DELETE FROM rag_documents WHERE tenant_id=?`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`DELETE FROM prompt_templates WHERE tenant_id=?`, tenant); err != nil {
		t.Fatal(err)
	}
	vs := NewSQLVectorStore(st)
	if err := vs.Upsert(ctx, []VectorDocument{
		{ID: "v1", Content: "alpha", Embedding: []float64{1, 0}},
		{ID: "v2", Content: "beta", Embedding: []float64{0, 1}},
	}); err != nil {
		t.Fatal(err)
	}
	// 另一个控制面实例（模拟重启/第二副本）应读到同一数据且排序精确。
	vs2 := NewSQLVectorStore(st)
	got, err := vs2.Search(ctx, []float64{1, 0}, 1, nil)
	if err != nil || len(got) != 1 || got[0].ID != "v1" {
		t.Fatalf("TopK = %+v, want v1 (err=%v)", got, err)
	}
	if n, err := vs2.Count(ctx); err != nil || n != 2 {
		t.Fatalf("Count = %d, want 2 (err=%v)", n, err)
	}

	ps := NewSQLPromptTemplateStore(st)
	if _, err := ps.Create(ctx, &PromptTemplate{ID: "p1", Name: "demo", Category: "system", Content: "hello {{name}}", Metadata: map[string]string{"env": "test"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ps.Create(ctx, &PromptTemplate{ID: "p1"}); err == nil {
		t.Fatal("重复 ID 应拒绝")
	}
	if _, err := ps.Update(ctx, "p1", "hi {{name}}", []string{"name"}); err != nil {
		t.Fatal(err)
	}
	gotT, ok, err := NewSQLPromptTemplateStore(st).Get(ctx, "p1")
	if err != nil || !ok || gotT.Version != 2 || gotT.Content != "hi {{name}}" {
		t.Fatalf("更新后模板 = %+v, want version=2 (err=%v)", gotT, err)
	}
	if list, err := NewSQLPromptTemplateStore(st).List(ctx, "system"); err != nil || len(list) != 1 || list[0].ID != "p1" {
		t.Fatalf("List = %+v, want p1 (err=%v)", list, err)
	}
	if deleted, err := NewSQLPromptTemplateStore(st).Delete(ctx, "p1"); err != nil || !deleted {
		t.Fatalf("删除模板应成功: deleted=%v err=%v", deleted, err)
	}
	if _, ok, err := NewSQLPromptTemplateStore(st).Get(ctx, "p1"); err != nil || ok {
		t.Fatalf("删除后不应再读到 p1: ok=%v err=%v", ok, err)
	}
}

func TestSQLVectorStoreRejectsPartialBatchAndMixedDimensions(t *testing.T) {
	st := newAITestSQLStore(t)
	ctx := tenantCtx("tenant-sql-vector-atomic")
	const tenant = "tenant-sql-vector-atomic"
	if _, err := st.DB().Exec(`DELETE FROM rag_documents WHERE tenant_id=?`, tenant); err != nil {
		t.Fatal(err)
	}
	vs := NewSQLVectorStore(st)
	err := vs.Upsert(ctx, []VectorDocument{
		{ID: "atomic-1", Embedding: []float64{1, 0}},
		{ID: "atomic-2", Embedding: []float64{0, 1}, Metadata: map[string]interface{}{"bad": func() {}}},
	})
	if err == nil {
		t.Fatal("不可序列化文档应拒绝")
	}
	if n, err := vs.Count(ctx); err != nil || n != 0 {
		t.Fatalf("批量 Upsert 不得留下半批数据: n=%d err=%v", n, err)
	}
	if err := vs.Upsert(ctx, []VectorDocument{{ID: "dim-1", Embedding: []float64{1, 0}}}); err != nil {
		t.Fatal(err)
	}
	if err := vs.Upsert(ctx, []VectorDocument{{ID: "dim-2", Embedding: []float64{1, 0, 0}}}); err == nil {
		t.Fatal("同一租户混入不同 embedding 维度应拒绝")
	}
}

func TestSQLVectorStoreNumericFilterAndTenantIsolation(t *testing.T) {
	st := newAITestSQLStore(t)
	ctxA := tenantCtx("tenant-sql-vector-a")
	ctxB := tenantCtx("tenant-sql-vector-b")
	for _, tenant := range []string{"tenant-sql-vector-a", "tenant-sql-vector-b"} {
		if _, err := st.DB().Exec(`DELETE FROM rag_documents WHERE tenant_id=?`, tenant); err != nil {
			t.Fatal(err)
		}
	}
	vs := NewSQLVectorStore(st)
	if err := vs.Upsert(ctxA, []VectorDocument{{ID: "same", Content: "A", Embedding: []float64{1, 0}, Metadata: map[string]interface{}{"rank": 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := vs.Upsert(ctxB, []VectorDocument{{ID: "same", Content: "B", Embedding: []float64{0, 1}}}); err != nil {
		t.Fatal(err)
	}
	got, err := vs.Search(ctxA, []float64{1, 0}, 10, map[string]interface{}{"rank": 1})
	if err != nil || len(got) != 1 || got[0].Content != "A" {
		t.Fatalf("数值 metadata 过滤/租户隔离错误: %+v err=%v", got, err)
	}
	if err := vs.Delete(ctxB, []string{"same"}); err != nil {
		t.Fatal(err)
	}
	if n, err := vs.Count(ctxA); err != nil || n != 1 {
		t.Fatalf("跨租户删除影响了 A: n=%d err=%v", n, err)
	}
}
