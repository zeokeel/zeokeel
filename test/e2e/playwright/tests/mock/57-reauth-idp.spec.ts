// 重新验证（第 9.2.4 节，ADR-089）：经企业微信、钉钉、飞书或 OIDC 登录的用户在确认页用身份源重新验证，
// 不只是密码；跳转带 returnTo 回到确认页，身份源验证失败（?reauth_error=）时提示。
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('IM 用户在确认页通过企业微信重新验证；本地用户仍用密码 @mock', async ({ page, backend, crm, loginAs }) => {
  await loginAs('sales1')
  const user = crm.users.sales1
  const c = backend.createConfirmation(
    'crm.opportunity.purge',
    { id: 'o1' },
    { user, backend, channel: 'ui', clientName: '浏览器' },
    { handler: () => ({}), title: '彻底删除商机', risk: 'critical' },
  )
  c.reauthRequired = true
  backend.reauthOptions = {
    password: false,
    idps: [{ id: 'w1', name: '企业微信', kind: 'wecom', url: '/auth/im/w1/reauth' }],
  }
  const visits: string[] = []
  await page.route(/\/auth\/im\/w1\/reauth/, (r) => {
    const u = new URL(r.request().url())
    visits.push(u.pathname + u.search)
    return r.fulfill({ status: 200, contentType: 'text/html', body: '<!doctype html><title>im</title><p>im</p>' })
  })

  await page.goto(`/confirm/${c.id}`)
  await page.getByRole('button', { name: '重新验证' }).click()
  const link = page.getByRole('link', { name: '通过企业微信重新验证' })
  await expect(link).toHaveAttribute('href', `/auth/im/w1/reauth?returnTo=%2Fconfirm%2F${c.id}`)
  await expect(page.getByLabel('密码')).toHaveCount(0)
  await link.click()
  await expect.poll(() => visits).toEqual([`/auth/im/w1/reauth?returnTo=%2Fconfirm%2F${c.id}`])

  // 身份源验证失败回到确认页
  await page.goto(`/confirm/${c.id}?reauth_error=mismatch`)
  await expect(page.getByText('重新验证没有成功')).toBeVisible()

  // 本地用户：密码表单
  backend.reauthOptions = { password: true, idps: [] }
  await page.goto(`/confirm/${c.id}`)
  await page.getByRole('button', { name: '重新验证' }).click()
  await expect(page.getByLabel('密码')).toBeVisible()
  await expect(page.getByRole('link', { name: /通过.*重新验证/ })).toHaveCount(0)
})
