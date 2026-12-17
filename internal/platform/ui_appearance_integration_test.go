package platform

import (
	"context"
	"image/color"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 背景图与全站默认外观（ADR-437、438）。site 行全局唯一：只在本测试中修改。
func TestUIBackgroundAndAppearance(t *testing.T) {
	e := newTestEnv(t)
	u := e.seedUser(t, uniq("bg"))
	other := e.seedUser(t, uniq("bg"))
	p := principal(u)
	img := pngBytes(t, solidImage(1200, 800, color.NRGBA{30, 60, 90, 255}))
	uri := dataURI("image/png", img)

	// 初始没有图片
	if g := e.mustInvoke(t, p, "platform.ui.background.get", map[string]any{"scope": "me"}); g["dataUri"] != nil {
		t.Fatalf("初始应无图片: %v", g)
	}
	// 本人上传
	out := e.mustInvoke(t, p, "platform.ui.background.set", map[string]any{"scope": "me", "dataUri": uri})
	ver, _ := out["version"].(string)
	if len(ver) != 16 || out["width"] != float64(1200) || out["height"] != float64(800) || out["bytes"].(float64) <= 0 || out["stats"] == nil {
		t.Fatalf("set 输出: %v", out)
	}
	g := e.mustInvoke(t, p, "platform.ui.background.get", map[string]any{"scope": "me"})
	if s, _ := g["dataUri"].(string); !strings.HasPrefix(s, "data:image/jpeg;base64,") || g["version"] != ver || g["width"] != float64(1200) {
		t.Fatalf("get: %v", g)
	}
	if st := g["stats"].(map[string]any); st["mean"] == nil {
		t.Fatalf("stats: %v", st)
	}
	// 只属于本人
	if g := e.mustInvoke(t, principal(other), "platform.ui.background.get", map[string]any{"scope": "me"}); g["dataUri"] != nil {
		t.Fatal("背景图只属于本人")
	}
	// 审计不保存图片数据
	var args string
	e.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT args::text FROM platform.audit WHERE user_id = $1 AND capability_id = 'platform.ui.background.set' ORDER BY at DESC LIMIT 1`, u).Scan(&args)
	})
	if strings.Contains(args, "base64") || !strings.Contains(args, `"scope"`) {
		t.Fatalf("审计参数不应包含图片: %s", args)
	}
	// 校验错误
	_, err := e.invoke(t, p, "platform.ui.background.set", map[string]any{"scope": "me", "dataUri": "data:image/gif;base64,R0lGOD"})
	wantCode(t, err, contract.CodeValidationFailed)
	// 删除
	if d := e.mustInvoke(t, p, "platform.ui.background.set", map[string]any{"scope": "me", "dataUri": nil}); d["version"] != nil {
		t.Fatalf("删除输出: %v", d)
	}
	if g := e.mustInvoke(t, p, "platform.ui.background.get", map[string]any{"scope": "me"}); g["dataUri"] != nil {
		t.Fatalf("删除后: %v", g)
	}

	// 员工不能设置全站背景图
	_, err = e.invoke(t, p, "platform.ui.background.set", map[string]any{"scope": "site", "dataUri": uri})
	wantCode(t, err, contract.CodeForbidden)

	// 先清理 site（-count>1 时可重复）
	e.mustInvoke(t, e.admin, "platform.ui.appearance.default.set", map[string]any{"appearance": nil})
	e.mustInvoke(t, e.admin, "platform.ui.background.set", map[string]any{"scope": "site", "dataUri": nil})
	if d := e.mustInvoke(t, p, "platform.ui.preferences.get", nil)["defaults"].(map[string]any); len(d) != 0 {
		t.Fatalf("没有全站默认时 defaults 应为空: %v", d)
	}
	// custom 但还没有全站图片
	_, err = e.invoke(t, e.admin, "platform.ui.appearance.default.set", map[string]any{"appearance": map[string]any{"background": "custom", "blur": 10, "dim": 20}})
	wantCode(t, err, contract.CodeValidationFailed)
	// 非法属性 / 取值由 inputSchema 拒绝
	_, err = e.invoke(t, e.admin, "platform.ui.appearance.default.set", map[string]any{"appearance": map[string]any{"background": "builtin:nope", "blur": 10, "dim": 20}})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.invoke(t, e.admin, "platform.ui.appearance.default.set", map[string]any{"appearance": map[string]any{"background": "plain", "blur": 41, "dim": 20}})
	wantCode(t, err, contract.CodeInvalidInput)
	_, err = e.invoke(t, e.admin, "platform.ui.appearance.default.set", map[string]any{"appearance": map[string]any{"background": "plain", "blur": 1, "dim": 2, "x": 1}})
	wantCode(t, err, contract.CodeInvalidInput)

	// 内置背景
	o := e.mustInvoke(t, e.admin, "platform.ui.appearance.default.set", map[string]any{"appearance": map[string]any{"background": "builtin:aurora", "blur": 16, "dim": 30}})
	if a := o["appearance"].(map[string]any); a["background"] != "builtin:aurora" {
		t.Fatalf("default.set 输出: %v", o)
	}
	d := e.mustInvoke(t, p, "platform.ui.preferences.get", nil)["defaults"].(map[string]any)["appearance"].(map[string]any)
	if d["background"] != "builtin:aurora" || d["blur"] != float64(16) || d["dim"] != float64(30) || d["customVersion"] != nil {
		t.Fatalf("defaults: %v", d)
	}

	// 管理员上传全站图片后可选 custom；员工可读取全站图片
	so := e.mustInvoke(t, e.admin, "platform.ui.background.set", map[string]any{"scope": "site", "dataUri": uri})
	e.mustInvoke(t, e.admin, "platform.ui.appearance.default.set", map[string]any{"appearance": map[string]any{"background": "custom", "blur": 0, "dim": 40}})
	d = e.mustInvoke(t, p, "platform.ui.preferences.get", nil)["defaults"].(map[string]any)["appearance"].(map[string]any)
	if d["background"] != "custom" || d["customVersion"] != so["version"] {
		t.Fatalf("custom defaults: %v（site %v）", d, so)
	}
	if g := e.mustInvoke(t, p, "platform.ui.background.get", map[string]any{"scope": "site"}); g["version"] != so["version"] || g["dataUri"] == nil {
		t.Fatalf("员工读取全站图片: %v", g)
	}
	// 删除全站图片：默认外观的 custom 回到纯色，其余保留
	e.mustInvoke(t, e.admin, "platform.ui.background.set", map[string]any{"scope": "site", "dataUri": nil})
	d = e.mustInvoke(t, p, "platform.ui.preferences.get", nil)["defaults"].(map[string]any)["appearance"].(map[string]any)
	if d["background"] != "plain" || d["dim"] != float64(40) || d["customVersion"] != nil {
		t.Fatalf("删除全站图片后: %v", d)
	}
	// 清除默认
	if o := e.mustInvoke(t, e.admin, "platform.ui.appearance.default.set", map[string]any{"appearance": nil}); o["appearance"] != nil {
		t.Fatalf("清除输出: %v", o)
	}
	if d := e.mustInvoke(t, p, "platform.ui.preferences.get", nil)["defaults"].(map[string]any); len(d) != 0 {
		t.Fatalf("清除后 defaults: %v", d)
	}

	// 只在界面暴露
	mcp := *p
	mcp.Channel = contract.ChannelMCP
	_, err = e.invoke(t, &mcp, "platform.ui.background.get", map[string]any{"scope": "me"})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, &mcp, "platform.ui.background.set", map[string]any{"scope": "me", "dataUri": nil})
	wantCode(t, err, contract.CodeNotFound)
	_, err = e.invoke(t, &mcp, "platform.ui.appearance.default.set", map[string]any{"appearance": nil})
	wantCode(t, err, contract.CodeNotFound)

	// 示例可执行
	for _, id := range []string{"platform.ui.background.get", "platform.ui.background.set", "platform.ui.appearance.default.set"} {
		sp, _ := e.svc.Spec(id)
		checkExamples(t, sp, e.admin)
	}
	e.mustInvoke(t, e.admin, "platform.ui.appearance.default.set", map[string]any{"appearance": nil})
}
