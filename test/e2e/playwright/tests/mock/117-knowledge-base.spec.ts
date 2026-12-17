// 企业知识库（第 22 章，ADR-355～358）：
// 平台管理员：空态 → 新建知识库（指定知识库管理员）→ 粘贴导入 → AI 整理完成，出现总览与新页面 → 上传扫描件 PDF 失败给出原因 →
//   授权全体员工 → 编辑页面、冲突提示、历史版本与恢复 → 删除知识库。
// 知识库管理员：看到 "可管理"，能导入与设置授权，但不能改管理员、不能删除库。
// 员工：只读浏览（目录、页面、站内链接、来源资料、搜索），没有编辑 / 导入 / 设置；未授权的库直接打开显示 "不存在或没有权限"；
//   手机宽度目录收进抽屉；暗色主题。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installKB, sampleKB } from '../../mock/kb.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/kb-${name}.png`, fullPage: false })
}

test('平台管理员：新建知识库、导入资料并自动整理、授权、编辑与历史版本、删除 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const kb = installKB(backend)
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/assistant')

  // 1) 侧栏第二行图标 "知识库"（ADR-424）
  await page.locator('[data-zk="ai-rail-personal"] [data-action="ai-rail-knowledge"]').click()
  await expect(page).toHaveURL(/\/assistant\/knowledge$/)
  await expect(page.getByText('还没有知识库')).toBeVisible()
  await shot(page, '01-admin-empty')

  // 2) 新建，名称必填；指定知识库管理员
  await page.locator('[data-action="kb-create"]').first().click()
  await page.locator('[data-action="kb-create-ok"]').click()
  await expect(page.locator('[data-zk="kb-create-form"] [role="alert"]')).toBeVisible()
  await page.locator('[data-zk="kb-create-form"] input').first().fill('销售手册')
  await page.locator('[data-zk="kb-create-form"] textarea').fill('报价、折扣与合同流程')
  const adminPick = page.locator('[data-zk="kb-admins-editor"] .ant-select')
  await adminPick.click()
  await page.keyboard.type('王')
  await page.locator('.ant-select-item-option').filter({ hasText: '王经理' }).click()
  await expect(page.locator('[data-zk="kb-admin"]')).toContainText('王经理')
  await shot(page, '02-admin-create')
  await page.locator('[data-action="kb-create-ok"]').click()
  await expect(page).toHaveURL(/\/assistant\/knowledge\/[0-9a-f-]+$/)
  await expect(page.getByText('导入第一份资料，AI 会把它整理成页面')).toBeVisible()

  // 3) 粘贴导入 → 整理完成：总览与新页面出现
  await page.locator('[data-action="kb-import"]').click()
  await page.getByRole('tab', { name: '粘贴文本' }).click()
  await page.locator('[data-action="kb-import-ok"]').click()
  await expect(page.locator('[data-zk="kb-import-errors"]')).toBeVisible()
  await page.locator('[data-zk="kb-import-title"]').fill('2026 报价规范')
  await page.locator('[data-zk="kb-import-text"]').fill('标准版每年 2 万元，专业版每年 5 万元。')
  await page.locator('[data-action="kb-import-ok"]').click()
  await expect(page.locator('[data-zk="kb-tree"]')).toContainText('总览')
  await expect(page.locator('[data-zk="kb-tree"]')).toContainText('2026 报价规范')
  await expect(page.locator('[data-zk="kb-page-view"]')).toContainText('销售手册')

  // 4) 上传扫描件：失败并说明原因
  await page.locator('[data-action="kb-import"]').click()
  await page
    .locator('[data-zk="kb-import-upload"] input[type="file"]')
    .setInputFiles({ name: '合同扫描件.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.4 image') })
  await page.locator('[data-action="kb-import-ok"]').click()
  await expect(page.locator('[data-zk="kb-import-errors"]')).toContainText('扫描件')
  await shot(page, '03-admin-import-scanned')
  await page.keyboard.press('Escape')
  await page.getByRole('tab', { name: '资料' }).click()
  await expect(page.locator('[data-zk="kb-sources"]')).toContainText('导入失败')
  await expect(page.locator('[data-zk="kb-source-error"]')).toContainText('不支持图片文字识别')
  await expect(page.locator('[data-zk="kb-sources"]')).toContainText('已整理')
  await shot(page, '04-admin-sources')

  // 5) 整理记录：总结、改动可点开
  await page.getByRole('tab', { name: '整理记录' }).click()
  await expect(page.locator('[data-zk="kb-compile"]').first()).toContainText('整理了 1 份资料')
  await shot(page, '05-admin-compiles')

  // 6) 授权全体员工（即时保存）；管理员名单可改
  await page.getByRole('tab', { name: '设置与授权' }).click()
  await page.locator('[data-zk="kb-grant-all"]').click()
  await expect(page.getByText('查看范围已更新')).toBeVisible()
  await expect(page.locator('[data-zk="kb-grant-list"]')).toContainText('全体员工')
  await expect(page.locator('[data-zk="kb-admins"] [data-zk="kb-admin"]')).toContainText('王经理')
  await expect(page.locator('[data-action="kb-delete"]')).toBeVisible()
  await shot(page, '06-admin-settings')
  expect(kb.kbs[0]?.grants).toEqual([{ type: 'all' }])

  // 7) 编辑页面 → 新版本；编辑期间被别人改过 → 冲突提示；历史版本恢复
  await page.getByRole('tab', { name: '页面' }).click()
  await page.locator('[data-zk="kb-tree"]').getByText('2026 报价规范').click()
  await page.locator('[data-action="kb-page-edit"]').click()
  const content = page.locator('[data-zk="kb-editor-content"]')
  await expect(content).toHaveValue(/标准版每年 2 万元/)
  await content.fill('# 2026 报价规范\n\n标准版每年 2.2 万元。')
  await shot(page, '07-admin-editor')
  await page.locator('[data-action="kb-page-save"]').click()
  await expect(page.locator('[data-zk="kb-page-view"]')).toContainText('2.2 万元')
  await expect(page.locator('[data-zk="kb-page-meta"]')).toContainText('管理员')

  await page.locator('[data-action="kb-page-edit"]').click()
  await expect(content).toHaveValue(/2\.2 万元/)
  const pg = kb.kbs[0]?.pages.find((p) => p.path === '资料/2026 报价规范')
  if (pg) pg.version += 1 // 模拟：编辑期间 AI 整理改过这一页
  await content.fill('再改一次')
  await page.locator('[data-action="kb-page-save"]').click()
  await expect(page.locator('[data-zk="kb-editor-error"]')).toContainText('这一页刚被修改过')
  await page.keyboard.press('Escape')
  await page.locator('.ant-modal-confirm .ant-btn-dangerous').click()

  await page.locator('[data-action="kb-page-history"]').click()
  const history = page.locator('[data-zk="kb-history"]')
  await expect(history.locator('li')).toHaveCount(2)
  await shot(page, '08-admin-history')
  await history.locator('li[data-version="1"] [data-action="kb-rollback"]').click()
  await page.locator('[data-action="kb-rollback-ok"]').click()
  await expect(page.getByText('已恢复为第 1 版')).toBeVisible()
  await page.locator('.ant-drawer .ant-drawer-close').click()
  await expect(page.locator('[data-zk="kb-page-view"]')).toContainText('标准版每年 2 万元')

  // 8) 删除知识库
  await page.getByRole('tab', { name: '设置与授权' }).click()
  await page.locator('[data-action="kb-delete"]').click()
  await page.locator('[data-action="kb-delete-ok"]').click()
  await expect(page).toHaveURL(/\/assistant\/knowledge$/)
  await expect(page.getByText('还没有知识库')).toBeVisible()
  expect(kb.kbs).toHaveLength(0)
  void crm
})

