package platform

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// platform.app.create 的 origin（第 10.13 节）：只接受 "ai"（向导 "描述需求 → AI 生成" 路径）；同时给出 template 时仍为 template:<名>。
func TestAppCreateOriginAI(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	e := newTestEnv(t, func(d *Deps) { d.Lifecycle = &recLifecycle{} })
	_, p := e.seedCreator(t)
	key := appKey()
	e.mustInvoke(t, p, "platform.app.create", map[string]any{"key": key, "name": "报销", "description": "员工报销", "stage": "draft", "origin": "ai"})
	if n := e.count(t, `SELECT count(*) FROM platform.app WHERE key = $1 AND origin = 'ai'`, key); n != 1 {
		t.Fatal("origin = ai")
	}
	key2 := appKey()
	e.mustInvoke(t, p, "platform.app.create", map[string]any{"key": key2, "name": "报销", "template": "crm", "stage": "draft", "origin": "ai"})
	if n := e.count(t, `SELECT count(*) FROM platform.app WHERE key = $1 AND origin = 'template:crm'`, key2); n != 1 {
		t.Fatal("带模板时 origin = template:<名>")
	}
	for _, bad := range []string{"import", "blank", "template:crm"} {
		_, err := e.invoke(t, p, "platform.app.create", map[string]any{"key": appKey(), "name": "x", "origin": bad})
		wantCode(t, err, contract.CodeInvalidInput)
	}
}
