package federation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 员工添加个人连接：保存后立即读取工具；令牌加密保存、输出不回显；别人看不到也改不了。
func TestPersonalMCPLifecycle(t *testing.T) {
	f := newFixture(t)
	srv := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", readOnlyAnn()), objSchemaTool("close_issue", "关闭工单", nil))
	srv.requireToken = "secret-tok"
	alice, bob := f.user(), f.user()

	// 测试连接（不保存）
	tr := f.mustCall(alice, "platform.federation.mine.test", fmt.Sprintf(`{"url":%q,"token":"secret-tok"}`, srv.URL()))
	if tr["ok"] != true || tr["toolCount"].(float64) != 2 {
		t.Fatalf("测试连接结果错误：%v", tr)
	}
	bad := f.mustCall(alice, "platform.federation.mine.test", fmt.Sprintf(`{"url":%q}`, srv.URL()))
	if bad["ok"] != false || bad["error"] == "" {
		t.Fatalf("缺少令牌时测试应失败并给出原因：%v", bad)
	}

	added := f.mustCall(alice, "platform.federation.mine.add",
		fmt.Sprintf(`{"title":"GitLab 工单","url":%q,"token":"secret-tok","headers":{"X-Tenant":"acme"}}`, srv.URL()))
	id := added["id"].(string)
	if added["toolCount"].(float64) != 2 || added["authSet"] != true || added["toolPrefix"] != "mcp__gitlab__" || added["enabled"] != true {
		t.Fatalf("添加结果错误：%v", added)
	}
	if names, _ := added["headerNames"].([]any); len(names) != 1 || names[0] != "X-Tenant" {
		t.Fatalf("应只返回请求头名称：%v", added["headerNames"])
	}
	raw, _ := json.Marshal(added)
	if strings.Contains(string(raw), "secret-tok") || strings.Contains(string(raw), "acme") {
		t.Fatalf("输出不得回显令牌或请求头的值：%s", raw)
	}
	// 数据库中只有密文
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		var cipher string
		if err := tx.QueryRow(ctx, `SELECT headers_cipher FROM platform.fed_personal_server WHERE id = $1`, id).Scan(&cipher); err != nil {
			return err
		}
		if strings.Contains(cipher, "secret-tok") || !strings.HasPrefix(cipher, "enc:") {
			t.Fatalf("凭据应加密保存：%q", cipher)
		}
		return nil
	})

	// 列表带内置推荐连接（ADR-497）
	if l := f.mustCall(bob, "platform.federation.mine.list", `{}`); len(l["presets"].([]any)) != len(MCPPresets) {
		t.Fatalf("应返回内置推荐连接：%v", l["presets"])
	}
	// 别人看不到、改不了、删不了
	if l := f.mustCall(bob, "platform.federation.mine.list", `{}`); len(l["servers"].([]any)) != 0 {
		t.Fatalf("别人的连接不应可见：%v", l)
	}
	for _, capID := range []string{"platform.federation.mine.update", "platform.federation.mine.refresh", "platform.federation.mine.delete"} {
		args := fmt.Sprintf(`{"id":%q}`, id)
		if capID == "platform.federation.mine.update" {
			args = fmt.Sprintf(`{"id":%q,"enabled":false}`, id)
		}
		if _, err := f.call(bob, capID, args); codeOf(err) != contract.CodeNotFound {
			t.Fatalf("%s 操作别人的连接应 not_found，得到 %v", capID, err)
		}
	}
	if _, err := f.call(bob, "platform.federation.mine.test", fmt.Sprintf(`{"id":%q}`, id)); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("测试别人的连接应 not_found，得到 %v", err)
	}

	// 停用 / 改名（未改地址与凭据时保留令牌）
	up := f.mustCall(alice, "platform.federation.mine.update", fmt.Sprintf(`{"id":%q,"title":"工单","enabled":false}`, id))
	if up["enabled"] != false || up["title"] != "工单" || up["authSet"] != true || up["toolPrefix"] != "mcp__gitlab__" {
		t.Fatalf("修改结果错误：%v", up)
	}
	// 用已保存的令牌测试
	if tr := f.mustCall(alice, "platform.federation.mine.test", fmt.Sprintf(`{"id":%q}`, id)); tr["ok"] != true {
		t.Fatalf("用已保存的凭据测试应成功：%v", tr)
	}
	// 刷新工具
	srv.setTools(objSchemaTool("get_issue", "读取工单", readOnlyAnn()))
	if r := f.mustCall(alice, "platform.federation.mine.refresh", fmt.Sprintf(`{"id":%q}`, id)); r["toolCount"].(float64) != 1 {
		t.Fatalf("刷新后工具数应为 1：%v", r)
	}
	// 清除令牌 → 重新读取失败，记录 lastError
	cl := f.mustCall(alice, "platform.federation.mine.update", fmt.Sprintf(`{"id":%q,"clearToken":true}`, id))
	if cl["authSet"] != false || cl["lastError"] == nil || cl["lastError"] == "" {
		t.Fatalf("清除令牌后应记录读取失败：%v", cl)
	}

	del := f.mustCall(alice, "platform.federation.mine.delete", fmt.Sprintf(`{"id":%q}`, id))
	if del["deleted"] != true {
		t.Fatalf("删除结果错误：%v", del)
	}
	if l := f.mustCall(alice, "platform.federation.mine.list", `{}`); len(l["servers"].([]any)) != 0 {
		t.Fatalf("删除后列表应为空：%v", l)
	}
}

