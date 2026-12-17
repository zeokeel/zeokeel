package imapi

import (
	"context"
	"fmt"
	"github.com/zeokeel/zeokeel/internal/contract"
	"net/url"
	"strconv"
	"strings"
)

// 钉钉 API 的默认地址。
const (
	DingTalkAPIBaseURL  = "https://api.dingtalk.com"
	DingTalkOAPIBaseURL = "https://oapi.dingtalk.com"
)

// 钉钉旧版接口的错误码。
const (
	dingInvalidToken = 40014 // 不合法的 access_token
	dingTokenExpired = 42001 // access_token 超时
	dingUserNotFound = 60121 // 找不到该用户
	dingBadUserID    = 33012 // 无效的 userid
)

// dingMaxTo 是 asyncsend_v2 每次的接收人上限。
const dingMaxTo = 100

// DingTalk 是钉钉客户端。
type DingTalk struct {
	APIBaseURL  string // 新版 API，为空时为 DingTalkAPIBaseURL
	OAPIBaseURL string // 旧版 API，为空时为 DingTalkOAPIBaseURL
	h           *httpc
}

func (d *DingTalk) api() string {
	if d.APIBaseURL == "" {
		return DingTalkAPIBaseURL
	}
	return d.APIBaseURL
}

func (d *DingTalk) oapi() string {
	if d.OAPIBaseURL == "" {
		return DingTalkOAPIBaseURL
	}
	return d.OAPIBaseURL
}

// Me 是钉钉登录用户的信息（contact/users/me）。
type Me struct {
	UnionID string `json:"unionId"`
	OpenID  string `json:"openId"`
	Nick    string `json:"nick"`
	Email   string `json:"email"`
	Mobile  string `json:"mobile"`
}

type dingErr struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

func (e dingErr) err(api string) error {
	if e.ErrCode == 0 {
		return nil
	}
	return &APIError{Vendor: VendorDingTalk, API: api, Code: e.ErrCode, Msg: e.ErrMsg,
		permanent: e.ErrCode == dingUserNotFound || e.ErrCode == dingBadUserID}
}

func (d *DingTalk) key(appKey, secret string) string {
	return tokenKey(VendorDingTalk, d.api(), appKey, secret)
}

// AccessToken 返回企业内部应用的 accessToken（v1.0/oauth2/accessToken，缓存到 expireIn − 300 秒）。
func (d *DingTalk) AccessToken(ctx context.Context, appKey, secret string) (string, error) {
	return d.h.token(ctx, d.key(appKey, secret), func(ctx context.Context) (string, int64, error) {
		var r struct {
			AccessToken string `json:"accessToken"`
			ExpireIn    int64  `json:"expireIn"`
		}
		st, b, err := d.h.call(ctx, VendorDingTalk, "oauth2/accessToken", "POST", d.api()+"/v1.0/oauth2/accessToken", nil,
			map[string]string{"appKey": appKey, "appSecret": secret})
		if err != nil {
			return "", 0, err
		}
		if err := decode(VendorDingTalk, "oauth2/accessToken", st, b, &r); err != nil {
			return "", 0, err
		}
		return r.AccessToken, r.ExpireIn, nil
	})
}

// UserByAuthCode 用扫码 / 免登回调的 authCode 换取用户令牌（v1.0/oauth2/userAccessToken），再读取 contact/users/me。
func (d *DingTalk) UserByAuthCode(ctx context.Context, appKey, secret, code string) (Me, error) {
	var tok struct {
		AccessToken string `json:"accessToken"`
	}
	st, b, err := d.h.call(ctx, VendorDingTalk, "oauth2/userAccessToken", "POST", d.api()+"/v1.0/oauth2/userAccessToken", nil,
		map[string]string{"clientId": appKey, "clientSecret": secret, "code": code, "grantType": "authorization_code"})
	if err != nil {
		return Me{}, err
	}
	if err := decode(VendorDingTalk, "oauth2/userAccessToken", st, b, &tok); err != nil {
		return Me{}, err
	}
	if tok.AccessToken == "" {
		return Me{}, &APIError{Vendor: VendorDingTalk, API: "oauth2/userAccessToken", Msg: "响应缺少 accessToken"}
	}
	var me Me
	st, b, err = d.h.call(ctx, VendorDingTalk, "contact/users/me", "GET", d.api()+"/v1.0/contact/users/me",
		map[string]string{"x-acs-dingtalk-access-token": tok.AccessToken}, nil)
	if err != nil {
		return Me{}, err
	}
	if err := decode(VendorDingTalk, "contact/users/me", st, b, &me); err != nil {
		return Me{}, err
	}
	if me.UnionID == "" {
		return Me{}, &APIError{Vendor: VendorDingTalk, API: "contact/users/me", Msg: "响应缺少 unionId"}
	}
	return me, nil
}

