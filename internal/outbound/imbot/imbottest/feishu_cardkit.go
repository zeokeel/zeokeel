package imbottest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// FeishuCard 是 mock 中的一个卡片实体（CardKit，/open-apis/cardkit/v1/cards）。
type FeishuCard struct {
	ID        string
	Data      string            // 创建时的卡片 JSON 原文
	Streaming bool              // 当前是否处于流式更新模式
	Elements  map[string]string // element_id → 当前内容
	Updates   []string          // 每次流式更新文本的内容（按顺序）
	Sequences []int             // 每次更新 / 设置的 sequence（按顺序）
	Settings  []string          // 每次更新设置的 settings 原文
	Summary   string            // 最近一次设置的摘要
}

// SetCardKit 设置是否允许使用卡片实体接口；为 false（默认）时创建卡片返回无权限，模拟应用没开通"创建与更新卡片"权限。
func (m *Feishu) SetCardKit(v bool) { m.mu.Lock(); m.cardkit = v; m.mu.Unlock() }

// SetCardUpdateCode 设置流式更新文本接口返回的 code（非 0 模拟更新失败）。
func (m *Feishu) SetCardUpdateCode(c int) { m.mu.Lock(); m.cardUpdCode = c; m.mu.Unlock() }

// Cards 返回全部卡片实体（按创建顺序）的副本。
func (m *Feishu) Cards() []FeishuCard {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]FeishuCard, 0, len(m.cardOrder))
	for _, id := range m.cardOrder {
		c := *m.cards[id]
		c.Elements = map[string]string{}
		for k, v := range m.cards[id].Elements {
			c.Elements[k] = v
		}
		c.Updates = append([]string(nil), c.Updates...)
		c.Sequences = append([]int(nil), c.Sequences...)
		c.Settings = append([]string(nil), c.Settings...)
		out = append(out, c)
	}
	return out
}

// WaitCardsClosed 等到至少 n 张卡片都已关闭流式模式。
func (m *Feishu) WaitCardsClosed(n int, d time.Duration) bool {
	return waitFor(d, func() bool {
		closed := 0
		for _, c := range m.Cards() {
			if !c.Streaming && len(c.Settings) > 0 {
				closed++
			}
		}
		return closed >= n
	})
}

// cardkit 处理 /open-apis/cardkit/v1/cards 下的请求；返回 false 表示不是卡片接口。
func (m *Feishu) cardkitRoute(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/open-apis/cardkit/v1/cards"
	p := r.URL.Path
	if !strings.HasPrefix(p, prefix) {
		return false
	}
	if !m.authorized(r) {
		writeJSON(w, map[string]any{"code": 99991663, "msg": "invalid token"})
		return true
	}
	rest := strings.Trim(strings.TrimPrefix(p, prefix), "/")
	parts := strings.Split(rest, "/")
	switch {
	case r.Method == http.MethodPost && rest == "":
		m.createCard(w, r)
	case r.Method == http.MethodPut && len(parts) == 4 && parts[1] == "elements" && parts[3] == "content":
		m.updateCardText(w, r, parts[0], parts[2])
	case r.Method == http.MethodPatch && len(parts) == 2 && parts[1] == "settings":
		m.cardSettings(w, r, parts[0])
	default:
		http.NotFound(w, r)
	}
	return true
}

func (m *Feishu) createCard(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Type string `json:"type"`
		Data string `json:"data"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.cardkit {
		writeJSON(w, map[string]any{"code": 99991672, "msg": "Access denied. One of the following scopes is required: [cardkit:card:write]"})
		return
	}
	if in.Type != "card_json" {
		writeJSON(w, map[string]any{"code": 300301, "msg": "invalid type"})
		return
	}
	var card struct {
		Config struct {
			StreamingMode bool `json:"streaming_mode"`
		} `json:"config"`
		Body struct {
			Elements []struct {
				Tag       string `json:"tag"`
				ElementID string `json:"element_id"`
				Content   string `json:"content"`
			} `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(in.Data), &card); err != nil {
		writeJSON(w, map[string]any{"code": 300301, "msg": "invalid card json"})
		return
	}
	m.seq++
	c := &FeishuCard{ID: fmt.Sprintf("card_%d", m.seq), Data: in.Data, Streaming: card.Config.StreamingMode, Elements: map[string]string{}}
	for _, e := range card.Body.Elements {
		if e.ElementID != "" {
			c.Elements[e.ElementID] = e.Content
		}
	}
	if m.cards == nil {
		m.cards = map[string]*FeishuCard{}
	}
	m.cards[c.ID] = c
	m.cardOrder = append(m.cardOrder, c.ID)
	writeJSON(w, map[string]any{"code": 0, "msg": "success", "data": map[string]any{"card_id": c.ID}})
}

// checkSeq 校验 sequence 严格递增（调用方持有锁）。
func (c *FeishuCard) checkSeq(seq int) bool {
	if n := len(c.Sequences); n > 0 && seq <= c.Sequences[n-1] {
		return false
	}
	c.Sequences = append(c.Sequences, seq)
	return true
}

func (m *Feishu) updateCardText(w http.ResponseWriter, r *http.Request, cardID, elementID string) {
	var in struct {
		UUID     string `json:"uuid"`
		Content  string `json:"content"`
		Sequence int    `json:"sequence"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.cards[cardID]
	switch {
	case c == nil:
		writeJSON(w, map[string]any{"code": 300309, "msg": "card not found"})
	case m.cardUpdCode != 0:
		writeJSON(w, map[string]any{"code": m.cardUpdCode, "msg": "update failed"})
	case !c.Streaming:
		writeJSON(w, map[string]any{"code": 300309, "msg": "streaming mode is closed"})
	case !c.checkSeq(in.Sequence):
		writeJSON(w, map[string]any{"code": 300317, "msg": "sequence number compare failed"})
	default:
		if _, ok := c.Elements[elementID]; !ok {
			writeJSON(w, map[string]any{"code": 300311, "msg": "element not found"})
			return
		}
		c.Elements[elementID] = in.Content
		c.Updates = append(c.Updates, in.Content)
		writeJSON(w, map[string]any{"code": 0, "msg": "success"})
	}
}

func (m *Feishu) cardSettings(w http.ResponseWriter, r *http.Request, cardID string) {
	var in struct {
		Settings string `json:"settings"`
		UUID     string `json:"uuid"`
		Sequence int    `json:"sequence"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	var st struct {
		Config struct {
			StreamingMode *bool `json:"streaming_mode"`
			Summary       *struct {
				Content string `json:"content"`
			} `json:"summary"`
		} `json:"config"`
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.cards[cardID]
	switch {
	case c == nil:
		writeJSON(w, map[string]any{"code": 300309, "msg": "card not found"})
	case json.Unmarshal([]byte(in.Settings), &st) != nil:
		writeJSON(w, map[string]any{"code": 300301, "msg": "invalid settings"})
	case !c.checkSeq(in.Sequence):
		writeJSON(w, map[string]any{"code": 300317, "msg": "sequence number compare failed"})
	default:
		c.Settings = append(c.Settings, in.Settings)
		if st.Config.StreamingMode != nil {
			c.Streaming = *st.Config.StreamingMode
		}
		if st.Config.Summary != nil {
			c.Summary = st.Config.Summary.Content
		}
		writeJSON(w, map[string]any{"code": 0, "msg": "success"})
	}
}
