package imapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/zeokeel/zeokeel/internal/contract"
	"net/url"
	"strconv"
	"strings"
)

// WeComBaseURL 是企业微信服务端 API 的默认地址。
const WeComBaseURL = "https://qyapi.weixin.qq.com"

// 企业微信的错误码。
const (
	wecomInvalidToken = 40014 // 不合法的 access_token
	wecomTokenExpired = 42001 // access_token 已过期
	wecomAllInvalid   = 81013 // 接收人全部无效
	wecomUserNotFound = 60111 // userid 不存在
)

// wecomMaxTo 是 message/send 每次的接收人上限。
const wecomMaxTo = 1000

// WeCom 是企业微信客户端。
type WeCom struct {
	BaseURL string // 为空时为 WeComBaseURL
	h       *httpc
}

func (w *WeCom) base() string {
	if w.BaseURL == "" {
		return WeComBaseURL
	}
	return w.BaseURL
}

type wecomErr struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

func (e wecomErr) err(api string) error {
	if e.ErrCode == 0 {
		return nil
	}
	return &APIError{Vendor: VendorWeCom, API: api, Code: e.ErrCode, Msg: e.ErrMsg, permanent: e.ErrCode == wecomUserNotFound}
}

func (w *WeCom) key(corpID, secret string) string {
	return tokenKey(VendorWeCom, w.base(), corpID, secret)
}

// AccessToken 返回应用的 access_token（gettoken；缓存到 expires_in − 300 秒）。
func (w *WeCom) AccessToken(ctx context.Context, corpID, secret string) (string, error) {
	return w.h.token(ctx, w.key(corpID, secret), func(ctx context.Context) (string, int64, error) {
		var r struct {
			wecomErr
			AccessToken string `json:"access_token"`
			ExpiresIn   int64  `json:"expires_in"`
		}
		q := url.Values{"corpid": {corpID}, "corpsecret": {secret}}
		st, b, err := w.h.call(ctx, VendorWeCom, "gettoken", "GET", w.base()+"/cgi-bin/gettoken?"+q.Encode(), nil, nil)
		if err != nil {
			return "", 0, err
		}
		if err := decode(VendorWeCom, "gettoken", st, b, &r); err != nil {
			return "", 0, err
		}
		if err := r.err("gettoken"); err != nil {
			return "", 0, err
		}
		return r.AccessToken, r.ExpiresIn, nil
	})
}

// withToken 以应用令牌调用 fn；令牌失效（40014、42001）时刷新并重试一次。
func (w *WeCom) withToken(ctx context.Context, corpID, secret string, fn func(tok string) (wecomErr, error)) error {
	for attempt := 0; ; attempt++ {
		tok, err := w.AccessToken(ctx, corpID, secret)
		if err != nil {
			return err
		}
		e, err := fn(tok)
		if err != nil {
			return err
		}
		if (e.ErrCode == wecomInvalidToken || e.ErrCode == wecomTokenExpired) && attempt == 0 {
			w.h.dropToken(w.key(corpID, secret))
			continue
		}
		return nil
	}
}

// UserByCode 用网页授权 / 扫码登录回调的 code 换取成员 userid（auth/getuserinfo）。
// 返回 openid（非企业成员）时为 ErrNotMember。
func (w *WeCom) UserByCode(ctx context.Context, corpID, secret, code string) (string, error) {
	var userID string
	var outErr error
	err := w.withToken(ctx, corpID, secret, func(tok string) (wecomErr, error) {
		var r struct {
			wecomErr
			UserID string `json:"userid"`
			OpenID string `json:"openid"`
		}
		q := url.Values{"access_token": {tok}, "code": {code}}
		st, b, err := w.h.call(ctx, VendorWeCom, "auth/getuserinfo", "GET", w.base()+"/cgi-bin/auth/getuserinfo?"+q.Encode(), nil, nil)
		if err != nil {
			return wecomErr{}, err
		}
		if err := decode(VendorWeCom, "auth/getuserinfo", st, b, &r); err != nil {
			return wecomErr{}, err
		}
		outErr = r.err("auth/getuserinfo")
		userID = r.UserID
		if outErr == nil && userID == "" {
			outErr = ErrNotMember
		}
		return r.wecomErr, nil
	})
	if err != nil {
		return "", err
	}
	if outErr != nil {
		return "", outErr
	}
	return userID, nil
}

