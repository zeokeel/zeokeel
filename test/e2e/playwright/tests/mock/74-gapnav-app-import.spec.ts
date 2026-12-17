// 应用导入进入界面、导出结果可下载（ADR-122）：平台管理 · 应用 "导入应用"（预检 → 新应用标识 → 人工确认）、
// 含数据的导出包在浏览器中不能上传、我的任务中下载导出包、构建工作室 "从导出包更新"（升级导入）。
import type { Args } from '../../mock/backend.ts'
import { bundleV1 } from '../../mock/gapnav.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const upload = (name: string, text: string | Buffer, mimeType = 'application/json') => ({
  name,
  mimeType,
  buffer: typeof text === 'string' ? Buffer.from(text) : text,
})

test('导入应用：上传导出包 → 预检 → 填写新标识 → 在确认对话框中确认后才执行 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  backend.on('platform.app.import', {
    confirm: true,
    allowed: (u) => u.role === 'admin',
    handler: (a: Args) => ({ key: a.key, status: 'provisioning', jobId: '0193a5c0-0000-7000-8000-00000000abcd' }),
  })
  await loginAs('admin')
  await page.goto('/admin/apps')
  await page.getByRole('button', { name: '导入应用' }).click()
  const dlg = page.getByRole('dialog', { name: '导入应用' })
  await expect(dlg.getByRole('button', { name: '导入', exact: true })).toBeDisabled()

  // 含数据的导出包（zstd）：提示改用我的导出记录或命令行
  await dlg
    .locator('input[type=file]')
    .setInputFiles(upload('crm.zeokeel.tar.zst', Buffer.from([0x28, 0xb5, 0x2f, 0xfd, 1]), 'application/zstd'))
  await expect(dlg).toContainText('这是含业务数据的导出包')
  await expect(dlg.getByRole('button', { name: '导入', exact: true })).toBeDisabled()

  await dlg.locator('input[type=file]').setInputFiles(upload('crm.zeokeel.json', bundleV1()))
  const summary = dlg.locator('[data-zk="bundle-summary"]')
  await expect(summary).toContainText('客户管理（crm）')
  await expect(summary).toContainText('v7')
  await expect(summary).toContainText('3 项')
  // 本部署已有 crm：新标识留空，需要填写
  await expect(dlg.getByLabel('新应用标识')).toHaveValue('')
  await dlg.getByLabel('新应用标识').fill('crm')
  await dlg.getByRole('button', { name: '导入', exact: true }).click()
  await expect(dlg).toContainText('应用标识 crm 已被占用')
  await dlg.getByLabel('新应用标识').fill('crmcopy')
  await dlg.getByLabel('新应用名称').fill('客户管理（副本）')
  await dlg.getByRole('button', { name: '导入', exact: true }).click()

  // 高风险：后端返回 428，确认对话框中本人确认后才执行
  await expect.poll(() => backend.callsOf('platform.app.import').length).toBe(1)
  expect(backend.executed('platform.app.import')).toBe(0)
  await page.getByRole('button', { name: '确认执行' }).click()
  await expect.poll(() => backend.executed('platform.app.import')).toBe(1)
  const args = backend.callsOf('platform.app.import').at(-1)?.args ?? {}
  expect(args.key).toBe('crmcopy')
  expect(args.name).toBe('客户管理（副本）')
  expect(JSON.parse(String(args.content)).format).toBe('zeokeel.app-bundle/v1')
  expect(args.fileId).toBeUndefined()
  await expect(page.getByText('已提交后台任务')).toBeVisible()
})

