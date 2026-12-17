package assistant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
)

// openAIProvider 调用 OpenAI 兼容的 Chat Completions 接口（POST {base_url}/chat/completions，流式）。
// base_url 含版本路径，例如 https://dashscope.example.com/compatible-mode/v1。
type openAIProvider struct {
	s Settings
	d Doer
}

type openAIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// openAIToolImagesNote 是 read_file 读到的图片随后那条 user 消息的说明（tool 消息只能是文本，ADR-432）。
const openAIToolImagesNote = "上面工具读取到的图片："

// openAIImagePart 构造 image_url 部件（data URI）。
func openAIImagePart(img Image) map[string]any {
	return map[string]any{"type": "image_url", "image_url": map[string]any{
		"url": "data:" + img.MediaType + ";base64," + base64.StdEncoding.EncodeToString(img.Data)}}
}

// openAIMessages 把内部消息转换为 Chat Completions 消息：tool_result 拆成 role = tool 的消息，
// 同一条用户消息中的文本放在工具结果之后；opaque 块忽略。
// 图片（ADR-432）：用户消息的图片块使 content 变为 [text, image_url…] 数组；工具结果带的图片（read_file 读图）
// 以紧随工具消息之后的一条 user 消息交给模型。
func openAIMessages(system string, msgs []Message) []map[string]any {
	var out []map[string]any
	if system != "" {
		out = append(out, map[string]any{"role": "system", "content": system})
	}
	for _, m := range msgs {
		var text []string
		var calls []openAIToolCall
		var images, toolImages []Image
		for _, b := range m.Content {
			switch b.Type {
			case BlockText:
				text = append(text, b.Text)
			case BlockImage:
				images = append(images, b.Images...)
			case BlockToolUse:
				var c openAIToolCall
				c.ID, c.Type = b.ID, "function"
				c.Function.Name, c.Function.Arguments = b.Name, string(emptyObject(string(b.Input)))
				calls = append(calls, c)
			case BlockToolResult:
				out = append(out, map[string]any{"role": "tool", "tool_call_id": b.ToolUseID, "content": b.Content})
				toolImages = append(toolImages, b.Images...)
			}
		}
		if len(toolImages) > 0 {
			parts := []any{map[string]any{"type": "text", "text": openAIToolImagesNote}}
			for _, img := range toolImages {
				parts = append(parts, openAIImagePart(img))
			}
			out = append(out, map[string]any{"role": RoleUser, "content": parts})
		}
		if len(text) == 0 && len(calls) == 0 && len(images) == 0 {
			continue
		}
		msg := map[string]any{"role": m.Role, "content": strings.Join(text, "\n")}
		if len(images) > 0 {
			var parts []any
			if t := strings.Join(text, "\n"); t != "" {
				parts = append(parts, map[string]any{"type": "text", "text": t})
			}
			for _, img := range images {
				parts = append(parts, openAIImagePart(img))
			}
			msg["content"] = parts
		}
		if len(calls) > 0 {
			msg["tool_calls"] = calls
		}
		out = append(out, msg)
	}
	return out
}

// Stream 实现 Provider。
func (p *openAIProvider) Stream(ctx context.Context, req *Request, onText func(string)) (*Response, error) {
	body := map[string]any{
		"model": req.Model, "max_tokens": req.MaxTokens, "stream": true,
		"stream_options": map[string]any{"include_usage": true},
		"messages":       openAIMessages(req.System, req.Messages),
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, t := range req.Tools {
			tools[i] = map[string]any{"type": "function", "function": map[string]any{
				"name": t.Name, "description": t.Description, "parameters": emptyObject(string(t.InputSchema))}}
		}
		body["tools"] = tools
	}
	h := http.Header{}
	h.Set("Authorization", "Bearer "+p.s.APIKey)
	rc, err := postStream(ctx, p.d, p.s.BaseURL+"/chat/completions", body, h)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return parseOpenAIWith(rc, onText, ThinkingSinkFrom(ctx))
}

func parseOpenAI(r io.Reader, onText func(string)) (*Response, error) {
	return parseOpenAIWith(r, onText, nil)
}