// SendCard 给成员发送文本卡片消息（message/send，textcard），每批至多 1000 人；返回企业微信判定无效的接收人。
// 接收人全部无效（81013）时不作为错误返回，全部记为无效。
func (w *WeCom) SendCard(ctx context.Context, corpID, secret, agentID string, to []string, c Card) ([]string, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	agent, err := strconv.ParseInt(agentID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("企业微信 agentId 必须是数字: %q", agentID)
	}
	desc := truncRunes(c.Body, 500)
	if desc == "" {
		desc = truncRunes(c.Title, 500)
	}
	var invalid []string
	for _, batch := range contract.ChunkStrings(to, wecomMaxTo) {
		body := map[string]any{"touser": strings.Join(batch, "|"), "msgtype": "textcard", "agentid": agent,
			"textcard": map[string]any{"title": truncRunes(c.Title, 128), "description": desc, "url": c.URL, "btntxt": truncRunes(c.button(), 4)}}
		var sendErr error
		err := w.withToken(ctx, corpID, secret, func(tok string) (wecomErr, error) {
			var r struct {
				wecomErr
				InvalidUser string `json:"invaliduser"`
			}
			st, b, err := w.h.call(ctx, VendorWeCom, "message/send", "POST", w.base()+"/cgi-bin/message/send?access_token="+url.QueryEscape(tok), nil, body)
			if err != nil {
				return wecomErr{}, err
			}
			if err := decode(VendorWeCom, "message/send", st, b, &r); err != nil {
				return wecomErr{}, err
			}
			sendErr = nil
			switch r.ErrCode {
			case 0:
				if r.InvalidUser != "" {
					invalid = append(invalid, strings.Split(r.InvalidUser, "|")...)
				}
			case wecomAllInvalid:
				invalid = append(invalid, batch...)
			default:
				sendErr = r.err("message/send")
			}
			return r.wecomErr, nil
		})
		if err != nil {
			return invalid, err
		}
		if sendErr != nil {
			return invalid, sendErr
		}
	}
	return invalid, nil
}

// WeComBotSignature 是智能机器人命令行配置接口的签名：sha256_hex(secret + bot_id + time + nonce)（与 wecom-cli 源码一致）。
func WeComBotSignature(secret, botID, ts, nonce string) string {
	sum := sha256.Sum256([]byte(secret + botID + ts + nonce))
	return hex.EncodeToString(sum[:])
}

// BotCLIToken 用智能机器人的 BotID / Secret 换取命令行访问令牌（aibot/cli/get_cli_config；连接器 wecom，ADR-404）。
// Secret 只参与签名，不随请求发送；令牌由调用方缓存（接口未给出有效期）。HTTP 方法与 bind_source 取值待真实联调确认。
func (w *WeCom) BotCLIToken(ctx context.Context, botID, secret string) (string, error) {
	now := w.h.now()
	ts := strconv.FormatInt(now.Unix(), 10)
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return "", fmt.Errorf("生成随机数: %w", err)
	}
	nonce := "cli_" + ts + "_" + hex.EncodeToString(rnd)
	body := map[string]any{"bot_id": botID, "time": now.Unix(), "nonce": nonce,
		"signature": WeComBotSignature(secret, botID, ts, nonce), "bind_source": "cli"}
	var r struct {
		wecomErr
		Token string `json:"token"`
	}
	st, b, err := w.h.call(ctx, VendorWeCom, "get_cli_config", "POST", w.base()+"/cgi-bin/aibot/cli/get_cli_config", nil, body)
	if err != nil {
		return "", err
	}
	if err := decode(VendorWeCom, "get_cli_config", st, b, &r); err != nil {
		return "", err
	}
	if err := r.err("get_cli_config"); err != nil {
		return "", err
	}
	if r.Token == "" {
		return "", &APIError{Vendor: VendorWeCom, API: "get_cli_config", Msg: "没有返回令牌"}
	}
	return r.Token, nil
}
