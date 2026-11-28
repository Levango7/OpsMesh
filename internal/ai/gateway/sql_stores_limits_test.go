package aigateway

import (
	"strings"
	"testing"
	"time"
)

func TestSQLVectorStoreCandidateLimit(t *testing.T) {
	st := newAITestSQLStore(t)
	ctx := tenantCtx("tenant-sql-vector-limit")
	const tenant = "tenant-sql-vector-limit"
	if _, err := st.DB().Exec(`DELETE FROM rag_documents WHERE tenant_id=?`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`SET SESSION cte_max_recursion_depth=3000`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO rag_documents (tenant_id, id, content, embedding, metadata, created_at)
	WITH RECURSIVE seq(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < 2001
	) SELECT ?, CAST(n AS CHAR), '', '[]', 'null', ? FROM seq`, tenant, time.Now()); err != nil {
		t.Fatal(err)
	}
	_, err := NewSQLVectorStore(st).Search(ctx, []float64{1}, 1, nil)
	if err == nil || !strings.Contains(err.Error(), "candidate set too large") {
		t.Fatalf("候选集超过 2000 必须显式报错: %v", err)
	}
}

func TestSQLVectorStoreClosedDBFailsClosed(t *testing.T) {
	st := newAITestSQLStore(t)
	ctx := tenantCtx("tenant-sql-vector-down")
	vs := NewSQLVectorStore(st)
	if err := st.DB().Close(); err != nil {
		t.Fatal(err)
	}
	if err := vs.Upsert(ctx, []VectorDocument{{ID: "d1", Embedding: []float64{1}}}); err == nil {
		t.Fatal("断库 Upsert 应返回错误")
	}
	if _, err := vs.Search(ctx, []float64{1}, 1, nil); err == nil {
		t.Fatal("断库 Search 不应伪装成空结果")
	}
	if err := vs.Delete(ctx, []string{"d1"}); err == nil {
		t.Fatal("断库 Delete 应返回错误")
	}
	if _, err := vs.Count(ctx); err == nil {
		t.Fatal("断库 Count 应返回错误")
	}
}
