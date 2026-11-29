package aigateway

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/aiutil"
	"github.com/Levango7/OpsMesh/internal/store/sqlstore"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
)

// SQLVectorStore 是 RAG VectorStore 的 SQL 实现：SQL 为唯一权威源，
// 写路径直接落库，读路径按租户候选集在应用侧做精确余弦。
type SQLVectorStore struct {
	db      *sql.DB
	dialect sqlstore.Dialect
}

func NewSQLVectorStore(s *sqlstore.SQLStore) *SQLVectorStore {
	if s == nil {
		return &SQLVectorStore{}
	}
	return &SQLVectorStore{db: s.DB(), dialect: s.Dialect()}
}

var _ VectorStore = (*SQLVectorStore)(nil)

func vectorStoreError(tenant, op string, err error) error {
	storefail.Record("[store] RAG %s 失败 (tenant=%s): %v", op, tenant, err)
	return err
}

func (s *SQLVectorStore) Upsert(ctx context.Context, docs []VectorDocument) error {
	if s.db == nil {
		return fmt.Errorf("database not available")
	}
	if len(docs) == 0 {
		return nil
	}
	tenant := aiutil.Tenant(ctx)
	type item struct {
		doc       VectorDocument
		embedding string
		metadata  string
	}
	items := make([]item, 0, len(docs))
	dimension := -1
	for i := range docs {
		doc := docs[i]
		doc.TenantID = tenant
		embedding, err := aiutil.JSONMarshal(doc.Embedding)
		if err != nil {
			return err
		}
		metadata, err := aiutil.JSONMarshal(doc.Metadata)
		if err != nil {
			return err
		}
		if err := aiutil.ValidateDimension(dimension, doc.Embedding); err != nil {
			return err
		}
		if len(doc.Embedding) > 0 && dimension < 0 {
			dimension = len(doc.Embedding)
		}
		items = append(items, item{doc: doc, embedding: embedding, metadata: metadata})
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return vectorStoreError(tenant, "Upsert", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, aiutil.SQL(s.dialect, `SELECT embedding FROM rag_documents WHERE tenant_id=? FOR UPDATE`), tenant) //nolint:gosec // 固定 SQL，租户使用占位符
	if err != nil {
		return vectorStoreError(tenant, "Upsert", err)
	}
	defer rows.Close()
	existingDimension := -1
	for rows.Next() {
		var raw sql.NullString
		if err := rows.Scan(&raw); err != nil {
			_ = rows.Close()
			return vectorStoreError(tenant, "Upsert", err)
		}
		var embedding []float64
		if err := aiutil.JSONUnmarshal(raw.String, &embedding); err != nil {
			_ = rows.Close()
			return vectorStoreError(tenant, "Upsert", err)
		}
		if err := aiutil.ValidateDimension(existingDimension, embedding); err != nil {
			_ = rows.Close()
			return vectorStoreError(tenant, "Upsert", err)
		}
		if len(embedding) > 0 && existingDimension < 0 {
			existingDimension = len(embedding)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return vectorStoreError(tenant, "Upsert", err)
	}
	if err := rows.Close(); err != nil {
		return vectorStoreError(tenant, "Upsert", err)
	}
	if existingDimension >= 0 && dimension >= 0 && existingDimension != dimension {
		return vectorStoreError(tenant, "Upsert", fmt.Errorf("embedding dimension mismatch: existing=%d incoming=%d", existingDimension, dimension))
	}
	if dimension < 0 {
		dimension = existingDimension
	}
	// 新批次所有非空向量必须与既有租户语料同维度。
	for i := range items {
		if err := aiutil.ValidateDimension(dimension, items[i].doc.Embedding); err != nil {
			return vectorStoreError(tenant, "Upsert", err)
		}
	}
	query := s.dialect.Upsert(
		"rag_documents",
		[]string{"tenant_id", "id", "content", "embedding", "metadata", "created_at"},
		[]string{"?", "?", "?", "?", "?", "?"},
		[]string{"tenant_id", "id"},
		[]string{"content", "embedding", "metadata"},
	)
	now := aiutil.NowUTC()
	for i := range items {
		doc := items[i].doc
		if _, err := tx.ExecContext(ctx, query, // #nosec G701 -- 固定表/列元数据生成，业务值全部占位
			tenant, doc.ID, doc.Content, items[i].embedding, items[i].metadata, now); err != nil {
			return vectorStoreError(tenant, "Upsert", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return vectorStoreError(tenant, "Upsert", err)
	}
	return nil
}

func (s *SQLVectorStore) Search(ctx context.Context, embedding []float64, topK int, filter map[string]interface{}) ([]VectorDocument, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	tenant := aiutil.Tenant(ctx)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var total int
	if err := s.db.QueryRowContext(ctx, aiutil.SQL(s.dialect, `SELECT COUNT(*) FROM rag_documents WHERE tenant_id=?`), tenant).Scan(&total); err != nil {
		return nil, vectorStoreError(tenant, "Search", err)
	}
	if total > aiutil.CandidateLimit {
		return nil, aiutil.CandidateErr(total)
	}
	rows, err := s.db.QueryContext(ctx, aiutil.SQL(s.dialect,
		`SELECT id, tenant_id, content, embedding, metadata FROM rag_documents WHERE tenant_id=? ORDER BY created_at ASC, id ASC LIMIT ?`),
		tenant, aiutil.CandidateLimit) //nolint:gosec // 固定 SQL，租户与上限使用占位符
	if err != nil {
		return nil, vectorStoreError(tenant, "Search", err)
	}
	defer rows.Close()
	type scored struct {
		doc   VectorDocument
		score float64
	}
	var results []scored
	for rows.Next() {
		var doc VectorDocument
		var embeddingJSON, metadataJSON sql.NullString
		if err := rows.Scan(&doc.ID, &doc.TenantID, &doc.Content, &embeddingJSON, &metadataJSON); err != nil {
			return nil, vectorStoreError(tenant, "Search", err)
		}
		if err := aiutil.JSONUnmarshal(embeddingJSON.String, &doc.Embedding); err != nil {
			return nil, vectorStoreError(tenant, "Search", err)
		}
		if err := aiutil.JSONUnmarshal(metadataJSON.String, &doc.Metadata); err != nil {
			return nil, vectorStoreError(tenant, "Search", err)
		}
		if !aiutil.MatchFilter(doc.Metadata, filter) {
			continue
		}
		results = append(results, scored{doc: doc, score: aiutil.CosineSimilarity(embedding, doc.Embedding)})
	}
	if err := rows.Err(); err != nil {
		return nil, vectorStoreError(tenant, "Search", err)
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].score == results[j].score {
			return results[i].doc.ID < results[j].doc.ID
		}
		return results[i].score > results[j].score
	})
	if topK < 0 {
		topK = 0
	}
	if topK > len(results) {
		topK = len(results)
	}
	out := make([]VectorDocument, 0, topK)
	for i := 0; i < topK; i++ {
		d := results[i].doc
		d.Score = results[i].score
		out = append(out, d)
	}
	return out, nil
}

func (s *SQLVectorStore) Delete(ctx context.Context, ids []string) error {
	if s.db == nil {
		return fmt.Errorf("database not available")
	}
	if len(ids) == 0 {
		return nil
	}
	tenant := aiutil.Tenant(ctx)
	placeholders := strings.TrimRight(strings.Repeat("?,", len(ids)), ",")
	args := make([]interface{}, 0, len(ids)+1)
	args = append(args, tenant)
	for _, id := range ids {
		args = append(args, id)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	query := aiutil.SQL(s.dialect, `DELETE FROM rag_documents WHERE tenant_id=? AND id IN (`+placeholders+`)`)
	if _, err := s.db.ExecContext(ctx, query, args...); err != nil { //nolint:gosec // 占位符仅由 ids 长度生成，所有值均参数化
		return vectorStoreError(tenant, "Delete", err)
	}
	return nil
}

func (s *SQLVectorStore) Count(ctx context.Context) (int, error) {
	if s.db == nil {
		return 0, fmt.Errorf("database not available")
	}
	tenant := aiutil.Tenant(ctx)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var n int
	err := s.db.QueryRowContext(ctx, aiutil.SQL(s.dialect, `SELECT COUNT(*) FROM rag_documents WHERE tenant_id=?`), tenant).Scan(&n)
	if err != nil {
		return 0, vectorStoreError(tenant, "Count", err)
	}
	return n, nil
}
