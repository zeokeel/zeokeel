package federation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

// discovered 是同步时发现的一个工具定义；Reason 非空表示不可批准（规格第 10.14.2 节）。
type discovered struct {
	Def    ToolDef
	Reason string
}

var openAPIMethods = []string{"get", "post", "put", "patch", "delete"}

// fetchOpenAPI 经出站客户端读取 OpenAPI 文档并解析。
func fetchOpenAPI(ctx context.Context, doer HTTPDoer, docURL string, cred credential) (string, []discovered, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, docURL, nil)
	if err != nil {
		return "", nil, fmt.Errorf("OpenAPI 文档地址无效: %w", err)
	}
	req.Header.Set("Accept", "application/json, application/yaml;q=0.9, */*;q=0.1")
	cred.apply(req)
	resp, err := doer.Do(ctx, req)
	if err != nil {
		return "", nil, fmt.Errorf("读取 OpenAPI 文档: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, fmt.Errorf("读取 OpenAPI 文档: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("读取 OpenAPI 文档: HTTP %d", resp.StatusCode)
	}
	return parseOpenAPI(body, docURL)
}

// parseOpenAPI 把 OpenAPI 3.x 文档（JSON 或 YAML）转换为工具定义；返回文档给出的调用基地址。
func parseOpenAPI(raw []byte, docURL string) (string, []discovered, error) {
	if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' {
		j, err := yaml.YAMLToJSON(raw)
		if err != nil {
			return "", nil, fmt.Errorf("解析 OpenAPI 文档: %w", err)
		}
		raw = j
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", nil, fmt.Errorf("解析 OpenAPI 文档: %w", err)
	}
	if v, _ := doc["openapi"].(string); !strings.HasPrefix(v, "3.") {
		return "", nil, errors.New("只支持 OpenAPI 3.x 文档")
	}
	base := ""
	if servers, _ := doc["servers"].([]any); len(servers) > 0 {
		if s0, _ := servers[0].(map[string]any); s0 != nil {
			if u, _ := s0["url"].(string); u != "" {
				ref, err := url.Parse(u)
				du, err2 := url.Parse(docURL)
				if err == nil && err2 == nil {
					base = strings.TrimSuffix(du.ResolveReference(ref).String(), "/")
				}
			}
		}
	}
	paths, _ := doc["paths"].(map[string]any)
	keys := make([]string, 0, len(paths))
	for p := range paths {
		keys = append(keys, p)
	}
	sort.Strings(keys)
	r := &refResolver{doc: doc}
	var out []discovered
	for _, p := range keys {
		item, _ := paths[p].(map[string]any)
		if item == nil {
			continue
		}
		for _, m := range openAPIMethods {
			op, _ := item[m].(map[string]any)
			if op == nil {
				continue
			}
			if len(out) >= maxTools {
				return "", nil, fmt.Errorf("OpenAPI 操作超过 %d 个", maxTools)
			}
			d := r.operation(p, m, item, op)
			d.Def.HTTP.Base = base
			if d.Reason == "" {
				d.Def = normalizeDef(d.Def)
			}
			out = append(out, d)
		}
	}
	return base, out, nil
}

type refResolver struct {
	doc map[string]any
}

const maxRefDepth = 32

var errRefCycle = errors.New("循环引用")

// resolve 递归展开本文档内的 $ref（#/...）；循环、过深或无法解析时报错。
func (r *refResolver) resolve(v any, stack []string) (any, error) {
	if len(stack) > maxRefDepth {
		return nil, errRefCycle
	}
	switch t := v.(type) {
	case map[string]any:
		if ref, ok := t["$ref"].(string); ok {
			for _, s := range stack {
				if s == ref {
					return nil, errRefCycle
				}
			}
			target, err := r.lookup(ref)
			if err != nil {
				return nil, err
			}
			return r.resolve(target, append(stack, ref))
		}
		out := make(map[string]any, len(t))
		for k, x := range t {
			rx, err := r.resolve(x, stack)
			if err != nil {
				return nil, err
			}
			out[k] = rx
		}
		return out, nil
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			rx, err := r.resolve(x, stack)
			if err != nil {
				return nil, err
			}
			out[i] = rx
		}
		return out, nil
	}
	return v, nil
}

func (r *refResolver) lookup(ref string) (any, error) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("不支持非本文档内的引用 %s", ref)
	}
	var cur any = r.doc
	for _, seg := range strings.Split(ref[2:], "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("引用 %s 无法解析", ref)
		}
		if cur, ok = m[seg]; !ok {
			return nil, fmt.Errorf("引用 %s 无法解析", ref)
		}
	}
	return cur, nil
}

