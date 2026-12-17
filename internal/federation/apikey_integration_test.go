package federation

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 服务级 API key：管理员登记时设置，加密保存、不回显；所有用户共用（规格第 10.14.4 节）。
func TestServerAPIKey(t *testing.T) {
	f := newFixture(t)
	ext := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", readOnlyAnn()))
	ext.requireHeader = [2]string{"X-API-Key", "k-server"}
	prefix := uniquePrefix()
	out := f.mustCall(f.admin, "platform.federation.register", `{"prefix":"`+prefix+`","kind":"mcp","title":"工单","url":"`+ext.URL()+`",
 "auth":{"type":"apikey","in":"header","name":"X-API-Key","per":"server"},"apiKey":"k-server"}`)
	id := out["id"].(string)
	f.mustCall(f.admin, "platform.federation.sync", `{"id":"`+id+`"}`)
	f.mustCall(f.admin, "platform.federation.tool.approve", `{"id":"`+id+`","tools":["get_issue"]}`)
	if _, err := f.call(f.user(), CapabilityID(prefix, "get_issue"), `{}`); err != nil {
		t.Fatal(err)
	}
	got := f.mustCall(f.admin, "platform.federation.get", `{"id":"`+id+`"}`)
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "k-server") {
		t.Fatal("API key 不得回显")
	}
	if got["server"].(map[string]any)["apiKeySet"] != true {
		t.Fatalf("应标明已设置 API key: %v", got["server"])
	}
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		var k string
		if err := tx.QueryRow(ctx, `SELECT api_key FROM platform.fed_server WHERE id = $1`, id).Scan(&k); err != nil {
			return err
		}
		if !strings.HasPrefix(k, "enc:") {
			t.Errorf("API key 未加密: %q", k)
		}
		return nil
	})
	f.mustCall(f.admin, "platform.federation.update", `{"id":"`+id+`","apiKey":"k2"}`)
	ext.requireHeader = [2]string{"X-API-Key", "k2"}
	if _, err := f.call(f.user(), CapabilityID(prefix, "get_issue"), `{}`); err != nil {
		t.Fatalf("替换 API key 后: %v", err)
	}
	conns := f.mustCall(f.user(), "platform.federation.connections", `{}`)
	found := false
	for _, x := range conns["servers"].([]any) {
		if m := x.(map[string]any); m["id"] == id {
			found = true
			if m["per"] != "server" {
				t.Fatalf("connections 应带 per = server: %v", m)
			}
		}
	}
	if !found {
		t.Fatal("connections 应列出该服务")
	}
	// 本人 API key 只用于 per = user 的服务。
	if _, err := f.call(f.user(), "platform.federation.set_api_key", `{"id":"`+id+`","apiKey":"x"}`); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("per = server 的服务不接受个人 API key: %v", err)
	}
}

// 每用户 API key：用户各自设置；没有时 forbidden 并提示 set_api_key（规格第 10.14.4 节）。
func TestPerUserAPIKey(t *testing.T) {
	f := newFixture(t)
	api := newFakeAPI(t)
	prefix := uniquePrefix()
	out := f.mustCall(f.admin, "platform.federation.register", `{"prefix":"`+prefix+`","kind":"openapi","title":"宠物","url":"`+api.srv.URL+`/openapi.json",
 "auth":{"type":"apikey","in":"query","name":"api_key","per":"user"}}`)
	id := out["id"].(string)
	if _, err := f.call(f.admin, "platform.federation.sync", `{"id":"`+id+`"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("管理员未设置个人 API key 时同步应为 forbidden: %v", err)
	}
	f.mustCall(f.admin, "platform.federation.set_api_key", `{"id":"`+id+`","apiKey":"admin-key"}`)
	f.mustCall(f.admin, "platform.federation.sync", `{"id":"`+id+`"}`)
	if q := api.last().Query; q != "api_key=admin-key" {
		t.Fatalf("读取文档应带调用者的 API key: %q", q)
	}
	f.mustCall(f.admin, "platform.federation.tool.approve", `{"id":"`+id+`","tools":["listPets"]}`)
	capID := CapabilityID(prefix, "listpets")
	u := f.user()
	_, err := f.call(u, capID, `{"tenant":"a"}`)
	if e := contract.AsError(err); e.Code != contract.CodeForbidden || !strings.Contains(e.Hint, "platform.federation.set_api_key") {
		t.Fatalf("未设置 API key: %+v", e)
	}
	f.mustCall(u, "platform.federation.set_api_key", `{"id":"`+id+`","apiKey":"user-key"}`)
	if _, err := f.call(u, capID, `{"tenant":"a","limit":2}`); err != nil {
		t.Fatal(err)
	}
	if q := api.last().Query; !strings.Contains(q, "api_key=user-key") || !strings.Contains(q, "limit=2") {
		t.Fatalf("应带本人的 API key: %q", q)
	}
	conns := f.mustCall(u, "platform.federation.connections", `{}`)
	for _, x := range conns["servers"].([]any) {
		if m := x.(map[string]any); m["id"] == id && (m["connected"] != true || m["per"] != "user") {
			t.Fatalf("设置后 connected 应为 true，per 为 user: %v", m)
		}
	}
	if _, err := f.call(u, "platform.federation.connect", `{"id":"`+id+`"}`); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("apikey 服务不能发起 OAuth: %v", err)
	}
	f.mustCall(u, "platform.federation.disconnect", `{"id":"`+id+`"}`)
	if _, err := f.call(u, capID, `{"tenant":"a"}`); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("删除后应为 forbidden: %v", err)
	}
	// 每用户的服务不接受服务级 apiKey。
	if _, err := f.call(f.admin, "platform.federation.update", `{"id":"`+id+`","apiKey":"x"}`); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("per = user 的服务不接受 apiKey: %v", err)
	}
}
