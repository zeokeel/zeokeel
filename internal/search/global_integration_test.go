package search

import (
	"context"
	"testing"
)

// platform.search 对每个应用调用同一个 Search：字段裁剪与行级过滤不变；不存在或出错的应用列入 skipped。
func TestSearchAllUsesAppSearch(t *testing.T) {
	f := newFixture(t)
	r1, _, _, _ := f.seed(t)
	dir := fakeDir{apps: []AppRef{{Key: f.app, Title: "合同管理", Objects: map[string]string{"contract": "合同"}}, {Key: "zzghost", Title: "已删除"}}}
	p := f.principal(f.alice)
	res, err := f.svc.SearchAll(context.Background(), p, dir, GlobalQuery{Query: "采购合同"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Results) != 1 || res.Results[0].ID != r1 || res.Results[0].App != f.app || res.Results[0].ObjectTitle != "合同" ||
		res.Results[0].Snippet != "华东区服务器【采购】合同" {
		t.Fatalf("结果: %+v", res.Results)
	}
	if !res.Partial || len(res.Skipped) != 1 || res.Skipped[0].App != "zzghost" {
		t.Fatalf("skipped: %+v", res)
	}
	// 被 deny 的字段不参与匹配，摘要不泄露
	res, err = f.svc.SearchAll(context.Background(), p, dir, GlobalQuery{Query: "底价", Apps: []string{f.app}})
	if err != nil || len(res.Results) != 0 || res.Partial {
		t.Fatalf("deny 字段: %+v %v", res, err)
	}
	// 空关键词：invalid_input
	if _, err := f.svc.SearchAll(context.Background(), p, dir, GlobalQuery{Query: "  "}); err == nil {
		t.Fatal("空关键词应报错")
	}
}
