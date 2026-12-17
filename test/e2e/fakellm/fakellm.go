// Package fakellm 是端到端测试用的 OpenAI 兼容模型假服务（规格第 17.3 节 e2e 9–15、第 14.2 节）。
//
// 它实现 POST {base}/chat/completions（流式 SSE 与非流式、文本与工具调用）与 GET {base}/models，
// 按用例脚本（Script）返回确定的回复，保证需要模型的端到端路径结果确定。只用标准库。
//
// 选取规则（无状态，同一用例可被多个会话并行使用）：
//   - 用例：请求的 model 等于 Case.Model 时命中；否则第一条用户消息包含 Case.Match 时命中（按脚本顺序取第一个）。
//   - 轮次：请求历史中 assistant 消息的条数 n → Turns[n]。每次模型调用（含助手自动修复循环中的再次调用）都会在
//     下一次请求的历史里留下一条 assistant 消息，因此第 n 次调用得到第 n 个轮次。
//   - Turn.ExpectLast 非空时，请求最后一条消息必须包含该子串（例如验证修复轮次收到了校验错误）。
//
// 未命中、脚本已用完或 ExpectLast 不满足时返回 400，并在 Requests() / Errors() 中留下原因，便于测试断言。
//
// 控制接口（供 Playwright 等非 Go 测试使用）：
//
//	POST /_fakellm/script     以 JSON 脚本替换当前脚本（204）
//	GET  /_fakellm/requests   已记录的模型请求（JSON 数组）
//	POST /_fakellm/reset      清空记录（204）
//	GET  /_fakellm/healthz    就绪检查
package fakellm

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// Script 是一组用例。
type Script struct {
	Cases []Case `json:"cases"`
}

// Case 是一个用例：按 Model 或 Match 命中，按轮次返回 Turns。
type Case struct {
	Name  string `json:"name"`
	Model string `json:"model,omitempty"` // 请求的 model 等于它时命中（优先于 Match）
	Match string `json:"match,omitempty"` // 第一条用户消息包含它时命中
	Turns []Turn `json:"turns"`
}

// Turn 是一次模型调用的回复。
type Turn struct {
	Text         string     `json:"text,omitempty"`
	ToolCalls    []ToolCall `json:"toolCalls,omitempty"`
	FinishReason string     `json:"finishReason,omitempty"` // 默认：有工具调用时 tool_calls，否则 stop
	ExpectLast   string     `json:"expectLast,omitempty"`   // 请求最后一条消息必须包含的子串
	Status       int        `json:"status,omitempty"`       // 非 0：直接返回该 HTTP 状态与错误体
	Error        string     `json:"error,omitempty"`        // Status = 0 时：流式输出 Text 之后以错误块中断（非流式为 500）
	DelayMs      int        `json:"delayMs,omitempty"`      // 回复前等待
}

