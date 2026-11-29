// Package aigateway 提示词模板管理
package aigateway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Levango7/OpsMesh/internal/store"
)

// PromptTemplate 提示词模板
type PromptTemplate struct {
	ID          string            `json:"id"`
	TenantID    string            `json:"tenantId,omitempty"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Category    string            `json:"category"` // system/user/tool/few-shot
	Content     string            `json:"content"`
	Variables   []string          `json:"variables"` // 模板变量名
	Version     int               `json:"version"`
	CreatedAt   time.Time         `json:"createdAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

var (
	ErrPromptTemplateRequired = errors.New("template ID is required")
	ErrPromptTemplateExists   = errors.New("prompt template already exists")
	ErrPromptTemplateNotFound = errors.New("prompt template not found")
)

// PromptTemplateStore 提示词模板存储
type PromptTemplateStore struct {
	mu        sync.RWMutex
	templates map[string]*PromptTemplate
}

func NewPromptTemplateStore() *PromptTemplateStore {
	return &PromptTemplateStore{
		templates: make(map[string]*PromptTemplate),
	}
}

func (s *PromptTemplateStore) Create(ctx context.Context, tmpl *PromptTemplate) (*PromptTemplate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if tmpl.ID == "" {
		return nil, ErrPromptTemplateRequired
	}
	key := tenantKey(ctx, tmpl.ID)
	if _, exists := s.templates[key]; exists {
		return nil, fmt.Errorf("template %s already exists: %w", tmpl.ID, ErrPromptTemplateExists)
	}

	now := time.Now()
	tmpl.CreatedAt = now
	tmpl.UpdatedAt = now
	tmpl.Version = 1
	tmpl.TenantID = ctxTenant(ctx)
	s.templates[key] = tmpl
	return tmpl, nil
}

func (s *PromptTemplateStore) Get(ctx context.Context, id string) (*PromptTemplate, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tmpl, ok := s.templates[tenantKey(ctx, id)]
	if !ok {
		return nil, false
	}
	cp := *tmpl
	if cp.TenantID == "" {
		cp.TenantID = ctxTenant(ctx)
	}
	return &cp, true
}

func (s *PromptTemplateStore) List(ctx context.Context, category string) []*PromptTemplate {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*PromptTemplate, 0)
	prefix := tenantPrefix(ctx)
	currentTenant := ctxTenant(ctx)
	for key, t := range s.templates {
		// TD-97 ②：只列本租户模板（提示词模板此前全平台共用）。
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		// 显式按 TenantID 过滤。
		docTenant := t.TenantID
		if docTenant == "" {
			docTenant = store.DefaultTenantID
		}
		if docTenant != currentTenant {
			continue
		}
		if category != "" && t.Category != category {
			continue
		}
		cp := *t
		cp.ID = bareID(key) // 出口还原裸 ID
		if cp.TenantID == "" {
			cp.TenantID = currentTenant
		}
		out = append(out, &cp)
	}
	return out
}

func (s *PromptTemplateStore) Update(ctx context.Context, id string, content string, variables []string) (*PromptTemplate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tmpl, ok := s.templates[tenantKey(ctx, id)]
	if !ok {
		return nil, fmt.Errorf("template %s not found: %w", id, ErrPromptTemplateNotFound)
	}

	tmpl.Content = content
	tmpl.Variables = variables
	tmpl.Version++
	tmpl.UpdatedAt = time.Now()
	if tmpl.TenantID == "" {
		tmpl.TenantID = ctxTenant(ctx)
	}
	return tmpl, nil
}

func (s *PromptTemplateStore) Delete(ctx context.Context, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := tenantKey(ctx, id)
	if _, ok := s.templates[key]; !ok {
		return false
	}
	delete(s.templates, key)
	return true
}

// Render 渲染模板，替换变量
func (t *PromptTemplate) Render(vars map[string]string) string {
	result := t.Content
	for k, v := range vars {
		result = replaceAll(result, "{{"+k+"}}", v)
	}
	return result
}

func replaceAll(s, old, new string) string {
	// 简化实现
	result := s
	for {
		idx := indexOf(result, old)
		if idx < 0 {
			break
		}
		result = result[:idx] + new + result[idx+len(old):]
	}
	return result
}

func indexOf(s, substr string) int {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}
