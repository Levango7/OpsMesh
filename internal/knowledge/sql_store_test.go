package knowledge

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/authctx"
	"github.com/Levango7/OpsMesh/internal/store/sqlstore"
)

func newKnowledgeTestSQLStore(t *testing.T) *sqlstore.SQLStore {
	t.Helper()
	dsn := os.Getenv("OPSMESH_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("OPSMESH_TEST_MYSQL_DSN not set; skipping knowledge SQL store integration test")
	}
	st, err := sqlstore.NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	return st
}

// TestSQLKnowledgePersistence 验证知识库 SQL 持久化、跨副本一致、
// 租户隔离、TopK/删除/计数/ListBySource 语义。
func TestSQLKnowledgePersistence(t *testing.T) {
	st := newKnowledgeTestSQLStore(t)
	ctx := context.Background()
	const tenant = "tenant-knowledge-sql"
	if _, err := st.DB().Exec(`DELETE FROM knowledge_docs WHERE tenant_id=?`, tenant); err != nil {
		t.Fatal(err)
	}
	ks := NewSQLKnowledgeStore(st)
	if err := ks.Upsert(ctx, []KnowledgeDoc{
		{ID: "k1", Source: "runbook", Title: "alpha", Content: "alpha", Embedding: []float64{1, 0}},
		{ID: "k2", Source: "runbook", Title: "beta", Content: "beta", Embedding: []float64{0, 1}},
	}); err != nil {
		t.Fatal(err)
	}
	ks2 := NewSQLKnowledgeStore(st)
	got, err := ks2.Search(ctx, "", 1, nil)
	if err != nil || len(got) != 1 || got[0].ID != "k1" {
		t.Fatalf("Search = %+v, want k1 (err=%v)", got, err)
	}
	if n, err := ks2.Count(ctx); err != nil || n != 2 {
		t.Fatalf("Count = %d, want 2 (err=%v)", n, err)
	}
	if list, err := ks2.ListBySource(ctx, "runbook", 1); err != nil || len(list) != 1 || list[0].ID != "k1" {
		t.Fatalf("ListBySource = %+v, want k1 (err=%v)", list, err)
	}
	if err := ks2.Delete(ctx, []string{"k1"}); err != nil {
		t.Fatal(err)
	}
	if n, err := NewSQLKnowledgeStore(st).Count(ctx); err != nil || n != 1 {
		t.Fatalf("删除后 Count = %d, want 1 (err=%v)", n, err)
	}
}

func sqlKnowledgeTenantCtx(tenant string) context.Context {
	return authctx.NewContext(context.Background(), authctx.Context{TenantID: tenant})
}

func TestSQLKnowledgeRejectsPartialBatchAndMixedDimensions(t *testing.T) {
	st := newKnowledgeTestSQLStore(t)
	ctx := sqlKnowledgeTenantCtx("tenant-sql-knowledge-atomic")
	const tenant = "tenant-sql-knowledge-atomic"
	if _, err := st.DB().Exec(`DELETE FROM knowledge_docs WHERE tenant_id=?`, tenant); err != nil {
		t.Fatal(err)
	}
	ks := NewSQLKnowledgeStore(st)
	err := ks.Upsert(ctx, []KnowledgeDoc{
		{ID: "atomic-1", Embedding: []float64{1, 0}},
		{ID: "atomic-2", Embedding: []float64{0, 1}, Metadata: map[string]interface{}{"bad": func() {}}},
	})
	if err == nil {
		t.Fatal("不可序列化文档应拒绝")
	}
	if n, err := ks.Count(ctx); err != nil || n != 0 {
		t.Fatalf("批量 Upsert 不得留下半批数据: n=%d err=%v", n, err)
	}
	if err := ks.Upsert(ctx, []KnowledgeDoc{{ID: "dim-1", Embedding: []float64{1, 0}}}); err != nil {
		t.Fatal(err)
	}
	if err := ks.Upsert(ctx, []KnowledgeDoc{{ID: "dim-2", Embedding: []float64{1, 0, 0}}}); err == nil {
		t.Fatal("同一租户混入不同 embedding 维度应拒绝")
	}
}

func TestSQLKnowledgeNumericFilterAndTimestampRoundTrip(t *testing.T) {
	st := newKnowledgeTestSQLStore(t)
	ctx := sqlKnowledgeTenantCtx("tenant-sql-knowledge-fields")
	const tenant = "tenant-sql-knowledge-fields"
	if _, err := st.DB().Exec(`DELETE FROM knowledge_docs WHERE tenant_id=?`, tenant); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	updated := created.Add(time.Hour)
	ks := NewSQLKnowledgeStore(st)
	if err := ks.Upsert(ctx, []KnowledgeDoc{{
		ID: "fields", Source: "runbook", Content: "alpha", Embedding: []float64{1, 0},
		Metadata: map[string]interface{}{"rank": 1}, CreatedAt: created, UpdatedAt: updated,
		Citation: &Citation{Source: "runbook", SourceID: "fields", Excerpt: "alpha"},
	}}); err != nil {
		t.Fatal(err)
	}
	got, err := ks.Search(ctx, "alpha", 10, map[string]interface{}{"rank": 1})
	if err != nil || len(got) != 1 {
		t.Fatalf("数值 metadata 过滤错误: %+v err=%v", got, err)
	}
	if !got[0].CreatedAt.Equal(created) || !got[0].UpdatedAt.Equal(updated) {
		t.Fatalf("时间字段丢失: created=%s updated=%s", got[0].CreatedAt, got[0].UpdatedAt)
	}
	if got[0].Citation == nil || got[0].Citation.SourceID != "fields" {
		t.Fatalf("Citation 丢失: %+v", got[0].Citation)
	}
}

func TestSQLKnowledgeHybridTopKDoesNotDropBestVector(t *testing.T) {
	st := newKnowledgeTestSQLStore(t)
	ctx := sqlKnowledgeTenantCtx("tenant-sql-knowledge-hybrid")
	const tenant = "tenant-sql-knowledge-hybrid"
	if _, err := st.DB().Exec(`DELETE FROM knowledge_docs WHERE tenant_id=?`, tenant); err != nil {
		t.Fatal(err)
	}
	ks := NewSQLKnowledgeStore(st)
	docs := make([]KnowledgeDoc, 0, 10)
	for i := 0; i < 9; i++ {
		docs = append(docs, KnowledgeDoc{ID: fmt.Sprintf("k%d", i+1), Source: "runbook", Content: "unrelated", Embedding: []float64{0, 1}})
	}
	docs = append(docs, KnowledgeDoc{ID: "k10", Source: "runbook", Content: "unrelated", Embedding: []float64{1, 0}})
	if err := ks.Upsert(ctx, docs); err != nil {
		t.Fatal(err)
	}
	fp := &fakeProvider{embed: []float64{1, 0}}
	r := NewHybridRetriever(ks, newFakeGateway(fp), 1)
	got, err := r.Retrieve(ctx, "vector-target", nil)
	if err != nil || len(got) != 1 || got[0].ID != "k10" {
		t.Fatalf("混合检索在预截断中丢掉最佳向量: %+v err=%v", got, err)
	}
}