test('知识库管理员：可导入与授权，不能改管理员、不能删除；整理失败显示原因 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const kb = installKB(backend, { kbs: [sampleKB([crm.users.manager.id], [])] })
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('manager1')
  await page.goto('/assistant/knowledge')
  const card = page.locator('[data-zk="kb-card"][data-kb="销售手册"]')
  await expect(card).toContainText('可管理')
  await card.click()
  await expect(page.locator('[data-zk="kb-page"]')).toHaveAttribute('data-role', 'admin')

  // 整理失败（例如余额不足）：顶部横幅说明原因
  kb.failNextCompile = 'AI 用量余额不足，请联系管理员充值'
  await page.locator('[data-action="kb-rebuild"]').click()
  await page.locator('[data-action="kb-rebuild-ok"]').click()
  await expect(page.locator('[data-zk="kb-compile-failed"]')).toContainText('余额不足')
  await shot(page, '09-kbadmin-failed')

  await page.getByRole('tab', { name: '设置与授权' }).click()
  await expect(page.locator('[data-action="kb-admins-save"]')).toHaveCount(0)
  await expect(page.locator('[data-action="kb-delete"]')).toHaveCount(0)
  await expect(page.locator('[data-zk="kb-grants-empty"]')).toBeVisible()
  // 授权一位员工
  const picker = page.locator('[data-zk="kb-grants"]')
  await picker.locator('.ant-select').first().click()
  await page
    .locator('.ant-select-item-option')
    .filter({ hasText: /^员工$/ })
    .click()
  await picker.locator('.ant-select').nth(1).click()
  await page.keyboard.type('张')
  await page.locator('.ant-select-item-option').filter({ hasText: '张销售' }).click()
  await picker.locator('[data-action="kb-grant-add"]').click()
  await expect(page.locator('[data-zk="kb-grant-list"]')).toContainText('张销售')
  await shot(page, '10-kbadmin-settings')
  expect(kb.kbs[0]?.grants).toEqual([{ type: 'user', id: crm.users.sales1.id }])
})

