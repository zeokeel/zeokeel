package federation

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const petstore = `{
 "openapi": "3.1.0",
 "info": {"title": "Pets", "version": "1"},
 "servers": [{"url": "/api/v1"}],
 "paths": {
  "/pets": {
   "get": {"operationId": "listPets", "summary": "列出宠物", "parameters": [
     {"name": "limit", "in": "query", "schema": {"type": "integer"}, "description": "最多返回条数"},
     {"name": "X-Trace", "in": "header", "schema": {"type": "string"}},
     {"name": "tenant", "in": "cookie", "required": true, "schema": {"type": "string"}}]},
   "post": {"operationId": "createPet", "summary": "新建宠物", "requestBody": {"required": true,
     "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pet"}}}}}
  },
  "/pets/{petId}": {
   "parameters": [{"$ref": "#/components/parameters/PetId"}],
   "get": {"summary": "读取宠物", "description": "按 ID 读取一只宠物"},
   "delete": {"operationId": "deletePet", "summary": "删除宠物"}
  },
  "/upload": {
   "post": {"operationId": "upload", "requestBody": {"content": {"multipart/form-data": {"schema": {"type": "object"}}}}}
  },
  "/loop": {
   "post": {"operationId": "loop", "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Node"}}}}}
  }
 },
 "components": {
  "parameters": {"PetId": {"name": "petId", "in": "path", "required": true, "schema": {"type": "string"}}},
  "schemas": {
   "Pet": {"type": "object", "properties": {"name": {"type": "string"}, "tag": {"$ref": "#/components/schemas/Tag"}}, "required": ["name"]},
   "Tag": {"type": "string"},
   "Node": {"type": "object", "properties": {"next": {"$ref": "#/components/schemas/Node"}}}
  }
 }
}`

func parsedByName(t *testing.T, ops []discovered) map[string]discovered {
	t.Helper()
	m := map[string]discovered{}
	for _, o := range ops {
		m[o.Def.Name] = o
	}
	return m
}

func TestParseOpenAPI(t *testing.T) {
	base, ops, err := parseOpenAPI([]byte(petstore), "https://pets.example.com/docs/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if base != "https://pets.example.com/api/v1" {
		t.Fatalf("基地址 %q", base)
	}
	m := parsedByName(t, ops)
	if len(m) != 6 {
		t.Fatalf("操作数 %d: %v", len(m), m)
	}
	list := m["listPets"]
	if list.Reason != "" || list.Def.Kind() != "query" || list.Def.Title != "列出宠物" {
		t.Fatalf("listPets: %+v", list)
	}
	if !strings.Contains(string(list.Def.InputSchema), `"limit"`) || !strings.Contains(string(list.Def.InputSchema), `"X-Trace"`) ||
		!strings.Contains(string(list.Def.InputSchema), `"required":["tenant"]`) {
		t.Fatalf("listPets 输入应含 query、header、cookie 参数: %s", list.Def.InputSchema)
	}
	if ps := list.Def.HTTP.Params; len(ps) != 3 || ps[1].In != "header" || ps[2].In != "cookie" || !ps[2].Required {
		t.Fatalf("listPets 参数绑定: %+v", ps)
	}
	create := m["createPet"]
	if create.Reason != "" || create.Def.Kind() != "mutation" || !create.Def.HTTP.Body || !create.Def.HTTP.BodyRequired {
		t.Fatalf("createPet: %+v", create)
	}
	if strings.Contains(string(create.Def.InputSchema), "$ref") || !strings.Contains(string(create.Def.InputSchema), `"required":["body"]`) {
		t.Fatalf("createPet 引用应展开、body 必填: %s", create.Def.InputSchema)
	}
	get := m["get_pets_petid"]
	if get.Reason != "" || get.Def.Description != "按 ID 读取一只宠物" || get.Def.HTTP.Path != "/pets/{petId}" {
		t.Fatalf("无 operationId 的操作: %+v", get)
	}
	if !strings.Contains(string(get.Def.InputSchema), `"required":["petId"]`) {
		t.Fatalf("路径参数应必填: %s", get.Def.InputSchema)
	}
	if m["deletePet"].Def.Risk() != 3 { // high
		t.Fatalf("DELETE 应为 high")
	}
	if m["upload"].Reason == "" {
		t.Fatal("非 JSON 请求体应不可批准")
	}
	if m["loop"].Reason == "" {
		t.Fatal("循环引用应不可批准")
	}
}

func TestParseOpenAPIYAMLAndVersion(t *testing.T) {
	y := "openapi: 3.0.3\ninfo: {title: t, version: '1'}\nservers: [{url: 'https://api.example.com'}]\npaths:\n  /a:\n    get:\n      operationId: a\n"
	base, ops, err := parseOpenAPI([]byte(y), "https://x.example.com/o.yaml")
	if err != nil || base != "https://api.example.com" || len(ops) != 1 {
		t.Fatalf("YAML: %q %v %v", base, ops, err)
	}
	if _, _, err := parseOpenAPI([]byte(`{"swagger":"2.0","paths":{}}`), "https://x.example.com/o.json"); err == nil {
		t.Fatal("非 3.x 文档应报错")
	}
}

// fakeAPI 是 httptest 伪造的 HTTP 接口。
type fakeAPI struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []recorded
}

