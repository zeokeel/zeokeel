package e2e

import "github.com/stretchr/testify/require"

// grantMCP 通过 platform.mcp.grant.set 给用户授予某应用（app 为空表示全部应用）的 MCP 最高接入阶段（第 8.11.1 节、第 20.4.1 节）。
// 严格「无匹配 grant = off」：MCP 端点的任何调用都需要显式授权；该能力是 Confirm = human，由管理员在确认页确认。
func (e *env) grantMCP(admin, userID, app, maxStage string) {
	e.t.Helper()
	args := map[string]any{"subjectType": "user", "subjectId": userID, "maxStage": maxStage}
	if app != "" {
		args["app"] = app
	}
	res := e.confirm(admin, "platform.mcp.grant.set", args)
	require.NotEmpty(e.t, res["id"], "grantMCP：%v", res)
}
