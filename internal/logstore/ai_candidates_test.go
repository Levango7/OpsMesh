// ai_candidates_test.go — AI-10 日志模板候选标注（查询面接线）测试。
//
// 覆盖目标（对应 docs/ai-design.md AI-10 接线语义）：
//   - 未启用：输入原样返回（同一底层数组、零拷贝、无 aiTemplate 字段）——
//     零行为变化；
//   - 启用：Drain3 模板归一正确产出（同模板同 ID、可变位置归一为 <*>、
//     窗口内计数正确），且只写在响应副本上，store 数据不被触碰；
//   - HTTP 层：启用时响应多出 aiTemplate 字段，禁用时响应逐字节不含该字段；
//     POST 客户端自报 aiTemplate 被忽略（存储不变性）。
package logstore

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newAICandidatesTestHandler 构造内存后端 + 指定开关的日志检索处理器。
func newAICandidatesTestHandler(enabled bool) *Handler {
	h := NewHandler(NewMemory(0))
	h.SetAIOpsEnabled(enabled)
	return h
}

// TestAnnotateLogAICandidatesDisabledReturnsInputUnchanged 守护：未启用时
// 输入原样返回（同一切片），无任何拷贝与改写——禁用路径零行为变化。
func TestAnnotateLogAICandidatesDisabledReturnsInputUnchanged(t *testing.T) {
	h := newAICandidatesTestHandler(false)
	in := []Entry{
		{ID: 1, TenantID: "t1", Message: "User alice login from 10.0.0.1"},
		{ID: 2, TenantID: "t1", Message: "User bob login from 10.0.0.2"},
	}

	got := h.annotateLogAICandidates(in)

	if len(got) != len(in) {
		t.Fatalf("len = %d, want %d", len(got), len(in))
	}
	for i := range in {
		if got[i].ID != in[i].ID || got[i].Message != in[i].Message {
			t.Fatalf("禁用路径条目被改写: got[%d] = %+v", i, got[i])
		}
		if got[i].AITemplate != nil {
			t.Fatalf("禁用路径不应有 aiTemplate 标注: got[%d] = %+v", i, got[i].AITemplate)
		}
	}
}

// TestAnnotateLogAICandidatesEnabledTemplates 守护：启用时候选模板正确产出——
// 仅数值位不同的日志归一到同一模板（可变位置 <*>，同一 templateID，计数递增）。
func TestAnnotateLogAICandidatesEnabledTemplates(t *testing.T) {
	h := newAICandidatesTestHandler(true)
	in := []Entry{
		{ID: 1, TenantID: "t1", Message: "User alice login from 10.0.0.1"},
		{ID: 2, TenantID: "t1", Message: "User alice login from 10.0.0.2"},
		{ID: 3, TenantID: "t1", Message: "   "}, // 纯空白：无 token，不产生模板
	}

	got := h.annotateLogAICandidates(in)

	if len(got) != len(in) {
		t.Fatalf("len = %d, want %d", len(got), len(in))
	}
	e1, e2 := got[0].AITemplate, got[1].AITemplate
	if e1 == nil || e2 == nil {
		t.Fatalf("前两条应标注候选模板: %+v / %+v", e1, e2)
	}
	if e1.TemplateID != e2.TemplateID {
		t.Fatalf("同模板日志应共享同一 templateID: %q vs %q", e1.TemplateID, e2.TemplateID)
	}
	if e1.Template != "User alice login from <*>" || e2.Template != "User alice login from <*>" {
		t.Fatalf("模板归一错误: %q / %q", e1.Template, e2.Template)
	}
	if e1.Count != 1 || e2.Count != 2 {
		t.Fatalf("窗口内计数错误: %d / %d, want 1 / 2", e1.Count, e2.Count)
	}
	if len(e1.TemplateID) != 16 {
		t.Fatalf("templateID 应为 16 字符: %q", e1.TemplateID)
	}
	if got[2].AITemplate != nil {
		t.Fatalf("纯空白行不应产生模板标注: %+v", got[2].AITemplate)
	}
}

// TestAnnotateLogAICandidatesDoesNotMutateInput 守护：标注只写响应副本，
// 输入切片元素不被触碰（查询面只读语义）。
func TestAnnotateLogAICandidatesDoesNotMutateInput(t *testing.T) {
	h := newAICandidatesTestHandler(true)
	in := []Entry{
		{ID: 1, TenantID: "t1", Message: "User alice login from 10.0.0.1"},
	}

	got := h.annotateLogAICandidates(in)

	if got[0].AITemplate == nil {
		t.Fatal("启用路径应产出标注")
	}
	if in[0].AITemplate != nil {
		t.Fatalf("输入条目被改写: %+v", in[0].AITemplate)
	}
	if in[0].Message != "User alice login from 10.0.0.1" {
		t.Fatalf("输入条目 Message 被改写: %q", in[0].Message)
	}
}

