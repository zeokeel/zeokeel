package assistant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// anthropicVersion 是 Anthropic Messages API 的版本头。
const anthropicVersion = "2026-10-21"

// anthropicProvider 调用 Anthropic Messages API（POST {base_url}/v1/messages，流式）。
type anthropicProvider struct {
	s Settings
	d Doer
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// anthropicImage 构造 Anthropic 的 base64 图片块。
func anthropicImage(img Image) map[string]any {
	return map[string]any{"type": "image", "source": map[string]any{
		"type": "base64", "media_type": img.MediaType, "data": base64.StdEncoding.EncodeToString(img.Data)}}
}

func anthropicBlocks(bs []Block) []any {
	out := make([]any, 0, len(bs))
	for _, b := range bs {
		switch b.Type {
		case BlockText:
			out = append(out, map[string]any{"type": "text", "text": b.Text})
		case BlockToolUse:
			out = append(out, map[string]any{"type": "tool_use", "id": b.ID, "name": b.Name, "input": emptyObject(string(b.Input))})
		case BlockToolResult:
			m := map[string]any{"type": "tool_result", "tool_use_id": b.ToolUseID, "content": b.Content}
			if len(b.Images) > 0 { // 带图片：content 改为 [文本, 图片…]
				parts := []any{map[string]any{"type": "text", "text": b.Content}}
				for _, img := range b.Images {
					parts = append(parts, anthropicImage(img))
				}
				m["content"] = parts
			}
			if b.IsError {
				m["is_error"] = true
			}
			out = append(out, m)
		case BlockImage:
			for _, img := range b.Images {
				out = append(out, anthropicImage(img))
			}
		case BlockOpaque:
			if b.Provider == ProviderAnthropic {
				out = append(out, b.Raw) // 思考块原样传回
			}
		}
	}
	return out
}

// Stream 实现 Provider。
func (p *anthropicProvider) Stream(ctx context.Context, req *Request, onText func(string)) (*Response, error) {
	body := map[string]any{"model": req.Model, "max_tokens": req.MaxTokens, "stream": true}
	if req.System != "" {
		body["system"] = req.System
	}
	msgs := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		if c := anthropicBlocks(m.Content); len(c) > 0 {
			msgs = append(msgs, map[string]any{"role": m.Role, "content": c})
		}
	}
	body["messages"] = msgs
	if len(req.Tools) > 0 {
		tools := make([]anthropicTool, len(req.Tools))
		for i, t := range req.Tools {
			tools[i] = anthropicTool{Name: t.Name, Description: t.Description, InputSchema: emptyObject(string(t.InputSchema))}
		}
		body["tools"] = tools
	}
	h := http.Header{}
	h.Set("x-api-key", p.s.APIKey)
	h.Set("anthropic-version", anthropicVersion)
	rc, err := postStream(ctx, p.d, p.s.BaseURL+"/v1/messages", body, h)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return parseAnthropicWith(rc, onText, ThinkingSinkFrom(ctx))
}

// anthropicBlock 是流中正在组装的内容块。
type anthropicBlock struct {
	typ      string
	text     strings.Builder
	id       string
	name     string
	input    strings.Builder
	thinking strings.Builder // thinking 块的增量（结束时写入 opaque["thinking"]）
	initial  json.RawMessage // tool_use 的初始 input（无增量时使用）
	opaque   map[string]any  // 其他类型（thinking、redacted_thinking）
}

func parseAnthropic(r io.Reader, onText func(string)) (*Response, error) {
	return parseAnthropicWith(r, onText, nil)
}

