package workflow

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/open-workflow-specification/sdk-go/v4/model"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound"
)

// httpCall 是求值后的 call: http 请求（第 5.7.1 节，只能调用 Connector 声明的地址）。
type httpCall struct {
	Position string            `json:"position"`
	Method   string            `json:"method"`
	URL      string            `json:"url"`
	Headers  map[string]string `json:"headers,omitempty"`
	Query    map[string]string `json:"query,omitempty"`
	Body     any               `json:"body,omitempty"`
	HasBody  bool              `json:"hasBody,omitempty"`
	Output   string            `json:"output,omitempty"` // content（默认）| response | raw
}

// httpResult 是 call: http 的结果：Output 或 Err。
type httpResult struct {
	Position string
	Output   any
	Err      *FlowError
}

// checkHTTPCall 编译期检查：认证只能来自 Connector；不支持 URI 模板占位符（用 ${ } 表达式）。
func checkHTTPCall(t *model.CallHTTP) error {
	ep := t.With.Endpoint
	if ep == nil {
		return fmt.Errorf("call: http 缺少 endpoint")
	}
	if ep.EndpointConfig != nil && ep.EndpointConfig.Authentication != nil {
		return fmt.Errorf("call: http 的认证由 Connector 提供，不能在 endpoint 中声明 authentication")
	}
	if ep.RuntimeExpression == nil && (ep.EndpointConfig == nil || ep.EndpointConfig.RuntimeExpression == nil) {
		if s := ep.String(); strings.ContainsAny(s, "{}") {
			return fmt.Errorf("endpoint 不支持 URI 模板占位符，请使用 ${ } 表达式")
		}
	}
	return nil
}

func endpointSource(ep *model.Endpoint) string {
	if ep.EndpointConfig != nil {
		if ep.EndpointConfig.RuntimeExpression != nil {
			return ep.EndpointConfig.RuntimeExpression.String()
		}
		if ep.EndpointConfig.URI != nil {
			return ep.EndpointConfig.URI.String()
		}
	}
	return ep.String()
}

func stringMap(v any, what string) (map[string]string, *FlowError) {
	if v == nil {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, exprError(fmt.Errorf("%s 必须是对象", what))
	}
	out := make(map[string]string, len(m))
	for k, x := range m {
		switch s := x.(type) {
		case string:
			out[k] = s
		case nil:
		default:
			b, _ := json.Marshal(s)
			out[k] = string(b)
		}
	}
	return out, nil
}

// execHTTP 执行 call: http：首次到达时求值请求并让出（宿主先保存状态再发请求），恢复时以结果完成任务。
func (m *machine) execHTTP(ctx context.Context, item *model.TaskItem, t *model.CallHTTP, ptr string, tin any, task map[string]any, started time.Time) (runOutcome, bool) {
	if m.sync {
		return m.fault(ctx, flowErr(model.ErrorTypeConfiguration, 400, "configuration", "同步执行的流程不能包含 call: http"), ptr, "call", tin, started)
	}
	if r := m.httpResult; r != nil && r.Position == ptr {
		m.httpResult = nil
		if r.Err != nil {
			return m.fault(ctx, r.Err, ptr, "call", tin, started)
		}
		return m.complete(ctx, item, ptr, "call", tin, normalizeJSON(r.Output), started, item.GetBase().Then)
	}
	u, ferr := m.evalValue(ctx, endpointSource(t.With.Endpoint), tin, task)
	if ferr != nil {
		return m.fault(ctx, ferr, ptr, "call", tin, started)
	}
	us, ok := u.(string)
	if !ok || us == "" {
		return m.fault(ctx, exprError(fmt.Errorf("endpoint 必须是字符串")), ptr, "call", tin, started)
	}
	req := &httpCall{Position: ptr, Method: strings.ToUpper(t.With.Method), URL: us, Output: t.With.Output}
	if t.With.Headers != nil {
		v, ferr := m.evalValue(ctx, t.With.Headers.GetValue(), tin, task)
		if ferr == nil {
			req.Headers, ferr = stringMap(v, "headers")
		}
		if ferr != nil {
			return m.fault(ctx, ferr, ptr, "call", tin, started)
		}
	}
	if t.With.Query != nil {
		v, ferr := m.evalValue(ctx, t.With.Query.GetValue(), tin, task)
		if ferr == nil {
			req.Query, ferr = stringMap(v, "query")
		}
		if ferr != nil {
			return m.fault(ctx, ferr, ptr, "call", tin, started)
		}
	}
	if len(t.With.Body) > 0 && string(t.With.Body) != "null" {
		var raw any
		if err := json.Unmarshal(t.With.Body, &raw); err != nil {
			return m.fault(ctx, flowErr(model.ErrorTypeConfiguration, 400, "configuration", "body 无效"), ptr, "call", tin, started)
		}
		v, ferr := m.evalValue(ctx, raw, tin, task)
		if ferr != nil {
			return m.fault(ctx, ferr, ptr, "call", tin, started)
		}
		req.Body, req.HasBody = v, true
	}
	return runOutcome{Status: FlowRunning, HTTP: req}, true
}

