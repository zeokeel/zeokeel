package e2e

// M2 验收（第 18 章）：内置 CRM 模板完整可用；销售与经理的权限隔离；Agent 创建商机、推进阶段，删除需要用户在确认页确认。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// createUser 新建用户（人工确认），返回 ID。
func (e *env) createUser(admin, username, display, password, managerID string) string {
	e.t.Helper()
	args := map[string]any{"username": username, "displayName": display, "password": password}
	if managerID != "" {
		args["managerId"] = managerID
	}
	u := e.confirm(admin, "platform.user.create", args)
	id, _ := u["id"].(string)
	require.NotEmpty(e.t, id, "%v", u)
	return id
}

// createFromTemplate 从内置模板新建应用并等待对象能力注册。
func (e *env) createFromTemplate(admin, key, name, template, probe string) {
	e.t.Helper()
	e.confirm(admin, "platform.app.create", map[string]any{"key": key, "name": name, "template": template})
	e.eventually(120*time.Second, "应用 "+key+" 变为 active", func() bool {
		_, out := e.call(admin, "platform.app.get", map[string]any{"key": key})
		return out["status"] == "active"
	})
	e.waitCapability(admin, probe, map[string]any{})
}

// waitCapability 等待能力出现在注册表中（不再返回 404）。
func (e *env) waitCapability(sid, capability string, args any) {
	e.t.Helper()
	e.eventually(30*time.Second, "能力 "+capability+" 已注册", func() bool {
		code, _ := e.call(sid, capability, args)
		return code != http.StatusNotFound
	})
}

// bindRole 绑定应用角色（人工确认），等待绑定对该用户生效。
func (e *env) bindRole(admin, app, role, user string) {
	e.t.Helper()
	e.confirm(admin, app+".role.bind", map[string]any{"role": role, "subjectType": "user", "subjectId": user})
}

// republish 取当前发布的 DSL 源，按 edit 修改后重新发布（沿用稳定 ID）。
func (e *env) republish(admin, app string, edit func(src string) string) {
	e.t.Helper()
	cur := e.callOK(admin, app+".dsl.get", map[string]any{})
	src, _ := cur["source"].(string)
	require.NotEmpty(e.t, src, "%v", cur)
	next := edit(src)
	require.NotEqual(e.t, src, next)
	e.publishDSL(admin, app, next)
}

// fetch 读取记录（写能力只返回标识性字段 id、row_version）。
func (e *env) fetch(sid, app, object string, rec map[string]any) map[string]any {
	e.t.Helper()
	return e.callOK(sid, app+"."+object+".get", map[string]any{"id": rec["id"]})
}