// parseAnthropicWith 解析 Anthropic 流；onThinking 收到 thinking_delta（可为 nil，ADR-325）。
func parseAnthropicWith(r io.Reader, onText, onThinking func(string)) (*Response, error) {
	resp := &Response{}
	var blocks []*anthropicBlock
	err := readSSE(r, func(_, data string) error {
		var ev struct {
			Type    string          `json:"type"`
			Index   int             `json:"index"`
			Message json.RawMessage `json:"message"`
			Block   json.RawMessage `json:"content_block"`
			Delta   struct {
				Type        string     `json:"type"`
				Text        string     `json:"text"`
				PartialJSON string     `json:"partial_json"`
				Thinking    string     `json:"thinking"`
				Signature   string     `json:"signature"`
				StopReason  StopReason `json:"stop_reason"`
			} `json:"delta"`
			Usage *struct {
				InputTokens              int64 `json:"input_tokens"`
				OutputTokens             int64 `json:"output_tokens"`
				CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
				CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return streamError("无法解析流事件：" + err.Error())
		}
		blockAt := func() (*anthropicBlock, error) {
			if ev.Index < 0 || ev.Index >= len(blocks) || blocks[ev.Index] == nil {
				return nil, streamError(fmt.Sprintf("内容块序号 %d 无效", ev.Index))
			}
			return blocks[ev.Index], nil
		}
		switch ev.Type {
		case "message_start":
			var m struct {
				Usage struct {
					InputTokens              int64 `json:"input_tokens"`
					OutputTokens             int64 `json:"output_tokens"`
					CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			}
			_ = json.Unmarshal(ev.Message, &m)
			resp.Usage = Usage{InputTokens: m.Usage.InputTokens, OutputTokens: m.Usage.OutputTokens,
				CacheReadTokens: m.Usage.CacheReadInputTokens, CacheWriteTokens: m.Usage.CacheCreationInputTokens}
		case "content_block_start":
			var cb struct {
				Type  string          `json:"type"`
				Text  string          `json:"text"`
				ID    string          `json:"id"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			}
			if err := json.Unmarshal(ev.Block, &cb); err != nil {
				return streamError("无法解析内容块")
			}
			b := &anthropicBlock{typ: cb.Type, id: cb.ID, name: cb.Name, initial: cb.Input}
			b.text.WriteString(cb.Text)
			if cb.Type != "text" && cb.Type != "tool_use" {
				_ = json.Unmarshal(ev.Block, &b.opaque)
			}
			for len(blocks) <= ev.Index {
				blocks = append(blocks, nil)
			}
			blocks[ev.Index] = b
		case "content_block_delta":
			b, err := blockAt()
			if err != nil {
				return err
			}
			switch ev.Delta.Type {
			case "text_delta":
				b.text.WriteString(ev.Delta.Text)
				if onText != nil && ev.Delta.Text != "" {
					onText(ev.Delta.Text)
				}
			case "input_json_delta":
				b.input.WriteString(ev.Delta.PartialJSON)
			case "thinking_delta":
				b.thinking.WriteString(ev.Delta.Thinking)
				if onThinking != nil && ev.Delta.Thinking != "" {
					onThinking(ev.Delta.Thinking)
				}
			case "signature_delta":
				if b.opaque != nil {
					b.opaque["signature"] = ev.Delta.Signature
				}
			}
		case "message_delta":
			if ev.Delta.StopReason != "" {
				resp.StopReason = ev.Delta.StopReason
			}
			if ev.Usage != nil {
				// message_delta 的 usage 是累计值；新版 API 还带 input_tokens（含工具结果等），有值时更新。
				resp.Usage.OutputTokens = ev.Usage.OutputTokens
				if ev.Usage.InputTokens > 0 {
					resp.Usage.InputTokens = ev.Usage.InputTokens
				}
				if ev.Usage.CacheReadInputTokens > 0 {
					resp.Usage.CacheReadTokens = ev.Usage.CacheReadInputTokens
				}
				if ev.Usage.CacheCreationInputTokens > 0 {
					resp.Usage.CacheWriteTokens = ev.Usage.CacheCreationInputTokens
				}
			}
		case "message_stop":
			return errStreamDone
		case "error":
			return streamError(ev.Error.Message)
		}
		return nil
	})
	if err := finishStream(err, false); err != nil {
		return nil, err
	}
	for _, b := range blocks {
		if b == nil {
			continue
		}
		switch b.typ {
		case "text":
			resp.Content = append(resp.Content, TextBlock(b.text.String()))
		case "tool_use":
			in := b.input.String()
			if in == "" && len(b.initial) > 0 {
				in = string(b.initial)
			}
			input, bad, msg := toolInput(in)
			resp.Content = append(resp.Content, Block{Type: BlockToolUse, ID: b.id, Name: b.name, Input: input, InvalidInput: bad, InputError: msg})
		default:
			if b.thinking.Len() > 0 && b.opaque != nil {
				s, _ := b.opaque["thinking"].(string)
				b.opaque["thinking"] = s + b.thinking.String()
			}
			raw, _ := json.Marshal(b.opaque)
			resp.Content = append(resp.Content, Block{Type: BlockOpaque, Provider: ProviderAnthropic, Raw: raw})
		}
	}
	return resp, nil
}
