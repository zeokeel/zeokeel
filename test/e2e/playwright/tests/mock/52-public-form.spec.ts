// 公开表单页（ADR-086，第 12.13 节）：匿名打开 /p/<app>/<form>，必填校验、邮箱验证码、工作量证明、提交成功页与进度页；
// 已停止收集、不存在、页面过期。/api/public/* 在 spec 内模拟（不需要登录）。
import { createHash } from 'node:crypto'
import type { Page, Route } from '@playwright/test'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const info = (over: Record<string, unknown> = {}) => ({
  app: 'itsm',
  form: 'repair',
  title: '设备报修',
  intro: '请写明设备所在位置与故障现象，我们会在 2 个工作小时内响应。',
  brand: { title: 'IT 服务台', primaryColor: '#0E7C86', footer: '由信息部维护' },
  submitLabel: '提交报修',
  schema: {
    type: 'object',
    required: ['title'],
    additionalProperties: false,
    properties: {
      title: { type: 'string', title: '问题标题', maxLength: 200 },
      location: { type: 'string', title: '所在位置' },
      reporter_email: { type: 'string', format: 'email', title: '联系邮箱' },
    },
  },
  identity: { mode: 'email', emailField: 'reporter_email' },
  antiSpam: { honeypot: true, minSeconds: 0, proofOfWork: 6 },
  status: true,
  open: true,
  formToken: 'ftok-1',
  challenge: 'chal-xyz',
  ...over,
})

const json = (route: Route, status: number, body: unknown) =>
  route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) })

function leadingZeroBits(buf: Buffer): number {
  let n = 0
  for (const b of buf) {
    if (b === 0) {
      n += 8
      continue
    }
    return n + Math.clz32(b) - 24
  }
  return n
}

async function mockPublic(page: Page, form: Record<string, unknown> = info()) {
  const submits: Array<Record<string, unknown>> = []
  const codes: Array<Record<string, unknown>> = []
  await page.route(/\/api\/public\/forms\/itsm\/repair$/, async (route) => {
    const req = route.request()
    if (req.method() === 'GET') return json(route, 200, form)
    const body = req.postDataJSON() as Record<string, unknown>
    // 请求不带会话 Cookie
    expect(req.headers().cookie ?? '').toBe('')
    submits.push(body)
    if (body.code !== '123456') {
      return json(route, 422, {
        code: 'validation_failed',
        message: '验证码不正确或已过期',
        retryable: false,
        fieldErrors: [{ field: 'code', reason: 'invalid', message: '验证码不正确或已过期' }],
      })
    }
    return json(route, 200, {
      recordId: 'r1',
      message: '已收到你的报修，编号 IT-202612-00042。处理进度会发到你的邮箱。',
      statusToken: 'stok.sig',
      statusUrl: `${new URL(req.url()).origin}/p/s/stok.sig`,
    })
  })
  await page.route(/\/api\/public\/forms\/itsm\/repair\/code$/, async (route) => {
    codes.push(route.request().postDataJSON() as Record<string, unknown>)
    return json(route, 200, { codeToken: 'ctok', expiresAt: new Date(Date.now() + 600_000).toISOString() })
  })
  await page.route(/\/api\/public\/status\/stok\.sig$/, (route) =>
    json(route, 200, {
      title: '设备报修',
      brand: { title: 'IT 服务台', primaryColor: '#0E7C86' },
      submittedAt: '2026-12-12T01:00:00Z',
      updatedAt: '2026-12-12T03:00:00Z',
      fields: [
        { name: 'code', title: '工单号', type: 'text', value: 'IT-202612-00042', display: 'IT-202612-00042' },
        { name: 'status', title: '状态', type: 'enum', value: 'in_progress', display: '处理中' },
        { name: 'resolution', title: '解决方案', type: 'longtext', value: null, display: '' },
      ],
    }),
  )
  return { submits, codes }
}