test('员工：只读浏览、站内链接、来源资料、搜索；无权的库打不开；手机与暗色 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const sample = sampleKB([crm.users.manager.id], [{ type: 'user', id: crm.users.sales1.id }])
  const hidden = { ...sampleKB([crm.users.manager.id], []), name: '财务制度' }
  installKB(backend, { kbs: [sample, hidden] })
  await installAssistant(backend, context)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant/knowledge')
  await expect(page.locator('[data-zk="kb-card"]')).toHaveCount(1)
  await expect(page.locator('[data-action="kb-create"]')).toHaveCount(0)
  await expect(page.locator('body')).not.toContainText('财务制度')
  await shot(page, '11-reader-list')
  await page.locator('[data-zk="kb-card"]').click()

  const view = page.locator('[data-zk="kb-page-view"]')
  await expect(view).toHaveAttribute('data-path', 'index')
  await expect(page.locator('[data-action="kb-import"]')).toHaveCount(0)
  await expect(page.locator('[data-action="kb-page-edit"]')).toHaveCount(0)
  await expect(page.getByRole('tab', { name: '设置与授权' })).toHaveCount(0)
  // [[路径]] 站内链接
  await view.getByRole('link', { name: '标准报价' }).click()
  await expect(view).toHaveAttribute('data-path', '报价/标准报价')
  await expect(view).toContainText('待核实')
  await shot(page, '12-reader-page')
  // 来源资料文字
  await view.getByRole('button', { name: '2026 报价规范' }).click()
  await expect(page.locator('[data-zk="kb-source-text"]')).toContainText('每人 300 元')
  await page.keyboard.press('Escape')
  // 搜索
  await page.locator('[data-zk="kb-search"] input').fill('总监')
  await page.locator('[data-zk="kb-search"] input').press('Enter')
  await expect(page.locator('[data-zk="kb-search-results"]')).toContainText('审批流程')
  await page.locator('[data-zk="kb-search-results"] button').first().click()
  await expect(view).toHaveAttribute('data-path', '合同/审批流程')
  await page.locator('[data-zk="kb-search"] input').fill('没有这个词')
  await page.locator('[data-zk="kb-search"] input').press('Enter')
  await expect(page.getByText('没有找到相关页面，换个关键词试试')).toBeVisible()

  // 无权的库：直接打开地址
  await page.goto(`/assistant/knowledge/${hidden.id}`)
  await expect(page.getByText('知识库不存在或你没有查看权限')).toBeVisible()
  await shot(page, '13-reader-denied')
  // 不存在的页面
  await page.goto(`/assistant/knowledge/${sample.id}?page=${encodeURIComponent('没有/这页')}`)
  await expect(page.getByText('这一页不存在了')).toBeVisible()

  // 手机宽度：目录收进抽屉
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto(`/assistant/knowledge/${sample.id}`)
  await expect(view).toBeVisible()
  await expect(page.locator('[data-zk="kb-tree"]')).toBeHidden()
  await shot(page, '14-reader-mobile')
  await page.locator('[data-action="kb-toc"]').click()
  await page.locator('.ant-drawer [data-zk="kb-tree"]').getByText('审批流程').click()
  await expect(view).toHaveAttribute('data-path', '合同/审批流程')
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, '15-reader-mobile-page')

  // 暗色主题
  await page.setViewportSize({ width: 1440, height: 900 })
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.goto(`/assistant/knowledge/${sample.id}?page=${encodeURIComponent('报价/标准报价')}`)
  await expect(view).toContainText('标准版')
  await expect(page.locator('html')).toHaveAttribute('data-zk-scheme', 'dark')
  await shot(page, '16-reader-dark')
})
