// 身份源：LDAP 的结构化表单（目录连接、属性映射、组织同步：部门来源、直属上级、离职时交接；ADR-078），
// 不再手写 JSON；保存时保留原配置中表单没有的项（第 9.4 节、第 12 章）。
import type { Args } from '../../mock/backend.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

test('LDAP 身份源：配置组织同步与离职交接 @mock', async ({ page, backend, loginAs }) => {
  const idp = {
    id: 'idp-ldap',
    name: '公司目录',
    kind: 'ldap',
    enabled: true,
    config: {
      url: 'ldaps://ldap.corp.example',
      baseDn: 'dc=corp,dc=example',
      bindDn: 'cn=svc,dc=corp,dc=example',
      linkUsername: true,
      attributes: { subject: 'entryUUID' },
    },
    hasSecret: true,
    sync: null,
    linkedUsers: 12,
  }
  backend.on('platform.idp.list', () => ({ items: [idp] }))
  backend.on('platform.idp.update', (a: Args) => ({ ...idp, ...a }))
  await loginAs('admin')
  await page.goto('/admin/idp')
  await page.getByRole('row').filter({ hasText: '公司目录' }).getByRole('button', { name: '编辑' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByLabel('目录地址')).toHaveValue('ldaps://ldap.corp.example')
  // LDAP 不再显示 JSON 配置框；唯一的多行输入是内部 CA 证书（ADR-550）
  await expect(dialog.locator('textarea:not(#ldap_caCert)')).toBeHidden()
  await expect(dialog.locator('#ldap_caCert')).toBeVisible()
  await dialog.getByLabel('职务 / 岗位').fill('title')
  await dialog.getByLabel('定时同步部门和人员').click()
  await dialog.getByText('按目录中的组').click()
  await dialog.getByLabel('组过滤器').fill('(objectClass=groupOfNames)')
  await dialog.getByText('自动把他的内容交接给直属上级').click()
  // 职务与岗位对照（positionMap，ADR-079）
  await dialog.getByRole('button', { name: '添加一行' }).click()
  await dialog.getByLabel('目录中的职务，如 部门经理').fill('部门经理')
  await dialog.getByLabel('岗位编码，如 MGR').fill('MGR')
  await dialog.getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ }).click()
  await expect.poll(() => backend.callsOf('platform.idp.update').length).toBe(1)
  const args = backend.callsOf('platform.idp.update')[0]?.args ?? {}
  expect(args.config).toMatchObject({
    url: 'ldaps://ldap.corp.example',
    linkUsername: true,
    departmentFrom: 'group',
    groupFilter: '(objectClass=groupOfNames)',
    attributes: { subject: 'entryUUID', title: 'title' },
    positionMap: { 部门经理: 'MGR' },
  })
  expect(args.sync).toMatchObject({ provider: 'ldap', enabled: true, handoverTo: 'manager', managerFrom: 'explicit' })
  // 不修改密码时不提交
  expect(args).not.toHaveProperty('secret')
})

test('企业微信身份源：组织同步设置离职交接对象与上级来源 @mock', async ({ page, backend, loginAs }) => {
  const idp = {
    id: 'idp-wecom',
    name: '企业微信',
    kind: 'oidc',
    enabled: true,
    config: { issuer: 'https://open.work.weixin.qq.com', clientId: 'ww-app' },
    hasSecret: true,
    sync: { provider: 'wecom', enabled: true, corpId: 'ww123', schedule: '0 2 * * *' },
    linkedUsers: 30,
  }
  backend.on('platform.idp.list', () => ({ items: [idp] }))
  backend.on('platform.idp.update', (a: Args) => ({ ...idp, ...a }))
  await loginAs('admin')
  await page.goto('/admin/idp')
  await page.getByRole('row').filter({ hasText: '企业微信' }).getByRole('button', { name: '编辑' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByLabel('企业 ID（corpId）')).toHaveValue('ww123')
  await dialog.getByText('自动把他的内容交接给直属上级').click()
  await dialog.getByLabel('直属上级取自').click()
  await page.locator('.ant-select-dropdown:visible .ant-select-item-option').filter({ hasText: '主部门负责人' }).click()
  await dialog.getByRole('button', { name: /^(确\s*定|保\s*存|创\s*建|完\s*成|OK)$/ }).click()
  await expect.poll(() => backend.callsOf('platform.idp.update').length).toBe(1)
  const args = backend.callsOf('platform.idp.update')[0]?.args ?? {}
  expect(args.sync).toEqual({
    provider: 'wecom',
    enabled: true,
    corpId: 'ww123',
    schedule: '0 2 * * *',
    handoverTo: 'manager',
    managerFrom: 'deptLeader',
  })
  expect(args.config).toEqual(idp.config)
})
