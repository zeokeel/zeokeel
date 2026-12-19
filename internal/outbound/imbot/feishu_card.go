package imbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 飞书流式卡片（CardKit 卡片实体，规格第 23.6.3.1 节"出站"，ADR-477）：
// 创建开启 streaming_mode 的卡片实体 → 用 card_id 回复原消息 → 按 element_id 流式更新 markdown 组件的全量文本
// （sequence 严格递增）→ 结束时写入最终文本并关闭 streaming_mode。
const (
	// FeishuCardElementID 是回答所在 markdown 组件的 element_id。
	FeishuCardElementID = "answer"
	// FeishuCardPlaceholder 是卡片创建时显示的文字（与渠道层流式占位文字一致，相同内容的更新不再发送）。
	FeishuCardPlaceholder = "正在查找资料…"
	// feishuCardRetryAfter 是创建卡片失败（多为应用没开通卡片权限）后，暂停尝试流式卡片的时长。
	feishuCardRetryAfter = 10 * time.Minute
)

// ErrStreamUnavailable 表示渠道暂时不能流式回复（调用方改为一次性回复）。
var ErrStreamUnavailable = errors.New("暂时不能流式回复")

// apiOK 以 tenant_access_token 调用开放接口，code 非 0 时返回错误。
func (b *Feishu) apiOK(ctx context.Context, what, method, path string, body any, out any) error {
	var r struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := b.api(ctx, method, path, body, &r); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if r.Code != 0 {
		return fmt.Errorf("飞书拒绝%s（%d %s）", what, r.Code, r.Msg)
	}
	if out != nil && len(r.Data) > 0 {
		if err := json.Unmarshal(r.Data, out); err != nil {
			return fmt.Errorf("%s：响应无法解析: %w", what, err)
		}
	}
	return nil
}

func compactJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

// OpenStream 实现 Streamer：创建流式卡片实体并回复原消息。
func (r *feishuReplier) OpenStream(ctx context.Context) (Stream, error) {
	b := r.b
	if until := b.cardOffUntil.Load(); until != 0 && time.Now().UnixNano() < until {
		return nil, ErrStreamUnavailable
	}
	card := map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"streaming_mode": true,
			"summary":        map[string]any{"content": FeishuCardPlaceholder},
			"streaming_config": map[string]any{
				"print_frequency_ms": map[string]any{"default": 50},
				"print_step":         map[string]any{"default": 2},
				"print_strategy":     "fast",
			},
		},
		"body": map[string]any{"elements": []any{
			map[string]any{"tag": "markdown", "element_id": FeishuCardElementID, "content": FeishuCardPlaceholder},
		}},
	}
	data, err := compactJSON(card)
	if err != nil {
		return nil, err
	}
	var created struct {
		CardID string `json:"card_id"`
	}
	err = b.apiOK(ctx, "创建流式卡片", http.MethodPost, "/open-apis/cardkit/v1/cards", map[string]string{"type": "card_json", "data": data}, &created)
	if err == nil && created.CardID == "" {
		err = errors.New("创建流式卡片：响应缺少 card_id")
	}
	if err != nil {
		b.cardOffUntil.Store(time.Now().Add(feishuCardRetryAfter).UnixNano())
		return nil, err
	}
	ref, err := compactJSON(map[string]any{"type": "card", "data": map[string]string{"card_id": created.CardID}})
	if err != nil {
		return nil, err
	}
	body := map[string]string{"msg_type": "interactive", "content": ref}
	if err := b.apiOK(ctx, "回复飞书消息", http.MethodPost, "/open-apis/im/v1/messages/"+url.PathEscape(r.messageID)+"/reply", body, nil); err != nil {
		return nil, err
	}
	return &feishuStream{b: b, cardID: created.CardID, last: FeishuCardPlaceholder}, nil
}

// feishuStream 是一张流式卡片；Update / Finish 由渠道层串行调用。
type feishuStream struct {
	b      *Feishu
	cardID string
	seq    int
	last   string
}

func (s *feishuStream) next() int { s.seq++; return s.seq }

// Update 用全量文本更新 markdown 组件（内容没变时不调用）。
func (s *feishuStream) Update(ctx context.Context, full string) error {
	if full == s.last {
		return nil
	}
	path := "/open-apis/cardkit/v1/cards/" + url.PathEscape(s.cardID) + "/elements/" + FeishuCardElementID + "/content"
	body := map[string]any{"uuid": randHex(16), "content": full, "sequence": s.next()}
	if err := s.b.apiOK(ctx, "更新流式卡片", http.MethodPut, path, body, nil); err != nil {
		return err
	}
	s.last = full
	return nil
}

// Finish 写入最终文本并关闭流式模式（摘要改为回答开头，会话列表里显示）。
func (s *feishuStream) Finish(ctx context.Context, full string) error {
	if err := s.Update(ctx, full); err != nil {
		return err
	}
	settings, err := compactJSON(map[string]any{"config": map[string]any{
		"streaming_mode": false, "summary": map[string]any{"content": DingTalkTitle(full)},
	}})
	if err != nil {
		return err
	}
	path := "/open-apis/cardkit/v1/cards/" + url.PathEscape(s.cardID) + "/settings"
	return s.b.apiOK(ctx, "结束流式卡片", http.MethodPatch, path, map[string]any{"settings": settings, "uuid": randHex(16), "sequence": s.next()}, nil)
}