type recorded struct {
	Method, Path, Query, Auth, Cookie, Body string
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, recorded{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("Cookie"), string(b)})
		f.mu.Unlock()
		switch {
		case r.URL.Path == "/openapi.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, strings.Replace(petstore, `"/api/v1"`, `"/api/v1"`, 1))
		case strings.HasSuffix(r.URL.Path, "/missing"):
			w.WriteHeader(404)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"method": r.Method, "path": r.URL.Path})
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) last() recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reqs[len(f.reqs)-1]
}

func TestCallOpenAPIBuildsRequest(t *testing.T) {
	f := newFakeAPI(t)
	b := &HTTPBinding{Method: "POST", Path: "/pets/{petId}/tags", Params: []HTTPParam{{Name: "petId", In: "path", Required: true}, {Name: "limit", In: "query"}}, Body: true}
	resp, err := callOpenAPI(context.Background(), testDoer(t), f.srv.URL+"/api/v1", b, bearer("tok"), json.RawMessage(`{"petId":"a b","limit":5,"body":{"name":"x"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 || resp.JSON == nil {
		t.Fatalf("响应: %+v", resp)
	}
	r := f.last()
	if r.Method != "POST" || r.Path != "/api/v1/pets/a%20b/tags" || r.Query != "limit=5" || r.Body != `{"name":"x"}` {
		t.Fatalf("请求: %+v", r)
	}
	if r.Auth != "Bearer tok" || r.Cookie != "" {
		t.Fatalf("凭据: %+v", r)
	}
}

func TestCallOpenAPIErrorStatusAndTraversal(t *testing.T) {
	f := newFakeAPI(t)
	b := &HTTPBinding{Method: "GET", Path: "/missing"}
	resp, err := callOpenAPI(context.Background(), testDoer(t), f.srv.URL, b, credential{}, nil)
	if err != nil || resp.Status != 404 || !strings.Contains(resp.Text, "not found") {
		t.Fatalf("%+v %v", resp, err)
	}
	if f.last().Auth != "" {
		t.Fatal("无令牌时不应带 Authorization")
	}
	bad := &HTTPBinding{Method: "GET", Path: "/a/{p}", Params: []HTTPParam{{Name: "p", In: "path", Required: true}}}
	for _, v := range []string{`".."`, `"."`, `"x/y"`, `"x\\y"`} {
		if _, err := callOpenAPI(context.Background(), testDoer(t), f.srv.URL+"/api", bad, credential{}, json.RawMessage(`{"p":`+v+`}`)); err == nil {
			t.Fatalf("路径参数 %s 应被拒绝", v)
		}
	}
}

func TestFetchOpenAPI(t *testing.T) {
	f := newFakeAPI(t)
	base, ops, err := fetchOpenAPI(context.Background(), testDoer(t), f.srv.URL+"/openapi.json", credential{})
	if err != nil {
		t.Fatal(err)
	}
	if base != f.srv.URL+"/api/v1" || len(ops) != 6 {
		t.Fatalf("%q %d", base, len(ops))
	}
}

func TestParseOpenAPIRejectsReservedAndCollidingParams(t *testing.T) {
	doc := `{"openapi":"3.0.0","paths":{
 "/a":{"get":{"operationId":"auth","parameters":[{"name":"Authorization","in":"header","schema":{"type":"string"}}]}},
 "/b":{"get":{"operationId":"host","parameters":[{"name":"Host","in":"header","schema":{"type":"string"}}]}},
 "/c":{"get":{"operationId":"dup","parameters":[{"name":"id","in":"query"},{"name":"id","in":"header"}]}},
 "/d":{"get":{"operationId":"cookiehdr","parameters":[{"name":"Cookie","in":"header"}]}}}}`
	_, ops, err := parseOpenAPI([]byte(doc), "https://x.example.com/o.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range ops {
		if o.Reason == "" {
			t.Errorf("%s 应不可批准", o.Def.Name)
		}
	}
}

func TestCallOpenAPIHeaderCookieAndAPIKey(t *testing.T) {
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Clone(r.Context()) }))
	t.Cleanup(srv.Close)
	b := &HTTPBinding{Method: "GET", Path: "/x", Params: []HTTPParam{{Name: "X-Trace", In: "header"}, {Name: "tenant", In: "cookie", Required: true},
		{Name: "q", In: "query"}}}
	cred := credential{Key: "k1", In: "query", Name: "api_key"}
	if _, err := callOpenAPI(context.Background(), testDoer(t), srv.URL, b, cred, json.RawMessage(`{"X-Trace":"t-1","tenant":"acme","q":"z"}`)); err != nil {
		t.Fatal(err)
	}
	if got.Header.Get("X-Trace") != "t-1" || got.Header.Get("Cookie") != "tenant=acme" {
		t.Fatalf("请求头 %v", got.Header)
	}
	if q := got.URL.Query(); q.Get("api_key") != "k1" || q.Get("q") != "z" {
		t.Fatalf("查询 %s", got.URL.RawQuery)
	}
	for _, args := range []string{`{"X-Trace":"a\r\nX-Evil: 1","tenant":"x"}`, `{"tenant":"a;b=c"}`, `{}`} {
		if _, err := callOpenAPI(context.Background(), testDoer(t), srv.URL, b, credential{}, json.RawMessage(args)); err == nil {
			t.Errorf("%s 应被拒绝", args)
		}
	}
}