// toolText 返回工具结果的文本内容（错误时排查用）。
func toolText(r *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func rv(rec map[string]any) float64 {
	v, _ := rec["row_version"].(float64)
	return v
}

func TestM2Acceptance(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.login("admin", adminPass)
	for _, k := range []string{"ratelimit.write_rps", "ratelimit.read_rps"} {
		e.confirm(admin, "platform.settings.update", map[string]any{"key": k, "value": 1000})
	}

	// 组织：经理 mgr；销售 s1 的直属上级是 mgr；销售 s2 不在 mgr 下。
	mgr := e.createUser(admin, "mgr", "经理", salesPass, "")
	s1 := e.createUser(admin, "s1", "销售一", salesPass, mgr)
	s2 := e.createUser(admin, "s2", "销售二", salesPass, "")

	// 内置 CRM 模板新建应用（客户、联系人、商机、商机明细、跟进记录）。
	e.createFromTemplate(admin, "crm", "客户关系管理", "crm", "crm.customer.query")
	for _, c := range []string{"crm.contact.query", "crm.opportunity.query", "crm.opportunity_line.query", "crm.followup.query"} {
		e.mustCall(admin, c, map[string]any{})
	}
	// MCP 阶段改为 write（模板为 write_confirm），使 Agent 的普通写入不需要确认，删除仍需要（第 10.6.2 节）。
	e.republish(admin, "crm", func(src string) string { return strings.Replace(src, "stage: write_confirm", "stage: write", 1) })

	e.bindRole(admin, "crm", "sales", s1)
	e.bindRole(admin, "crm", "sales", s2)
	e.bindRole(admin, "crm", "sales_manager", mgr)
	sid1, sid2, sidM := e.login("s1", salesPass), e.login("s2", salesPass), e.login("mgr", salesPass)

	// 写入：各自建客户。
	var custA map[string]any
	e.eventually(10*time.Second, "s1 获得角色", func() bool {
		code, out := e.call(sid1, "crm.customer.create", map[string]any{"name": "甲公司"})
		custA = out
		return code == 200
	})
	var custB map[string]any
	e.eventually(10*time.Second, "s2 获得角色", func() bool {
		code, out := e.call(sid2, "crm.customer.create", map[string]any{"name": "乙公司"})
		custB = out
		return code == 200
	})
	idA, idB := custA["id"].(string), custB["id"].(string)

	t.Run("销售与经理的权限隔离", func(t *testing.T) {
		assert.Equal(t, []string{"甲公司"}, names(items(t, e.mustCall(sid1, "crm.customer.query", map[string]any{})), "name"))
		assert.Equal(t, []string{"乙公司"}, names(items(t, e.mustCall(sid2, "crm.customer.query", map[string]any{})), "name"))
		var seen []string
		e.eventually(10*time.Second, "经理获得角色", func() bool {
			code, out := e.call(sidM, "crm.customer.query", map[string]any{})
			if code != 200 {
				return false
			}
			seen = names(items(t, out), "name")
			return len(seen) > 0
		})
		assert.Equal(t, []string{"甲公司"}, seen, "经理看到下属的客户，看不到其他人的")
		code, _ := e.call(sid1, "crm.customer.get", map[string]any{"id": idB})
		assert.Equal(t, 404, code)
		// 字段权限：销售不能修改客户等级（readOnly: [level]）。
		code, out := e.call(sid1, "crm.customer.update", map[string]any{"id": idA, "row_version": rv(custA), "level": "A"})
		assert.NotEqual(t, 200, code, "%v", out)
	})

	t.Run("更新、乐观锁与历史", func(t *testing.T) {
		got := e.mustCall(sid1, "crm.customer.get", map[string]any{"id": idA})
		up := e.mustCall(sid1, "crm.customer.update", map[string]any{"id": idA, "row_version": rv(got), "name": "甲公司（集团）"})
		assert.Equal(t, rv(got)+1, rv(up))
		code, out := e.call(sid1, "crm.customer.update", map[string]any{"id": idA, "row_version": rv(got), "name": "过期写入"})
		assert.Equal(t, http.StatusConflict, code, "%v", out)
		h := items(t, e.mustCall(sid1, "crm.customer.history", map[string]any{"id": idA}))
		assert.GreaterOrEqual(t, len(h), 2, "create + update")
	})

	var opp map[string]any
	t.Run("商机：自动编号、状态机流转", func(t *testing.T) {
		opp = e.fetch(sid1, "crm", "opportunity", e.mustCall(sid1, "crm.opportunity.create", map[string]any{"name": "甲公司 ERP", "customer": idA}))
		assert.Equal(t, "lead", opp["stage"], "初始状态")
		assert.True(t, strings.HasPrefix(opp["code"].(string), "OPP-"), "%v", opp["code"])
		opp = e.fetch(sid1, "crm", "opportunity", e.mustCall(sid1, "crm.opportunity.qualify", map[string]any{"id": opp["id"], "row_version": rv(opp)}))
		assert.Equal(t, "requirement", opp["stage"])
		// guard：没有明细不能报价。
		code, out := e.call(sid1, "crm.opportunity.quote", map[string]any{"id": opp["id"], "row_version": rv(opp)})
		assert.NotEqual(t, 200, code, "%v", out)
		// 从 lead 之外的状态不能再 qualify。
		code, _ = e.call(sid1, "crm.opportunity.qualify", map[string]any{"id": opp["id"], "row_version": rv(opp)})
		assert.NotEqual(t, 200, code)
	})

	t.Run("删除与恢复（回收站）", func(t *testing.T) {
		f := e.mustCall(sid1, "crm.followup.create", map[string]any{"subject": "电话回访", "customer": idA, "opportunity": opp["id"],
			"method": "phone", "followed_at": "2026-12-01T10:00:00Z"})
		_ = f
		// 销售没有 delete 权限；经理可以删除下属的记录并恢复。
		code, _ := e.call(sid1, "crm.followup.delete", map[string]any{"id": f["id"], "row_version": rv(f)})
		assert.Equal(t, 403, code)
		e.mustCall(sidM, "crm.followup.delete", map[string]any{"id": f["id"], "row_version": rv(f)})
		code, _ = e.call(sidM, "crm.followup.get", map[string]any{"id": f["id"]})
		assert.Equal(t, 404, code)
		e.mustCall(sidM, "crm.followup.restore", map[string]any{"id": f["id"]})
		e.mustCall(sidM, "crm.followup.get", map[string]any{"id": f["id"]})
	})

	t.Run("负责人变更（assign）", func(t *testing.T) {
		got := e.mustCall(sidM, "crm.customer.get", map[string]any{"id": idA})
		e.mustCall(sidM, "crm.customer.assign", map[string]any{"id": idA, "row_version": rv(got), "owner_id": s2})
		code, _ := e.call(sid1, "crm.customer.get", map[string]any{"id": idA})
		assert.Equal(t, 404, code, "转给 s2 后 s1 不可见")
		assert.ElementsMatch(t, []string{"甲公司（集团）", "乙公司"}, names(items(t, e.mustCall(sid2, "crm.customer.query", map[string]any{})), "name"))
	})

	t.Run("Agent 创建商机、推进阶段，删除需要确认页确认", func(t *testing.T) {
		e.sql(`INSERT INTO platform.oauth_client (id, kind, name, redirect_uris, status, created_at)
			VALUES ($1, 'registered', 'E2E Agent', $2, 'active', now()) ON CONFLICT DO NOTHING`, clientID, []string{redirectURI})
		resource := e.base + "/mcp/apps/crm"
		// Agent 代表经理（有 delete 权限；没有权限的能力不出现在工具目录中）。
		custC := e.mustCall(sidM, "crm.customer.create", map[string]any{"name": "丙公司"})
		idB := custC["id"].(string)
		token := e.oauthToken(sidM, resource, "app:crm:read app:crm:write")
		s := e.mcpSession(ctx, resource, token)
		call := func(name string, args map[string]any) map[string]any {
			t.Helper()
			r, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "catalog_invoke", Arguments: map[string]any{"name": name, "arguments": args}})
			require.NoError(t, err)
			require.False(t, r.IsError, "%s: %s", name, toolText(r))
			return structured(t, r)
		}
		o := call("opportunity_create", map[string]any{"name": "乙公司 CRM", "customer": idB})
		require.NotEmpty(t, o["id"], "%v", o)
		o = call("opportunity_qualify", map[string]any{"id": o["id"], "row_version": rv(o)})
		assert.Equal(t, "requirement", call("opportunity_get", map[string]any{"id": o["id"]})["stage"])
		o = call("opportunity_lose", map[string]any{"id": o["id"], "row_version": rv(o), "lost_reason": "预算取消"})
		assert.Equal(t, "lost", call("opportunity_get", map[string]any{"id": o["id"]})["stage"])

		// 删除：返回 confirmation_required，用户在确认页（浏览器会话）确认后执行。
		r, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "catalog_invoke", Arguments: map[string]any{"name": "contact_create",
			"arguments": map[string]any{"name": "王五", "customer": idB, "mobile": "13800000000"}}})
		require.NoError(t, err)
		require.False(t, r.IsError, toolText(r))
		contact := structured(t, r)
		r, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "catalog_invoke", Arguments: map[string]any{"name": "contact_delete",
			"arguments": map[string]any{"id": contact["id"], "row_version": rv(contact)}}})
		require.NoError(t, err)
		require.True(t, r.IsError, "删除需要确认")
		text := r.Content[0].(*mcp.TextContent).Text
		var pending map[string]any
		require.NoError(t, json.Unmarshal([]byte(text[:strings.LastIndex(text, "}")+1]), &pending), text)
		require.Equal(t, "confirmation_required", pending["code"], text)
		cid := pending["confirmationId"].(string)
		e.mustCall(sidM, "crm.contact.get", map[string]any{"id": contact["id"]}) // 确认前未删除
		res := e.mustCall(sidM, "platform.confirmation.decide", map[string]any{"id": cid, "decision": "approve"})
		assert.Equal(t, "executed", res["status"], "%v", res)
		code, _ := e.call(sidM, "crm.contact.get", map[string]any{"id": contact["id"]})
		assert.Equal(t, 404, code, "确认后已删除")
		// Agent 在应用端点用 confirmation_get 轮询结果（第 10.6.3 节第 5 步，core 工具，app:crm:read 即可）。
		r, err = s.CallTool(ctx, &mcp.CallToolParams{Name: "confirmation_get", Arguments: map[string]any{"id": cid}})
		require.NoError(t, err)
		require.False(t, r.IsError, toolText(r))
		got := structured(t, r)
		assert.Equal(t, "executed", got["status"], "%v", got)
		assert.Equal(t, "crm.contact.delete", got["capabilityId"], "%v", got)
	})
}
