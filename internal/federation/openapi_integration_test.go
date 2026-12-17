package federation

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/contract/contracttest"
)

// OpenAPI 文档 → 能力：GET 为 query，其余为 mutation；全部需要逐个批准（规格第 10.14.2、10.14.3 节）。
func TestOpenAPIToCapabilities(t *testing.T) {
	f := newFixture(t)
	api := newFakeAPI(t)
	prefix := uniquePrefix()
	out := f.mustCall(f.admin, "platform.federation.register",
		`{"prefix":"`+prefix+`","kind":"openapi","title":"宠物接口","url":"`+api.srv.URL+`/openapi.json"}`)
	id := out["id"].(string)
	sync := f.mustCall(f.admin, "platform.federation.sync", `{"id":"`+id+`"}`)
	if sync["added"].(float64) != 6 || sync["unsupported"].(float64) != 2 {
		t.Fatalf("同步结果 %v", sync)
	}
	fed, err := f.svc.FederatedSpecs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range fed {
		if strings.HasPrefix(s.ID, "platform.ext."+prefix+".") {
			t.Fatal("未批准的操作不应生成能力")
		}
	}
	f.mustCall(f.admin, "platform.federation.tool.approve", `{"id":"`+id+`","tools":["listPets","createPet","deletePet"]}`)
	list, ok := f.specByID(CapabilityID(prefix, "listpets"))
	if !ok || list.Kind != contract.KindQuery || list.Risk != contract.RiskMedium {
		t.Fatalf("listPets: %+v", list)
	}
	create, _ := f.specByID(CapabilityID(prefix, "createpet"))
	if create.Kind != contract.KindMutation || create.Risk != contract.RiskMedium || create.Confirm != contract.ConfirmNone {
		t.Fatalf("createPet: %s %v %s", create.Kind, create.Risk, create.Confirm)
	}
	del, _ := f.specByID(CapabilityID(prefix, "deletepet"))
	if del.Risk != contract.RiskHigh || del.Confirm != contract.ConfirmHuman {
		t.Fatalf("deletePet: %v %s", del.Risk, del.Confirm)
	}
	for _, s := range []contract.CapabilitySpec{list, create, del} {
		if errs := contracttest.CheckSpecStatic(s); len(errs) > 0 {
			t.Fatal(errs)
		}
	}

	u := f.user()
	res, err := f.callSpec(list, u, `{"limit":3,"tenant":"acme"}`)
	if err != nil {
		t.Fatal(err)
	}
	o := res.Value.(extOutput)
	if o.Status != 200 || o.StructuredContent == nil || !strings.Contains(res.Text, "宠物接口") {
		t.Fatalf("结果 %+v", o)
	}
	if r := api.last(); r.Method != "GET" || r.Path != "/api/v1/pets" || r.Query != "limit=3" || r.Auth != "" || r.Cookie != "tenant=acme" {
		t.Fatalf("请求 %+v", r)
	}
	if _, err := f.callSpec(create, u, `{"body":{"name":"旺财"},"idempotency_key":"c1"}`); err != nil {
		t.Fatal(err)
	}
	if r := api.last(); r.Method != "POST" || r.Body != `{"name":"旺财"}` {
		t.Fatalf("请求 %+v", r)
	}
	if _, err := f.callSpec(del, u, `{"petId":"missing"}`); codeOf(err) != contract.CodeValidationFailed {
		t.Fatalf("HTTP 404 应为 validation_failed: %v", err)
	}

	// baseUrl 覆盖文档地址，并使全部工具回到待批准。
	upd := f.mustCall(f.admin, "platform.federation.update", `{"id":"`+id+`","baseUrl":"`+api.srv.URL+`/v2"}`)
	if upd["resetApprovals"] != true {
		t.Fatalf("%v", upd)
	}
	f.mustCall(f.admin, "platform.federation.tool.approve", `{"id":"`+id+`","tools":["listPets"]}`)
	list, _ = f.specByID(CapabilityID(prefix, "listpets"))
	if _, err := f.callSpec(list, u, `{"tenant":"acme"}`); err != nil {
		t.Fatal(err)
	}
	if r := api.last(); r.Path != "/v2/pets" {
		t.Fatalf("应使用登记的 baseUrl: %+v", r)
	}
}
