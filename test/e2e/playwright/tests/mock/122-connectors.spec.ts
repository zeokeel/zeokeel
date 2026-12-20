// 连接器与登录方式（第 23 章 5.7，ADR-381～386、421～423）：
// 管理员：连接器目录（空态给导入命令 → 导入后开放给全员 → 选项 → 检查连通性；需要的应用凭据说明来源）；
// 登录方式（账号密码、飞书、钉钉、企业微信可开关，展开填凭据，"这份凭据还用于"，最后一种不能关）；
// 员工：连接器页三组（微信卡片、连接器卡片五种状态、自定义连接）→ 授权弹窗（链接、倒计时、手机上确认后自动关闭）→ 状态变化
// → 详情抽屉 → 断开二次确认；侧栏 "连接器" 紧挨技能、微信状态跳到微信卡片；输入框下侧工具行连接器小图标（WorkBuddy 方式，ADR-444）；手机版与深色模式。
import type { Page } from '@playwright/test'
import { installAssistant } from '../../mock/assistant.ts'
import { installConnectors, seedConnectorUse } from '../../mock/connectors.ts'
import { installPersonalMcp, seedPersonalMcp } from '../../mock/personalMcp.ts'
import { installWechat } from '../../mock/wechat.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

test('管理员：目录空态给导入命令；导入后开放给全员、改选项、检查连通性；自定义连接总开关在本页 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  const m = installConnectors(backend, { imported: false })
  installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  await page.goto('/admin/integrations/connectors')
  const root = page.locator('[data-zk="connector-catalog"]')
  await expect(root.getByRole('heading', { name: '连接器目录' })).toBeVisible({ timeout: 15_000 })
  await expect(root).toContainText('还没有导入连接器')
  await expect(root.locator('[data-zk="catalog-import-command"]')).toContainText('zeokeel connector import')
  await expect(root.locator('[data-zk="personal-mcp-admin"]')).toBeVisible()
  await shot(page, 'c01-catalog-empty')

  // 侧栏：连接器与机器人分组（ADR-421；ADR-490 起为不可折叠的分组标题）
  await expect(
    page.locator('[data-zk="admin-nav"] .ant-menu-item-group-title').filter({ hasText: '连接器与机器人' }),
  ).toBeVisible()

  m.importDemo()
  await root.locator('[data-action="catalog-refresh"]').click()
  const demo = root.locator('[data-zk="catalog-item"][data-name="demo"]')
  await expect(demo).toContainText('演示连接器')
  await expect(demo).toContainText('1.0.0 · MIT')
  // 没有设置开放范围 = 全员（ADR-493）
  await expect(demo.locator('[data-zk="catalog-grants"]')).toHaveText('全员')
  // 需要的应用凭据：智能机器人的凭据在企业机器人渠道里填（用户追加 3）
  const orgItem = root.locator('[data-zk="catalog-item"][data-name="demo_org"]')
  await expect(orgItem).toContainText('企业微信智能机器人')
  await expect(orgItem.locator('[data-action="catalog-app-configure"]')).toHaveAttribute(
    'href',
    '/admin/integrations/bots',
  )

  await demo.locator('[data-action="connector-grant-edit"]').click()
  const modal = page.locator('[data-zk="connector-grant-modal"]')
  await expect(modal.getByRole('checkbox', { name: '开放给全员' })).toBeChecked()
  await page.locator('[data-action="connector-grant-save"]').click()
  await expect(demo.locator('[data-zk="catalog-grants"]')).toHaveText('全员')
  expect(backend.callsOf('platform.connector.grant.set').at(-1)?.args).toMatchObject({
    name: 'demo',
    grants: [{ subjectType: 'all' }],
  })

  // 管理员关闭：状态显示已关闭；再打开
  await demo.locator('[data-action="connector-admin-enabled"]').click()
  await expect.poll(() => m.options.get('demo')?.enabled).toBe(false)
  await expect(demo).toContainText('已关闭')
  await demo.locator('[data-action="connector-admin-enabled"]').click()
  await expect.poll(() => m.options.get('demo')?.enabled).toBe(true)

  await demo.locator('[data-action="connector-allow-session"]').click()
  await expect.poll(() => m.options.get('demo')?.allowSessionRule).toBe(false)

  await demo.locator('[data-action="connector-check"]').click()
  await expect(demo.locator('[data-zk="catalog-check"]')).toHaveAttribute('data-ok', 'true')
  m.unreachable = true
  await demo.locator('[data-action="connector-check"]').click()
  await expect(demo.locator('[data-zk="catalog-check"]')).toContainText('连不上：open.demo.example')
  await shot(page, 'c02-catalog', true)
})