func (r *refResolver) operation(path, method string, item, op map[string]any) discovered {
	name, _ := op["operationId"].(string)
	if name == "" {
		name = method + "_" + strings.Trim(path, "/")
		name = strings.ToLower(strings.NewReplacer("/", "_", "{", "", "}", "").Replace(name))
	}
	summary, _ := op["summary"].(string)
	desc, _ := op["description"].(string)
	if desc == "" {
		desc = summary
	}
	b := &HTTPBinding{Method: strings.ToUpper(method), Path: path}
	def := ToolDef{Name: name, Title: summary, Description: desc, HTTP: b, InputSchema: json.RawMessage(`{"type":"object"}`)}
	fail := func(reason string) discovered { return discovered{Def: normalizeDef(def), Reason: reason} }

	props := map[string]any{}
	var required []string
	// 路径级参数在前，操作级同名参数覆盖。
	params := map[string]map[string]any{}
	var order []string
	for _, src := range []any{item["parameters"], op["parameters"]} {
		list, _ := src.([]any)
		for _, p := range list {
			rp, err := r.resolve(p, nil)
			if err != nil {
				return fail("参数：" + err.Error())
			}
			pm, _ := rp.(map[string]any)
			n, _ := pm["name"].(string)
			in, _ := pm["in"].(string)
			if n == "" {
				continue
			}
			key := in + ":" + n
			if _, ok := params[key]; !ok {
				order = append(order, key)
			}
			params[key] = pm
		}
	}
	for _, key := range order {
		pm := params[key]
		n, _ := pm["name"].(string)
		in, _ := pm["in"].(string)
		req, _ := pm["required"].(bool)
		switch in {
		case "path", "query":
		case "header":
			if strings.EqualFold(n, "Authorization") || reservedHeader(n) || !headerNameRe.MatchString(n) {
				return fail("请求头参数 " + n + " 由平台管理，不能作为工具参数")
			}
		case "cookie":
			if strings.ContainsAny(n, " ;=,\t\r\n") {
				return fail("Cookie 参数名 " + n + " 不合法")
			}
		default:
			if req {
				return fail("不支持必填的 " + in + " 参数 " + n)
			}
			continue
		}
		if n == "body" {
			return fail("参数名 body 与请求体属性冲突")
		}
		if _, dup := props[n]; dup {
			return fail("参数名 " + n + " 在不同位置重复")
		}
		sch, _ := pm["schema"].(map[string]any)
		if sch == nil {
			sch = map[string]any{}
		}
		if d, _ := pm["description"].(string); d != "" {
			if _, has := sch["description"]; !has {
				sch["description"] = d
			}
		}
		props[n] = sch
		if in == "path" {
			req = true
		}
		if req {
			required = append(required, n)
		}
		b.Params = append(b.Params, HTTPParam{Name: n, In: in, Required: req})
	}
	if rb, ok := op["requestBody"]; ok {
		rrb, err := r.resolve(rb, nil)
		if err != nil {
			return fail("请求体：" + err.Error())
		}
		rbm, _ := rrb.(map[string]any)
		content, _ := rbm["content"].(map[string]any)
		js, ok := content["application/json"].(map[string]any)
		if !ok {
			return fail("请求体不是 application/json")
		}
		sch, _ := js["schema"].(map[string]any)
		if sch == nil {
			sch = map[string]any{}
		}
		props["body"] = sch
		b.Body = true
		if req, _ := rbm["required"].(bool); req {
			b.BodyRequired = true
			required = append(required, "body")
		}
	}
	top := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		top["required"] = required
	}
	sch, err := json.Marshal(top)
	if err != nil {
		return fail("Schema 无法编码")
	}
	def.InputSchema = sch
	def = normalizeDef(def)
	return discovered{Def: def, Reason: unsupportedReason(def)}
}

// apiResponse 是 OpenAPI 操作的响应。
type apiResponse struct {
	Status int
	Text   string
	JSON   any // 响应为 JSON 时的解析结果
}

// callOpenAPI 按绑定发出请求，最后由 cred 设置外部凭据（覆盖同名参数，不透传平台凭据）。
func callOpenAPI(ctx context.Context, doer HTTPDoer, baseURL string, b *HTTPBinding, cred credential, args json.RawMessage) (*apiResponse, error) {
	var in map[string]json.RawMessage
	if len(args) > 0 {
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, fmt.Errorf("参数不是对象: %w", err)
		}
	}
	path := b.Path
	q := url.Values{}
	headers := http.Header{}
	var cookies []*http.Cookie
	for _, p := range b.Params {
		raw, ok := in[p.Name]
		if !ok {
			if p.Required {
				return nil, fmt.Errorf("缺少参数 %s", p.Name)
			}
			continue
		}
		v := scalarString(raw)
		switch p.In {
		case "path":
			if v == "" || v == "." || v == ".." || strings.ContainsAny(v, "/\\") {
				return nil, fmt.Errorf("路径参数 %s 的值不合法", p.Name)
			}
			path = strings.ReplaceAll(path, "{"+p.Name+"}", url.PathEscape(v))
		case "query":
			q.Set(p.Name, v)
		case "header":
			if strings.ContainsAny(v, "\r\n\x00") {
				return nil, fmt.Errorf("请求头参数 %s 的值不合法", p.Name)
			}
			headers.Set(p.Name, v)
		case "cookie":
			if strings.ContainsAny(v, ";,\r\n\x00\" ") {
				return nil, fmt.Errorf("Cookie 参数 %s 的值不合法", p.Name)
			}
			cookies = append(cookies, &http.Cookie{Name: p.Name, Value: v})
		}
	}
	u, err := url.Parse(strings.TrimSuffix(baseURL, "/") + path)
	if err != nil {
		return nil, fmt.Errorf("调用地址无效: %w", err)
	}
	u.RawQuery = q.Encode()
	var body io.Reader
	if raw, ok := in["body"]; ok && b.Body {
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, b.Method, u.String(), body)
	if err != nil {
		return nil, fmt.Errorf("构造请求: %w", err)
	}
	for k, v := range headers {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "application/json, */*;q=0.5")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	cred.apply(req)
	for _, c := range cookies {
		if cred.Key != "" && cred.In == "cookie" && c.Name == cred.Name {
			continue
		}
		req.AddCookie(c)
	}
	resp, err := doer.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	out := &apiResponse{Status: resp.StatusCode, Text: string(data)}
	if strings.Contains(resp.Header.Get("Content-Type"), "json") {
		var v any
		if json.Unmarshal(data, &v) == nil {
			out.JSON = v
		}
	}
	return out, nil
}

// scalarString 把 JSON 标量转换为参数文本；对象与数组按 JSON 文本。
func scalarString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return strconv.FormatBool(b)
	}
	return string(raw)
}
