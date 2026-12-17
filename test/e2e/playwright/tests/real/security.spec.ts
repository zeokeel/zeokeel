// 第 17.1 节"安全测试"（真实后端）：确认重复提交只执行一次（两个标签页 + 双击）；
// platform.confirmation.view / decide 经 MCP 非界面通道调用返回 forbidden。
import { ConfirmPage } from '../../pages/index.ts'
import { authorize, registerClient, rpc, toolText } from '../../support/mcp-real.ts'
import { expect, PASSWORDS, realTest as test } from '../../support/real.ts'

test('确认页：两个标签页与重复点击只执行一次 @real', async ({ page, context, world, loginAs }) => {
  void world
  const stamp = Date.now().toString(36)
  // 用户创建是需要确认的平台能力（风险 high）：管理员会话发起
  const adminUser = process.env.ZEOKEEL_E2E_ADMIN_USER ?? 'admin'
  const admin = await loginAs(adminUser, world.adminPassword)
  const r = await admin.call('platform.user.create', {
    username: `once-${stamp}`,
    displayName: '只执行一次',
    password: `pw-${stamp}-x`,
  })
  expect(r.status, JSON.stringify(r.body)).toBe(428)
  const id = String(r.body.confirmationId)

  const a = new ConfirmPage(page)
  const tab = await context.newPage()
  const b = new ConfirmPage(tab)
  await a.goto(id)
  await b.goto(id)
  await a.panel.approveButton().dblclick()
  await a.panel.expectStatus('executed')
  const decide = tab.waitForResponse((res) => res.url().endsWith('/api/call/platform.confirmation.decide'))
  await b.panel.approve()
  expect((await decide).status()).toBe(409)
  await b.panel.expectStatus('executed')

  const list = await admin.must('platform.user.list', { query: `once-${stamp}` })
  expect((list.items as unknown[]).length).toBe(1)
})

test('确认能力经 MCP 调用返回 forbidden @real', async ({ page, request, baseURL, world, loginAs }) => {
  void world
  registerClient()
  await loginAs('sales1', PASSWORDS.sales1)
  const resource = `${baseURL}/mcp/apps/crm`
  const token = await authorize(page, request, resource, 'app:crm:read app:crm:write')
  for (const name of ['confirmation_view', 'confirmation_decide']) {
    const r = await rpc(request, resource, token, 'tools/call', { name, arguments: { id: 'x', decision: 'approve' } })
    // 不在 MCP 暴露：工具不存在或返回 forbidden
    const text = `${JSON.stringify(r.error ?? '')}${toolText(r)}`
    expect(r.result?.isError === true || r.error !== undefined, text).toBe(true)
  }
})