test('管理员：登录方式页列出全部登录方式；展开飞书填凭据后开启扫码登录；这份凭据还用于；最后一种不能关 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  const m = installConnectors(backend)
  // 起点：只有账号密码可以登录（企业微信的扫码登录也关着）
  for (const a of m.apps) a.login = false
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('admin')
  // 旧地址（企业应用、企业应用与登录、身份源）都跳到登录方式（ADR-421）
  await page.goto('/admin/integrations/apps')
  await expect(page).toHaveURL(/\/admin\/login-methods$/)
  await page.goto('/admin/enterprise-apps?x=1')
  await expect(page).toHaveURL(/\/admin\/login-methods\?x=1$/)
  const root = page.locator('[data-zk="login-methods-page"]')
  await expect(root.getByRole('heading', { name: '登录方式', exact: true })).toBeVisible({ timeout: 15_000 })
  // 全部登录方式：账号密码、飞书、钉钉、企业微信；单点登录与 LDAP 在下方；公众号不在这里
  const rows = root.locator('[data-zk="login-method"]')
  await expect(rows).toHaveCount(4)
  expect(await rows.evaluateAll((els) => els.map((e) => e.getAttribute('data-method')))).toEqual([
    'password',
    'feishu',
    'dingtalk',
    'wecom',
  ])
  await expect(root.locator('[data-zk="login-methods"]')).toContainText('还没有单点登录或 LDAP')
  await expect(root).not.toContainText('微信公众号')
  const password = root.locator('[data-zk="login-method"][data-method="password"]')
  await expect(password).toContainText('3 个账号设置了密码')

  // 账号密码：其他登录方式都没开时不能关——直接说明，不先问 "确定关闭吗"，也不发请求（r8 复走查）
  await password.locator('[data-action="login-method-password"]').click()
  await expect(page.locator('.ant-modal-confirm-title').filter({ hasText: '不能关闭这个登录方式' })).toBeVisible()
  await expect(page.getByText(/账号密码是现在唯一可用的登录方式/)).toBeVisible()
  await expect(page.getByRole('button', { name: '关闭', exact: true })).toHaveCount(0)
  expect(backend.callsOf('platform.login.password.set')).toHaveLength(0)
  await page.getByRole('button', { name: /知道了|确\s*定|OK/ }).click()
  await expect(password.locator('[data-action="login-method-password"]')).toHaveAttribute('aria-checked', 'true')

  // 飞书：没有凭据时开关不可用；展开填凭据
  const feishu = root.locator('[data-zk="login-method"][data-method="feishu"]')
  const loginSwitch = feishu.locator('[data-action="enterprise-app-use"][data-use="login"]')
  await expect(loginSwitch).toBeDisabled()
  await expect(feishu).toContainText('还没有填写应用凭据')
  await feishu.locator('[data-action="login-method-expand"]').click()
  const form = feishu.locator('[data-zk="enterprise-app-form"]')
  await form.locator('[data-field="appId"]').fill('cli_demo')
  await feishu.locator('[data-action="enterprise-app-save"]').click()
  await expect(form).toContainText('请填写应用 Secret')
  await form.locator('[data-field="secret"]').fill('feishu-secret')
  await feishu.locator('[data-action="enterprise-app-save"]').click()
  await expect(loginSwitch).toBeEnabled()
  expect(backend.callsOf('platform.enterprise_app.save').at(-1)?.args).toMatchObject({
    kind: 'feishu',
    appId: 'cli_demo',
    secret: 'feishu-secret',
  })
  await feishu.locator('[data-action="enterprise-app-check"]').click()
  await expect(feishu.locator('[data-zk="enterprise-app-check-result"]')).toHaveAttribute('data-ok', 'true')
  await shot(page, 'c03-login-methods', true)

  // 打开扫码登录：先提示回调地址，确认后开启，登录页随即出现飞书扫码登录
  await loginSwitch.click()
  const notice = page.locator('[data-zk="login-setup-notice"]')
  await expect(notice).toContainText('登录页会立即出现「飞书扫码登录」')
  await expect(notice.locator('[data-zk="login-callback"]')).toContainText('/auth/im/idp-feishu/callback')
  await page.getByRole('button', { name: '开启', exact: true }).click()
  await expect(loginSwitch).toHaveAttribute('aria-checked', 'true')
  await expect(page.getByText('已开启，登录页已出现「飞书扫码登录」')).toBeVisible()
  expect(backend.callsOf('platform.enterprise_app.set_use').at(-1)?.args).toMatchObject({
    kind: 'feishu',
    use: 'login',
    on: true,
  })
  await shot(page, 'c05b-login-on')

  // 这份凭据还用于：通讯录同步、消息通知两个开关，直接开关不弹确认
  const uses = feishu.locator('[data-zk="enterprise-app-uses"]')
  await expect(uses).toContainText('这份凭据还用于')
  const directory = uses.locator('[data-action="enterprise-app-use"][data-use="directory"]')
  await directory.click()
  await expect(directory).toHaveAttribute('aria-checked', 'true')
  await expect(uses.locator('[data-action="enterprise-app-use"][data-use="notify"]')).toBeVisible()

  // 飞书扫码登录开着：账号密码可以关
  await password.locator('[data-action="login-method-password"]').click()
  await page.getByRole('button', { name: '关闭', exact: true }).click()
  await expect(password.locator('[data-action="login-method-password"]')).toHaveAttribute('aria-checked', 'false')
  await expect(password).toContainText('登录页不显示账号密码')
  expect(m.password.on).toBe(false)

  // 关闭飞书登录：最后一个可用的登录方式时阻止并说明
  m.lastLogin = true
  await loginSwitch.click()
  await page.getByRole('button', { name: '关闭', exact: true }).click()
  await expect(page.locator('.ant-modal-confirm-title').filter({ hasText: '不能关闭这个登录方式' })).toBeVisible()
  await expect(page.getByText(/这是最后一个可用的登录方式/)).toBeVisible()
  await expect(loginSwitch).toHaveAttribute('aria-checked', 'true')
  await shot(page, 'c05c-login-last')
})

