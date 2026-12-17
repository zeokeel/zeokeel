package expr

import "testing"

// 入站接口与公开表单的 request / result 变量（ADR-081、086）。
func TestEvalRequestVars(t *testing.T) {
	v, err := evalOne(t, Decls{Request: true}, "request.body.title + ':' + string(result.id)", Activation{
		Vars: map[string]any{"request": map[string]any{"body": map[string]any{"title": "打印机"}}, "result": map[string]any{"id": 7}},
	})
	if err != nil || v != "打印机:7" {
		t.Fatalf("v = %v，err = %v", v, err)
	}
	if _, err := mustEnv(t, Decls{}).Compile("request.body", AnyResult); err == nil {
		t.Fatal("未声明 Request 时不应有 request 变量")
	}
}
