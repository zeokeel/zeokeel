// 平台管理体验修正（ADR-044）：标签名 "<页面> · <产品名>"、系统状态忽略已退出的实例、本人与 system 账号的操作限制、
// 站点设置只列规格定义的项、任务列表默认隐藏系统维护任务、通知页 "只看未读" 只出现一次。
import { rowMenuItem } from '../../pages/rowActions.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SYSTEM_ID = '00000000-0000-7000-8000-000000000001'

test('浏览器标签名随页面变化，格式为 “<页面> · ZeoKeel” @mock', async ({ page, loginAs }) => {
  await loginAs('admin')
  // 取消工作台后 / 跳到 AI 首页（ADR-440），以 "我的应用" 页检查固定页面的标签名
  await page.goto('/apps')
  await expect(page).toHaveTitle('我的应用 · ZeoKeel')
  await page.goto('/admin/system')
  await expect(page).toHaveTitle('系统状态 · ZeoKeel')
  // 一个 api + worker 实例存活即为 "正常"；时间按本地时区显示，不是 ISO 原文
  await expect(page.getByText('正常').first()).toBeVisible()
  await expect(page.getByText(/\d{4}-\d{2}-\d{2}T/)).toHaveCount(0)
})

test('用户管理：不能停用、重置或强制退出自己；system 账号全部不可操作 @mock', async ({ page, backend, loginAs }) => {
  const admin = backend.users.get('admin')
  if (!admin) throw new Error('缺少模拟管理员')
  const user = (id: string, username: string, displayName: string, isService = false) => ({
    id,
    username,
    displayName,
    status: 'active',
    isService,
    departments: [],
  })
  backend.on('platform.user.list', () => ({
    items: [user(admin.id, 'admin', '管理员'), user(SYSTEM_ID, 'system', 'system', true), user('u-3', 'zhang', '张三')],
  }))
  await loginAs('admin')
  await page.goto('/admin/users')
  const row = (name: string) => page.getByRole('row').filter({ hasText: name })
  // 行内只外露 "编辑"；不可用的操作在 "更多" 菜单中禁用并写明原因（ADR-135）
  await expect(row('管理员').getByRole('button', { name: '编辑' })).toBeEnabled()
  for (const name of ['停用', '重置密码']) {
    await expect(await rowMenuItem(page, row('管理员'), name)).toHaveAttribute('aria-disabled', 'true')
    await page.keyboard.press('Escape')
  }
  await expect(row('system').getByRole('button', { name: '编辑' })).toHaveCount(0)
  for (const name of ['编辑', '停用', '重置密码']) {
    await expect(await rowMenuItem(page, row('system'), name)).toHaveAttribute('aria-disabled', 'true')
    await page.keyboard.press('Escape')
  }
  await expect(await rowMenuItem(page, row('张三'), '停用')).not.toHaveAttribute('aria-disabled', 'true')
})

test('站点设置：内部键只读、不能新增设置 @mock', async ({ page, backend, loginAs }) => {
  backend.on('platform.settings.get', () => ({
    settings: {
      'site.name': '集团业务平台',
      deployment_id: '01JABCDEF',
      'dsl.api_group': 'apps.example.com',
      'pg.last_major_version': 19,
    },
  }))
  await loginAs('admin')
  await page.goto('/admin/settings')
  await expect(page.getByText('集团业务平台')).toBeVisible()
  await expect(page.getByRole('button', { name: '新增设置' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: /编辑 部署标识/ })).toHaveCount(0)
  await expect(page.getByText('系统信息')).toBeVisible()
  await expect(page.getByText('01JABCDEF')).toBeVisible()
})

test('任务列表默认隐藏系统维护任务，类型显示业务名称 @mock', async ({ page, backend, loginAs }) => {
  backend.on('platform.job.list', (args) => ({
    items: [
      ...(args.excludeMaintenance
        ? []
        : [
            {
              id: 'j1',
              queue: 'maintenance',
              kind: 'system.task',
              status: 'succeeded',
              createdAt: '2026-12-12T02:00:00Z',
            },
          ]),
      { id: 'j2', queue: 'maintenance', kind: 'app.delete', status: 'succeeded', createdAt: '2026-12-12T01:00:00Z' },
    ],
  }))
  await loginAs('admin')
  await page.goto('/admin/jobs')
  await expect(page.getByRole('button', { name: '删除应用' })).toBeVisible()
  await expect(page.getByText('系统定时维护')).toHaveCount(0)
  await page.getByLabel('显示系统维护任务').click()
  await expect(page.getByRole('button', { name: '系统定时维护' })).toBeVisible()
})

test('通知页 “只看未读” 只出现一次 @mock', async ({ page, loginAs }) => {
  await loginAs('admin')
  await page.goto('/me/notifications')
  await expect(page.getByText('只看未读', { exact: true })).toHaveCount(1)
  await expect(page.getByLabel('只看未读')).toBeVisible()
})
