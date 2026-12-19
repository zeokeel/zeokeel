package federation

import (
	"net/url"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 批准后的外部工具：确认预览显示调用地址的主机（OpenAPI 文档给出的基地址，ADR-476）。
func TestFederatedSpecEgressPreview(t *testing.T) {
	f := newFixture(t)
	api := newFakeAPI(t)
	prefix := uniquePrefix()
	out := f.mustCall(f.admin, "platform.federation.register",
		`{"prefix":"`+prefix+`","kind":"openapi","title":"宠物接口","url":"`+api.srv.URL+`/openapi.json"}`)
	id := out["id"].(string)
	f.mustCall(f.admin, "platform.federation.sync", `{"id":"`+id+`"}`)
	f.mustCall(f.admin, "platform.federation.tool.approve", `{"id":"`+id+`","tools":["deletePet"]}`)
	del, ok := f.specByID(CapabilityID(prefix, "deletepet"))
	if !ok || del.DryRun == nil {
		t.Fatalf("deletePet 缺少确认预览: %+v", del)
	}
	got, err := del.DryRun(t.Context(), &contract.Call{CapabilityID: del.ID})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(api.srv.URL)
	if want := "会发送数据到 " + u.Host + "（外部服务 宠物接口）"; got != want {
		t.Fatalf("预览 %q，期望 %q", got, want)
	}
}
