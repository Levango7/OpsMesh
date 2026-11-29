package knowledge

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Levango7/OpsMesh/internal/store/aiutil"
	"github.com/Levango7/OpsMesh/internal/store/sqlstore"
	"github.com/Levango7/OpsMesh/internal/store/storefail"
)

// SQLKnowledgeStore 是知识库 KnowledgeStore 的 SQL 实现：SQL 为唯一权威源，
// 保留租户隔离、候选读取、删除/计数/ListBySource 语义，重启与多副本一致。
type SQLKnowledgeStore struct {
	db      *sql.DB
	dialect sqlstore.Dialect
}

func NewSQLKnowledgeStore(s *sqlstore.SQLStore) *SQLKnowledgeStore {
	if s == nil {
		return &SQLKnowledgeStore{}
	}
	return &SQLKnowledgeStore{db: s.DB(), dialect: s.Dialect()}
}

var _ KnowledgeStore = (*SQLKnowledgeStore)(nil)

func knowledgeStoreError(tenant, op string, err error) error {
	storefail.Record("[store] Knowledge %s 失败 (tenant=%s): %v", op, tenant, err)
	return err
}

func scanKnowledgeDoc(scanner interface{ Scan(...interface{}) error }) (KnowledgeDoc, error) {
	var doc KnowledgeDoc
	var embeddingJSON, metadataJSON, citationJSON sql.NullString
	var createdAt, updatedAt sql.NullTime
	err := scanner.Scan(&doc.ID, &doc.TenantID, &doc.Source, &doc.Title, &doc.Content,
		&embeddingJSON, &metadataJSON, &citationJSON, &createdAt, &updatedAt)
	if err != nil {
		return KnowledgeDoc{}, err
	}
	if err := aiutil.JSONUnmarshal(embeddingJSON.String, &doc.Embedding); err != nil {
		return KnowledgeDoc{}, err
	}
	if err := aiutil.JSONUnmarshal(metadataJSON.String, &doc.Metadata); err != nil {
		return KnowledgeDoc{}, err
	}
	if citationJSON.Valid && citationJSON.String != "" {
		if err := aiutil.JSONUnmarshal(citationJSON.String, &doc.Citation); err != nil {
			return KnowledgeDoc{}, err
		}
	}
	if createdAt.Valid {
		doc.CreatedAt = createdAt.Time
	}
	if updatedAt.Valid {
		doc.UpdatedAt = updatedAt.Time
	}
	return doc, nil
}

