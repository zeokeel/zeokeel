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

// openAIResponsesProvider 调用 OpenAI Responses 接口（POST {base_url}/responses，流式，ADR-520）。
// base_url 含版本路径，例如 https://api.openai.com/v1。平台每次发送完整对话历史，因此请求带 store: false，
// 不使用服务端保存的对话（previous_response_id）。
type openAIResponsesProvider struct {
	s Settings
	d Doer
}

// responsesImagePart 构造 input_image 部件（data URI）。
func responsesImagePart(img Image) map[string]any {
	return map[string]any{"type": "input_image",
		"image_url": "data:" + img.MediaType + ";base64," + base64.StdEncoding.EncodeToString(img.Data)}
}

// responsesInput 把内部消息转换为 Responses 的 input 项：
// 用户文本与图片为 role = user 的消息（input_text / input_image），助手文本为 output_text，
// 工具调用为 function_call 项，工具结果为 function_call_output 项；工具结果带的图片以随后一条 user 消息交给模型（同 Chat Completions）。
// opaque 块（其他协议的思考块）忽略。
func responsesInput(msgs []Message) []map[string]any {
	var out []map[string]any
	for _, m := range msgs {
		var text []string
		var images, toolImages []Image
		var calls []map[string]any
		for _, b := range m.Content {
			switch b.Type {
			case BlockText:
				text = append(text, b.Text)
			case BlockImage:
				images = append(images, b.Images...)
			case BlockToolUse:
				calls = append(calls, map[string]any{"type": "function_call", "call_id": b.ID, "name": b.Name,
					"arguments": string(emptyObject(string(b.Input)))})
			case BlockToolResult:
				out = append(out, map[string]any{"type": "function_call_output", "call_id": b.ToolUseID, "output": b.Content})
				toolImages = append(toolImages, b.Images...)
			}
		}
		if len(toolImages) > 0 {
			parts := []any{map[string]any{"type": "input_text", "text": openAIToolImagesNote}}
			for _, img := range toolImages {
				parts = append(parts, responsesImagePart(img))
			}
			out = append(out, map[string]any{"role": RoleUser, "content": parts})
		}
		joined := strings.Join(text, "\n")
		if m.Role == RoleAssistant {
			if joined != "" {
				out = append(out, map[string]any{"role": RoleAssistant,
					"content": []any{map[string]any{"type": "output_text", "text": joined}}})
			}
			out = append(out, calls...)
			continue
		}
		var parts []any
		if joined != "" {
			parts = append(parts, map[string]any{"type": "input_text", "text": joined})
		}
		for _, img := range images {
			parts = append(parts, responsesImagePart(img))
		}
		if len(parts) > 0 {
			out = append(out, map[string]any{"role": m.Role, "content": parts})
		}
	}
	return out
}

// Stream 实现 Provider。
func (p *openAIResponsesProvider) Stream(ctx context.Context, req *Request, onText func(string)) (*Response, error) {
	body := map[string]any{
		"model": req.Model, "max_output_tokens": req.MaxTokens, "stream": true, "store": false,
		"input": responsesInput(req.Messages),
	}
	if req.System != "" {
		body["instructions"] = req.System
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, len(req.Tools))
		for i, t := range req.Tools {
			tools[i] = map[string]any{"type": "function", "name": t.Name, "description": t.Description,
				"parameters": emptyObject(string(t.InputSchema))}
		}
		body["tools"] = tools
	}
	applyModelParams(ProviderOpenAIResponses, body, p.s.Params)
	h := http.Header{}
	h.Set("Authorization", "Bearer "+p.s.APIKey)
	rc, err := postStream(ctx, p.d, p.s.BaseURL+"/responses", body, h)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return parseOpenAIResponses(rc, onText, ThinkingSinkFrom(ctx))
}

