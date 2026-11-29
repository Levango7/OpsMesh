package knowledge

import (
	"strings"
	"testing"
	"time"
)

func TestSQLKnowledgeListBySourceCandidateLimit(t *testing.T) {
	st := newKnowledgeTestSQLStore(t)
	ctx := sqlKnowledgeTenantCtx("tenant-sql-knowledge-limit")
	const tenant = "tenant-sql-knowledge-limit"
	if _, err := st.DB().Exec(`DELETE FROM knowledge_docs WHERE tenant_id=?`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`SET SESSION cte_max_recursion_depth=3000`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO knowledge_docs (tenant_id, id, source, title, content, embedding, metadata, citation, created_at, updated_at)
	WITH RECURSIVE seq(n) AS (
		SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < 2001
	) SELECT ?, CAST(n AS CHAR), 'runbook', '', '', '[]', 'null', 'null', ?, NULL FROM seq`, tenant, time.Now()); err != nil {
		t.Fatal(err)
	}
	_, err := NewSQLKnowledgeStore(st).ListBySource(ctx, "runbook", 0)
	if err == nil || !strings.Contains(err.Error(), "candidate set too large") {
		t.Fatalf("ListBySource 候选集超过 2000 必须显式报错: %v", err)
	}
}

func TestSQLKnowledgeClosedDBFailsClosed(t *testing.T) {
	st := newKnowledgeTestSQLStore(t)
	ctx := sqlKnowledgeTenantCtx("tenant-sql-knowledge-down")
	ks := NewSQLKnowledgeStore(st)
	if err := st.DB().Close(); err != nil {
		t.Fatal(err)
	}
	if err := ks.Upsert(ctx, []KnowledgeDoc{{ID: "d1", Embedding: []float64{1}}}); err == nil {
		t.Fatal("断库 Upsert 应返回错误")
	}
	if _, err := ks.Search(ctx, "q", 0, nil); err == nil {
		t.Fatal("断库 Search 不应伪装成空结果")
	}
	if _, err := ks.ListBySource(ctx, "runbook", 0); err == nil {
		t.Fatal("断库 ListBySource 不应伪装成空结果")
	}
	if err := ks.Delete(ctx, []string{"d1"}); err == nil {
		t.Fatal("断库 Delete 应返回错误")
	}
	if _, err := ks.Count(ctx); err == nil {
		t.Fatal("断库 Count 应返回错误")
	}
}
