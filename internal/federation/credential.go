package federation

import (
	"net/http"
	"regexp"
	"strings"
)

// credential 是发往外部服务的凭据：OAuth 访问令牌或 API key（规格第 10.14.4 节）。
// apply 先去掉请求上一切凭据（Authorization、Cookie），再只设置本凭据，保证不透传平台凭据。
type credential struct {
	Bearer string
	Key    string
	In     string
	Name   string
	Scheme string
	// Headers 是个人 MCP 连接的自定义请求头（第 10.14.10 节）；在 Bearer 之后设置。
	Headers map[string]string
}

func bearer(t string) credential { return credential{Bearer: t} }

func (c credential) apply(r *http.Request) {
	r.Header.Del("Authorization")
	r.Header.Del("Cookie")
	r.Header.Del("Proxy-Authorization")
	if c.Bearer != "" {
		r.Header.Set("Authorization", "Bearer "+c.Bearer)
	}
	applyHeaders(r, c.Headers)
	if c.Key == "" {
		return
	}
	switch c.In {
	case "header":
		v := c.Key
		if c.Scheme != "" {
			v = c.Scheme + " " + v
		}
		r.Header.Set(c.Name, v)
	case "query":
		q := r.URL.Query()
		q.Set(c.Name, c.Key)
		r.URL.RawQuery = q.Encode()
	case "cookie":
		r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Key})
	}
}

var headerNameRe = regexp.MustCompile("^[!#$%&'*+\\-.^_`|~0-9A-Za-z]{1,100}$")

// reservedHeaders 是平台自己管理、不能由 API key 或 OpenAPI 参数设置的请求头。
// bounded: 只读常量表，初始化后不再写入。
var reservedHeaders = map[string]bool{
	"host": true, "content-length": true, "content-type": true, "accept": true, "connection": true,
	"transfer-encoding": true, "cookie": true, "proxy-authorization": true, "user-agent": true, "te": true,
	"upgrade": true, "trailer": true, "keep-alive": true, "mcp-protocol-version": true, "mcp-session-id": true,
	"mcp-method": true, "mcp-name": true,
}

func reservedHeader(name string) bool { return reservedHeaders[strings.ToLower(name)] }