func httpFlowErr(status int, code contract.Code, typ, detail string) *FlowError {
	return &FlowError{Type: typ, Status: status, Title: "http", Detail: detail, Code: string(code)}
}

// resolveConnector 找到 url 所属的 Connector（scheme、主机相同且路径在 baseUrl 之下），按 allowedPaths 检查规范化后的路径，
// 返回实际请求的 URL（使用规范化后的路径，第 16.6 节）。
func resolveConnector(defs *AppDefs, raw string) (*ConnectorDef, *url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, nil, fmt.Errorf("endpoint %q 不是合法的绝对 URL", raw)
	}
	for _, name := range sortedKeys(defs.Connectors) {
		c := defs.Connectors[name]
		b, err := url.Parse(c.BaseURL)
		if err != nil || !strings.EqualFold(b.Scheme, u.Scheme) || !strings.EqualFold(b.Host, u.Host) {
			continue
		}
		base := strings.TrimSuffix(b.EscapedPath(), "/")
		p := u.EscapedPath()
		if p != base && !strings.HasPrefix(p, base+"/") {
			continue
		}
		rel := strings.TrimPrefix(p, base)
		if rel == "" {
			rel = "/"
		}
		norm, err := outbound.CheckPath(rel, c.AllowedPaths)
		if err != nil {
			return nil, nil, fmt.Errorf("连接器 %s: %w", c.Name, err)
		}
		out := *b
		out.Path = strings.TrimSuffix(b.Path, "/") + norm
		out.RawPath = ""
		out.RawQuery = u.RawQuery
		out.Fragment = ""
		return c, &out, nil
	}
	return nil, nil, fmt.Errorf("endpoint %q 不属于任何已声明的 Connector", raw)
}

