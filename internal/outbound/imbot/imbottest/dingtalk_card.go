package imbottest

import (
	"encoding/json"
	"net/http"
	"time"
)

// DingTalkCard 是 mock 中投放的一张 AI 卡片（/v1.0/card/instances/createAndDeliver）。
type DingTalkCard struct {
	OutTrackID   string
	TemplateID   string
	OpenSpaceID  string
	RobotCode    string
	CallbackType string
	Params       map[string]string // cardData.cardParamMap
	Content      map[string]string // 流式更新后各 key 的当前内容
	Updates      []DingTalkStreamUpdate
	Finalized    bool
	Failed       bool // 收到 isError=true 的更新
}

// DingTalkStreamUpdate 是一次 /v1.0/card/streaming 调用。
type DingTalkStreamUpdate struct {
	GUID       string
	Key        string
	Content    string
	IsFull     bool
	IsFinalize bool
	IsError    bool
}

// mockDingToken 是 mock 发放的应用 accessToken。
const mockDingToken = "ding-mock-token"

// SetCardFail 为 true 时创建并投放卡片返回 HTTP 400（模拟模板不存在 / 没有权限）。
func (m *DingTalk) SetCardFail(v bool) { m.mu.Lock(); m.cardFail = v; m.mu.Unlock() }

// Cards 返回全部 AI 卡片（按投放顺序）的副本。
func (m *DingTalk) Cards() []DingTalkCard {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]DingTalkCard, 0, len(m.cardOrder))
	for _, id := range m.cardOrder {
		c := *m.cards[id]
		c.Params, c.Content = copyMap(c.Params), copyMap(c.Content)
		c.Updates = append([]DingTalkStreamUpdate(nil), c.Updates...)
		out = append(out, c)
	}
	return out
}

// WaitCardsFinalized 等到至少 n 张卡片都已结束流式更新。
func (m *DingTalk) WaitCardsFinalized(n int, d time.Duration) bool {
	return waitFor(d, func() bool {
		k := 0
		for _, c := range m.Cards() {
			if c.Finalized {
				k++
			}
		}
		return k >= n
	})
}

func copyMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func dingError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	b, _ := json.Marshal(map[string]string{"code": code, "message": msg})
	_, _ = w.Write(b)
}

// cardRoute 处理应用 accessToken 与 AI 卡片接口；返回 false 表示不是这些接口。
func (m *DingTalk) cardRoute(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1.0/oauth2/accessToken":
		m.accessToken(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/v1.0/card/instances/createAndDeliver":
		if r.Header.Get("x-acs-dingtalk-access-token") != mockDingToken {
			dingError(w, http.StatusUnauthorized, "InvalidAuthentication", "access token invalid")
			return true
		}
		m.createAndDeliver(w, r)
	case r.Method == http.MethodPut && r.URL.Path == "/v1.0/card/streaming":
		if r.Header.Get("x-acs-dingtalk-access-token") != mockDingToken {
			dingError(w, http.StatusUnauthorized, "InvalidAuthentication", "access token invalid")
			return true
		}
		m.streaming(w, r)
	default:
		return false
	}
	return true
}

func (m *DingTalk) accessToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AppKey    string `json:"appKey"`
		AppSecret string `json:"appSecret"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in.AppKey != m.ClientID || in.AppSecret != m.ClientSecret {
		dingError(w, http.StatusBadRequest, "invalidClientIdOrSecret", "无效的 appKey 或 appSecret")
		return
	}
	writeJSON(w, map[string]any{"accessToken": mockDingToken, "expireIn": 7200})
}

func (m *DingTalk) createAndDeliver(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CardTemplateID string `json:"cardTemplateId"`
		OutTrackID     string `json:"outTrackId"`
		CallbackType   string `json:"callbackType"`
		OpenSpaceID    string `json:"openSpaceId"`
		CardData       struct {
			CardParamMap map[string]string `json:"cardParamMap"`
		} `json:"cardData"`
		ImGroupOpenDeliverModel *struct {
			RobotCode string `json:"robotCode"`
		} `json:"imGroupOpenDeliverModel"`
		ImRobotOpenDeliverModel *struct {
			SpaceType string `json:"spaceType"`
			RobotCode string `json:"robotCode"`
		} `json:"imRobotOpenDeliverModel"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cardFail || in.CardTemplateID == "" || in.OutTrackID == "" || in.OpenSpaceID == "" {
		dingError(w, http.StatusBadRequest, "param.invalid", "卡片模板不存在或参数错误")
		return
	}
	c := &DingTalkCard{OutTrackID: in.OutTrackID, TemplateID: in.CardTemplateID, OpenSpaceID: in.OpenSpaceID,
		CallbackType: in.CallbackType, Params: in.CardData.CardParamMap, Content: map[string]string{}}
	switch {
	case in.ImGroupOpenDeliverModel != nil:
		c.RobotCode = in.ImGroupOpenDeliverModel.RobotCode
	case in.ImRobotOpenDeliverModel != nil:
		c.RobotCode = in.ImRobotOpenDeliverModel.RobotCode
	}
	if m.cards == nil {
		m.cards = map[string]*DingTalkCard{}
	}
	m.cards[c.OutTrackID] = c
	m.cardOrder = append(m.cardOrder, c.OutTrackID)
	writeJSON(w, map[string]any{"success": true, "result": map[string]any{"outTrackId": c.OutTrackID,
		"deliverResults": []any{map[string]any{"spaceId": in.OpenSpaceID, "success": true}}}})
}

func (m *DingTalk) streaming(w http.ResponseWriter, r *http.Request) {
	var in struct {
		OutTrackID string `json:"outTrackId"`
		GUID       string `json:"guid"`
		Key        string `json:"key"`
		Content    string `json:"content"`
		IsFull     bool   `json:"isFull"`
		IsFinalize bool   `json:"isFinalize"`
		IsError    bool   `json:"isError"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.cards[in.OutTrackID]
	switch {
	case c == nil:
		dingError(w, http.StatusBadRequest, "card.notFound", "卡片不存在")
		return
	case c.Finalized:
		dingError(w, http.StatusBadRequest, "card.streamingFinished", "卡片流式更新已结束")
		return
	case in.GUID == "" || in.Key == "":
		dingError(w, http.StatusBadRequest, "param.invalid", "缺少 guid 或 key")
		return
	}
	c.Updates = append(c.Updates, DingTalkStreamUpdate{GUID: in.GUID, Key: in.Key, Content: in.Content, IsFull: in.IsFull,
		IsFinalize: in.IsFinalize, IsError: in.IsError})
	if in.IsFull {
		c.Content[in.Key] = in.Content
	} else {
		c.Content[in.Key] += in.Content
	}
	c.Finalized = c.Finalized || in.IsFinalize
	c.Failed = c.Failed || in.IsError
	writeJSON(w, map[string]any{"success": true, "result": true})
}