// ToolCall 是一次工具调用。Arguments 为 JSON 对象，或已序列化的 JSON 字符串。
type ToolCall struct {
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// Message 是记录下来的请求消息（content 片段数组已拼接为文本）。
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"toolCalls,omitempty"`
	ToolCallID string     `json:"toolCallId,omitempty"`
}

// Request 是一次已记录的模型请求。
type Request struct {
	At       time.Time `json:"at"`
	Model    string    `json:"model"`
	Stream   bool      `json:"stream"`
	Messages []Message `json:"messages"`
	Tools    []string  `json:"tools,omitempty"`
	Case     string    `json:"case,omitempty"`
	Turn     int       `json:"turn"`
	Error    string    `json:"error,omitempty"`
}

// Options 是假服务的选项。
type Options struct {
	Script    Script
	APIKey    string // 非空时要求 Authorization: Bearer <APIKey>
	ChunkSize int    // 流式输出每个分片的字符数，默认 8
}

// Server 是假服务；实现 http.Handler。URL 只在 Start 启动时设置。
type Server struct {
	URL string

	apiKey string
	chunk  int

	mu     sync.Mutex
	script Script
	reqs   []Request
	seq    int
}

// Validate 检查脚本结构。
func (s Script) Validate() error {
	seen := map[string]bool{}
	for i, c := range s.Cases {
		if c.Name == "" {
			return fmt.Errorf("第 %d 个用例缺少 name", i+1)
		}
		if seen[c.Name] {
			return fmt.Errorf("用例名重复：%s", c.Name)
		}
		seen[c.Name] = true
		if c.Model == "" && c.Match == "" {
			return fmt.Errorf("用例 %s：model 与 match 至少填一个", c.Name)
		}
		if len(c.Turns) == 0 {
			return fmt.Errorf("用例 %s 没有 turns", c.Name)
		}
		for j, t := range c.Turns {
			for _, tc := range t.ToolCalls {
				if tc.Name == "" {
					return fmt.Errorf("用例 %s 第 %d 轮：工具调用缺少 name", c.Name, j+1)
				}
				if _, err := argumentsText(tc.Arguments); err != nil {
					return fmt.Errorf("用例 %s 第 %d 轮工具 %s：%w", c.Name, j+1, tc.Name, err)
				}
			}
		}
	}
	return nil
}

// LoadScript 读取 JSON 脚本文件并校验。
func LoadScript(path string) (Script, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Script{}, fmt.Errorf("读取脚本：%w", err)
	}
	var s Script
	if err := json.Unmarshal(b, &s); err != nil {
		return Script{}, fmt.Errorf("解析脚本 %s：%w", path, err)
	}
	if err := s.Validate(); err != nil {
		return Script{}, fmt.Errorf("脚本 %s：%w", path, err)
	}
	return s, nil
}

// New 创建假服务（脚本不合法时 panic：脚本由测试代码给出）。
func New(o Options) *Server {
	if err := o.Script.Validate(); err != nil {
		panic(err)
	}
	if o.ChunkSize <= 0 {
		o.ChunkSize = 8
	}
	return &Server{apiKey: o.APIKey, chunk: o.ChunkSize, script: o.Script}
}

// Start 以 httptest 启动假服务，测试结束时关闭；URL 为服务根地址（模型 base_url 可用 URL + "/v1"）。
func Start(t testing.TB, o Options) *Server {
	t.Helper()
	s := New(o)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	s.URL = ts.URL
	return s
}

// SetScript 替换脚本。
func (s *Server) SetScript(sc Script) error {
	if err := sc.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.script = sc
	return nil
}

// Requests 返回已记录的模型请求（副本）。
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.reqs...)
}

// Errors 返回全部失败请求的原因（未命中、脚本用完、ExpectLast 不满足）。
func (s *Server) Errors() []string {
	var out []string
	for _, r := range s.Requests() {
		if r.Error != "" {
			out = append(out, r.Error)
		}
	}
	return out
}

// Reset 清空记录。
func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = nil
}

// ServeHTTP 实现 http.Handler。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case p == "/_fakellm/healthz":
		w.WriteHeader(http.StatusOK)
	case p == "/_fakellm/requests" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, s.Requests())
	case p == "/_fakellm/reset" && r.Method == http.MethodPost:
		s.Reset()
		w.WriteHeader(http.StatusNoContent)
	case p == "/_fakellm/script" && (r.Method == http.MethodPost || r.Method == http.MethodPut):
		var sc Script
		if err := json.NewDecoder(r.Body).Decode(&sc); err != nil {
			apiError(w, http.StatusBadRequest, "脚本不是合法 JSON："+err.Error())
			return
		}
		if err := s.SetScript(sc); err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case strings.HasSuffix(p, "/chat/completions") && r.Method == http.MethodPost:
		s.chat(w, r)
	case strings.HasSuffix(p, "/models") && r.Method == http.MethodGet:
		s.models(w)
	default:
		apiError(w, http.StatusNotFound, "fakellm 不支持："+r.Method+" "+p)
	}
}

func (s *Server) models(w http.ResponseWriter) {
	s.mu.Lock()
	data := []map[string]any{{"id": "fake", "object": "model", "owned_by": "fakellm"}}
	for _, c := range s.script.Cases {
		if c.Model != "" {
			data = append(data, map[string]any{"id": c.Model, "object": "model", "owned_by": "fakellm"})
		}
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// chatRequest 是 Chat Completions 请求中用到的部分。
type chatRequest struct {
	Model         string `json:"model"`
	Stream        bool   `json:"stream"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
	Messages []struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		ToolCallID string          `json:"tool_call_id"`
		ToolCalls  []struct {
			ID       string `json:"id"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	} `json:"messages"`
	Tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tools"`
}

// contentText 把 content（字符串或片段数组）拼接为文本。
func contentText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Text)
		}
		return b.String()
	}
	return string(raw)
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	if s.apiKey != "" && r.Header.Get("Authorization") != "Bearer "+s.apiKey {
		apiError(w, http.StatusUnauthorized, "API key 无效")
		return
	}
	var in chatRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		apiError(w, http.StatusBadRequest, "请求不是合法的 Chat Completions JSON："+err.Error())
		return
	}
	rec := Request{At: time.Now(), Model: in.Model, Stream: in.Stream}
	for _, t := range in.Tools {
		rec.Tools = append(rec.Tools, t.Function.Name)
	}
	assistants := 0
	firstUser := ""
	for _, m := range in.Messages {
		msg := Message{Role: m.Role, Content: contentText(m.Content), ToolCallID: m.ToolCallID}
		for _, tc := range m.ToolCalls {
			args, _ := json.Marshal(tc.Function.Arguments)
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: args})
		}
		if m.Role == "assistant" {
			assistants++
		}
		if m.Role == "user" && firstUser == "" {
			firstUser = msg.Content
		}
		rec.Messages = append(rec.Messages, msg)
	}

	turn, err := s.pick(&rec, in.Model, firstUser, assistants)
	s.mu.Lock()
	s.seq++
	id := fmt.Sprintf("chatcmpl-fake-%d", s.seq)
	if err != nil {
		rec.Error = err.Error()
	}
	s.reqs = append(s.reqs, rec)
	s.mu.Unlock()
	if err != nil {
		apiError(w, http.StatusBadRequest, "fakellm："+err.Error())
		return
	}

	if turn.DelayMs > 0 {
		select {
		case <-time.After(time.Duration(turn.DelayMs) * time.Millisecond):
		case <-r.Context().Done():
			return
		}
	}
	if turn.Status != 0 {
		apiError(w, turn.Status, turn.Error)
		return
	}
	calls := make([]outCall, len(turn.ToolCalls))
	for i, tc := range turn.ToolCalls {
		args, _ := argumentsText(tc.Arguments)
		cid := tc.ID
		if cid == "" {
			cid = fmt.Sprintf("call_%s_%d_%d", rec.Case, rec.Turn, i)
		}
		calls[i] = outCall{id: cid, name: tc.Name, args: args}
	}
	finish := turn.FinishReason
	if finish == "" {
		finish = "stop"
		if len(calls) > 0 {
			finish = "tool_calls"
		}
	}
	usage := map[string]any{"prompt_tokens": tokens(rec), "completion_tokens": completionTokens(turn.Text, calls)}
	usage["total_tokens"] = usage["prompt_tokens"].(int) + usage["completion_tokens"].(int)

	if !in.Stream {
		if turn.Error != "" {
			apiError(w, http.StatusInternalServerError, turn.Error)
			return
		}
		msg := map[string]any{"role": "assistant", "content": turn.Text}
		if len(calls) > 0 {
			tcs := make([]map[string]any, len(calls))
			for i, c := range calls {
				tcs[i] = map[string]any{"id": c.id, "type": "function", "function": map[string]any{"name": c.name, "arguments": c.args}}
			}
			msg["tool_calls"] = tcs
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id": id, "object": "chat.completion", "created": time.Now().Unix(), "model": in.Model,
			"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
			"usage":   usage,
		})
		return
	}
	s.stream(w, id, in, turn, calls, finish, usage)
}

