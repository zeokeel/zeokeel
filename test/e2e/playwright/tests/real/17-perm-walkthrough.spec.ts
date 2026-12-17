// 权限走查（真实后端，第 8.3.1、8.11、12.11.5 节，ADR-227～240）：三种身份——普通员工、应用业务管理员、平台管理员。
// 断言入口可见性与路由守卫，截图写到 ZEOKEEL_E2E_SHOTS_DIR（默认测试输出目录）。

import { join } from 'node:path'
import type { Page } from '@playwright/test'
import { expect, PASSWORDS, realTest as test } from '../../support/real.ts'

const shot = (page: Page, name: string) =>
  page.screenshot({ path: join(process.env.ZEOKEEL_E2E_SHOTS_DIR ?? test.info().outputDir, `${name}.png`) })

/** 记录本页发出的能力调用（/api/call/<能力>）。 */
function watchCalls(page: Page): string[] {
  const calls: string[] = []
  page.on('request', (r) => {
    const m = /\/api\/call\/([^?]+)/.exec(r.url())
    if (m?.[1]) calls.push(m[1])
  })
  return calls
}

test('权限走查：员工 / 业务管理员 / 平台管理员 @real', async ({ page, world, loginAs }) => {
  test.setTimeout(240_000)
  await page.setViewportSize({ width: 1440, height: 900 })

  // 平台管理员把 manager1 设为 crm 的业务管理员（内置角色按稳定 ID 引用，ADR-228）
  const impact = await world.admin.must('crm.role.impact', {
    role: 'rol_biz_admin',
    subjectType: 'user',
    subjectId: world.users.manager1,
  })
  expect(impact.high).toBe(true)
  expect(String(impact.summary)).toContain('业务管理员')
  await world.admin.confirmAndCall('crm.role.bind', {
    role: 'rol_biz_admin',
    subjectType: 'user',
    subjectId: world.users.manager1,
  })

  // ── 普通员工 sales1 ──
  {
    const s = await loginAs('sales1', PASSWORDS.sales1)
    const perm = await s.must('platform.me.permissions')
    const abilities = perm.abilities as string[]
    expect(abilities).not.toContain('build')
    expect(abilities.some((a) => a.startsWith('admin.'))).toBe(false)
    expect(abilities).toContain('me.connections')
    await page.goto('/')
    await page.waitForLoadState('networkidle')
    await shot(page, 'employee-01-home')
    const calls = watchCalls(page)
    await page.goto('/templates')
    await expect(page.locator('[data-zk="access-denied"]')).toBeVisible({ timeout: 20_000 })
    await shot(page, 'employee-02-templates-denied')
    await page.goto('/admin/users')
    await expect(page.locator('[data-zk="access-denied"]')).toBeVisible({ timeout: 20_000 })
    await shot(page, 'employee-03-admin-denied')
    expect(calls.filter((c) => c.startsWith('platform.template.') || c === 'platform.user.list')).toEqual([])
    await page.goto('/me/connections')
    await expect(page.locator('[data-zk="page-guide"]')).toBeVisible({ timeout: 20_000 })
    await shot(page, 'employee-04-me-connections')
    await page.goto('/me/mcp')
    await expect(page.locator('[data-zk="page-guide"]')).toBeVisible({ timeout: 20_000 })
    await shot(page, 'employee-05-me-mcp')
  }

  // ── 业务管理员 manager1 ──
  {
    const s = await loginAs('manager1', PASSWORDS.manager1)
    const perm = await s.must('platform.me.permissions')
    expect(perm.abilities as string[]).not.toContain('build')
    const crm = (perm.apps as Array<Record<string, unknown>>).find((a) => a.key === 'crm')
    expect(crm).toMatchObject({ manage: true, develop: false, owner: false, allData: true })
    // 服务端：不能改结构、不能授予内置角色、能看全部数据
    expect((await s.call('crm.dsl.get')).status).toBe(403)
    expect((await s.call('crm.opportunity.query', {})).status).toBe(200)
    const denied = await s.call('crm.role.bind', { role: 'rol_admin', subjectType: 'user', subjectId: world.users.sales2 })
    expect(denied.status).toBe(403)
    expect((await s.call('platform.template.list')).status).toBe(403)

    await page.goto('/')
    await page.waitForLoadState('networkidle')
    await shot(page, 'bizadmin-01-home')
    await page.goto('/templates')
    await expect(page.locator('[data-zk="access-denied"]')).toBeVisible({ timeout: 20_000 })
    const bizCalls = watchCalls(page)
    await page.goto('/studio/crm/roles')
    await expect(page.locator('[data-zk="role-row"]').first()).toBeVisible({ timeout: 20_000 })
    await page.waitForLoadState('networkidle')
    expect(bizCalls.filter((c) => c.startsWith('crm.dsl.'))).toEqual([])
    await shot(page, 'bizadmin-02-roles')
    await page.getByRole('tab', { name: /按人查看/ }).click()
    await shot(page, 'bizadmin-03-explain-tab')
    await page.goto('/studio/crm/pages')
    await expect(page.locator('[data-zk="access-denied"]')).toBeVisible({ timeout: 20_000 })
    await shot(page, 'bizadmin-04-model-denied')
  }

  // ── 平台管理员 ──
  {
    await loginAs(world.admin.username, world.adminPassword)
    await page.goto('/')
    await page.waitForLoadState('networkidle')
    await shot(page, 'admin-01-home')
    await page.goto('/admin/apps')
    await expect(page.locator('[data-zk="owner-count"]').first()).toBeVisible({ timeout: 20_000 })
    await shot(page, 'admin-02-apps-owner')
    await page.goto('/studio/crm/roles')
    await expect(page.locator('[data-zk="role-row"]').first()).toBeVisible({ timeout: 20_000 })
    await shot(page, 'admin-03-roles')
    // 选中 "业务管理员"，打开添加成员弹窗看红色警示
    await page.locator('[data-zk="role-row"]').filter({ hasText: '业务管理员' }).first().click()
    await page.getByRole('button', { name: /添加成员/ }).first().click()
    await expect(page.locator('[data-zk="role-impact"]')).toBeVisible({ timeout: 20_000 })
    await page.waitForTimeout(400) // 等弹层进场动画结束（ADR-216）
    await shot(page, 'admin-04-add-builtin-dialog')
    await page.keyboard.press('Escape')
    await page.goto('/admin/users')
    await page.waitForLoadState('networkidle')
    await shot(page, 'admin-05-users')
  }
})
