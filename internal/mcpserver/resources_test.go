package mcpserver

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeokeel/zeokeel/internal/contract"
)

var oppSchema = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"商机名称"}},"x-details":{"stage":"阶段：lead 线索"}}`)

func crmObjects(app string) []ObjectSpec {
	return []ObjectSpec{
		{Name: "opportunity", Title: "商机", Description: "销售机会", Schema: oppSchema},
		{Name: "secret", Title: "密钥", Schema: json.RawMessage(`{"type":"object"}`)}, // get 为 hidden：不提供资源
		{Name: "ghost", Title: "无 get 能力", Schema: json.RawMessage(`{"type":"object"}`)},
	}
}

func TestResources_List(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-read", v2026, nil)
	lr, err := cs.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(lr.Resources) != 1 {
		t.Fatalf("resources = %+v", lr.Resources)
	}
	r := lr.Resources[0]
	if r.URI != "app://crm/schema/opportunity" || r.Name != "opportunity" || r.Title != "商机" || r.MIMEType != "application/json" ||
		r.Description != "销售机会" {
		t.Fatalf("resource = %+v", r)
	}
	lt, err := cs.ListResourceTemplates(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var uris []string
	for _, x := range lt.ResourceTemplates {
		uris = append(uris, x.URITemplate)
		if x.MIMEType != "application/json" {
			t.Errorf("template %s mime = %q", x.URITemplate, x.MIMEType)
		}
	}
	slices.Sort(uris)
	if !slices.Equal(uris, []string{"app://crm/files/{id}", "app://crm/records/opportunity/{id}"}) {
		t.Fatalf("templates = %v", uris)
	}
	for _, m := range []string{"resources/list", "resources/templates/list"} {
		raw := e.raw(t, "/mcp/apps/crm", "t-read", v2026, m, nil, nil)
		res := raw.rpc["result"].(map[string]any)
		if res["cacheScope"] != "private" || res["ttlMs"] != float64(60000) {
			t.Fatalf("%s cache = %v", m, res)
		}
	}
	// 平台端点没有对象资源
	cs = e.connect(t, "/mcp/platform", "t-read", v2026, nil)
	if lr, err := cs.ListResources(t.Context(), nil); err != nil || len(lr.Resources) != 0 {
		t.Fatalf("platform resources = %v %v", lr, err)
	}
}

func TestResources_ReadSchema(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-read", v2026, nil)
	rr, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "app://crm/schema/opportunity"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Contents) != 1 || rr.Contents[0].Text != string(oppSchema) || rr.Contents[0].MIMEType != "application/json" ||
		rr.Contents[0].URI != "app://crm/schema/opportunity" {
		t.Fatalf("contents = %+v", rr.Contents)
	}
	raw := e.raw(t, "/mcp/apps/crm", "t-read", v2026, "resources/read", map[string]any{"uri": "app://crm/schema/opportunity"},
		map[string]string{"Mcp-Name": "app://crm/schema/opportunity"})
	res := raw.rpc["result"].(map[string]any)
	if res["cacheScope"] != "private" || res["ttlMs"] != float64(60000) {
		t.Fatalf("resources/read cache = %v", raw.body)
	}
	for _, uri := range []string{"app://crm/schema/secret", "app://crm/schema/ghost", "app://crm/schema/nope", "app://erp/schema/opportunity"} {
		_, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
		var je *jsonrpc.Error
		if !errors.As(err, &je) || je.Code != jsonrpc.CodeInvalidParams {
			t.Errorf("%s: err = %v", uri, err)
		}
	}
}

func TestResources_ReadRecordAndFile(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-read", v2026, nil)
	rr, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "app://crm/records/opportunity/r1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rr.Contents) != 1 || !strings.Contains(rr.Contents[0].Text, `"capability":"crm.opportunity.get"`) ||
		rr.Contents[0].MIMEType != "application/json" {
		t.Fatalf("contents = %+v", rr.Contents)
	}
	if c := e.reg.called(); c[len(c)-1] != "crm.opportunity.get" || e.reg.args[len(e.reg.args)-1] != `{"id":"r1"}` {
		t.Fatalf("calls = %v %v", c, e.reg.args)
	}
	rr, err = cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "app://crm/files/f1"})
	if err != nil || !strings.Contains(rr.Contents[0].Text, `"capability":"crm.file.get"`) {
		t.Fatalf("file: %v %+v", err, rr)
	}
	if e.reg.args[len(e.reg.args)-1] != `{"fileId":"f1"}` {
		t.Fatalf("file args = %v", e.reg.args)
	}
	// 记录不存在或无权读取：资源不存在（-32602）
	_, err = cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "app://crm/records/opportunity/missing"})
	var je *jsonrpc.Error
	if !errors.As(err, &je) || je.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("missing: %v", err)
	}
	// 其他错误：-32603，带错误码
	_, err = cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "app://crm/records/opportunity/boom"})
	if !errors.As(err, &je) || je.Code != jsonrpc.CodeInternalError || !strings.Contains(string(je.Data), "unavailable") {
		t.Fatalf("boom: %v", err)
	}
	// hidden 对象没有记录模板
	_, err = cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "app://crm/records/secret/x"})
	if !errors.As(err, &je) || je.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("secret: %v", err)
	}
	if slices.Contains(e.reg.called(), "crm.secret.get") {
		t.Fatal("hidden capability reached registry")
	}
}

func TestResources_ReadonlyStageStillReadable(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/ro", "t-read", v2026, nil)
	if _, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "app://ro/records/opportunity/r1"}); err != nil {
		t.Fatal(err)
	}
}

func TestResources_InsufficientScope403(t *testing.T) {
	e := newEnv(t)
	want := `Bearer error="insufficient_scope", scope="app:crm:read", resource_metadata="https://paas.example.com/.well-known/oauth-protected-resource/mcp/apps/crm"`
	for _, v := range []string{v2026, v2025} {
		for _, uri := range []string{"app://crm/records/opportunity/r1", "app://crm/schema/opportunity", "app://crm/files/f1"} {
			r := e.raw(t, "/mcp/apps/crm", "t-min", v, "resources/read", map[string]any{"uri": uri}, map[string]string{"Mcp-Name": uri})
			if r.status != 403 || r.header.Get("WWW-Authenticate") != want {
				t.Errorf("%s %s: %d %q %s", v, uri, r.status, r.header.Get("WWW-Authenticate"), r.body)
			}
		}
	}
	if slices.Contains(e.reg.called(), "crm.opportunity.get") {
		t.Fatal("registry reached despite insufficient scope")
	}
}

func TestToolDescriptionLinksSchemaResource(t *testing.T) {
	e := newEnv(t)
	cs := e.connect(t, "/mcp/apps/crm", "t-read", v2026, nil)
	lt, _ := cs.ListTools(t.Context(), nil)
	for _, tl := range lt.Tools {
		switch tl.Name {
		case "opportunity_query":
			if !strings.HasSuffix(tl.Description, "app://crm/schema/opportunity") || !strings.HasPrefix(tl.Description, "查询商机列表") {
				t.Errorf("description = %q", tl.Description)
			}
		case "opportunity_win":
			if strings.Contains(tl.Description, "app://") {
				t.Errorf("tool without object: %q", tl.Description)
			}
		}
	}
	// catalog_describe 同样带资源 URI
	res, _ := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "catalog_describe", Arguments: map[string]any{"names": []string{"opportunity_get"}}})
	if !strings.Contains(textOf(res), "app://crm/schema/opportunity") {
		t.Fatalf("describe = %s", textOf(res))
	}
	// 注册表的视图不被修改
	v, _ := e.reg.Endpoint(t.Context(), mcpPrincipal(), "crm")
	for _, tl := range v.Tools {
		if strings.Contains(tl.Description, "app://") {
			t.Fatal("view mutated")
		}
	}
}

func TestWithSchemaRef(t *testing.T) {
	if got := withSchemaRef("查询商机", "app://crm/schema/o"); got != "查询商机\n\n字段详情见资源 app://crm/schema/o" {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("长", 1100)
	got := withSchemaRef(long, "app://crm/schema/o")
	if len([]rune(got)) > 1024 || !strings.HasSuffix(got, "app://crm/schema/o") || !strings.HasPrefix(got, "长长") {
		t.Fatalf("len=%d %q", len([]rune(got)), got[len(got)-60:])
	}
}

func mcpPrincipal() *contract.Principal {
	return &contract.Principal{UserID: testUser, Channel: contract.ChannelMCP}
}
