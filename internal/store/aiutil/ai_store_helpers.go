package aiutil

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/Levango7/OpsMesh/internal/authctx"
	"github.com/Levango7/OpsMesh/internal/store"
)

// CandidateLimit 是单租户检索候选集硬上限。
// 超过即显式报错，不静默返回不精确 TopK；知识库可按 source 预过滤。
const CandidateLimit = 2000

// PlaceholderDialect 只暴露 SQL 文本转换，避免辅助包反向依赖具体存储。
type PlaceholderDialect interface {
	ConvertPlaceholders(string) string
}

// SQL 把仓内统一的 ? 占位符转成当前方言；MySQL 原样返回，PG 转为 $n。
func SQL(d PlaceholderDialect, query string) string {
	return d.ConvertPlaceholders(query)
}

// Tenant 归一化请求租户（空归 default），与内存实现一致。
func Tenant(ctx context.Context) string {
	tenant := authctx.FromContext(ctx).TenantID
	if tenant == "" {
		tenant = store.DefaultTenantID
	}
	return tenant
}

// MatchFilter 按 JSON 值语义比较 metadata。SQL 读回的数字统一为 float64，
// 不能因为内存调用方传入 int(1) 就把同一个 JSON number 判成不等。
func MatchFilter(metadata, filter map[string]interface{}) bool {
	if filter == nil {
		return true
	}
	for k, v := range filter {
		gotJSON, gotErr := json.Marshal(metadata[k])
		wantJSON, wantErr := json.Marshal(v)
		if gotErr != nil || wantErr != nil || !bytes.Equal(gotJSON, wantJSON) {
			return false
		}
	}
	return true
}

// ValidateDimension 校验同一租户的非空 embedding 维度；expected<0 表示尚未观察到维度。
func ValidateDimension(expected int, embedding []float64) error {
	if expected >= 0 && len(embedding) > 0 && len(embedding) != expected {
		return fmt.Errorf("embedding dimension mismatch: got %d, want %d", len(embedding), expected)
	}
	return nil
}

// CosineSimilarity 与内存 RAG 实现同语义。
func CosineSimilarity(a, b []float64) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func JSONMarshal(v interface{}) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func JSONUnmarshal(data string, v interface{}) error {
	if data == "" {
		return nil
	}
	return json.Unmarshal([]byte(data), v)
}

func NowUTC() time.Time { return time.Now().UTC() }

func CandidateErr(n int) error {
	return fmt.Errorf("candidate set too large (%d > %d)", n, CandidateLimit)
}