// doHTTP 在事务外执行 call: http；错误以 FlowError 返回（可被 try 捕获）。
func (e *Engine) doHTTP(ctx context.Context, app string, defs *AppDefs, c *httpCall) *httpResult {
	res := &httpResult{Position: c.Position}
	fail := func(fe *FlowError) *httpResult { res.Err = fe; return res }
	conn, u, err := resolveConnector(defs, c.URL)
	if err != nil {
		return fail(httpFlowErr(403, contract.CodeForbidden, model.ErrorTypeAuthorization, err.Error()))
	}
	if e.d.HTTP == nil && !appEnv(app).IsTest() {
		return fail(httpFlowErr(503, contract.CodeUnavailable, model.ErrorTypeCommunication, "出站客户端未配置"))
	}
	if appEnv(app).IsTest() { // 测试环境：不发出请求，记录并返回模拟结果（第 6.20.4 节）
		target := stripQuery(u.String())
		if err := e.intercept(ctx, nil, app, Effect{Kind: EffectHTTP, Source: conn.Name, Target: target,
			Summary: map[string]any{"method": c.Method, "hasBody": c.HasBody}}); err != nil {
			return fail(httpFlowErr(503, contract.CodeUnavailable, model.ErrorTypeCommunication, err.Error()))
		}
		res.Output = map[string]any{"status": 200, "body": nil, "intercepted": true}
		return res
	}
	if len(c.Query) > 0 {
		q := u.Query()
		for k, v := range c.Query {
			q.Set(k, v)
		}
		u.RawQuery = q.Encode()
	}
	var body io.Reader
	if c.HasBody {
		b, err := json.Marshal(c.Body)
		if err != nil {
			return fail(httpFlowErr(400, contract.CodeInvalidInput, model.ErrorTypeValidation, "body 无法序列化"))
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, c.Method, u.String(), body)
	if err != nil {
		return fail(httpFlowErr(400, contract.CodeInvalidInput, model.ErrorTypeValidation, err.Error()))
	}
	if c.HasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	if err := e.connectorAuth(ctx, app, conn, req); err != nil {
		return fail(httpFlowErr(503, contract.CodeUnavailable, model.ErrorTypeAuthentication, err.Error()))
	}
	resp, err := e.d.HTTP.DoWith(ctx, req, outbound.RequestOptions{Timeout: conn.Timeout()})
	if err != nil {
		var de *outbound.DeniedError
		if errors.As(err, &de) {
			return fail(httpFlowErr(403, contract.CodeForbidden, model.ErrorTypeAuthorization, err.Error()))
		}
		return fail(httpFlowErr(503, contract.CodeUnavailable, model.ErrorTypeCommunication, err.Error()))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fail(httpFlowErr(502, contract.CodeUnavailable, model.ErrorTypeCommunication, err.Error()))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fail(httpFlowErr(resp.StatusCode, contract.CodeUnavailable, model.ErrorTypeCommunication,
			truncateRunes(fmt.Sprintf("HTTP %d: %s", resp.StatusCode, raw), 1024)))
	}
	var content any = string(raw)
	if strings.Contains(resp.Header.Get("Content-Type"), "json") && len(raw) > 0 {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			content = v
		}
	}
	switch c.Output {
	case "raw":
		res.Output = base64.StdEncoding.EncodeToString(raw)
	case "response":
		h := map[string]any{}
		for k := range resp.Header {
			h[k] = resp.Header.Get(k)
		}
		res.Output = map[string]any{"statusCode": resp.StatusCode, "headers": h, "content": content}
	default:
		res.Output = content
	}
	return res
}

// connectorAuth 按 Connector.spec.auth 设置认证（密钥来自 app_<key>_sys.secret）。
func (e *Engine) connectorAuth(ctx context.Context, app string, c *ConnectorDef, req *http.Request) error {
	switch c.Auth.Type {
	case "", "none":
		return nil
	case "bearer":
		s, err := e.readSecret(ctx, app, c.Auth.SecretRef)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+string(s))
	case "basic":
		s, err := e.readSecret(ctx, app, c.Auth.SecretRef)
		if err != nil {
			return err
		}
		user, pass, _ := strings.Cut(string(s), ":")
		req.SetBasicAuth(user, pass)
	case "oauth2_client_credentials":
		tok, err := e.clientCredentialsToken(ctx, app, c)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	default:
		return fmt.Errorf("不支持的认证类型 %s", c.Auth.Type)
	}
	return nil
}

// clientCredentialsToken 以 OAuth 2.0 client credentials 向 tokenUrl 申请访问令牌（密钥为 client_secret）。
func (e *Engine) clientCredentialsToken(ctx context.Context, app string, c *ConnectorDef) (string, error) {
	secret, err := e.readSecret(ctx, app, c.Auth.SecretRef)
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	if c.Auth.Scope != "" {
		form.Set("scope", c.Auth.Scope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Auth.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(c.Auth.ClientID), url.QueryEscape(string(secret)))
	resp, err := e.d.HTTP.DoWith(ctx, req, outbound.RequestOptions{Timeout: c.Timeout()})
	if err != nil {
		return "", fmt.Errorf("获取访问令牌: %w", err)
	}
	defer resp.Body.Close()
	var tr struct {
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&tr) != nil || tr.AccessToken == "" {
		return "", fmt.Errorf("获取访问令牌失败（HTTP %d）", resp.StatusCode)
	}
	return tr.AccessToken, nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
