// 第 17.3 节第 5 条：MCP 客户端完成 OAuth 授权（授权码 + PKCE、CIMD）→ 查询 → 创建 → 需要确认的操作返回
// URL 模式 elicitation（或降级结果）并打开确认页 → 用户确认 → 客户端通过 MRTR 重试或 confirmation_get 取得结果。
// mock：客户端侧由 MockMcp 模拟，授权页与确认页由真实前端渲染。
import { CIMD_CLIENT_ID } from '../../mock/mcp.ts'
import { ConfirmPage } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { authorizeInBrowser } from '../../support/mock-oauth.ts'

test('路径 5：OAuth（PKCE、CIMD）→ 查询 → 创建 → URL elicitation 确认 → MRTR / confirmation_get @mock', async ({
  page,
  context,
  backend,
  crm,
  mcp,
  loginAs,
}) => {
  expect(CIMD_CLIENT_ID).toMatch(/^https:\/\//)
  await loginAs('sales1')
  const token = await authorizeInBrowser(page, mcp, ['app:crm:read', 'app:crm:write'])

  // 查询：只看到自己的商机
  const q = mcp.callTool(token, 'opportunity_query', {})
  expect((q.structuredContent as { items: Array<{ name: string }> }).items.map((x) => x.name)).toEqual(['甲公司扩容'])

  // 创建（mutation，stage = write 时无需确认）
  const created = mcp.callTool(token, 'opportunity_create', { name: 'Agent 创建的商机' })
  expect(created.resultType).toBe('complete')
  const id = (created.structuredContent as { id: string }).id

  // 删除：MCP 通道 Verb = delete 需要确认；客户端声明了 elicitation.url → MRTR input_required
  const del = mcp.callTool(token, 'opportunity_delete', { id }, { clientElicitationUrl: true })
  expect(del.resultType).toBe('input_required')
  expect(del.elicitation?.url).toMatch(/\/confirm\/[^/]+$/)
  expect(del.structuredContent).toBeUndefined()

  // 用户在浏览器中打开确认页（新标签页，同一会话）
  const tab = await context.newPage()
  const confirm = new ConfirmPage(tab)
  await confirm.goto(del.elicitation?.url ?? '')
  await expect(confirm.panel.root.getByText('Example Agent')).toBeVisible()
  await expect(confirm.panel.root.getByText('客户关系管理')).toBeVisible()
  // 待删除的记录按业务名称显示（标题 "记录"、值为记录标题，不显示 UUID；ADR-217）
  await expect(confirm.panel.param('记录')).toContainText('Agent 创建的商机')
  await expect(confirm.panel.root).not.toContainText(id)
  // 确认前 MRTR 重试：仍在等待，不再返回 elicitation
  const early = mcp.callTool(token, 'opportunity_delete', { id }, { requestState: del.requestState ?? '' })
  expect(early.isError).toBe(true)
  expect(early.text).toContain('confirmation_pending')
  expect(early.elicitation).toBeUndefined()

  await confirm.panel.approve()
  await confirm.panel.expectStatus('executed')
  await expect(confirm.panel.approveButton()).toHaveCount(0)

  // 客户端取得结果：MRTR 重试与 confirmation_get
  const retried = mcp.callTool(token, 'opportunity_delete', { id }, { requestState: del.requestState ?? '' })
  expect(retried.resultType).toBe('complete')
  expect(retried.structuredContent).toMatchObject({ id, deleted: true })
  const got = mcp.callTool(token, 'confirmation_get', { id: del.requestState })
  expect(got.structuredContent).toMatchObject({ status: 'executed' })
  expect(crm.recordsOf('opportunity').some((r) => r.id === id)).toBe(false)
  expect(backend.executed('crm.opportunity.delete')).toBe(1)

  // 降级：客户端未声明 URL 模式 → isError 文本中带确认链接；用户拒绝后 confirmation_get 为 rejected
  const keep = crm.findByName('opportunity', '甲公司扩容')
  const degraded = mcp.callTool(token, 'opportunity_delete', { id: keep.id })
  expect(degraded.isError).toBe(true)
  const payload = JSON.parse(degraded.text ?? '{}') as { code: string; confirmUrl: string; confirmationId: string }
  expect(payload.code).toBe('confirmation_required')
  await confirm.goto(payload.confirmUrl)
  await confirm.panel.rejectButton().click()
  await confirm.panel.expectStatus('rejected')
  expect(mcp.callTool(token, 'confirmation_get', { id: payload.confirmationId }).structuredContent).toMatchObject({
    status: 'rejected',
  })
  expect(crm.recordsOf('opportunity').some((r) => r.id === keep.id)).toBe(true)
})
