// 新建向导第 ① 步（第 14.6 节）：应用列表晚于用户输入返回时，已输入的需求描述不能丢失。
// 曾经的缺陷：AI 是否已配置的查询以 "第一个可构建应用" 为查询键，应用列表返回后查询键变化、重新进入加载态，
// 整个表单被骨架屏替换后重建：输入框失去焦点，这期间键入的内容丢失。真实后端 e2e 10 在高负载下偶发：
// 描述恰好在表单重建时填入而丢失，新建应用不带 description，向导第 ② 步不自动发出首轮消息，提议一直不出现。
import { PASSWORD } from '../../mock/crm.ts'
import { LoginPage } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('向导：应用列表晚到时已输入的需求描述保留并随新建提交 @mock', async ({ page, backend, crm }) => {
  void crm
  backend.on('platform.assistant.status', () => ({ enabled: true, configured: true }))
  const login = new LoginPage(page)
  await login.goto()
  await login.login('admin', PASSWORD)

  // 应用列表推迟到用户输入描述之后才返回
  let release: () => void = () => {}
  const gate = new Promise<void>((ok) => {
    release = ok
  })
  await page.route('**/api/call/platform.app.list', async (route) => {
    await gate
    await route.fallback()
  })
  await page.goto('/new')
  const describe = page.locator('[data-zk="describe"]')
  const description = '员工在线提交请假申请，部门经理审批'
  const box = describe.getByLabel('需求描述')
  await box.click()
  await page.keyboard.type('员工在线提交请假申请，')
  release()
  // 等应用列表返回并据此完成重新查询
  await expect.poll(() => backend.callsOf('platform.app.list').length).toBeGreaterThan(0)
  await expect.poll(() => backend.callsOf('platform.assistant.status').length).toBeGreaterThan(1)
  // 用户继续键入：焦点仍在描述框中
  await page.keyboard.type('部门经理审批')
  await expect(box).toHaveValue(description)
  // 名称与标识收在 "应用名称与标识" 高级区里，展开后仍可自定义（ADR-555）
  await describe.locator('[data-zk="identity-advanced"] summary').click()
  await expect(page.getByLabel('应用标识')).toBeVisible()
  await describe.getByLabel('应用名称').fill('请假管理')
  await describe.getByLabel('应用标识').fill('leave')
  await describe.locator('[data-action="create"]').click()
  await expect.poll(() => backend.callsOf('platform.app.create').length).toBe(1)
  expect(backend.callsOf('platform.app.create')[0]?.args).toMatchObject({ key: 'leave', description })
})

test('向导：默认只描述需求即可开始，名称与标识自动生成 @mock', async ({ page, backend, crm }) => {
  void crm
  backend.on('platform.assistant.status', () => ({ enabled: true, configured: true }))
  const login = new LoginPage(page)
  await login.goto()
  await login.login('admin', PASSWORD)

  await page.goto('/new')
  const describe = page.locator('[data-zk="describe"]')
  await expect(describe.getByLabel('需求描述')).toBeVisible()
  await expect(describe.getByLabel('应用名称')).toBeHidden()
  await expect(describe.getByLabel('应用标识')).toBeHidden()
  await expect(describe.locator('[data-zk="identity-advanced"] summary')).toBeVisible()
  await expect(describe.getByRole('link', { name: '从空白分步搭建' })).toHaveCount(0)

  await describe.getByLabel('需求描述').fill('员工在线提交请假申请，部门经理审批')
  await describe.locator('[data-action="create"]').click()
  await expect.poll(() => backend.callsOf('platform.app.create').length).toBe(1)
  const args = backend.callsOf('platform.app.create')[0]?.args as Record<string, unknown>
  expect(args).toMatchObject({
    name: '员工在线提交请假申请',
    description: '员工在线提交请假申请，部门经理审批',
    origin: 'ai',
    stage: 'draft',
  })
  expect(args.key).toMatch(/^app[a-z0-9]{5}$/)
})
