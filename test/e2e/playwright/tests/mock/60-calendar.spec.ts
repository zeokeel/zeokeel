// 工作日历（ADR-090）：平台管理员查看内置日历、在年视图中把某天设为放假、导入节假日 CSV、新建日历；
// 普通用户看不到工作日历入口。后端能力在 spec 内模拟。
import type { Args, MockBackend, MockUser } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

type Day = { date: string; kind: 'holiday' | 'workday'; note?: string }
type Cal = {
  id: string
  name: string
  title: string
  timezone: string
  weekdays: number[]
  hours: [string, string][]
  builtin: boolean
  days: Day[]
}

const isAdmin = (u: MockUser) => u.role === 'admin'

function installCalendars(backend: MockBackend) {
  const cals: Cal[] = [
    {
      id: 'c1',
      name: 'default',
      title: '默认工作日历',
      timezone: '',
      weekdays: [1, 2, 3, 4, 5],
      hours: [['09:00', '18:00']],
      builtin: true,
      days: [],
    },
    {
      id: 'c2',
      name: 'always',
      title: '全天候（7×24）',
      timezone: '',
      weekdays: [1, 2, 3, 4, 5, 6, 7],
      hours: [['00:00', '24:00']],
      builtin: true,
      days: [],
    },
  ]
  const out = (c: Cal) => {
    const { days, ...rest } = c
    return { ...rest, dayCount: days.length, updatedAt: '2026-12-01T00:00:00Z' }
  }
  const find = (name: unknown) => {
    const c = cals.find((x) => x.name === name)
    if (!c) throw new Error(`日历 ${String(name)} 不存在`)
    return c
  }
  backend.on('platform.calendar.list', () => ({ items: cals.map(out) }))
  backend.on('platform.calendar.get', (a: Args) => {
    const c = find(a.name)
    return { ...out(c), days: c.days.filter((d) => !a.year || d.date.startsWith(`${a.year}-`)) }
  })
  const admin = (handler: (a: Args) => unknown) => ({ allowed: isAdmin, risk: 'medium' as const, handler })
  backend.on(
    'platform.calendar.create',
    admin((a) => {
      const c: Cal = {
        id: `c${cals.length + 1}`,
        name: String(a.name),
        title: String(a.title),
        timezone: String(a.timezone ?? ''),
        weekdays: a.weekdays as number[],
        hours: a.hours as [string, string][],
        builtin: false,
        days: [],
      }
      cals.push(c)
      return out(c)
    }),
  )
  backend.on(
    'platform.calendar.update',
    admin((a) => {
      const c = find(a.name)
      Object.assign(c, { title: a.title ?? c.title, weekdays: a.weekdays ?? c.weekdays, hours: a.hours ?? c.hours })
      return out(c)
    }),
  )
  backend.on(
    'platform.calendar.set_days',
    admin((a) => {
      const c = find(a.name)
      const rm = new Set((a.remove as string[] | undefined) ?? [])
      c.days = c.days.filter((d) => !rm.has(d.date))
      for (const d of (a.days as Day[] | undefined) ?? []) {
        c.days = [...c.days.filter((x) => x.date !== d.date), d]
      }
      return { name: c.name, updated: ((a.days as Day[] | undefined) ?? []).length, removed: rm.size }
    }),
  )
  backend.on(
    'platform.calendar.import',
    admin((a) => {
      const c = find(a.name)
      const rows = String(a.csv)
        .split('\n')
        .map((l) => l.trim())
        .filter((l) => l && !l.startsWith('日期'))
      for (const l of rows) {
        const [date = '', kind = '', , note = ''] = l.split(',')
        c.days.push({ date, kind: kind === '上班' || kind === 'workday' ? 'workday' : 'holiday', note })
      }
      return { name: c.name, imported: rows.length }
    }),
  )
  backend.on(
    'platform.calendar.delete',
    admin((a) => ({ name: a.name })),
  )
  return cals
}

// 页面按 Playwright 的 timezoneId（Asia/Shanghai）取当前年份；CI 的 Node 在 UTC 时不能直接用本地年份。
const year = Number(new Intl.DateTimeFormat('en', { timeZone: 'Asia/Shanghai', year: 'numeric' }).format(new Date()))

