package knowledge

import (
	"os"
	"testing"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/sqlstore"
)

func newKnowledgeTestPGStore(t *testing.T) *sqlstore.SQLStore {
	t.Helper()
	dsn := os.Getenv("OPSMESH_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("OPSMESH_TEST_PG_DSN not set; skipping knowledge PG store integration test")
	}
	st, err := sqlstore.NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	return st
}

func TestPGKnowledgePersistence(t *testing.T) {
	st := newKnowledgeTestPGStore(t)
	ctx := sqlKnowledgeTenantCtx("tenant-pg-knowledge-sql")
	const tenant = "tenant-pg-knowledge-sql"
	if _, err := st.DB().Exec(`DELETE FROM knowledge_docs WHERE tenant_id=$1`, tenant); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	ks := NewSQLKnowledgeStore(st)
	if err := ks.Upsert(ctx, []KnowledgeDoc{
		{ID: "k1", Source: "runbook", Content: "alpha", Embedding: []float64{1, 0}, Metadata: map[string]interface{}{"rank": 1}, CreatedAt: created, UpdatedAt: created.Add(time.Hour), Citation: &Citation{Source: "runbook", SourceID: "k1"}},
		{ID: "k2", Source: "runbook", Content: "beta", Embedding: []float64{0, 1}},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := NewSQLKnowledgeStore(st).Search(ctx, "alpha", 0, map[string]interface{}{"rank": 1})
	if err != nil || len(got) != 1 || got[0].ID != "k1" || !got[0].CreatedAt.Equal(created) || got[0].Citation == nil {
		t.Fatalf("PG Search/字段回读 = %+v err=%v", got, err)
	}
	if list, err := ks.ListBySource(ctx, "runbook", 1); err != nil || len(list) != 1 || list[0].ID != "k1" {
		t.Fatalf("PG ListBySource = %+v err=%v", list, err)
	}
	if n, err := ks.Count(ctx); err != nil || n != 2 {
		t.Fatalf("PG Count = %d err=%v", n, err)
	}
	if err := ks.Delete(ctx, []string{"k1", "k2"}); err != nil {
		t.Fatal(err)
	}
	if n, err := ks.Count(ctx); err != nil || n != 0 {
		t.Fatalf("PG 删除后 Count = %d err=%v", n, err)
	}
}
