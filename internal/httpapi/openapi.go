package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/registry"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// errorSchema 是统一错误结构（规格第 10.5.1 节）的 JSON Schema。
var errorSchema = json.RawMessage(`{"type":"object","required":["code","message","retryable"],"properties":{
"code":{"type":"string"},"message":{"type":"string"},
"fieldErrors":{"type":"array","items":{"type":"object","properties":{"field":{"type":"string"},"reason":{"type":"string"},"message":{"type":"string"}}}},
"hint":{"type":"string"},"retryable":{"type":"boolean"},"retryAfterMs":{"type":"integer"},"traceId":{"type":"string"},"details":{"type":"object"}}}`)

// confirmationSchema 是 428 确认指引（规格第 10.6.3 节）。
var confirmationSchema = json.RawMessage(`{"type":"object","required":["code","message"],"properties":{
"code":{"enum":["confirmation_required","confirmation_pending"]},"message":{"type":"string"},
"confirmUrl":{"type":"string","format":"uri"},"confirmationId":{"type":"string","format":"uuid"},"expiresAt":{"type":"string","format":"date-time"}}}`)

func jsonContent(schema any) map[string]any {
	return map[string]any{"application/json": map[string]any{"schema": schema}}
}

// BuildOpenAPI 由能力列表生成 OpenAPI 3.2 文档（JSON Schema 2020-12 方言）。
func BuildOpenAPI(caps []*registry.Capability, serverURL, version string) map[string]any {
	errRef := map[string]any{"$ref": "#/components/schemas/Error"}
	paths := map[string]any{}
	for _, c := range caps {
		tag := c.App
		if tag == "" {
			tag = string(contract.ScopePlatform)
		}
		scopes := c.Scopes
		if scopes == nil {
			scopes = []string{}
		}
		ok := map[string]any{"description": "成功"}
		if c.OutputDoc != nil {
			ok["content"] = jsonContent(c.OutputDoc)
		}
		responses := map[string]any{
			"200":     ok,
			"401":     map[string]any{"description": "未登录，或访问令牌无效、已过期、已吊销", "content": jsonContent(errRef)},
			"428":     map[string]any{"description": "需要人工确认", "content": jsonContent(map[string]any{"$ref": "#/components/schemas/ConfirmationRequired"})},
			"default": map[string]any{"description": "错误", "content": jsonContent(errRef)},
		}
		paths["/api/call/"+c.ID] = map[string]any{"post": map[string]any{
			"operationId": c.ID,
			"summary":     c.Title,
			"description": c.Description,
			"tags":        []string{tag},
			"requestBody": map[string]any{"required": true, "content": jsonContent(c.InputDoc)},
			"responses":   responses,
			// 会话或 Bearer 令牌（个人访问令牌、服务账号密钥、OAuth access token，ADR-080）；令牌需具备任一 scope。
			"security":         []any{map[string]any{"session": []string{}}, map[string]any{"bearer": []string{}}, map[string]any{"oauth2": scopes}},
			"x-zeokeel-scopes": scopes,
		}}
	}
	return map[string]any{
		"openapi":           "3.2.0",
		"jsonSchemaDialect": "https://json-schema.org/draft/2020-12/schema",
		"info":              map[string]any{"title": "zeokeel 能力 API", "version": version},
		"servers":           []any{map[string]any{"url": serverURL}},
		"security":          []any{map[string]any{"session": []string{}}, map[string]any{"bearer": []string{}}},
		"paths":             paths,
		"components": map[string]any{
			"schemas": map[string]any{"Error": errorSchema, "ConfirmationRequired": confirmationSchema},
			"securitySchemes": map[string]any{
				"session": map[string]any{"type": "apiKey", "in": "cookie", "name": "__Host-" + brand.ID + "_sid"},
				"bearer": map[string]any{"type": "http", "scheme": "bearer",
					"description": "个人访问令牌（zkp_）、服务账号密钥（zks_）或 OAuth access token（资源为 <站点>/api）"},
				"oauth2": map[string]any{"type": "oauth2", "flows": map[string]any{"clientCredentials": map[string]any{
					"tokenUrl": serverURL + "/oauth/token", "scopes": map[string]string{
						"platform:read": "读取平台", "platform:write": "修改平台", "platform:admin": "管理平台",
						"app:<key>:read": "读取应用", "app:<key>:write": "修改应用", "app:<key>:admin": "管理应用"}}}},
			},
		},
	}
}

// handleOpenAPI：由注册表生成的 OpenAPI 文档（当前用户视角，规格第 10.11 节）；?app=crm 过滤。
// 以 Bearer 请求时通道为 api，只包含令牌 scope 覆盖的能力（ADR-080）。
func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request, p *contract.Principal) {
	reqID := registry.RequestInfoFrom(r.Context()).RequestID
	caps, err := s.opts.Registry.ListFor(r.Context(), p, r.URL.Query().Get("app"))
	if err != nil {
		s.writeError(w, s.internal(r.Context(), err, reqID), reqID)
		return
	}
	s.writeJSON(w, http.StatusOK, BuildOpenAPI(caps, s.origin, s.opts.Version), reqID)
}
