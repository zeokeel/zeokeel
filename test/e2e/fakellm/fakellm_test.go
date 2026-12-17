package fakellm

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chunk 是流式响应中的一个 chat.completion.chunk。
type chunk struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Choices []struct {
		Delta struct {
			Role      string `json:"role"`
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// streamResult 把流式响应还原为文本、工具调用与结束原因。
type streamResult struct {
	text   string
	calls  map[int]*ToolCallOut
	finish string
	usage  bool
	done   bool
	errMsg string
	chunks int
}

// ToolCallOut 是还原后的工具调用（测试用）。
type ToolCallOut struct {
	ID, Name, Args string
}

func readStream(t *testing.T, r io.Reader) streamResult {
	t.Helper()
	res := streamResult{calls: map[int]*ToolCallOut{}}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		data, ok := strings.CutPrefix(line, "data: ")
		require.True(t, ok, "非 data 行：%q", line)
		if data == "[DONE]" {
			res.done = true
			continue
		}
		var ch chunk
		require.NoError(t, json.Unmarshal([]byte(data), &ch), data)
		res.chunks++
		if ch.Error != nil {
			res.errMsg = ch.Error.Message
		}
		if ch.Usage != nil {
			res.usage = true
		}
		for _, c := range ch.Choices {
			res.text += c.Delta.Content
			for _, tc := range c.Delta.ToolCalls {
				cl := res.calls[tc.Index]
				if cl == nil {
					cl = &ToolCallOut{}
					res.calls[tc.Index] = cl
				}
				if tc.ID != "" {
					cl.ID = tc.ID
				}
				if tc.Function.Name != "" {
					cl.Name = tc.Function.Name
				}
				cl.Args += tc.Function.Arguments
			}
			if c.FinishReason != nil {
				res.finish = *c.FinishReason
			}
		}
	}
	require.NoError(t, sc.Err())
	return res
}

func post(t *testing.T, url string, body any, key string) *http.Response {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequest("POST", url, strings.NewReader(string(b)))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func userMsg(text string) map[string]any { return map[string]any{"role": "user", "content": text} }

func scriptOf(cases ...Case) Script { return Script{Cases: cases} }

func TestStreamTextChunked(t *testing.T) {
	s := Start(t, Options{ChunkSize: 3, Script: scriptOf(Case{Name: "c1", Match: "你好", Turns: []Turn{{Text: "这是一个较长的回复文本"}}})})
	resp := post(t, s.URL+"/v1/chat/completions", map[string]any{
		"model": "m", "stream": true, "stream_options": map[string]any{"include_usage": true},
		"messages": []any{map[string]any{"role": "system", "content": "sys"}, userMsg("你好呀")},
	}, "")
	require.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"))
	r := readStream(t, resp.Body)
	assert.Equal(t, "这是一个较长的回复文本", r.text)
	assert.Equal(t, "stop", r.finish)
	assert.True(t, r.done, "以 [DONE] 结束")
	assert.True(t, r.usage, "include_usage 时输出 usage")
	assert.Greater(t, r.chunks, 4, "文本按 ChunkSize 个字符分片输出")
}

func TestStreamToolCalls(t *testing.T) {
	s := Start(t, Options{ChunkSize: 4, Script: scriptOf(Case{Name: "c1", Match: "建应用", Turns: []Turn{{
		Text: "我先问一下",
		ToolCalls: []ToolCall{
			{Name: "ask_user", Arguments: json.RawMessage(`{"questions":[{"id":"q1","text":"需要审批吗？"}]}`)},
			{ID: "my-id", Name: "dsl_get", Arguments: json.RawMessage(`"{}"`)},
		},
	}}})})
	resp := post(t, s.URL+"/chat/completions", map[string]any{"model": "m", "stream": true, "messages": []any{userMsg("帮我建应用")}}, "")
	require.Equal(t, 200, resp.StatusCode)
	r := readStream(t, resp.Body)
	assert.Equal(t, "我先问一下", r.text)
	assert.Equal(t, "tool_calls", r.finish)
	assert.False(t, r.usage, "未要求 include_usage 时不输出 usage")
	require.Len(t, r.calls, 2)
	assert.Equal(t, "ask_user", r.calls[0].Name)
	assert.NotEmpty(t, r.calls[0].ID)
	assert.JSONEq(t, `{"questions":[{"id":"q1","text":"需要审批吗？"}]}`, r.calls[0].Args)
	assert.Equal(t, "my-id", r.calls[1].ID)
	assert.Equal(t, "{}", r.calls[1].Args, "JSON 字符串形式的参数原样输出")
}

func TestNonStream(t *testing.T) {
	s := Start(t, Options{Script: scriptOf(Case{Name: "c1", Match: "x", Turns: []Turn{{
		Text: "好的", ToolCalls: []ToolCall{{Name: "propose_changes", Arguments: json.RawMessage(`{"summary":"s"}`)}},
	}}})})
	resp := post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "m", "messages": []any{userMsg("x")}}, "")
	require.Equal(t, 200, resp.StatusCode)
	var out struct {
		Object  string `json:"object"`
		Choices []struct {
			Message struct {
				Role      string `json:"role"`
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	assert.Equal(t, "chat.completion", out.Object)
	require.Len(t, out.Choices, 1)
	c := out.Choices[0]
	assert.Equal(t, "assistant", c.Message.Role)
	assert.Equal(t, "好的", c.Message.Content)
	assert.Equal(t, "tool_calls", c.FinishReason)
	require.Len(t, c.Message.ToolCalls, 1)
	assert.Equal(t, "function", c.Message.ToolCalls[0].Type)
	assert.Equal(t, "propose_changes", c.Message.ToolCalls[0].Function.Name)
	assert.JSONEq(t, `{"summary":"s"}`, c.Message.ToolCalls[0].Function.Arguments)
	assert.Positive(t, out.Usage.PromptTokens)
}

// 轮次按请求历史中 assistant 消息的条数选取：无状态，同一用例可被多个会话并行使用。
func TestTurnSelectedByAssistantCount(t *testing.T) {
	s := Start(t, Options{Script: scriptOf(Case{Name: "c1", Match: "需求", Turns: []Turn{
		{ToolCalls: []ToolCall{{Name: "propose_changes", Arguments: json.RawMessage(`{"n":1}`)}}},
		{ExpectLast: "error", ToolCalls: []ToolCall{{Name: "propose_changes", Arguments: json.RawMessage(`{"n":2}`)}}},
		{Text: "完成"},
	}})})
	call := func(msgs ...any) streamResult {
		resp := post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "m", "stream": true, "messages": msgs}, "")
		require.Equal(t, 200, resp.StatusCode)
		return readStream(t, resp.Body)
	}
	r := call(userMsg("需求：报销"))
	assert.JSONEq(t, `{"n":1}`, r.calls[0].Args)

	asst := map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{
		"id": "a", "type": "function", "function": map[string]any{"name": "propose_changes", "arguments": "{}"}}}}
	r = call(userMsg("需求：报销"), asst, map[string]any{"role": "tool", "tool_call_id": "a", "content": `{"errors":[{"message":"error: 缺少 title"}]}`})
	assert.JSONEq(t, `{"n":2}`, r.calls[0].Args)

	r = call(userMsg("需求：报销"), asst, map[string]any{"role": "tool", "tool_call_id": "a", "content": "x"}, asst,
		map[string]any{"role": "tool", "tool_call_id": "a", "content": `{"valid":true}`})
	assert.Equal(t, "完成", r.text)

	reqs := s.Requests()
	require.Len(t, reqs, 3)
	assert.Equal(t, "c1", reqs[1].Case)
	assert.Equal(t, 1, reqs[1].Turn)
	assert.Empty(t, reqs[1].Error)
	assert.Equal(t, "tool", reqs[1].Messages[2].Role)
	assert.Equal(t, "a", reqs[1].Messages[2].ToolCallID)
	assert.Equal(t, "propose_changes", reqs[1].Messages[1].ToolCalls[0].Name)
}

