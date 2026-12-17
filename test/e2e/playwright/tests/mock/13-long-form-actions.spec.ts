// 长表单的操作栏与错误定位（第 12.3.4 节）。曾经的缺陷：「新增客户」表单在 1440×900 下"提交"位于页面 y≈1064，
// 需要滚动到底才能看到；空表单提交后错误汇总出现在视口外（被顶栏遮住），既不滚动也不聚焦。
// 这里给客户对象加上十几个字段（其中一个必填字段位于中部），断言：
//   - 底部操作栏固定在视口内，"提交"首屏可见，左侧显示未填必填项计数；
//   - 空表单提交后第一个错误字段获得焦点且在视口内；错误汇总吸顶可见；
//   - 点击错误汇总里的条目滚动并聚焦对应字段，不被顶栏或底部操作栏遮住。
// 移动端（/m）同样：空表单提交后聚焦第一个错误字段。
import type { Locator, Page } from '@playwright/test'
import type { MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const extra: Record<string, Record<string, unknown>> = {
  contact: { type: 'string', title: '联系人' },
  phone: { type: 'string', title: '联系电话', 'x-zeokeel-type': 'phone' },
  email: { type: 'string', title: '邮箱', format: 'email' },
  industry: { type: 'string', title: '行业', enum: ['制造', '零售', '金融'] },
  website: { type: 'string', title: '官网', format: 'uri' },
  region: { type: 'string', title: '所在地区' },
  address: { type: 'string', title: '详细地址' },
  source: { type: 'string', title: '客户来源' },
  employees: { type: 'integer', title: '员工人数' },
  tax_no: { type: 'string', title: '税号' },
  bank: { type: 'string', title: '开户行' },
  account: { type: 'string', title: '银行账号' },
  remark: { type: 'string', title: '备注', 'x-zeokeel-type': 'longtext' },
}

/** 页签布局：必填的"所在地区"和带规则的"员工人数"在第二个页签"其他"里。 */
const tabbed = {
  type: 'Categorization',
  elements: [
    {
      type: 'Category',
      label: '基本',
      elements: ['name', 'level', 'contact', 'phone'].map((f) => ({ type: 'Control', scope: `#/properties/${f}` })),
    },
    {
      type: 'Category',
      label: '其他',
      elements: ['region', 'employees', 'remark'].map((f) => ({ type: 'Control', scope: `#/properties/${f}` })),
    },
  ],
}

/**
 * 把客户对象换成长表单（region 必填，位于表单中部）；employees 带对象级规则（未填时不应报规则错误，第 5.15.1 节）。
 * tabs 为 true 时用页签布局。
 */
function longCustomer(backend: MockBackend, crm: CrmScenario, tabs = false) {
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as {
      etag: string
      objects: Record<string, { schema: Record<string, unknown> }>
      forms?: Record<string, unknown>
    }
    const s = m.objects.customer?.schema as Record<string, unknown> & {
      required: string[]
      properties: Record<string, unknown>
    }
    s.properties = { ...s.properties, ...extra }
    s.required = ['name', 'region', 'employees']
    s['x-zeokeel-validations'] = [{ rule: 'self.employees >= 1', message: '员工人数至少为 1', fieldPath: '.employees' }]
    if (tabs) {
      m.forms = {
        ...m.forms,
        customer_tabs: { spec: { object: 'customer', purpose: ['create', 'edit'], uischema: tabbed } },
      }
    }
    return { ...m, etag: `${m.etag}-long${tabs ? '-tabs' : ''}` }
  })
}

async function inViewport(page: Page, el: Locator) {
  const box = await el.boundingBox()
  const vh = page.viewportSize()?.height ?? 0
  return !!box && box.y >= 0 && box.y + box.height <= vh
}

