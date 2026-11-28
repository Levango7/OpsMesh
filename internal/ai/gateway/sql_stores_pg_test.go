package aigateway

import (
	"os"
	"testing"

	"github.com/Levango7/OpsMesh/internal/store/sqlstore"
)

func newAITestPGStore(t *testing.T) *sqlstore.SQLStore {
	t.Helper()
	dsn := os.Getenv("OPSMESH_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("OPSMESH_TEST_PG_DSN not set; skipping AI PG store integration test")
	}
	st, err := sqlstore.NewSQLStore(dsn, "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.DB().Close() })
	return st
}

func TestPGVectorAndPromptPersistence(t *testing.T) {
	st := newAITestPGStore(t)
	ctx := tenantCtx("tenant-pg-ai-sql")
	const tenant = "tenant-pg-ai-sql"
	if _, err := st.DB().Exec(`DELETE FROM rag_documents WHERE tenant_id=$1`, tenant); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`DELETE FROM prompt_templates WHERE tenant_id=$1`, tenant); err != nil {
		t.Fatal(err)
	}
	vs := NewSQLVectorStore(st)
	if err := vs.Upsert(ctx, []VectorDocument{
		{ID: "v1", Content: "alpha", Embedding: []float64{1, 0}, Metadata: map[string]interface{}{"rank": 1}},
		{ID: "v2", Content: "beta", Embedding: []float64{0, 1}},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := NewSQLVectorStore(st).Search(ctx, []float64{1, 0}, 1, map[string]interface{}{"rank": 1})
	if err != nil || len(got) != 1 || got[0].ID != "v1" {
		t.Fatalf("PG TopK/filter = %+v err=%v", got, err)
	}
	if n, err := vs.Count(ctx); err != nil || n != 2 {
		t.Fatalf("PG Count = %d err=%v", n, err)
	}

	ps := NewSQLPromptTemplateStore(st)
	if _, err := ps.Create(ctx, &PromptTemplate{ID: "p1", Name: "demo", Category: "system", Content: "hello {{name}}"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ps.Update(ctx, "p1", "hi {{name}}", []string{"name"}); err != nil {
		t.Fatal(err)
	}
	tmpl, ok, err := NewSQLPromptTemplateStore(st).Get(ctx, "p1")
	if err != nil || !ok || tmpl.Version != 2 || tmpl.Content != "hi {{name}}" {
		t.Fatalf("PG template = %+v ok=%v err=%v", tmpl, ok, err)
	}
	if list, err := ps.List(ctx, "system"); err != nil || len(list) != 1 {
		t.Fatalf("PG List = %+v err=%v", list, err)
	}
	if deleted, err := ps.Delete(ctx, "p1"); err != nil || !deleted {
		t.Fatalf("PG Delete = %v err=%v", deleted, err)
	}
	if err := vs.Delete(ctx, []string{"v1", "v2"}); err != nil {
		t.Fatal(err)
	}
	if n, err := vs.Count(ctx); err != nil || n != 0 {
		t.Fatalf("PG 删除后 Count = %d err=%v", n, err)
	}
}
