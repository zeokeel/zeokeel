package e2e

// e2e 22（ADR-160、第 8.11.1 节、第 20.4.1 节）：MCP 按人授权。
// 覆盖（ADR-198 授权只收紧）：无匹配 grant 按应用 stage；显式 off 端点 404；多部门 / 多层取最严；
// tool_filter 只收窄、不能放宽 stage；app IS NULL（全部应用）的全局授权是收紧规则，覆盖之后新建的应用，
// 按应用单独授权也不能放宽全局收紧。

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestV2E2E22MCPGrant(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.login("admin", adminPass) // 平台管理员
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}
	adminID := e.callOK(admin, "platform.user.me", map[string]any{})["id"].(string)

	// 组织：集团 ⊃ 销售部 ⊃ 华东销售部；集团 ⊃ 研发部。
	dept := func(name, parent string) string {
		args := map[string]any{"name": name}
		if parent != "" {
			args["parentId"] = parent
		}
		return e.confirm(admin, "platform.department.create", args)["id"].(string)
	}
	root := dept("集团", "")
	sales := dept("销售部", root)
	east := dept("华东销售部", sales)
	rd := dept("研发部", root)
	user := func(name string, depts ...string) string {
		var ds []map[string]any
		for _, d := range depts {
			ds = append(ds, map[string]any{"id": d})
		}
		u := e.confirm(admin, "platform.user.create", map[string]any{
			"username": name, "displayName": name, "password": salesPass, "departments": ds,
		})
		return u["id"].(string)
	}
	uSales := user("gsales", sales)
	uEast := user("geast", east)
	uMulti := user("gmulti", sales, rd) // 兼属销售部与研发部
	uNone := user("gnone", sales)

	// 应用 crm（内置模板）并改为 stage write；把销售角色绑定给 4 个用户。
	e.createFromTemplate(admin, "crm", "客户关系管理", "crm", "crm.customer.query")
	e.republish(admin, "crm", func(src string) string {
		return strings.Replace(src, "stage: write_confirm", "stage: write", 1)
	})
	sids := map[string]string{}
	for _, u := range []struct{ name, id string }{{"gsales", uSales}, {"geast", uEast}, {"gmulti", uMulti}, {"gnone", uNone}} {
		e.bindRole(admin, "crm", "sales", u.id)
		sids[u.id] = e.login(u.name, salesPass)
	}
	for id, sid := range sids {
		e.eventually(15*time.Second, "用户获得 crm 角色 "+id, func() bool {
			code, _ := e.call(sid, "crm.customer.query", map[string]any{})
			return code == http.StatusOK
		})
	}
	resource := e.base + "/mcp/apps/crm"
	e.sql(`INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, status, created_at)
		VALUES ($1, 'registered', 'E2E Agent', $2, 'active', now())`, clientID, []string{redirectURI})
	token := func(uid, scope string) string { return e.oauthToken(sids[uid], resource, scope) }
	call := func(tok, tool string, args map[string]any) (*mcp.CallToolResult, error) {
		s := e.mcpSession(ctx, resource, tok)
		return s.CallTool(ctx, &mcp.CallToolParams{Name: "catalog_invoke",
			Arguments: map[string]any{"name": tool, "arguments": args}})
	}
	allowed := func(tok, tool string, args map[string]any) {
		t.Helper()
		r, err := call(tok, tool, args)
		require.NoError(t, err, tool)
		require.False(t, r.IsError, "%s: %s", tool, toolText(r))
	}
	// denied：被 stage 或 tool_filter 收窄掉的工具必须从 MCP 视图中移除，catalog_invoke 返回 JSON-RPC -32602「未知工具」。
	// 若返回 isError forbidden，说明工具仍在视图里、只是调用被 registry 拒绝——本用例要验证的视图过滤并未生效，应失败。
	denied := func(tok, tool string, args map[string]any) {
		t.Helper()
		r, err := call(tok, tool, args)
		require.Error(t, err, "%s 应因未暴露被拒（未知工具），实际返回 %+v", tool, r)
		assert.Contains(t, err.Error(), "未知工具", "%s 应因未暴露/未授权被拒：%v", tool, err)
	}

	// 1) 授权只收紧：无匹配 grant 时按应用 stage（write），升级后既有 MCP 客户端不受影响；
	//    显式 off 授权后端点 404（第 10.9.3 节）。
	tokNone := token(uNone, "app:crm:read app:crm:write")
	assert.Equal(t, http.StatusOK, mcpStatus(t, resource, tokNone), "无匹配 grant 时按应用 stage 开放")
	allowed(tokNone, "customer_create", map[string]any{"name": "无授权按应用阶段"})
	e.confirm(admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": uNone, "app": "crm", "maxStage": "off",
	})
	assert.Equal(t, http.StatusNotFound, mcpStatus(t, resource, tokNone), "显式 off 授权时 MCP 端点应 404")

	// 2) 多部门 / 多层取最严：
	//    销售部（包含下级部门）授予 write；研发部授予 readonly。
	//    销售部直属 uSales、子部门 uEast 继承 write；兼属两部门的 uMulti 取 min(write, readonly) = readonly。
	e.confirm(admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "department", "subjectId": sales, "app": "crm", "maxStage": "write", "includeSubDepartments": true,
	})
	e.confirm(admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "department", "subjectId": rd, "app": "crm", "maxStage": "readonly",
	})
	tokSales := token(uSales, "app:crm:read app:crm:write")
	tokEast := token(uEast, "app:crm:read app:crm:write")
	tokMulti := token(uMulti, "app:crm:read app:crm:write")

	allowed(tokSales, "customer_create", map[string]any{"name": "销售部客户"})
	allowed(tokEast, "customer_create", map[string]any{"name": "华东客户"})
	allowed(tokMulti, "customer_query", map[string]any{"limit": 1})
	denied(tokMulti, "customer_create", map[string]any{"name": "越权客户"})

	// 3) tool_filter 是 stage 之后的后置过滤：只能收窄，不能放宽 stage。
	tokAdmin := e.oauthToken(admin, resource, "app:crm:read app:crm:write")
	// 只读 + allow 写工具：写仍被 stage 拒绝（allow 不能提权）；未列入 allow 的查询也被过滤。
	e.confirm(admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": adminID, "app": "crm", "maxStage": "readonly",
		"toolFilter": map[string]any{"allow": []string{"crm.customer.create"}},
	})
	// 只读 + allow 写工具：写仍被 stage 拒绝（allow 不能提权）；未列入 allow 的查询也被过滤。
	denied(tokAdmin, "customer_create", map[string]any{"name": "只读下的写入"})
	denied(tokAdmin, "customer_query", map[string]any{"limit": 1})
	// write + deny 写工具：查询可、写入被后置过滤拒绝。
	e.confirm(admin, "platform.mcp.grant.set", map[string]any{
		"subjectType": "user", "subjectId": adminID, "app": "crm", "maxStage": "write",
		"toolFilter": map[string]any{"deny": []string{"crm.customer.create"}},
	})
	allowed(tokAdmin, "customer_query", map[string]any{"limit": 1})
	denied(tokAdmin, "customer_create", map[string]any{"name": "被 deny 的写入"})

	// 4) 删除按应用授权后恢复为应用 stage（不收紧）；app IS NULL（全部应用）的全局 readonly 是收紧规则。
	list := items(t, e.callOK(admin, "platform.mcp.grant.list", map[string]any{"subjectType": "user", "subjectId": adminID, "app": "crm"}))
	require.Len(t, list, 1)
	e.confirm(admin, "platform.mcp.grant.delete", map[string]any{"id": list[0]["id"].(string)})
	assert.Equal(t, http.StatusOK, mcpStatus(t, resource, tokAdmin), "删除按应用授权后按应用 stage 开放")
	allowed(tokAdmin, "customer_create", map[string]any{"name": "删除授权后恢复"})
	e.grantMCP(admin, adminID, "", "readonly") // app 省略 => 全部应用
	allowed(tokAdmin, "customer_query", map[string]any{"limit": 1})
	denied(tokAdmin, "customer_create", map[string]any{"name": "全局只读下的写入"})

	// 新建应用 crm2 晚于全局授权创建：全局收紧同样覆盖；按应用单独授权 write 不能放宽全局 readonly。
	e.createFromTemplate(admin, "crm2", "客户关系管理二", "crm", "crm2.customer.query")
	e.republish(admin, "crm2", func(src string) string {
		return strings.Replace(src, "stage: write_confirm", "stage: write", 1)
	})
	resource2 := e.base + "/mcp/apps/crm2"
	tok2 := e.oauthToken(admin, resource2, "app:crm2:read app:crm2:write")
	e.grantMCP(admin, adminID, "crm2", "write")
	assert.Equal(t, http.StatusOK, mcpStatus(t, resource2, tok2), "全局只读下 crm2 端点仍开放（只读）")
	call2 := func(tool string, args map[string]any) (*mcp.CallToolResult, error) {
		s2 := e.mcpSession(ctx, resource2, tok2)
		return s2.CallTool(ctx, &mcp.CallToolParams{Name: "catalog_invoke", Arguments: map[string]any{"name": tool, "arguments": args}})
	}
	r, err := call2("customer_query", map[string]any{"limit": 1})
	require.NoError(t, err)
	require.False(t, r.IsError, toolText(r))
	_, err = call2("customer_create", map[string]any{"name": "放宽尝试"})
	require.Error(t, err, "按应用授权 write 不能放宽全局 readonly")
	assert.Contains(t, err.Error(), "未知工具")
}