func TestExpectLastMismatchFails(t *testing.T) {
	s := Start(t, Options{Script: scriptOf(Case{Name: "c1", Match: "q", Turns: []Turn{{ExpectLast: "必须出现", Text: "x"}}})})
	resp := post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "m", "stream": true, "messages": []any{userMsg("q")}}, "")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	reqs := s.Requests()
	require.Len(t, reqs, 1)
	assert.Contains(t, reqs[0].Error, "必须出现")
	assert.NotEmpty(t, s.Errors())
}

func TestCaseByModelAndUnmatched(t *testing.T) {
	s := Start(t, Options{Script: scriptOf(
		Case{Name: "by-model", Model: "e2e-10", Turns: []Turn{{Text: "按模型"}}},
		Case{Name: "by-match", Match: "关键字", Turns: []Turn{{Text: "按内容"}}},
	)})
	resp := post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "e2e-10", "stream": true, "messages": []any{userMsg("关键字")}}, "")
	assert.Equal(t, "按模型", readStream(t, resp.Body).text, "model 优先于内容匹配")

	resp = post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "other", "stream": true,
		"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "含关键字的数组内容"}}}}}, "")
	assert.Equal(t, "按内容", readStream(t, resp.Body).text, "content 为片段数组时也能匹配")

	resp = post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "other", "messages": []any{userMsg("无关")}}, "")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Contains(t, s.Requests()[2].Error, "没有匹配")
}

func TestScriptExhausted(t *testing.T) {
	s := Start(t, Options{Script: scriptOf(Case{Name: "c1", Match: "q", Turns: []Turn{{Text: "x"}}})})
	resp := post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "m",
		"messages": []any{userMsg("q"), map[string]any{"role": "assistant", "content": "x"}, userMsg("再来")}}, "")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Contains(t, s.Requests()[0].Error, "脚本已用完")
}