test('公开报修：必填校验、邮箱验证码、工作量证明、成功页与进度页 @mock', async ({ page }) => {
  const m = await mockPublic(page)
  await page.goto('/p/itsm/repair')
  await expect(page.getByRole('heading', { name: '设备报修' })).toBeVisible()
  await expect(page.getByText('IT 服务台')).toBeVisible()
  await expect(page.getByText('由信息部维护')).toBeVisible()
  // 蜜罐对用户不可见（移出可视区域，屏幕阅读器跳过）
  const hp = await page.locator('input[name="website"]').boundingBox()
  expect(hp?.x ?? 0).toBeLessThan(0)
  await expect(page.locator('.pf-hp')).toHaveAttribute('aria-hidden', 'true')

  // 必填项为空：不提交
  await page.getByRole('button', { name: '提交报修' }).click()
  await expect(page.getByText('请先修改标红的项目')).toBeVisible()
  expect(m.submits).toHaveLength(0)

  await page.getByLabel('问题标题', { exact: true }).fill('三楼打印机卡纸')
  await page.getByLabel('所在位置', { exact: true }).fill('3F 东侧')
  await page.getByLabel('联系邮箱', { exact: true }).fill('li@example.com')
  // 没有验证码不能提交
  await page.getByRole('button', { name: '提交报修' }).click()
  await expect(page.getByText('请填写邮箱验证码')).toBeVisible()

  await page.getByRole('button', { name: '获取验证码' }).click()
  await expect(page.getByText('验证码已发送到 li@example.com')).toBeVisible()
  await expect(page.getByRole('button', { name: /秒后可重新获取/ })).toBeDisabled()
  expect(m.codes[0]).toEqual({ formToken: 'ftok-1', email: 'li@example.com' })

  // 错误的验证码：显示在验证码下方
  await page.getByRole('textbox', { name: '验证码', exact: true }).fill('000000')
  await page.getByRole('button', { name: '提交报修' }).click()
  await expect(page.getByRole('alert').filter({ hasText: '验证码不正确或已过期' })).toBeVisible()

  await page.getByRole('textbox', { name: '验证码', exact: true }).fill('123456')
  await page.getByRole('button', { name: '提交报修' }).click()
  await expect(page.getByText('提交成功')).toBeVisible()
  await expect(page.getByText('已收到你的报修，编号 IT-202612-00042')).toBeVisible()
  const last = m.submits[m.submits.length - 1] ?? {}
  expect(last).toMatchObject({
    formToken: 'ftok-1',
    website: '',
    code: '123456',
    codeToken: 'ctok',
    values: { title: '三楼打印机卡纸', location: '3F 东侧', reporter_email: 'li@example.com' },
  })
  // 工作量证明：sha256(challenge ‖ nonce) 前 6 位为 0
  const sum = createHash('sha256')
    .update(`chal-xyz${String(last.nonce)}`)
    .digest()
  expect(leadingZeroBits(sum)).toBeGreaterThanOrEqual(6)

  await page.getByRole('link', { name: '查看进度' }).click()
  await expect(page).toHaveURL(/\/p\/s\/stok\.sig$/)
  await expect(page.locator('.pf-eyebrow', { hasText: '处理进度' })).toBeVisible()
  await expect(page.getByText('IT-202612-00042')).toBeVisible()
  await expect(page.locator('.pf-tag')).toHaveText('处理中')
})

test('公开表单：已停止收集、不存在、进度链接无效 @mock', async ({ page }) => {
  await mockPublic(page, info({ open: false, formToken: undefined, challenge: undefined }))
  await page.goto('/p/itsm/repair')
  await expect(page.getByText('该表单已停止收集')).toBeVisible()
  await expect(page.getByLabel('问题标题', { exact: true })).toHaveCount(0)

  await page.route(/\/api\/public\/forms\/itsm\/gone$/, (route) =>
    json(route, 404, { code: 'not_found', message: '表单不存在或已下线', retryable: false }),
  )
  await page.goto('/p/itsm/gone')
  await expect(page.getByText('表单不存在或已下线')).toBeVisible()

  await page.route(/\/api\/public\/status\/bad$/, (route) =>
    json(route, 404, { code: 'not_found', message: '链接无效或已过期', retryable: false }),
  )
  await page.goto('/p/s/bad')
  await expect(page.getByText('链接无效或已过期')).toBeVisible()
})

test('公开表单在手机上全宽显示，过期后提示刷新 @mock', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 760 })
  await page.route(/\/api\/public\/forms\/itsm\/repair$/, async (route) => {
    if (route.request().method() === 'GET')
      return json(
        route,
        200,
        info({ identity: { mode: 'none' }, antiSpam: { honeypot: true, minSeconds: 0, proofOfWork: 0 } }),
      )
    return json(route, 400, { code: 'invalid_input', message: '页面已过期，请刷新后重新填写', retryable: false })
  })
  await page.goto('/p/itsm/repair')
  await page.getByLabel('问题标题', { exact: true }).fill('投影仪无信号')
  const card = await page.locator('.pf-card').boundingBox()
  expect(card?.width ?? 0).toBeGreaterThan(340)
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(0)
  await page.getByRole('button', { name: '提交报修' }).click()
  await expect(page.getByText('页面已过期，请刷新后重新填写')).toBeVisible()
  await expect(page.getByRole('button', { name: '刷新页面' })).toBeVisible()
})