// 运行时：只给本人启用的连接；会话关闭的不给；管理员关闭后都不给；调用写审计。
func TestPersonalMCPRuntime(t *testing.T) {
	f := newFixture(t)
	srv := newFakeMCP(t, objSchemaTool("get_issue", "读取工单", readOnlyAnn()), objSchemaTool("fail", "失败", nil))
	alice, bob := f.user(), f.user()
	a := f.mustCall(alice, "platform.federation.mine.add", fmt.Sprintf(`{"title":"Jira","url":%q}`, srv.URL()))
	sid := uuid.MustParse(a["id"].(string))
	f.mustCall(alice, "platform.federation.mine.add", fmt.Sprintf(`{"title":"Jira","url":%q}`, srv.URL())) // 同名 → slug 去重
	ctx := context.Background()
	conv := uuid.Must(uuid.NewV7())

	tools, err := f.svc.PersonalToolsFor(ctx, alice.UserID, conv)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 4 {
		t.Fatalf("两个连接共 4 个工具，得到 %d", len(tools))
	}
	names := map[string]bool{}
	for _, x := range tools {
		names[x.Name] = true
	}
	if !names["mcp__jira__get_issue"] || !names["mcp__jira2__get_issue"] {
		t.Fatalf("工具名应带去重后的连接短名：%v", names)
	}
	if bt, _ := f.svc.PersonalToolsFor(ctx, bob.UserID, conv); len(bt) != 0 {
		t.Fatalf("别人不应得到我的工具：%v", bt)
	}

	// 会话关闭
	f.mustCall(alice, "platform.federation.mine.session.set", fmt.Sprintf(`{"id":%q,"conversationId":%q,"enabled":false}`, sid, conv))
	if tl, _ := f.svc.PersonalToolsFor(ctx, alice.UserID, conv); len(tl) != 2 {
		t.Fatalf("会话中关闭一个连接后应剩 2 个工具，得到 %d", len(tl))
	}
	if tl, _ := f.svc.PersonalToolsFor(ctx, alice.UserID, uuid.Must(uuid.NewV7())); len(tl) != 4 {
		t.Fatal("会话开关只影响该会话")
	}
	l := f.mustCall(alice, "platform.federation.mine.list", fmt.Sprintf(`{"conversationId":%q}`, conv))
	off := 0
	for _, s := range l["servers"].([]any) {
		if s.(map[string]any)["sessionEnabled"] == false {
			off++
		}
	}
	if off != 1 {
		t.Fatalf("列表应标出本会话关闭的连接：%v", l)
	}
	if _, err := f.call(bob, "platform.federation.mine.session.set", fmt.Sprintf(`{"id":%q,"conversationId":%q,"enabled":true}`, sid, conv)); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("别人不能开关我的连接：%v", err)
	}
	f.mustCall(alice, "platform.federation.mine.session.set", fmt.Sprintf(`{"id":%q,"conversationId":%q,"enabled":true}`, sid, conv))

	// 调用
	out, err := f.svc.CallPersonal(ctx, PersonalCallMeta{UserID: alice.UserID, ClientID: "agent:t1", RequestID: "r1"}, sid, "get_issue", json.RawMessage(`{"id":"A-1"}`))
	if err != nil || out.IsError || !strings.Contains(out.Content, `A-1`) {
		t.Fatalf("调用结果错误：%+v %v", out, err)
	}
	if _, err := f.svc.CallPersonal(ctx, PersonalCallMeta{UserID: bob.UserID}, sid, "get_issue", nil); codeOf(err) != contract.CodeNotFound {
		t.Fatalf("别人不能调用我的连接：%v", err)
	}
	rwTx(t, f.env, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.federation.mine.call' AND user_id = $1`, alice.UserID).Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			t.Fatalf("调用应写一条审计，得到 %d", n)
		}
		return nil
	})

	// 管理员关闭
	adm := f.mustCall(f.admin, "platform.federation.personal.get", `{}`)
	if adm["allowed"] != true || adm["servers"].(float64) < 2 || adm["users"].(float64) < 1 {
		t.Fatalf("管理员视图错误：%v", adm)
	}
	f.mustCall(f.admin, "platform.federation.personal.set", `{"allowed":false}`)
	if tl, _ := f.svc.PersonalToolsFor(ctx, alice.UserID, conv); len(tl) != 0 {
		t.Fatal("管理员关闭后不应提供个人工具")
	}
	if _, err := f.svc.CallPersonal(ctx, PersonalCallMeta{UserID: alice.UserID}, sid, "get_issue", nil); err == nil {
		t.Fatal("管理员关闭后不能调用")
	}
	if _, err := f.call(alice, "platform.federation.mine.add", fmt.Sprintf(`{"title":"x","url":%q}`, srv.URL())); codeOf(err) != contract.CodeForbidden {
		t.Fatalf("管理员关闭后不能新增：%v", err)
	}
	l = f.mustCall(alice, "platform.federation.mine.list", `{}`)
	if l["allowed"] != false || len(l["servers"].([]any)) != 2 {
		t.Fatalf("关闭后仍可查看已有连接：%v", l)
	}
	f.mustCall(alice, "platform.federation.mine.delete", fmt.Sprintf(`{"id":%q}`, sid))
	f.mustCall(f.admin, "platform.federation.personal.set", `{"allowed":true}`)
}
