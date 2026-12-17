// 第 17.3 节第 8 条：只读 token 调用写工具 → 返回 403 insufficient_scope → 客户端追加授权后成功（第 10.9.4 节）。
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { authorizeInBrowser } from '../../support/mock-oauth.ts'

test('路径 8：只读 token 写入 → 403 insufficient_scope → 追加授权后成功 @mock', async ({ page, crm, mcp, loginAs }) => {
  await loginAs('sales1')
  const readOnly = await authorizeInBrowser(page, mcp, ['app:crm:read'])

  // 读工具可用
  expect(mcp.callTool(readOnly, 'opportunity_query', {}).httpStatus).toBe(200)

  // 写工具：403 + WWW-Authenticate 指明所需 scope 与 PRM 地址
  const denied = mcp.callTool(readOnly, 'opportunity_create', { name: '只读 token 写入' })
  expect(denied.httpStatus).toBe(403)
  expect(denied.wwwAuthenticate).toContain('error="insufficient_scope"')
  expect(denied.wwwAuthenticate).toMatch(/scope="[^"]*app:crm:write[^"]*"/)
  expect(denied.wwwAuthenticate).toContain('resource_metadata="')
  expect(crm.recordsOf('opportunity').some((r) => r.name === '只读 token 写入')).toBe(false)

  // 客户端据此追加授权（step-up）：用户在授权页同意更大的 scope
  const scope = /scope="([^"]+)"/.exec(denied.wwwAuthenticate ?? '')?.[1]?.split(' ') ?? []
  const upgraded = await authorizeInBrowser(page, mcp, scope)
  const ok = mcp.callTool(upgraded, 'opportunity_create', { name: '只读 token 写入' })
  expect(ok.httpStatus).toBe(200)
  expect(ok.resultType).toBe('complete')
  expect(crm.findByName('opportunity', '只读 token 写入').owner_id).toBe(crm.users.sales1.id)
})