test('员工：三组卡片 → 授权弹窗（链接、倒计时）→ 手机上确认后变已连接 → 详情 → 断开二次确认 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const m = installConnectors(backend)
  const mcp = installPersonalMcp(backend)
  seedPersonalMcp(mcp, crm.users.sales1.id)
  installWechat(backend)
  m.options.set('demo', { enabled: false, allowPersonalAuth: false, allowSessionRule: true })
  const me = crm.users.sales1.id
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/connectors')
  const root = page.locator('[data-zk="connectors-page"]')
  await expect(root.getByRole('heading', { name: '连接器', exact: true })).toBeVisible({ timeout: 15_000 })
  await expect(root.locator('[data-zk="connectors-group-find"]')).toContainText('在哪里找助理')
  await expect(root.locator('#wechat')).toBeVisible()
  // 管理员关闭（连接器默认对全员开放，ADR-493）：灰色卡片、没有按钮
  const demo = root.locator('[data-zk="connector-card"][data-name="demo"]')
  await expect(demo).toHaveAttribute('data-status', 'not_enabled')
  await expect(demo).toContainText('管理员已关闭')
  await expect(demo.locator('button')).toHaveCount(0)
  // 自定义连接并入（复用我的 MCP 连接）
  await expect(root.locator('[data-zk="connectors-group-custom"] [data-zk="my-mcp-server"]')).toHaveCount(1)
  await expect(root).not.toContainText(/token|OAuth|CLI/i)
  await shot(page, 'c06-mine-not-enabled', true)

  // 管理员重新打开后：未连接 → 授权
  m.options.set('demo', { enabled: true, allowPersonalAuth: false, allowSessionRule: true })
  await page.reload()
  await expect(demo).toHaveAttribute('data-status', 'not_connected')
  await expect(demo).toContainText('需要你用演示公司账号授权一次')
  await demo.locator('[data-action="connector-authorize"]').click()
  const auth = page.locator('[data-zk="connector-auth-modal"]')
  await expect(auth.locator('[data-zk="connector-auth-qr"]')).toBeVisible()
  await expect(auth).toContainText('https://auth.demo.example/device?code=')
  await expect(auth.locator('[data-zk="connector-auth-waiting"]')).toContainText(/后过期/)
  await shot(page, 'c07-auth')
  // 取消不留半成品
  await page.locator('[data-action="connector-auth-cancel"]').click()
  await expect(auth).toBeHidden()
  await expect.poll(() => m.pending.size).toBe(0)
  await expect(demo).toHaveAttribute('data-status', 'not_connected')

  await demo.locator('[data-action="connector-authorize"]').click()
  await expect(auth.locator('[data-zk="connector-auth"]')).toHaveAttribute('data-status', 'pending')
  m.approve(me, 'demo')
  await expect(auth.locator('[data-zk="connector-auth"]')).toHaveAttribute('data-status', 'done', { timeout: 8000 })
  await expect(auth).toContainText('已连接')
  await expect(auth).toBeHidden({ timeout: 5000 })
  await expect(demo).toHaveAttribute('data-status', 'available')
  await expect(demo).toContainText('已连接')

  // 过期 → 重新授权（橙点）
  m.markExpired(me, 'demo')
  await page.reload()
  await expect(demo).toHaveAttribute('data-status', 'expired')
  await expect(demo.locator('[data-action="connector-reauthorize"]')).toBeVisible()
  // 出错 → 重试 / 查看原因
  m.markError(me, 'demo', '对方服务连不上，请稍后再试')
  await page.reload()
  await expect(demo).toHaveAttribute('data-status', 'error')
  await expect(demo).toContainText('对方服务连不上')
  await expect(demo.locator('[data-action="connector-retry"]')).toBeVisible()
  await shot(page, 'c08-mine-error')

  // 恢复后看详情、断开
  m.accounts.set(`${me}:demo`, { status: 'connected', mode: 'personal' })
  seedConnectorUse(m, me, 'demo', '查看明天的日程')
  await page.reload()
  await demo.locator('[data-action="connector-detail"]').click()
  const drawer = page.locator('[data-zk="connector-detail"]')
  await expect(drawer).toContainText('只读')
  await expect(drawer).toContainText('改我的东西')
  await expect(drawer).toContainText('发送前会让你确认')
  await expect(drawer).toContainText('查看明天的日程')
  await expect(drawer).toContainText('还没有免确认的规则')
  await shot(page, 'c09-detail')
  await drawer.locator('[data-action="connector-disconnect"]').click()
  const confirm = page.locator('.ant-modal-confirm')
  await expect(confirm).toContainText('助理将不能再使用你的演示连接器')
  await confirm.getByRole('button', { name: '断开' }).click()
  await expect(page.locator('.ant-message')).toContainText('已断开 演示连接器')
  await expect(demo).toHaveAttribute('data-status', 'not_connected')
  expect(m.accounts.has(`${me}:demo`)).toBe(false)
})

