package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const (
	mimeJSON           = "application/json"
	descriptionMaxRune = 1024 // 工具描述上限（规格第 10.9.2 节）
)

// 资源 URI（规格第 10.9.2 节给出 Schema 资源；记录与附件资源的 URI 由本包约定）：
//
//	app://<app>/schema/<object>        对象 Schema 与字段详情
//	app://<app>/records/<object>/{id}  记录（经 <app>.<object>.get 读取）
//	app://<app>/files/{id}             附件元数据与下载链接（经 <app>.file.get 读取）
func schemaURI(app, object string) string { return "app://" + app + "/schema/" + object }
func recordTemplate(app, object string) string {
	return "app://" + app + "/records/" + object + "/{id}"
}
func fileTemplate(app string) string { return "app://" + app + "/files/{id}" }

// withSchemaRef 在工具描述末尾给出 Schema 资源 URI；总长超过 1024 字符时截短原描述。
func withSchemaRef(desc, uri string) string {
	suffix := "\n\n字段详情见资源 " + uri
	if utf8.RuneCountInString(desc)+utf8.RuneCountInString(suffix) > descriptionMaxRune {
		desc = truncateRunes(desc, descriptionMaxRune-utf8.RuneCountInString(suffix))
	}
	return desc + suffix
}

// addResources 注册对象 Schema 资源、记录与附件资源模板（M4，第 10.10.1 节）。
func (h *Handler) addResources(s *mcp.Server, rc *requestCtx) {
	ts := rc.tools
	if ts.app == "" {
		return
	}
	for _, name := range slices.Sorted(maps.Keys(ts.objects)) {
		o := ts.objects[name]
		s.AddResource(&mcp.Resource{URI: schemaURI(ts.app, name), Name: name, Title: o.Title, Description: o.Description, MIMEType: mimeJSON},
			schemaHandler(name))
		s.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: recordTemplate(ts.app, name), Name: name + "_record",
			Title: o.Title + "记录", Description: "按记录 ID 读取一条" + o.Title, MIMEType: mimeJSON},
			h.invokeResourceHandler(ts.app+"."+name+".get", "app://"+ts.app+"/records/"+name+"/", "id"))
	}
	if _, ok := ts.byCap[ts.app+".file.get"]; ok {
		s.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: fileTemplate(ts.app), Name: "file", Title: "附件",
			Description: "附件的名称、大小、类型与短期下载链接", MIMEType: mimeJSON},
			h.invokeResourceHandler(ts.app+".file.get", "app://"+ts.app+"/files/", "fileId"))
	}
}

func schemaHandler(object string) mcp.ResourceHandler {
	return func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		rc, ok := requestFrom(ctx)
		if !ok {
			return nil, errNoRequest
		}
		o, ok := rc.tools.objects[object]
		if !ok || req.Params.URI != schemaURI(rc.tools.app, object) {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: mimeJSON, Text: string(o.Schema)}}}, nil
	}
}

// invokeResourceHandler 经调用管道读取资源：权限、行级过滤、审计与直接调用能力相同。
func (h *Handler) invokeResourceHandler(capID, prefix, argName string) mcp.ResourceHandler {
	return func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		rc, ok := requestFrom(ctx)
		if !ok {
			return nil, errNoRequest
		}
		uri := req.Params.URI
		id, ok := strings.CutPrefix(uri, prefix)
		if _, visible := rc.tools.byCap[capID]; !ok || id == "" || strings.Contains(id, "/") || !visible {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		args, _ := json.Marshal(map[string]string{argName: id})
		res, err := h.opts.Registry.Invoke(ctx, rc.principal, capID, args)
		if err != nil {
			return nil, resourceError(uri, err)
		}
		var text string
		if res != nil && res.Value != nil {
			b, err := json.Marshal(res.Value)
			if err != nil {
				return nil, resourceError(uri, contract.Wrap(contract.CodeInternal, err, "结果序列化失败"))
			}
			text = string(b)
		} else if res != nil {
			text = res.Text
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: mimeJSON, Text: text}}}, nil
	}
}

// resourceError：不存在、无权读取、能力未暴露 → 资源不存在（-32602，不泄露记录是否存在）；
// 参数错误 → -32602；其他 → -32603，data 为错误 JSON。
func resourceError(uri string, err error) error {
	if errors.Is(err, ErrCapabilityNotFound) {
		return mcp.ResourceNotFoundError(uri)
	}
	e := contract.AsError(err)
	switch e.Code {
	case contract.CodeNotFound, contract.CodeForbidden:
		return mcp.ResourceNotFoundError(uri)
	case contract.CodeInvalidInput, contract.CodeValidationFailed:
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: e.Message}
	}
	data, _ := json.Marshal(e)
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: e.Message, Data: data}
}

// resourceScopes 返回读取资源所需的 scope（scope 中间件用于 step-up）；不认识的 URI 返回 false。
func (ts *toolset) resourceScopes(uri string) ([]string, bool) {
	if ts.app == "" {
		return nil, false
	}
	if name, ok := strings.CutPrefix(uri, "ui://"+ts.app+"/"); ok && name != "" {
		return []string{ts.baseScope}, true
	}
	rest, ok := strings.CutPrefix(uri, "app://"+ts.app+"/")
	if !ok {
		return nil, false
	}
	switch {
	case strings.HasPrefix(rest, "schema/"):
		return []string{ts.baseScope}, true
	case strings.HasPrefix(rest, "files/"):
		if t, ok := ts.byCap[ts.app+".file.get"]; ok {
			return scopesOf(t, ts.baseScope), true
		}
	case strings.HasPrefix(rest, "records/"):
		obj, _, _ := strings.Cut(strings.TrimPrefix(rest, "records/"), "/")
		if t, ok := ts.byCap[ts.app+"."+obj+".get"]; ok {
			return scopesOf(t, ts.baseScope), true
		}
	}
	return nil, false
}