// TestAnnotateLogAICandidatesDeterministic 守护：同一页数据两次标注恒得
// 同一结果（无跨请求状态，确定可复现）。
func TestAnnotateLogAICandidatesDeterministic(t *testing.T) {
	h := newAICandidatesTestHandler(true)
	in := []Entry{
		{ID: 1, TenantID: "t1", Message: "GET /api/v1/devices 200 12ms"},
		{ID: 2, TenantID: "t1", Message: "GET /api/v1/alerts 200 8ms"},
	}
	first := h.annotateLogAICandidates(in)
	second := h.annotateLogAICandidates(in)
	for i := range first {
		if first[i].AITemplate == nil || second[i].AITemplate == nil {
			t.Fatalf("第 %d 条应标注模板", i)
		}
		if *first[i].AITemplate != *second[i].AITemplate {
			t.Fatalf("标注不确定: %+v vs %+v", *first[i].AITemplate, *second[i].AITemplate)
		}
	}
}

// postAICandidateLog 经 HTTP POST 写一条日志（走 Append 落库路径）。
func postAICandidateLog(t *testing.T, h *Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/logs", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.handleLogs(rec, req)
	return rec
}

// getAICandidateLogs 经 HTTP GET 查询日志（走查询面标注路径）。
func getAICandidateLogs(t *testing.T, h *Handler) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs", nil)
	rec := httptest.NewRecorder()
	h.handleLogs(rec, req)
	return rec
}

// TestHandleLogsAITemplateInResponseWhenEnabled HTTP 层：启用时响应出现
// aiTemplate 字段（只增不改），落库对象不含候选字段内容。
func TestHandleLogsAITemplateInResponseWhenEnabled(t *testing.T) {
	h := newAICandidatesTestHandler(true)
	if rec := postAICandidateLog(t, h, `{"message":"User alice login from 10.0.0.1","level":"info","source":"system"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, body=%s", rec.Code, rec.Body.String())
	}
	rec := getAICandidateLogs(t, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"aiTemplate"`) {
		t.Fatalf("启用时响应应包含 aiTemplate 标注: %s", rec.Body.String())
	}
	// 落库对象（内存后端原数据）不含候选字段：再经禁用 handler 查询同后端，
	// 响应逐字节不含 aiTemplate。
	hOff := &Handler{ls: h.Store()}
	recOff := getAICandidateLogs(t, hOff)
	if strings.Contains(recOff.Body.String(), "aiTemplate") {
		t.Fatalf("落库对象不应含候选字段: %s", recOff.Body.String())
	}
}

// TestHandleLogsNoAIFieldWhenDisabled HTTP 层：禁用时响应逐字节不含
// aiTemplate 字段（omitempty + 未启用原样返回的双保险）。
func TestHandleLogsNoAIFieldWhenDisabled(t *testing.T) {
	h := newAICandidatesTestHandler(false)
	if rec := postAICandidateLog(t, h, `{"message":"User alice login from 10.0.0.1","level":"info","source":"system"}`); rec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d", rec.Code)
	}
	rec := getAICandidateLogs(t, h)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "aiTemplate") {
		t.Fatalf("禁用时响应不得包含 aiTemplate 字段: %s", rec.Body.String())
	}
	var arr []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &arr); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(arr) != 1 {
		t.Fatalf("entries = %d, want 1", len(arr))
	}
}

// TestHandleLogsPostIgnoresClientAITemplate 守护：POST 客户端自报的
// aiTemplate 被强制清空（存储不变性：候选字段只由查询面产出，不落库）。
func TestHandleLogsPostIgnoresClientAITemplate(t *testing.T) {
	h := newAICandidatesTestHandler(true)
	rec := postAICandidateLog(t, h,
		`{"message":"User alice login from 10.0.0.1","level":"info","source":"system",`+
			`"aiTemplate":{"templateID":"fake","template":"fake tpl","count":99}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "fake") {
		t.Fatalf("客户端自报 aiTemplate 未被清空: %s", rec.Body.String())
	}
	// 查询面上标注由 Drain3 重新计算：templateID 为消息模板哈希，非注入值。
	got := getAICandidateLogs(t, h)
	if strings.Contains(got.Body.String(), "fake") {
		t.Fatalf("注入值不应出现在响应: %s", got.Body.String())
	}
	if !strings.Contains(got.Body.String(), `"aiTemplate"`) {
		t.Fatalf("查询面应重新产出候选标注: %s", got.Body.String())
	}
}