type outCall struct{ id, name, args string }

// pick 按规则选出用例与轮次。
func (s *Server) pick(rec *Request, model, firstUser string, n int) (Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var c *Case
	for i := range s.script.Cases {
		if cs := &s.script.Cases[i]; cs.Model != "" && cs.Model == model {
			c = cs
			break
		}
	}
	if c == nil {
		for i := range s.script.Cases {
			if cs := &s.script.Cases[i]; cs.Match != "" && strings.Contains(firstUser, cs.Match) {
				c = cs
				break
			}
		}
	}
	if c == nil {
		return Turn{}, fmt.Errorf("没有匹配的用例（model=%q，首条用户消息=%q）", model, firstUser)
	}
	rec.Case, rec.Turn = c.Name, n
	if n >= len(c.Turns) {
		return Turn{}, fmt.Errorf("用例 %s 的脚本已用完（第 %d 次调用，共 %d 轮）", c.Name, n+1, len(c.Turns))
	}
	t := c.Turns[n]
	if t.ExpectLast != "" {
		last := ""
		if k := len(rec.Messages); k > 0 {
			last = rec.Messages[k-1].Content
		}
		if !strings.Contains(last, t.ExpectLast) {
			return Turn{}, fmt.Errorf("用例 %s 第 %d 轮：最后一条消息应包含 %q，实际为 %q", c.Name, n+1, t.ExpectLast, last)
		}
	}
	return t, nil
}