test('桌面端长表单：提交按钮首屏可见；空提交聚焦第一个错误字段；错误汇总可跳转 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  longCustomer(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/a/crm/objects/customer/new')
  const submit = page.locator('[data-action="submit"]')
  await expect(page.getByLabel('备注', { exact: true })).toBeAttached()
  // 表单本身比视口高，但提交按钮在首屏完整可见
  const formHeight = await page.locator('[data-role="record-form"]').evaluate((e) => e.getBoundingClientRect().height)
  expect(formHeight).toBeGreaterThan(900)
  await expect(submit).toBeInViewport({ ratio: 1 })
  await expect(page.locator('[data-role="required-left"]')).toHaveText('3 项必填未完成')

  await submit.click()
  const name = page.getByLabel('客户名称', { exact: true })
  await expect(name).toBeFocused()
  await expect(name).toBeInViewport({ ratio: 1 })
  const summary = page.locator('[data-role="error-summary"]')
  await expect(summary).toBeInViewport()
  expect(backend.callsOf('crm.customer.create')).toHaveLength(0)

  // 填好第一个必填项后计数随之减少
  await name.fill('丙公司')
  await expect(page.locator('[data-role="required-left"]')).toHaveText('2 项必填未完成')
  // 未填的字段不触发规则（只报"必填"）
  await expect(summary).not.toContainText('员工人数至少为 1')

  // 滚到底再提交：聚焦中部的必填字段，且不被顶栏 / 底部操作栏遮住
  await page.mouse.wheel(0, 3000)
  await submit.click()
  const region = page.getByLabel('所在地区', { exact: true })
  await expect(region).toBeFocused()
  await expect.poll(() => inViewport(page, region)).toBe(true)
  // 没有顶栏（ADR-424）；窄屏时内容区顶部的页面工具条吸顶，字段不能被它遮住
  const bar = page.locator('[data-zk="shell-pagebar"]')
  const header = (await bar.count()) > 0 ? await bar.first().boundingBox() : null
  const footer = await page.locator('[data-role="form-footer"]').boundingBox()
  const box = await region.boundingBox()
  expect(box && (!header || box.y >= header.y + header.height)).toBe(true)
  expect(box && footer && box.y + box.height <= footer.y).toBe(true)

  // 错误汇总吸顶：滚动后仍在顶栏下方可见；点击条目跳到字段
  await page.mouse.wheel(0, 3000)
  await expect(summary).toBeInViewport()
  await summary.locator('a[data-target="region"]').click()
  await expect(region).toBeFocused()

  await region.fill('华东')
  await page.getByLabel('员工人数', { exact: true }).fill('20')
  await expect(page.locator('[data-role="required-left"]')).toBeEmpty()
  await submit.click()
  await expect(page).toHaveURL(/\/objects\/customer\/[^/]+$/)
  expect(backend.executed('crm.customer.create')).toBe(1)
})

test('移动端长表单：提交按钮固定在底部；空提交聚焦第一个错误字段 @mock', async ({ page, backend, crm, loginAs }) => {
  longCustomer(backend, crm)
  await loginAs('admin')
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/m/a/crm/objects/customer/new')
  const submit = page.locator('[data-action="submit"]')
  await expect(submit).toBeInViewport({ ratio: 1 })
  await expect(page.locator('[data-role="required-left"]')).toHaveText('3 项必填未完成')
  await page.mouse.wheel(0, 3000)
  await submit.click()
  const name = page.locator('[data-field="name"] input')
  await expect(name).toBeFocused()
  await expect(name).toBeInViewport({ ratio: 1 })
  await page.locator('[data-role="error-summary"] a[data-target="region"]').click()
  await expect(page.locator('[data-field="region"] input')).toBeFocused()
  expect(backend.callsOf('crm.customer.create')).toHaveLength(0)
})

test('页签表单：页签标出错误数，空提交切换到第一个错误所在的页签并聚焦；未填字段不报规则错误 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  longCustomer(backend, crm, true)
  await loginAs('admin')
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto('/a/crm/objects/customer/new')
  const other = page.getByRole('tab', { name: /其他/ })
  await expect(other).toBeVisible()
  await page.getByLabel('客户名称', { exact: true }).fill('丁公司')
  await page.locator('[data-action="submit"]').click()
  // 第一个错误在"其他"页签：自动切换过去并聚焦
  const region = page.getByLabel('所在地区', { exact: true })
  await expect(region).toBeFocused()
  await expect(other).toHaveAttribute('aria-selected', 'true')
  await expect(other.locator('[data-role="tab-errors"]')).toContainText('2')
  await expect(page.locator('[data-role="error-summary"]')).not.toContainText('员工人数至少为 1')
  // 回到第一个页签后，点击错误汇总条目再切回来
  await page.getByRole('tab', { name: /基本/ }).click()
  await page.locator('[data-role="error-summary"] a[data-target="employees"]').click()
  await expect(page.getByLabel('员工人数', { exact: true })).toBeFocused()
  expect(backend.callsOf('crm.customer.create')).toHaveLength(0)
})

test('移动端页签表单：必填项带 * 标记；空提交切换到错误所在页签并聚焦 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  longCustomer(backend, crm, true)
  await loginAs('admin')
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/m/a/crm/objects/customer/new')
  await expect(page.locator('[data-field="name"] .adm-form-item-required-asterisk')).toBeVisible()
  await expect(page.locator('[data-field="level"] .adm-form-item-required-asterisk')).toHaveCount(0)
  await page.locator('[data-field="name"] input').fill('戊公司')
  await page.locator('[data-action="submit"]').click()
  await expect(page.locator('[data-field="region"] input')).toBeFocused()
  await expect(page.locator('[data-role="tab-errors"]')).toHaveText('2')
  await expect(page.locator('[data-role="error-summary"]')).not.toContainText('员工人数至少为 1')
})