test('员工：侧栏 "连接器" 紧挨技能，微信状态跳到微信卡片；输入框下侧工具行连接器小图标与菜单 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  await installAssistant(backend, context)
  const m = installConnectors(backend)
  m.grants.set('demo', [{ subjectType: 'all', label: '全员' }])
  m.accounts.set(`${crm.users.sales1.id}:demo`, { status: 'connected', mode: 'personal' })
  installPersonalMcp(backend)
  installWechat(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/assistant')
  const personal = page.locator('[data-zk="ai-rail-personal"]')
  await expect(personal.locator('[data-nav="connections"]')).toHaveText('连接器', { timeout: 15_000 })
  await expect(personal.locator('[data-nav="connections"]')).toHaveAttribute('href', '/me/connectors')
  const order = await personal.locator('[data-nav]').evaluateAll((els) => els.map((e) => e.getAttribute('data-nav')))
  expect(order.indexOf('connections')).toBe(order.indexOf('skills') + 1)

  // 连接器入口在输入框下侧工具行、附件按钮旁边（ADR-444，WorkBuddy 方式）：小图标 + 待授权；顶栏不再有
  await expect(page.locator('[data-zk="shell-pagebar"] [data-action="mcp-session-open"]')).toHaveCount(0)
  const entry = page.locator('[data-zk="assistant-composer"] [data-action="mcp-session-open"]')
  await expect(entry).toBeVisible()
  await expect(entry).toHaveAccessibleName(/本次对话使用的连接器：.*演示连接器/)
  await page.locator('textarea').first().fill('你好')
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/assistant\/c\//, { timeout: 15_000 })
  await expect(page.locator('[data-zk="assistant-composer"] [data-action="mcp-session-open"]')).toBeVisible()
  await expect(page.locator('[data-zk="shell-pagebar"] [data-action="mcp-session-open"]')).toHaveCount(0)
  await page.locator('[data-zk="assistant-composer"] [data-action="mcp-session-open"]').click()
  const menu = page.locator('[data-zk="mcp-session-menu"]')
  await expect(page.locator('.ant-popover-title')).toHaveText('本次对话使用的连接器')
  await expect(menu.locator('[data-kind="connector"]')).toContainText('演示连接器')
  await menu.locator('[data-action="connector-session-toggle"]').click()
  await expect(page.locator('.ant-message')).toContainText('已在本次对话中关闭')
  expect([...m.sessionOff][0]).toMatch(/:demo$/)
  await shot(page, 'c10-composer-connectors')
  await page.keyboard.press('Escape')

  // 侧栏不再单独显示微信（ADR-424）：从 "连接器" 图标进入，微信卡片在连接器页
  await expect(page.locator('[data-zk="ai-rail-wechat"]')).toHaveCount(0)
  await page.goto('/me/connectors#wechat')
  await expect(page.locator('[data-zk="connectors-wechat"]')).toBeInViewport()
  await expect(page.locator('[data-zk="connectors-wechat"]')).toContainText('在微信里使用助理')

  // 旧地址跳转到自定义连接
  await page.goto('/me/mcp-connections')
  await expect(page).toHaveURL(/\/me\/connectors#custom$/)
})

test('手机宽度与深色模式：卡片不溢出、授权弹窗只给按钮；手机版 "我的" 有连接器入口 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const m = installConnectors(backend)
  m.grants.set('demo', [{ subjectType: 'all', label: '全员' }])
  installPersonalMcp(backend)
  installWechat(backend)
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/me/connectors?desktop=1')
  const demo = page.locator('[data-zk="connector-card"][data-name="demo"]')
  await expect(demo).toHaveAttribute('data-status', 'not_connected', { timeout: 15_000 })
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  )
  expect(overflow).toBeLessThanOrEqual(1)
  await shot(page, 'c11-narrow-dark', true)
  await demo.locator('[data-action="connector-authorize"]').click()
  const auth = page.locator('[data-zk="connector-auth-modal"]')
  await expect(auth.locator('[data-action="connector-auth-open"]')).toBeVisible()
  await expect(auth.locator('[data-zk="connector-auth-qr"]')).toHaveCount(0)
  await shot(page, 'c12-narrow-auth')
  await page.locator('[data-action="connector-auth-cancel"]').click()

  // 手机版
  await page.goto('/m/me')
  await page.getByText('连接器', { exact: true }).click()
  await expect(page).toHaveURL(/\/m\/me\/connectors$/)
  const row = page.locator('[data-zk="m-connector-row"][data-status="not_connected"]')
  await expect(row).toContainText('演示连接器')
  await row.locator('[data-action="m-connector-authorize"]').click()
  await expect(page.locator('[data-zk="m-connector-auth"]')).toHaveAttribute('data-status', 'pending')
  m.approve(crm.users.sales1.id, 'demo')
  await expect(
    page.locator('[data-zk="m-connector-row"][data-name], [data-zk="m-connector-row"]').first(),
  ).toBeVisible()
  await expect(page.locator('[data-zk="m-connector-row"][data-status="available"]')).toHaveCount(1, { timeout: 10_000 })
  await expect(page.locator('[data-action="m-connector-toggle"]')).toHaveCount(1)
  await shot(page, 'c13-mobile', true)
})