// parseOpenAIWith 解析 OpenAI 兼容流；onThinking 收到 delta.reasoning_content / delta.reasoning（可为 nil，ADR-325）。
// 推理内容只外送，不进入回复正文，也不回传模型。
func parseOpenAIWith(r io.Reader, onText, onThinking func(string)) (*Response, error) {
	resp := &Response{StopReason: StopEndTurn}
	var text strings.Builder
	type call struct {
		id, name string
		args     strings.Builder
	}
	calls := map[int]*call{}
	last := -1        // 最近一个工具调用的序号（片段不带 index 时使用）
	finished := false // 部分网关不发送 [DONE]：收到 finish_reason 即视为完整
	err := readSSE(r, func(_, data string) error {
		if strings.TrimSpace(data) == "[DONE]" {
			return errStreamDone
		}
		var ch struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					ToolCalls        []struct {
						Index    *int   `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens        int64 `json:"prompt_tokens"`
				CompletionTokens    int64 `json:"completion_tokens"`
				PromptTokensDetails *struct {
					CachedTokens int64 `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				PromptCacheHitTokens int64 `json:"prompt_cache_hit_tokens"` // DeepSeek 等网关
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return streamError("无法解析流数据：" + err.Error())
		}
		if ch.Error != nil {
			return streamError(ch.Error.Message)
		}
		// stream_options.include_usage：usage 通常在最后一个 choices 为空的片段中；部分网关每个片段都带累计值，
		// 或在结尾补一个全零的 usage——全零不覆盖已读到的值。
		if u := ch.Usage; u != nil && (u.PromptTokens != 0 || u.CompletionTokens != 0) {
			// prompt_tokens 含命中缓存的部分：拆出为缓存读，InputTokens 只记未命中部分（ADR-281）。
			cached := u.PromptCacheHitTokens
			if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
				cached = u.PromptTokensDetails.CachedTokens
			}
			cached = min(max(cached, 0), u.PromptTokens)
			resp.Usage = Usage{InputTokens: u.PromptTokens - cached, OutputTokens: u.CompletionTokens, CacheReadTokens: cached}
		}
		for _, c := range ch.Choices {
			if onThinking != nil {
				if c.Delta.ReasoningContent != "" {
					onThinking(c.Delta.ReasoningContent)
				} else if c.Delta.Reasoning != "" {
					onThinking(c.Delta.Reasoning)
				}
			}
			if c.Delta.Content != "" {
				text.WriteString(c.Delta.Content)
				if onText != nil {
					onText(c.Delta.Content)
				}
			}
			for _, tc := range c.Delta.ToolCalls {
				// 部分网关的片段不带 index：带新 id 的片段开始一个新调用，否则续接上一个调用。
				i := last
				switch {
				case tc.Index != nil:
					i = *tc.Index
				case last < 0 || (tc.ID != "" && calls[last].id != "" && calls[last].id != tc.ID):
					i = len(calls)
					for calls[i] != nil {
						i++
					}
				}
				last = i
				cl := calls[i]
				if cl == nil {
					cl = &call{}
					calls[i] = cl
				}
				if tc.ID != "" {
					cl.id = tc.ID
				}
				if tc.Function.Name != "" {
					cl.name = tc.Function.Name
				}
				cl.args.WriteString(tc.Function.Arguments)
			}
			if c.FinishReason != nil {
				finished = true
				switch *c.FinishReason {
				case "tool_calls", "function_call":
					resp.StopReason = StopToolUse
				case "length":
					resp.StopReason = StopMaxTokens
				case "content_filter":
					resp.StopReason = StopRefusal
				default:
					resp.StopReason = StopEndTurn
				}
			}
		}
		return nil
	})
	if err := finishStream(err, finished); err != nil {
		return nil, err
	}
	if text.Len() > 0 {
		resp.Content = append(resp.Content, TextBlock(text.String()))
	}
	idx := make([]int, 0, len(calls))
	for i := range calls {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		c := calls[i]
		input, bad, msg := toolInput(c.args.String())
		resp.Content = append(resp.Content, Block{Type: BlockToolUse, ID: c.id, Name: c.name, Input: input, InvalidInput: bad, InputError: msg})
	}
	// 部分网关有工具调用时 finish_reason 仍为 stop：视为工具调用。达到输出上限（length）时工具参数不完整，保持 max_tokens。
	if len(calls) > 0 && resp.StopReason != StopMaxTokens {
		resp.StopReason = StopToolUse
	}
	return resp, nil
}
