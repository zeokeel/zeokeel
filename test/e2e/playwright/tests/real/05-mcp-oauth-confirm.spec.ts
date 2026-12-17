// 第 17.3 节第 5 条（真实后端）：MCP 客户端完成 OAuth 授权（授权码 + PKCE）→ 查询 → 创建 → 需要确认的操作返回
// URL 模式 elicitation（或降级结果）并打开确认页 → 用户确认 → 客户端通过 confirmation_get 取得结果。
// CIMD 需要可访问的 https 元数据地址，本地部署用登记客户端代替（CIMD 的取回与校验由 Go 集成测试覆盖）。
import { authorize, callTool, registerClient, rpc } from '../../support/mcp-real.ts'
import { expect, PASSWORDS, realTest as test } from '../../support/real.ts'

test('路径 5：OAuth（PKCE）→ 查询 → 创建 → 确认页确认 → confirmation_get @real', async ({
  page,
  request,
  baseURL,
  world,
  loginAs,
}) => {
  void world
  registerClient()
  const resource = `${baseURL}/mcp/apps/crm`
  // PRM 指向授权服务器（第 9.3.4 节）
  const prm = await (await request.get('/.well-known/oauth-protected-resource/mcp/apps/crm')).json()
  expect(prm.resource).toBe(resource)

  await loginAs('sales1', PASSWORDS.sales1)
  const token = await authorize(page, request, resource, 'app:crm:read app:crm:write')

  const tools = await rpc(request, resource, token, 'tools/list', {})
  const names = ((tools.result?.tools ?? []) as Array<{ name: string }>).map((t) => t.name)
  expect(names).toEqual(expect.arrayContaining(['opportunity_query', 'catalog_search']))

  const stamp = Date.now().toString(36)
  // 创建：CRM 模板 stage = write_confirm，写操作都需要确认。create / delete 为 extended 层，
  // exposure: progressive 时经 catalog_invoke 调用（第 10.9.1 节），确认闸门按被调用能力执行
  const catalog = { via: 'catalog' } as const
  const cust = await callTool(page, request, resource, token, 'customer_create', { name: `MCP 客户-${stamp}` }, catalog)
  expect(cust.confirmed).toBe(true)
  const opp = await callTool(
    page,
    request,
    resource,
    token,
    'opportunity_create',
    { name: `MCP 商机-${stamp}`, customer: cust.structured.id },
    catalog,
  )
  expect(opp.confirmed).toBe(true)
  const q = await callTool(page, request, resource, token, 'opportunity_query', { limit: 200 })
  expect(JSON.stringify(q.structured)).toContain(`MCP 商机-${stamp}`)

  // 修改：确认页确认后执行一次（CRM 模板中销售没有删除权限，opportunity_delete 不在其目录中，第 10.9.1 节按角色裁剪）
  expect(opp.structured.row_version, JSON.stringify(opp.structured)).toBeDefined()
  const upd = await callTool(
    page,
    request,
    resource,
    token,
    'opportunity_update',
    { id: opp.structured.id, row_version: opp.structured.row_version, name: `MCP 商机改-${stamp}` },
    catalog,
  )
  expect(upd.confirmed).toBe(true)
  const after = await callTool(page, request, resource, token, 'opportunity_query', { limit: 200 })
  expect(JSON.stringify(after.structured)).toContain(`MCP 商机改-${stamp}`)
  const got = await callTool(page, request, resource, token, 'opportunity_get', { id: opp.structured.id })
  expect(got.structured.row_version).toBe(Number(opp.structured.row_version) + 1)
})
