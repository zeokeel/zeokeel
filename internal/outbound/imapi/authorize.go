package imapi

import (
	"fmt"
	"net/url"
)

// AuthParams 是构造授权（扫码 / 客户端内免登）地址的参数。
type AuthParams struct {
	Vendor      string
	ClientID    string // 企业微信 corpId、钉钉 AppKey、飞书 App ID
	AgentID     string // 企业微信应用 AgentId
	Domain      string // 飞书：feishu（默认）| lark
	RedirectURI string
	State       string
	// InApp 为 true 表示在 IM 客户端内打开（企业微信使用网页授权地址；钉钉、飞书与扫码相同，由客户端静默授权）。
	InApp bool
}

// AuthorizeURL 返回授权地址（ADR-083 的协议表）。不加载任何厂商 JSAPI：扫码与客户端内免登都是页面跳转。
func AuthorizeURL(p AuthParams) (string, error) {
	switch p.Vendor {
	case VendorWeCom:
		if p.InApp {
			q := url.Values{"appid": {p.ClientID}, "redirect_uri": {p.RedirectURI}, "response_type": {"code"}, "scope": {"snsapi_base"},
				"state": {p.State}, "agentid": {p.AgentID}}
			return "https://open.weixin.qq.com/connect/oauth2/authorize?" + q.Encode() + "#wechat_redirect", nil
		}
		q := url.Values{"login_type": {"CorpApp"}, "appid": {p.ClientID}, "agentid": {p.AgentID}, "redirect_uri": {p.RedirectURI}, "state": {p.State}}
		return "https://login.work.weixin.qq.com/wwlogin/sso/login?" + q.Encode(), nil
	case VendorDingTalk:
		q := url.Values{"client_id": {p.ClientID}, "response_type": {"code"}, "scope": {"openid"}, "prompt": {"consent"},
			"redirect_uri": {p.RedirectURI}, "state": {p.State}}
		return "https://login.dingtalk.com/oauth2/auth?" + q.Encode(), nil
	case VendorFeishu:
		host := "accounts.feishu.cn"
		if p.Domain == "lark" {
			host = "accounts.larksuite.com"
		}
		q := url.Values{"client_id": {p.ClientID}, "redirect_uri": {p.RedirectURI}, "state": {p.State}}
		return "https://" + host + "/open-apis/authen/v1/authorize?" + q.Encode(), nil
	}
	return "", fmt.Errorf("不支持的 IM 厂商 %q", p.Vendor)
}
