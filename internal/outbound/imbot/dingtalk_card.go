package imbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// 钉钉 AI 卡片（规格第 23.6.3.1 节"出站"，ADR-477）：配置了 AI 卡片模板时，
// 创建并投放卡片（/v1.0/card/instances/createAndDeliver，callbackType=STREAM）→
// 流式更新模板变量（PUT /v1.0/card/streaming，每次全量 isFull=true）→ 结束时 isFinalize=true。
// 单聊投放到 "dtv1.card//IM_ROBOT.<员工 userId>"，群聊投放到 "dtv1.card//IM_GROUP.<openConversationId>"。

// DingTalkCardContentKey 是 AI 卡片模板中承载回答的变量名（钉钉卡片平台 "AI 卡片" 模板的 Markdown 变量）。
const DingTalkCardContentKey = "content"

// DingTokener 取企业内部应用的 accessToken（*imapi.DingTalk 满足）。
type DingTokener interface {
	AccessToken(ctx context.Context, appKey, secret string) (string, error)
}

// dingCardTarget 是投放卡片需要的消息信息。
type dingCardTarget struct {
	group          bool
	conversationID string
	staffID        string
	robotCode      string
}

// dingCardReplier 是配置了 AI 卡片模板时的回复器：Send 仍用 sessionWebhook 发 Markdown，另支持流式卡片。
type dingCardReplier struct {
	*dingReplier
	to dingCardTarget
}

func (b *DingTalk) apiBase() string {
	if base := strings.TrimRight(b.APIBaseURL, "/"); base != "" {
		return base
	}
	return DingTalkAPIBaseURL
}

// cardAPI 以应用 accessToken 调用卡片接口；HTTP 非 200 时返回带钉钉错误码的错误。
func (b *DingTalk) cardAPI(ctx context.Context, what, method, path string, body any, out any) error {
	if b.Tokens == nil {
		return fmt.Errorf("%s：没有配置取 accessToken 的客户端", what)
	}
	tok, err := b.Tokens.AccessToken(ctx, b.ClientID, b.ClientSecret)
	if err != nil {
		return fmt.Errorf("%s：取 accessToken: %w", what, err)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, b.apiBase()+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-acs-dingtalk-access-token", tok)
	resp, err := b.HTTP.Do(ctx, req)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &e)
		return fmt.Errorf("钉钉拒绝%s（HTTP %d %s %s）", what, resp.StatusCode, e.Code, e.Message)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("%s：响应无法解析: %w", what, err)
		}
	}
	return nil
}

// OpenStream 实现 Streamer：创建并投放一张 AI 卡片。
func (r *dingCardReplier) OpenStream(ctx context.Context) (Stream, error) {
	b := r.b
	robot := r.to.robotCode
	if robot == "" {
		robot = b.RobotCode
	}
	if robot == "" {
		robot = b.ClientID
	}
	in := map[string]any{
		"cardTemplateId": b.CardTemplateID,
		"outTrackId":     "zk" + randHex(16),
		"callbackType":   "STREAM",
		"cardData":       map[string]any{"cardParamMap": map[string]string{DingTalkCardContentKey: ""}},
	}
	if r.to.group {
		if r.to.conversationID == "" {
			return nil, errors.New("群聊消息缺少会话 ID，不能投放 AI 卡片")
		}
		in["openSpaceId"] = "dtv1.card//IM_GROUP." + r.to.conversationID
		in["imGroupOpenSpaceModel"] = map[string]any{"supportForward": true}
		in["imGroupOpenDeliverModel"] = map[string]any{"robotCode": robot}
	} else {
		if r.to.staffID == "" {
			return nil, errors.New("单聊消息缺少员工 ID，不能投放 AI 卡片")
		}
		in["openSpaceId"] = "dtv1.card//IM_ROBOT." + r.to.staffID
		in["imRobotOpenSpaceModel"] = map[string]any{"supportForward": true}
		in["imRobotOpenDeliverModel"] = map[string]any{"spaceType": "IM_ROBOT", "robotCode": robot}
	}
	var out struct {
		Success bool `json:"success"`
		Result  struct {
			DeliverResults []struct {
				Success  bool   `json:"success"`
				ErrorMsg string `json:"errorMsg"`
			} `json:"deliverResults"`
		} `json:"result"`
	}
	if err := b.cardAPI(ctx, "投放 AI 卡片", http.MethodPost, "/v1.0/card/instances/createAndDeliver", in, &out); err != nil {
		return nil, err
	}
	if !out.Success {
		return nil, errors.New("钉钉拒绝投放 AI 卡片")
	}
	for _, d := range out.Result.DeliverResults {
		if !d.Success {
			return nil, fmt.Errorf("钉钉投放 AI 卡片失败：%s", d.ErrorMsg)
		}
	}
	return &dingStream{b: b, outTrackID: in["outTrackId"].(string)}, nil
}

// dingStream 是一张流式更新中的 AI 卡片。
type dingStream struct {
	b          *DingTalk
	outTrackID string
	last       string
}

func (s *dingStream) put(ctx context.Context, full string, finalize bool) error {
	body := map[string]any{"outTrackId": s.outTrackID, "guid": randHex(16), "key": DingTalkCardContentKey,
		"content": full, "isFull": true, "isFinalize": finalize, "isError": false}
	what := "更新 AI 卡片"
	if finalize {
		what = "结束 AI 卡片"
	}
	if err := s.b.cardAPI(ctx, what, http.MethodPut, "/v1.0/card/streaming", body, nil); err != nil {
		return err
	}
	s.last = full
	return nil
}

// Update 用全量内容更新卡片（内容没变时不调用）。
func (s *dingStream) Update(ctx context.Context, full string) error {
	if full == s.last {
		return nil
	}
	return s.put(ctx, full, false)
}

// Finish 写入最终内容并结束流式更新。
func (s *dingStream) Finish(ctx context.Context, full string) error { return s.put(ctx, full, true) }
