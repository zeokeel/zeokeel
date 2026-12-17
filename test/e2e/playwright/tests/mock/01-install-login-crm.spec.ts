// 第 17.3 节第 1 条：首次安装 → 登录 → 从模板创建 CRM 应用 → 新建客户和商机。
import { PASSWORD } from '../../mock/crm.ts'
import { HomePage, LoginPage, ObjectListPage, RecordDetailPage } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test.use({ freshInstall: true })

test('路径 1：首次安装 → 登录 → 从模板创建 CRM → 新建客户和商机 @mock', async ({ page, backend, crm }) => {
  // 未登录访问首页：跳转登录页并带回跳地址
  await page.goto('/')
  await expect(page).toHaveURL(/\/login\?returnTo=%2F$/)

  const login = new LoginPage(page)
  await page.getByLabel('用户名').fill('admin')
  await page.getByLabel('密码').fill('wrong-password')
  await page.getByRole('button', { name: /登\s*录/ }).click()
  await expect(login.error()).toContainText('用户名或密码错误')

  await login.login('admin', PASSWORD)
  // 取消工作台（ADR-440）：登录后进入 AI 首页；应用列表在 "我的应用"（/apps）
  await expect(page).toHaveURL(/\/assistant$/)
  const home = new HomePage(page)
  await home.goto()
  await expect(home.myApps().getByText('还没有应用，描述一个需求开始吧')).toBeVisible()

  // 从模板新建应用（v2：platform.app.create 为 medium，无需确认，ADR-023）
  const via = await home.createAppFromTemplate('crm', '客户关系管理', 'crm')
  test.info().annotations.push({ type: 'create-app', description: via })
  expect(backend.executed('platform.app.create')).toBe(1)
  expect(backend.callsOf('platform.app.create')[0]?.args).toMatchObject({ key: 'crm', template: 'crm' })

  await home.goto()
  await home.appLink('客户关系管理').click()
  // 应用首页 = 第一个菜单项
  await expect(page).toHaveURL(/\/a\/crm\/objects\/customer$/)

  // 新建客户
  const customers = new ObjectListPage(page, 'crm', 'customer')
  await customers.goto()
  let form = await customers.create()
  await form.fill('客户名称', '丙公司')
  await form.submit()
  const detail = new RecordDetailPage(page)
  await expect(detail.title()).toHaveText('丙公司')
  await customers.goto()
  await expect(customers.row('丙公司')).toBeVisible()

  // 新建商机
  const opps = new ObjectListPage(page, 'crm', 'opportunity')
  await opps.goto()
  form = await opps.create()
  await form.fill('商机名称', '丙公司首单')
  await form.submit()
  await expect(detail.title()).toHaveText('丙公司首单')

  const created = crm.findByName('opportunity', '丙公司首单')
  expect(created.owner_id).toBe(crm.users.admin.id)
  expect(created.stage).toBe('lead')
})