func (s *SQLKnowledgeStore) Upsert(ctx context.Context, docs []KnowledgeDoc) error {
	if s.db == nil {
		return fmt.Errorf("database not available")
	}
	if len(docs) == 0 {
		return nil
	}
	tenant := aiutil.Tenant(ctx)
	type item struct {
		doc       KnowledgeDoc
		embedding string
		metadata  string
		citation  string
		createdAt time.Time
		updatedAt interface{}
	}
	items := make([]item, 0, len(docs))
	dimension := -1
	now := aiutil.NowUTC()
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
		citation, err := aiutil.JSONMarshal(doc.Citation)
		if err != nil {
			return err
		}
		if err := aiutil.ValidateDimension(dimension, doc.Embedding); err != nil {
			return err
		}
		if len(doc.Embedding) > 0 && dimension < 0 {
			dimension = len(doc.Embedding)
		}
		createdAt := doc.CreatedAt
		if createdAt.IsZero() {
			createdAt = now
		}
		var updatedAt interface{}
		if !doc.UpdatedAt.IsZero() {
			updatedAt = doc.UpdatedAt.UTC()
		}
		items = append(items, item{doc: doc, embedding: embedding, metadata: metadata, citation: citation, createdAt: createdAt.UTC(), updatedAt: updatedAt})
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return knowledgeStoreError(tenant, "Upsert", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, aiutil.SQL(s.dialect, `SELECT embedding FROM knowledge_docs WHERE tenant_id=? FOR UPDATE`), tenant) //nolint:gosec // 固定 SQL，租户使用占位符
	if err != nil {
		return knowledgeStoreError(tenant, "Upsert", err)
	}
	defer rows.Close()
	existingDimension := -1
	for rows.Next() {
		var raw sql.NullString
		if err := rows.Scan(&raw); err != nil {
			_ = rows.Close()
			return knowledgeStoreError(tenant, "Upsert", err)
		}
		var embedding []float64
		if err := aiutil.JSONUnmarshal(raw.String, &embedding); err != nil {
			_ = rows.Close()
			return knowledgeStoreError(tenant, "Upsert", err)
		}
		if err := aiutil.ValidateDimension(existingDimension, embedding); err != nil {
			_ = rows.Close()
			return knowledgeStoreError(tenant, "Upsert", err)
		}
		if len(embedding) > 0 && existingDimension < 0 {
			existingDimension = len(embedding)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return knowledgeStoreError(tenant, "Upsert", err)
	}
	if err := rows.Close(); err != nil {
		return knowledgeStoreError(tenant, "Upsert", err)
	}
	if existingDimension >= 0 && dimension >= 0 && existingDimension != dimension {
		return knowledgeStoreError(tenant, "Upsert", fmt.Errorf("embedding dimension mismatch: existing=%d incoming=%d", existingDimension, dimension))
	}
	if dimension < 0 {
		dimension = existingDimension
	}
	for i := range items {
		if err := aiutil.ValidateDimension(dimension, items[i].doc.Embedding); err != nil {
			return knowledgeStoreError(tenant, "Upsert", err)
		}
	}
	query := s.dialect.Upsert(
		"knowledge_docs",
		[]string{"tenant_id", "id", "source", "title", "content", "embedding", "metadata", "citation", "created_at", "updated_at"},
		[]string{"?", "?", "?", "?", "?", "?", "?", "?", "?", "?"},
		[]string{"tenant_id", "id"},
		[]string{"source", "title", "content", "embedding", "metadata", "citation", "updated_at"},
	)
	for i := range items {
		doc := items[i].doc
		if _, err := tx.ExecContext(ctx, query, tenant, doc.ID, doc.Source, doc.Title, doc.Content, // #nosec G701 -- 固定表/列元数据生成，业务值全部占位
			items[i].embedding, items[i].metadata, items[i].citation, items[i].createdAt, items[i].updatedAt); err != nil {
			return knowledgeStoreError(tenant, "Upsert", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return knowledgeStoreError(tenant, "Upsert", err)
	}
	return nil
}

func (s *SQLKnowledgeStore) Search(ctx context.Context, query string, topK int, filter map[string]interface{}) ([]KnowledgeDoc, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	tenant := aiutil.Tenant(ctx)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var total int
	if err := s.db.QueryRowContext(ctx, aiutil.SQL(s.dialect, `SELECT COUNT(*) FROM knowledge_docs WHERE tenant_id=?`), tenant).Scan(&total); err != nil {
		return nil, knowledgeStoreError(tenant, "Search", err)
	}
	if total > aiutil.CandidateLimit {
		return nil, aiutil.CandidateErr(total)
	}
	rows, err := s.db.QueryContext(ctx, aiutil.SQL(s.dialect,
		`SELECT id, tenant_id, source, title, content, embedding, metadata, citation, created_at, updated_at FROM knowledge_docs WHERE tenant_id=? ORDER BY created_at ASC, id ASC LIMIT ?`),
		tenant, aiutil.CandidateLimit) //nolint:gosec // 固定 SQL，租户与上限使用占位符
	if err != nil {
		return nil, knowledgeStoreError(tenant, "Search", err)
	}
	defer rows.Close()
	var results []KnowledgeDoc
	for rows.Next() {
		doc, err := scanKnowledgeDoc(rows)
		if err != nil {
			return nil, knowledgeStoreError(tenant, "Search", err)
		}
		if aiutil.MatchFilter(doc.Metadata, filter) {
			results = append(results, doc)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, knowledgeStoreError(tenant, "Search", err)
	}
	// query 的向量/BM25 最终排序由 HybridRetriever 完成；topK=0 表示
	// 返回完整受限候选集，避免在任意子集上计算所谓全局 TopK。
	if topK > 0 && topK < len(results) {
		results = results[:topK]
	}
	return results, nil
}

func (s *SQLKnowledgeStore) Delete(ctx context.Context, ids []string) error {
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
	query := aiutil.SQL(s.dialect, `DELETE FROM knowledge_docs WHERE tenant_id=? AND id IN (`+placeholders+`)`)
	if _, err := s.db.ExecContext(ctx, query, args...); err != nil { //nolint:gosec // 占位符仅由 ids 长度生成，所有值均参数化
		return knowledgeStoreError(tenant, "Delete", err)
	}
	return nil
}

func (s *SQLKnowledgeStore) Count(ctx context.Context) (int, error) {
	if s.db == nil {
		return 0, fmt.Errorf("database not available")
	}
	tenant := aiutil.Tenant(ctx)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var n int
	err := s.db.QueryRowContext(ctx, aiutil.SQL(s.dialect, `SELECT COUNT(*) FROM knowledge_docs WHERE tenant_id=?`), tenant).Scan(&n)
	if err != nil {
		return 0, knowledgeStoreError(tenant, "Count", err)
	}
	return n, nil
}

// ListBySource 列出指定来源的文档；limit<=0 也受候选集硬上限保护。
func (s *SQLKnowledgeStore) ListBySource(ctx context.Context, source KnowledgeSource, limit int) ([]KnowledgeDoc, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not available")
	}
	tenant := aiutil.Tenant(ctx)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var total int
	if err := s.db.QueryRowContext(ctx, aiutil.SQL(s.dialect, `SELECT COUNT(*) FROM knowledge_docs WHERE tenant_id=? AND source=?`), tenant, source).Scan(&total); err != nil {
		return nil, knowledgeStoreError(tenant, "ListBySource", err)
	}
	if total > aiutil.CandidateLimit {
		return nil, aiutil.CandidateErr(total)
	}
	query := `SELECT id, tenant_id, source, title, content, embedding, metadata, citation, created_at, updated_at FROM knowledge_docs WHERE tenant_id=? AND source=? ORDER BY created_at ASC, id ASC LIMIT ?`
	candidateLimit := limit
	if candidateLimit <= 0 || candidateLimit > aiutil.CandidateLimit {
		candidateLimit = aiutil.CandidateLimit
	}
	rows, err := s.db.QueryContext(ctx, aiutil.SQL(s.dialect, query), tenant, source, candidateLimit) //nolint:gosec // 固定 SQL，所有值均参数化
	if err != nil {
		return nil, knowledgeStoreError(tenant, "ListBySource", err)
	}
	defer rows.Close()
	var results []KnowledgeDoc
	for rows.Next() {
		doc, err := scanKnowledgeDoc(rows)
		if err != nil {
			return nil, knowledgeStoreError(tenant, "ListBySource", err)
		}
		results = append(results, doc)
	}
	if err := rows.Err(); err != nil {
		return nil, knowledgeStoreError(tenant, "ListBySource", err)
	}
	return results, nil
}