// withToken 以应用令牌调用 fn；令牌失效时刷新并重试一次。
func (d *DingTalk) withToken(ctx context.Context, appKey, secret string, fn func(tok string) (dingErr, error)) error {
	for attempt := 0; ; attempt++ {
		tok, err := d.AccessToken(ctx, appKey, secret)
		if err != nil {
			return err
		}
		e, err := fn(tok)
		if err != nil {
			return err
		}
		if (e.ErrCode == dingInvalidToken || e.ErrCode == dingTokenExpired) && attempt == 0 {
			d.h.dropToken(d.key(appKey, secret))
			continue
		}
		return nil
	}
}

// UserIDByUnionID 用 unionId 查企业内的 userid（topapi/user/getbyunionid），作为 im_user_id。
func (d *DingTalk) UserIDByUnionID(ctx context.Context, appKey, secret, unionID string) (string, error) {
	var userID string
	var apiErr error
	err := d.withToken(ctx, appKey, secret, func(tok string) (dingErr, error) {
		var r struct {
			dingErr
			Result struct {
				UserID string `json:"userid"`
			} `json:"result"`
		}
		st, b, err := d.h.call(ctx, VendorDingTalk, "user/getbyunionid", "POST", d.oapi()+"/topapi/user/getbyunionid?access_token="+url.QueryEscape(tok), nil,
			map[string]string{"unionid": unionID})
		if err != nil {
			return dingErr{}, err
		}
		if err := decode(VendorDingTalk, "user/getbyunionid", st, b, &r); err != nil {
			return dingErr{}, err
		}
		apiErr, userID = r.err("user/getbyunionid"), r.Result.UserID
		return r.dingErr, nil
	})
	if err != nil {
		return "", err
	}
	if apiErr != nil {
		return "", apiErr
	}
	return userID, nil
}

// SendWorkNotice 发送工作通知（topapi/message/corpconversation/asyncsend_v2，action_card），每批至多 100 人。
// 钉钉异步投递，单个接收人无效不在同步响应中报告。
func (d *DingTalk) SendWorkNotice(ctx context.Context, appKey, secret, agentID string, to []string, c Card) error {
	if err := c.Validate(); err != nil {
		return err
	}
	agent, err := strconv.ParseInt(agentID, 10, 64)
	if err != nil {
		return fmt.Errorf("钉钉 agentId 必须是数字: %q", agentID)
	}
	md := "#### " + c.Title
	if c.Body != "" {
		md += "\n\n" + c.Body
	}
	card := map[string]any{"title": truncRunes(c.Title, 64), "markdown": truncRunes(md, 2000), "single_title": c.button(), "single_url": c.URL}
	for _, batch := range contract.ChunkStrings(to, dingMaxTo) {
		body := map[string]any{"agent_id": agent, "userid_list": strings.Join(batch, ","),
			"msg": map[string]any{"msgtype": "action_card", "action_card": card}}
		var apiErr error
		err := d.withToken(ctx, appKey, secret, func(tok string) (dingErr, error) {
			var r dingErr
			st, b, err := d.h.call(ctx, VendorDingTalk, "corpconversation/asyncsend_v2", "POST",
				d.oapi()+"/topapi/message/corpconversation/asyncsend_v2?access_token="+url.QueryEscape(tok), nil, body)
			if err != nil {
				return dingErr{}, err
			}
			if err := decode(VendorDingTalk, "corpconversation/asyncsend_v2", st, b, &r); err != nil {
				return dingErr{}, err
			}
			apiErr = r.err("corpconversation/asyncsend_v2")
			return r, nil
		})
		if err != nil {
			return err
		}
		if apiErr != nil {
			return apiErr
		}
	}
	return nil
}