func (s *Server) stream(w http.ResponseWriter, id string, in chatRequest, turn Turn, calls []outCall, finish string, usage map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	created := time.Now().Unix()
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		if fl != nil {
			fl.Flush()
		}
	}
	chunk := func(delta map[string]any, finish any) map[string]any {
		return map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": in.Model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
	}
	send(chunk(map[string]any{"role": "assistant", "content": ""}, nil))
	for _, piece := range split(turn.Text, s.chunk) {
		send(chunk(map[string]any{"content": piece}, nil))
	}
	if turn.Error != "" {
		send(map[string]any{"error": map[string]any{"message": turn.Error, "type": "server_error"}})
		return
	}
	for i, c := range calls {
		send(chunk(map[string]any{"tool_calls": []any{map[string]any{"index": i, "id": c.id, "type": "function",
			"function": map[string]any{"name": c.name, "arguments": ""}}}}, nil))
		for _, piece := range split(c.args, s.chunk) {
			send(chunk(map[string]any{"tool_calls": []any{map[string]any{"index": i, "function": map[string]any{"arguments": piece}}}}, nil))
		}
	}
	send(chunk(map[string]any{}, finish))
	if in.StreamOptions != nil && in.StreamOptions.IncludeUsage {
		send(map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": in.Model,
			"choices": []any{}, "usage": usage})
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	if fl != nil {
		fl.Flush()
	}
}

// argumentsText 把脚本中的参数（JSON 对象或 JSON 字符串）转为 arguments 文本。
func argumentsText(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "{}", nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", errors.New("arguments 应为 JSON 对象或 JSON 字符串")
	}
	b, _ := json.Marshal(obj)
	return string(b), nil
}

// split 按 n 个字符（rune）切分文本。
func split(s string, n int) []string {
	var out []string
	for s != "" {
		i, k := 0, 0
		for i < len(s) && k < n {
			_, size := utf8.DecodeRuneInString(s[i:])
			i += size
			k++
		}
		out = append(out, s[:i])
		s = s[i:]
	}
	return out
}

// tokens 粗略估计提示 token 数（确定性：字符数 / 4 + 1）。
func tokens(r Request) int {
	n := 0
	for _, m := range r.Messages {
		n += utf8.RuneCountInString(m.Content)
	}
	return n/4 + 1
}

func completionTokens(text string, calls []outCall) int {
	n := utf8.RuneCountInString(text)
	for _, c := range calls {
		n += len(c.args)
	}
	return n/4 + 1
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func apiError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": map[string]any{"message": msg, "type": "fakellm_error"}})
}