// responsesItem 是流事件中的输出项（只用到函数调用的字段）。
type responsesItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// responsesFinal 是 response.completed / incomplete / failed 事件中的 response 对象。
type responsesFinal struct {
	Status            string `json:"status"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Usage *struct {
		InputTokens        int64 `json:"input_tokens"`
		OutputTokens       int64 `json:"output_tokens"`
		InputTokensDetails *struct {
			CachedTokens int64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

// parseOpenAIResponses 解析 Responses 流：文本增量交给 onText，推理摘要 / 推理文本交给 onThinking（可为 nil），
// 函数调用按 output_index 排序；response.completed / response.incomplete 为结束，error / response.failed 为错误。
func parseOpenAIResponses(r io.Reader, onText, onThinking func(string)) (*Response, error) {
	resp := &Response{StopReason: StopEndTurn}
	var text strings.Builder
	type call struct {
		index          int
		id, name, item string
		args           strings.Builder
		done           bool
	}
	calls := map[string]*call{} // item id → 调用
	byIndex := map[int]*call{}
	finished := false
	err := readSSE(r, func(_, data string) error {
		var ev struct {
			Type        string          `json:"type"`
			Delta       string          `json:"delta"`
			ItemID      string          `json:"item_id"`
			OutputIndex *int            `json:"output_index"`
			Item        *responsesItem  `json:"item"`
			Message     string          `json:"message"`
			Response    *responsesFinal `json:"response"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return streamError("无法解析流数据：" + err.Error())
		}
		lookup := func() *call {
			if c := calls[ev.ItemID]; c != nil {
				return c
			}
			if ev.OutputIndex != nil {
				return byIndex[*ev.OutputIndex]
			}
			return nil
		}
		switch ev.Type {
		case "response.output_text.delta":
			if ev.Delta != "" {
				text.WriteString(ev.Delta)
				if onText != nil {
					onText(ev.Delta)
				}
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if onThinking != nil && ev.Delta != "" {
				onThinking(ev.Delta)
			}
		case "response.output_item.added", "response.output_item.done":
			if ev.Item == nil || ev.Item.Type != "function_call" {
				return nil
			}
			c := calls[ev.Item.ID]
			if c == nil {
				c = &call{item: ev.Item.ID, index: len(byIndex)}
				if ev.OutputIndex != nil {
					c.index = *ev.OutputIndex
				}
				calls[ev.Item.ID] = c
				byIndex[c.index] = c
			}
			if ev.Item.CallID != "" {
				c.id = ev.Item.CallID
			}
			if ev.Item.Name != "" {
				c.name = ev.Item.Name
			}
			// 完成事件带完整参数：以它为准（增量可能缺失）。
			if ev.Type == "response.output_item.done" {
				c.args.Reset()
				c.args.WriteString(ev.Item.Arguments)
				c.done = true
			} else if ev.Item.Arguments != "" {
				c.args.WriteString(ev.Item.Arguments)
			}
		case "response.function_call_arguments.delta":
			if c := lookup(); c != nil && !c.done {
				c.args.WriteString(ev.Delta)
			}
		case "error":
			msg := ev.Message
			if msg == "" {
				msg = data
			}
			return streamError(msg)
		case "response.failed":
			msg := "回复失败"
			if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
				msg = ev.Response.Error.Message
			}
			return streamError(msg)
		case "response.completed", "response.incomplete":
			finished = true
			if f := ev.Response; f != nil {
				if f.IncompleteDetails != nil {
					switch f.IncompleteDetails.Reason {
					case "max_output_tokens":
						resp.StopReason = StopMaxTokens
					case "content_filter":
						resp.StopReason = StopRefusal
					}
				}
				if u := f.Usage; u != nil {
					// input_tokens 含命中缓存的部分：拆出为缓存读（ADR-281）。
					var cached int64
					if u.InputTokensDetails != nil {
						cached = min(max(u.InputTokensDetails.CachedTokens, 0), u.InputTokens)
					}
					resp.Usage = Usage{InputTokens: u.InputTokens - cached, OutputTokens: u.OutputTokens, CacheReadTokens: cached}
				}
			}
			return errStreamDone
		}
		return nil
	})
	if err := finishStream(err, finished); err != nil {
		return nil, err
	}
	if text.Len() > 0 {
		resp.Content = append(resp.Content, TextBlock(text.String()))
	}
	idx := make([]int, 0, len(byIndex))
	for i := range byIndex {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		c := byIndex[i]
		input, bad, msg := toolInput(c.args.String())
		resp.Content = append(resp.Content, Block{Type: BlockToolUse, ID: c.id, Name: c.name, Input: input, InvalidInput: bad, InputError: msg})
	}
	if len(byIndex) > 0 && resp.StopReason != StopMaxTokens {
		resp.StopReason = StopToolUse
	}
	return resp, nil
}
