package federation

import (
	"github.com/google/uuid"
)

// 外部服务类型（规格第 10.14.1 节）。
const (
	KindMCP     = "mcp"
	KindOpenAPI = "openapi"
)

// 外部授权类型（规格第 10.14.4 节）。
const (
	AuthNone   = "none"
	AuthOAuth2 = "oauth2"
	AuthAPIKey = "apikey"
)

// API key 的归属（规格第 10.14.4 节）：整个服务共用一个，或每个用户各自设置。
const (
	PerServer = "server"
	PerUser   = "user"
)

// AuthConfig 是外部服务的授权配置（不含 client_secret）。
type AuthConfig struct {
	Type                  string   `json:"type"`
	AuthorizationEndpoint string   `json:"authorizationEndpoint,omitempty"`
	TokenEndpoint         string   `json:"tokenEndpoint,omitempty"`
	ClientID              string   `json:"clientId,omitempty"`
	Scopes                []string `json:"scopes,omitempty"`
	// 以下用于 apikey：密钥放在请求头、查询参数或 Cookie 的 Name 中；请求头可带前缀 Scheme（如 "Bearer"）。
	In     string `json:"in,omitempty"`
	Name   string `json:"name,omitempty"`
	Scheme string `json:"scheme,omitempty"`
	Per    string `json:"per,omitempty"`
}

// perUser 报告该服务是否需要每个用户各自的凭据。
func (a AuthConfig) perUser() bool {
	return a.Type == AuthOAuth2 || (a.Type == AuthAPIKey && a.Per == PerUser)
}

// serverRef 是调用外部服务所需的服务信息。
type serverRef struct {
	ID      uuid.UUID
	Prefix  string
	Kind    string
	Title   string
	URL     string
	BaseURL string
	Auth    AuthConfig
	// ClientSecret 是 client_secret 密文（可空）。
	ClientSecret string
	// APIKey 是 per = server 的 API key 密文（可空）。
	APIKey string
	Status string
}
