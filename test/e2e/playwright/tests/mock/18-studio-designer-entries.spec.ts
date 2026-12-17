// 第 12.2 节构建工作室的设计器入口：数据模型 /model[/:object]、流程与审批 /flows[/:name]、页面与导航 /pages
// 各自只列本页的资源并支持深链接；发布统一经顶部条进入 "发布到正式版" 页（第 12.5 节）；
// 没有草稿是正常状态，不请求 draft.get、控制台无错误（第 12.10.6 节）；概览的迁移状态按中文显示。
import { installAdminOps } from '../../mock/adminOps.ts'
import { OPPORTUNITY_YAML } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const APPROVAL = `apiVersion: paas.example.com/v1
kind: Approval
metadata:
  name: big_deal
  id: apv_01BIGDEALXYZ
  title: 大额商机审批
spec:
  object: opportunity
  steps:
    - {name: director, title: 销售总监, assignees: [{managerOf: self.owner_id}], mode: single}
`

test('数据模型与流程：各入口只列本页资源，深链接选中对象 / 审批，不显示内部 ID @mock', async ({
  page,
  crm,
  loginAs,
}) => {
  crm.draft = `${OPPORTUNITY_YAML.trimEnd()}\n---\n${APPROVAL}`
  await loginAs('admin')

  await page.goto('/studio/crm/model')
  const wb = page.getByTestId('modeling-workbench')
  await expect(wb.getByRole('heading', { name: '数据模型' })).toBeVisible()
  await expect(wb.getByRole('menuitem', { name: '对象关系图' })).toBeVisible()
  // 默认选中第一个对象（字段编辑器），审批不在数据模型中
  await expect(wb.getByTestId('field-editor')).toBeVisible()
  await expect(wb.getByRole('menu')).not.toContainText('大额商机审批')
  // 选中项写回地址（深链接）
  await wb.getByRole('menuitem', { name: '对象关系图' }).click()
  await expect(page).toHaveURL(/\/studio\/crm\/model$/)
  await wb.getByRole('menuitem', { name: '商机' }).click()
  await expect(page).toHaveURL(/\/studio\/crm\/model\/opportunity$/)
  await expect(wb.getByTestId('field-editor')).toBeVisible()

  await page.goto('/studio/crm/model/opportunity')
  await expect(wb.getByTestId('field-editor')).toBeVisible()

  await page.goto('/studio/crm/flows/big_deal')
  await expect(wb.getByRole('heading', { name: '流程与审批' })).toBeVisible()
  await expect(wb.getByRole('menuitem', { name: '大额商机审批' })).toBeVisible()
  await expect(wb.getByRole('menuitem', { name: '对象关系图' })).toHaveCount(0)
  await expect(wb.getByText('销售总监').first()).toBeVisible()
  await expect(wb).not.toContainText('apv_01BIGDEALXYZ')
  // 流程画布不显示 React Flow 水印
  await expect(page.locator('.react-flow__attribution')).toHaveCount(0)

  await page.goto('/studio/crm/pages')
  await expect(wb.getByRole('heading', { name: '页面与导航' })).toBeVisible()
  await expect(wb.getByRole('menu')).not.toContainText('大额商机审批')
})

test('设计器页没有页内 "发布"；有草稿时经顶部条进入发布页，没有草稿时顶部条按钮不可用 @mock', async ({
  page,
  crm,
  loginAs,
}) => {
  await loginAs('admin')
  // 没有草稿（草稿与正式版相同）
  await page.goto('/studio/crm/model')
  await expect(page.getByTestId('modeling-workbench')).toBeVisible()
  await expect(page.locator('[data-action="publish"]')).toHaveCount(0)
  await expect(page.locator('button[data-action="go-publish"]')).toBeDisabled()

  crm.draft = `${OPPORTUNITY_YAML.trimEnd()}\n---\n${APPROVAL}`
  await page.goto('/studio/crm/flows')
  await expect(page.getByTestId('modeling-workbench')).toBeVisible()
  await expect(page.locator('[data-action="publish"]')).toHaveCount(0)
  const go = page.locator('button[data-action="go-publish"]')
  await expect(go).toBeEnabled()
  await go.click()
  await expect(page).toHaveURL(/\/studio\/crm\/publish$/)
})

test('没有草稿时工作室各页不请求 draft.get、控制台无错误 @mock', async ({ page, backend, loginAs }) => {
  const errors: string[] = []
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text())
  })
  // 模拟后端没有成员能力：按真实后端补上（概览读取正式版成员数）
  backend.on('crm.role.list', () => ({ roles: [] }))
  // 概览的 "使用情况" 区块（ADR-291）读取 platform.app.usage：按真实后端补上
  installAdminOps(backend)
  page.on('response', async (r) => {
    if (r.status() === 404) errors.push(`404 ${r.url()} ${r.request().postData() ?? ''}`)
  })
  await loginAs('admin')
  for (const path of ['/studio/crm', '/studio/crm/model', '/studio/crm/flows', '/studio/crm/pages']) {
    await page.goto(path)
    await expect(page.locator('[data-zk="studio"]')).toBeVisible()
    await page.waitForLoadState('networkidle')
  }
  expect(backend.callsOf('crm.dsl.draft.get')).toHaveLength(0)
  expect(errors).toEqual([])
})

test('概览：最近迁移的状态按中文显示，风险带 "风险：" 前缀 @mock', async ({ page, backend, loginAs }) => {
  backend.on('crm.migration.list', {
    allowed: (u) => u.role === 'admin',
    handler: () => ({
      items: [
        {
          id: 'mig_01OVERVIEW',
          kind: 'publish',
          status: 'completed',
          risk: 'low',
          planText: '',
          phase: null,
          error: null,
          toVersionNo: 1,
          createdAt: '2026-12-01T08:00:00Z',
        },
      ],
    }),
  })
  await loginAs('admin')
  await page.goto('/studio/crm')
  const page0 = page.locator('[data-page="studio-overview"]')
  await expect(page0.getByText('已完成')).toBeVisible()
  await expect(page0).not.toContainText('completed')
  await expect(page0.getByText('风险：')).toBeVisible()
})