test('员工：飞书这类两步授权——先关联自己的应用，再登录授权，弹窗自动进入第二步（ADR-493） @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  const m = installConnectors(backend)
  m.twoStep.add('demo')
  const me = crm.users.sales1.id
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/connectors')
  const demo = page.locator('[data-zk="connector-card"][data-name="demo"]')
  await expect(demo).toHaveAttribute('data-status', 'not_connected', { timeout: 15_000 })
  await demo.locator('[data-action="connector-authorize"]').click()
  const auth = page.locator('[data-zk="connector-auth-modal"]')
  await expect(auth.locator('[data-zk="connector-auth"]')).toHaveAttribute('data-step', 'link_app')
  await expect(auth).toContainText('第 1 步（共 2 步）')
  await expect(auth.locator('[data-zk="connector-auth-qr"]')).toHaveCount(0)
  await expect(auth.locator('[data-action="connector-auth-open"]')).toHaveAttribute('href', /open\.demo\.example\/app/)
  m.approve(me, 'demo')
  await expect(auth.locator('[data-zk="connector-auth"]')).toHaveAttribute('data-step', 'sign_in', { timeout: 8000 })
  await expect(auth).toContainText('第 2 步（共 2 步）')
  await expect(auth.locator('[data-zk="connector-auth-qr"]')).toBeVisible()
  m.approve(me, 'demo')
  await expect(auth.locator('[data-zk="connector-auth"]')).toHaveAttribute('data-status', 'done', { timeout: 8000 })
  await expect(demo).toHaveAttribute('data-status', 'available', { timeout: 8000 })
})