func TestErrorTurns(t *testing.T) {
	s := Start(t, Options{Script: scriptOf(
		Case{Name: "http", Match: "http", Turns: []Turn{{Status: 503, Error: "过载"}}},
		Case{Name: "stream", Match: "stream", Turns: []Turn{{Text: "半截", Error: "中途出错"}}},
	)})
	resp := post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "m", "stream": true, "messages": []any{userMsg("http")}}, "")
	assert.Equal(t, 503, resp.StatusCode)
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&e))
	assert.Equal(t, "过载", e.Error.Message)

	resp = post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "m", "stream": true, "messages": []any{userMsg("stream")}}, "")
	require.Equal(t, 200, resp.StatusCode)
	r := readStream(t, resp.Body)
	assert.Equal(t, "半截", r.text)
	assert.Equal(t, "中途出错", r.errMsg)
	assert.False(t, r.done)
}

func TestAPIKey(t *testing.T) {
	s := Start(t, Options{APIKey: "sk-test", Script: scriptOf(Case{Name: "c", Match: "q", Turns: []Turn{{Text: "x"}}})})
	resp := post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "m", "messages": []any{userMsg("q")}}, "wrong")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	resp = post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "m", "messages": []any{userMsg("q")}}, "sk-test")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Len(t, s.Requests(), 1, "鉴权失败的请求不记录为模型调用")
}

func TestRecordsToolsAndStream(t *testing.T) {
	s := Start(t, Options{Script: scriptOf(Case{Name: "c", Match: "q", Turns: []Turn{{Text: "x"}}})})
	post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "m1", "stream": true, "messages": []any{userMsg("q")},
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "dsl_get", "parameters": map[string]any{}}},
			map[string]any{"type": "function", "function": map[string]any{"name": "propose_changes"}}}}, "")
	r := s.Requests()[0]
	assert.Equal(t, "m1", r.Model)
	assert.True(t, r.Stream)
	assert.Equal(t, []string{"dsl_get", "propose_changes"}, r.Tools)
	assert.Equal(t, "q", r.Messages[0].Content)
}

// 控制接口供 Playwright 等非 Go 测试使用：替换脚本、读取记录、清空记录。
func TestControlAPI(t *testing.T) {
	s := Start(t, Options{})
	resp := post(t, s.URL+"/_fakellm/script", scriptOf(Case{Name: "c", Match: "q", Turns: []Turn{{Text: "来自控制接口"}}}), "")
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	resp = post(t, s.URL+"/v1/chat/completions", map[string]any{"model": "m", "stream": true, "messages": []any{userMsg("q")}}, "")
	assert.Equal(t, "来自控制接口", readStream(t, resp.Body).text)

	g, err := http.Get(s.URL + "/_fakellm/requests")
	require.NoError(t, err)
	defer g.Body.Close()
	var reqs []Request
	require.NoError(t, json.NewDecoder(g.Body).Decode(&reqs))
	require.Len(t, reqs, 1)
	assert.Equal(t, "c", reqs[0].Case)

	resp = post(t, s.URL+"/_fakellm/reset", map[string]any{}, "")
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Empty(t, s.Requests())

	resp = post(t, s.URL+"/_fakellm/script", map[string]any{"cases": "坏"}, "")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	h, err := http.Get(s.URL + "/_fakellm/healthz")
	require.NoError(t, err)
	h.Body.Close()
	assert.Equal(t, 200, h.StatusCode)

	m, err := http.Get(s.URL + "/v1/models")
	require.NoError(t, err)
	m.Body.Close()
	assert.Equal(t, 200, m.StatusCode)
}

func TestLoadScriptAndValidate(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s.json")
	require.NoError(t, os.WriteFile(p, []byte(`{"cases":[{"name":"a","match":"x","turns":[{"text":"hi"}]}]}`), 0o600))
	sc, err := LoadScript(p)
	require.NoError(t, err)
	assert.Equal(t, "hi", sc.Cases[0].Turns[0].Text)

	for _, bad := range []Script{
		{Cases: []Case{{Name: "", Match: "x", Turns: []Turn{{Text: "a"}}}}},
		{Cases: []Case{{Name: "a", Turns: []Turn{{Text: "a"}}}}},
		{Cases: []Case{{Name: "a", Match: "x"}}},
		{Cases: []Case{{Name: "a", Match: "x", Turns: []Turn{{Text: "a"}}}, {Name: "a", Match: "y", Turns: []Turn{{Text: "a"}}}}},
		{Cases: []Case{{Name: "a", Match: "x", Turns: []Turn{{ToolCalls: []ToolCall{{Name: "t", Arguments: json.RawMessage(`[1]`)}}}}}}},
	} {
		assert.Error(t, bad.Validate(), "%+v", bad)
	}
	_, err = LoadScript(filepath.Join(dir, "missing.json"))
	assert.Error(t, err)
}

// New 返回的 Handler 也可直接挂到 httptest（不经 Start）。
func TestHandlerDirect(t *testing.T) {
	s := New(Options{Script: scriptOf(Case{Name: "c", Match: "q", Turns: []Turn{{Text: "x"}}})})
	ts := httptest.NewServer(s)
	defer ts.Close()
	resp := post(t, ts.URL+"/v1/chat/completions", map[string]any{"model": "m", "messages": []any{userMsg("q")}}, "")
	assert.Equal(t, 200, resp.StatusCode)
	resp = post(t, ts.URL+"/v1/chat/completions", "不是对象", "")
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
}