test('工作日历：查看内置日历，把某天设为放假，导入节假日 @mock', async ({ page, backend, loginAs }) => {
  const cals = installCalendars(backend)
  await loginAs('admin')
  await page.goto('/admin')
  await page.getByRole('link', { name: '工作日历' }).first().click()
  await expect(page).toHaveURL(/\/admin\/calendars$/)
  await expect(page.getByRole('heading', { name: '工作日历' })).toBeVisible()
  await expect(page.locator('[data-calendar="default"]')).toContainText('默认工作日历')
  await expect(page.locator('[data-calendar="always"]')).toContainText('全天候')
  await expect(page.getByText('一、二、三、四、五')).toBeVisible()
  await expect(page.locator('[data-month]')).toHaveCount(12)

  // 点 10 月 1 日 → 设为放假
  const oct1 = page.locator(`[data-date="${year}-10-01"]`)
  await oct1.click()
  const dlg = page.getByRole('dialog', { name: `${year}-10-01` })
  await dlg.getByLabel('放假').check()
  await dlg.getByLabel('说明').fill('国庆节')
  await dlg.getByRole('button', { name: /保\s*存/ }).click()
  await expect.poll(() => backend.callsOf('platform.calendar.set_days').length).toBe(1)
  expect(backend.callsOf('platform.calendar.set_days')[0]?.args).toMatchObject({
    name: 'default',
    days: [{ date: `${year}-10-01`, kind: 'holiday', note: '国庆节' }],
  })
  await expect(oct1).toHaveAttribute('data-kind', 'holiday')

  // 导入：调休上班
  await page.getByRole('button', { name: '导入节假日' }).click()
  const imp = page.getByRole('dialog', { name: '导入节假日与调休' })
  await imp.getByRole('textbox').fill(`日期,类型,时段,说明\n${year}-10-10,上班,,国庆调休`)
  await imp.getByRole('button', { name: '导入节假日' }).click()
  await expect(page.getByText('已导入 1 条')).toBeVisible()
  await expect(page.locator(`[data-date="${year}-10-10"]`)).toHaveAttribute('data-kind', 'adjusted')
  expect(cals[0]?.days).toHaveLength(2)
  await page.screenshot({ path: test.info().outputPath('calendar-year.png'), fullPage: true })

  // 全天候日历不需要设置
  await page.locator('[data-calendar="always"]').click()
  await expect(page.getByText('全天候日历不需要设置')).toBeVisible()
  await expect(page.getByRole('button', { name: '导入节假日' })).toHaveCount(0)
})

test('工作日历：新建客服日历，时段格式错误时提示 @mock', async ({ page, backend, loginAs }) => {
  installCalendars(backend)
  await loginAs('admin')
  await page.goto('/admin/calendars')
  await page.getByRole('button', { name: '新建日历' }).click()
  const dlg = page.getByRole('dialog', { name: '新建日历' })
  await dlg.getByLabel('日历标识').fill('support')
  await dlg.getByLabel('名称').fill('客服中心')
  await dlg.getByLabel('六').check()
  await dlg.getByLabel('每日工作时间').fill('9-18')
  await dlg.getByRole('button', { name: /保\s*存/ }).click()
  await expect(dlg.getByText('工作时间格式不正确，例如 09:00-18:00')).toBeVisible()
  await dlg.getByLabel('每日工作时间').fill('08:00-20:00')
  await dlg.getByRole('button', { name: /保\s*存/ }).click()
  await expect.poll(() => backend.callsOf('platform.calendar.create').length).toBe(1)
  expect(backend.callsOf('platform.calendar.create')[0]?.args).toMatchObject({
    name: 'support',
    title: '客服中心',
    weekdays: [1, 2, 3, 4, 5, 6],
    hours: [['08:00', '20:00']],
  })
  await expect(page.locator('[data-calendar="support"]')).toContainText('客服中心')
  await expect(page.getByText('一、二、三、四、五、六')).toBeVisible()
})

test('工作日历：普通用户没有入口 @mock', async ({ page, backend, crm, loginAs }) => {
  installCalendars(backend)
  await loginAs(crm.users.sales1.username)
  await page.goto('/admin')
  await expect(page.getByRole('link', { name: '工作日历' })).toHaveCount(0)
})