test('导入应用：从我的导出记录中选择（含数据的导出包以文件导入） @mock', async ({ page, backend, crm, loginAs }) => {
  backend.on('platform.job.list', (a: Args) => ({
    items:
      a.kind === 'app.export'
        ? [
            {
              id: 'job-exp-1',
              queue: 'default',
              kind: 'app.export',
              app: 'crm',
              status: 'succeeded',
              createdBy: crm.users.admin.id,
              createdAt: '2026-12-10T08:00:00Z',
              result: { format: 'zeokeel.app-bundle/v2', versionNo: 4, bytes: 4096, fileId: 'crm/f-export' },
            },
          ]
        : [],
  }))
  backend.on('platform.app.import', {
    confirm: true,
    handler: (a: Args) => ({ key: a.key, status: 'provisioning', jobId: 'job-imp-1' }),
  })
  await loginAs('admin')
  await page.goto('/admin/apps')
  await page.getByRole('button', { name: '导入应用' }).click()
  const dlg = page.getByRole('dialog', { name: '导入应用' })
  await dlg.getByText('我的导出记录', { exact: true }).click()
  await dlg.getByRole('combobox', { name: '我的导出记录' }).click()
  await page.locator('.ant-select-item-option').filter({ hasText: '第 4 版' }).click()
  await dlg.getByLabel('新应用标识').fill('crmtest')
  await dlg.getByRole('button', { name: '导入', exact: true }).click()
  await page.getByRole('button', { name: '确认执行' }).click()
  await expect.poll(() => backend.executed('platform.app.import')).toBe(1)
  const args = backend.callsOf('platform.app.import').at(-1)?.args ?? {}
  expect(args).toMatchObject({ key: 'crmtest', fileId: 'crm/f-export' })
  expect(args.content).toBeUndefined()
})

test('我的任务：导出任务可下载导出包与只含定义的文件 @mock', async ({ page, backend, crm, loginAs }) => {
  backend.on('platform.job.list', () => ({
    items: [
      {
        id: 'job-exp-2',
        queue: 'default',
        kind: 'app.export',
        app: 'crm',
        status: 'succeeded',
        createdBy: crm.users.admin.id,
        createdAt: '2026-12-10T08:00:00Z',
        result: {
          format: 'zeokeel.app-bundle/v2',
          versionNo: 3,
          bytes: 2048,
          fileId: 'crm/f-export',
          content: bundleV1('crm', '客户管理', 3),
        },
      },
    ],
  }))
  backend.on('crm.file.get', (a: Args) => ({
    name: 'crm.zeokeel.tar.zst',
    size: 2048,
    mime: 'application/zstd',
    downloadUrl: `/files/crm/${String(a.fileId)}`,
    downloadToken: 'tok',
    expiresAt: '2026-12-10T08:01:00Z',
  }))
  await page.route('**/files/crm/f-export', (route) =>
    route.fulfill({
      status: 200,
      headers: {
        'Content-Type': 'application/zstd',
        'Content-Disposition': 'attachment; filename="crm.zeokeel.tar.zst"',
      },
      body: Buffer.from([0x28, 0xb5, 0x2f, 0xfd]),
    }),
  )
  await loginAs('admin')
  await page.goto('/me/jobs')
  await page.getByRole('button', { name: '下载导出包' }).first().click()
  const drawer = page.locator('.ant-drawer')
  await expect(drawer).toContainText('含应用定义、业务数据与附件')
  const def = page.waitForEvent('download')
  await drawer.getByRole('button', { name: '只下载应用定义' }).click()
  expect((await def).suggestedFilename()).toBe('crm-v3.zeokeel.json')
  const file = page.waitForEvent('download')
  await drawer.locator('[data-action="download-export"]').click()
  expect((await file).suggestedFilename()).toBe('crm.zeokeel.tar.zst')
  expect(backend.callsOf('crm.file.get').at(-1)?.args).toEqual({ fileId: 'f-export' })
})

test('构建工作室：从导出包更新本应用（升级导入，人工确认） @mock', async ({ page, backend, loginAs }) => {
  backend.on('platform.app.import', {
    confirm: true,
    handler: () => ({ draft: { id: 'v9' }, trashDays: 30 }),
  })
  await loginAs('admin')
  await page.goto('/studio/crm/publish')
  await page.getByRole('button', { name: '从导出包更新' }).click()
  const dlg = page.getByRole('dialog', { name: '从导出包更新本应用' })
  await dlg.locator('input[type=file]').setInputFiles(upload('other.zeokeel.json', bundleV1('hr', '人事')))
  await expect(dlg).toContainText('导出包来自应用 hr')
  await dlg.locator('input[type=file]').setInputFiles(upload('crm.zeokeel.json', bundleV1()))
  await expect(dlg).not.toContainText('导出包来自应用 hr')
  await dlg.getByRole('button', { name: '保存为待发布的修改' }).click()
  await page.getByRole('button', { name: '确认执行' }).click()
  await expect.poll(() => backend.executed('platform.app.import')).toBe(1)
  const args = backend.callsOf('platform.app.import').at(-1)?.args ?? {}
  expect(args.targetApp).toBe('crm')
  expect(args.key).toBeUndefined()
  await expect(page.getByText('已保存为待发布的修改')).toBeVisible()
})
