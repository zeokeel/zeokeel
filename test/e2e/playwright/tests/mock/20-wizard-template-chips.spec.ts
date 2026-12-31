// 新建向导第 ① 步（第 14.6 节）：模板芯片单选，选中后立即显示选中态，并把模板包含的对象预填进需求描述；
// 换模板时替换自动文本，取消选择时清除；用户自己写的描述不被覆盖。曾经的缺陷：点模板只填了应用名称与标识，
// 描述框仍为空、选中态只有边框变色，用户以为没点上而反复点击。
import { PASSWORD } from '../../mock/crm.ts'
import { LoginPage } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const crmTpl = {
  name: 'crm',
  title: '客户关系管理',
  summary: '客户、商机与合同全流程',
  category: 'sales',
  complexity: 'standard',
  scope: { objects: 4, roles: 3, approvals: 1, workflows: 3, views: 10, dashboards: 1 },
  objectTitles: ['客户', '联系人', '商机', '合同'],
}
const oaTpl = {
  name: 'oa',
  title: '行政办公',
  summary: '请假、报销、用印',
  category: 'admin',
  complexity: 'standard',
  scope: { objects: 2, roles: 2, approvals: 2, workflows: 0, views: 4, dashboards: 0 },
  objectTitles: ['请假', '报销'],
}

test('向导：点模板芯片立即选中并预填对象到需求描述 @mock', async ({ page, backend, crm }) => {
  void crm
  backend.on('platform.assistant.status', () => ({ enabled: true, configured: true }))
  backend.on('platform.template.list', () => ({ items: [crmTpl, oaTpl] }))
  const login = new LoginPage(page)
  await login.goto()
  await login.login('admin', PASSWORD)
  await page.goto('/new')

  const describe = page.locator('[data-zk="describe"]')
  const box = describe.getByLabel('需求描述')
  const crmChip = describe.getByRole('button', { name: '客户关系管理' })
  const oaChip = describe.getByRole('button', { name: '行政办公' })
  await expect(crmChip).toHaveAttribute('aria-pressed', 'false')

  await crmChip.click()
  await expect(crmChip).toHaveAttribute('aria-pressed', 'true')
  // 选中态是着色底（不只是边框）并带对勾
  const bg = await crmChip.evaluate((el) => getComputedStyle(el).backgroundColor)
  const idle = await oaChip.evaluate((el) => getComputedStyle(el).backgroundColor)
  expect(bg).not.toBe(idle)
  await expect(crmChip.locator('[data-zk="chip-check"]')).toBeVisible()
  await expect(box).toHaveValue('基于客户关系管理：客户、联系人、商机、合同')
  await describe.locator('[data-zk="identity-advanced"] summary').click()
  await expect(describe.getByLabel('应用名称')).toHaveValue('客户关系管理')

  // 换模板：自动文本被替换，单选
  await oaChip.click()
  await expect(oaChip).toHaveAttribute('aria-pressed', 'true')
  await expect(crmChip).toHaveAttribute('aria-pressed', 'false')
  await expect(box).toHaveValue('基于行政办公：请假、报销')

  // 取消选择：清除自动文本
  await oaChip.click()
  await expect(oaChip).toHaveAttribute('aria-pressed', 'false')
  await expect(box).toHaveValue('')

  // 用户自己写的描述不被覆盖
  await box.fill('我们要管理经销商')
  await crmChip.click()
  await expect(crmChip).toHaveAttribute('aria-pressed', 'true')
  await expect(box).toHaveValue('我们要管理经销商')

  // 浏览模板库仍是文字链接；AI 可用时不再把 "从空白分步搭建" 摆在主路径上（ADR-555）
  const browse = describe.getByRole('link', { name: '浏览模板库' })
  await expect(browse).toBeVisible()
  await expect(browse).not.toHaveClass(/zk-chip/)
  await expect(describe.getByRole('link', { name: '从空白分步搭建' })).toHaveCount(0)
})
