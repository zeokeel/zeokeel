// 顶栏全局搜索（ADR-094）：输入至少两个字后搜索各应用的记录（platform.search），按应用分组显示，
// 命中片段的【】标记显示为高亮、HTML 按纯文本；部分应用超时给出提示；选中打开记录详情。应用名与模板仍在前端过滤。
import type { Args } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('全局搜索：按应用分组显示命中记录，高亮命中词，部分应用未返回时提示，选中打开记录 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const [opp] = [...(crm.records.opportunity?.values() ?? [])]
  const oppId = String(opp?.id)
  backend.on('platform.search', (a: Args) => {
    if (String(a.query) !== '采购') return { results: [], partial: false, skipped: [] }
    return {
      results: [
        {
          app: 'crm',
          appTitle: '客户关系管理',
          object: 'opportunity',
          objectTitle: '商机',
          id: oppId,
          title: '服务器采购项目',
          snippet: '华东区服务器【采购】<b>加急</b>',
          score: 0.9,
        },
        {
          app: 'oa',
          appTitle: '行政办公',
          object: 'purchase',
          objectTitle: '采购申请',
          id: 'p-1',
          title: '办公椅采购',
          snippet: '【采购】20 把',
          score: 0.5,
        },
      ],
      partial: true,
      skipped: [{ app: 'hr', reason: 'timeout' }],
    }
  })
  await loginAs('admin')
  await page.goto('/')
  const box = page.getByRole('searchbox')
  // 一个字不搜索记录
  await box.fill('采')
  await page.waitForTimeout(500)
  expect(backend.callsOf('platform.search')).toHaveLength(0)

  await box.fill('采购')
  const dropdown = page.locator('.ant-select-dropdown:visible')
  const rec = dropdown.locator('[data-zk="search-record"]')
  await expect(rec).toHaveCount(2)
  await expect(dropdown.getByText('客户关系管理 · 记录')).toBeVisible()
  await expect(dropdown.getByText('行政办公 · 记录')).toBeVisible()
  await expect(rec.first()).toContainText('服务器采购项目')
  await expect(rec.first()).toContainText('商机')
  await expect(rec.first().locator('mark')).toHaveText('采购')
  // 片段中的 HTML 按纯文本显示
  await expect(rec.first()).toContainText('<b>加急</b>')
  await expect(dropdown.locator('[data-zk="search-partial"]')).toHaveText('部分应用未返回结果')
  const calls = backend.callsOf('platform.search')
  expect(calls).toHaveLength(1)
  expect(calls[0]?.args).toEqual({ query: '采购', limit: 20 })

  await rec.first().click()
  await expect(page).toHaveURL(new RegExp(`/a/crm/objects/opportunity/${oppId}$`))
})

test('全局搜索：没有命中记录时仍可按应用名找到应用 @mock', async ({ page, loginAs }) => {
  await loginAs('admin')
  await page.goto('/')
  await page.getByRole('searchbox').fill('客户')
  const dropdown = page.locator('.ant-select-dropdown:visible')
  await expect(dropdown.getByText('客户关系管理').first()).toBeVisible()
  await expect(dropdown.locator('[data-zk="search-record"]')).toHaveCount(0)
})

test('全局搜索：输入后立即回车（记录还在搜索），结果返回时打开第一条记录 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const [opp] = [...(crm.records.opportunity?.values() ?? [])]
  const oppId = String(opp?.id)
  slowSearch(backend, 'CUS-2026-000001', oppId, '评审测试客户-甲')
  await loginAs('admin')
  await page.goto('/')
  const box = page.getByRole('searchbox')
  await box.fill('CUS-2026-000001')
  await box.press('Enter')
  await expect(page).toHaveURL(new RegExp(`/a/crm/objects/opportunity/${oppId}$`))
})

/** 记录搜索延迟返回（模拟真实环境：防抖 300 毫秒 + 接口耗时），命中一条 crm 商机。 */
function slowSearch(backend: import('../../mock/backend.ts').MockBackend, query: string, id: string, title: string) {
  backend.on('platform.search', {
    delayMs: 700,
    handler: (a: Args) =>
      String(a.query) === query
        ? {
            results: [
              {
                app: 'crm',
                appTitle: 'crm',
                object: 'opportunity',
                objectTitle: '商机',
                id,
                title,
                snippet: `【${query}】`,
                score: 0.9,
              },
            ],
            partial: false,
            skipped: [],
          }
        : { results: [], partial: false, skipped: [] },
  })
}

test('全局搜索：记录已显示后直接回车（不按方向键）打开第一条记录 @mock', async ({ page, backend, crm, loginAs }) => {
  const [opp] = [...(crm.records.opportunity?.values() ?? [])]
  const oppId = String(opp?.id)
  slowSearch(backend, '评审测试', oppId, '评审测试客户-甲')
  await loginAs('admin')
  await page.goto('/')
  const box = page.getByRole('searchbox')
  await box.pressSequentially('评审测试', { delay: 50 })
  const dropdown = page.locator('.ant-select-dropdown:visible')
  await expect(dropdown.locator('[data-zk="search-record"]')).toHaveCount(1)
  await box.press('Enter')
  await expect(page).toHaveURL(new RegExp(`/a/crm/objects/opportunity/${oppId}$`))
})

test('全局搜索：应用也命中时记录组仍显示（排在模板之前），回车打开第一个应用 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const [opp] = [...(crm.records.opportunity?.values() ?? [])]
  slowSearch(backend, '客户', String(opp?.id), '评审测试客户-甲')
  await loginAs('admin')
  await page.goto('/')
  const box = page.getByRole('searchbox')
  await box.pressSequentially('客户', { delay: 50 })
  const dropdown = page.locator('.ant-select-dropdown:visible')
  const rec = dropdown.locator('[data-zk="search-record"]')
  await expect(rec).toHaveCount(1)
  await expect(rec).toBeInViewport()
  await expect(dropdown.getByText('crm · 记录')).toBeVisible()
  await box.press('Enter')
  await expect(page).toHaveURL(/\/(a|studio)\/crm\/?$/)
})
