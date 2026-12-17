import { describe, expect, it } from 'vitest'
import {
  handoverInput,
  handoverRetryMode,
  ldapForm,
  ldapInput,
  oidcSyncForm,
  oidcSyncInput,
  positionInput,
  positionPatch,
  reportingLine,
  userPositionsInput,
} from './org.ts'

describe('岗位表单', () => {
  it('positionInput 去掉首尾空格、职级取整', () => {
    expect(positionInput({ code: ' CFO ', name: ' 财务总监 ', level: 7.4 })).toEqual({
      code: 'CFO',
      name: '财务总监',
      level: 7,
    })
  })
  it('positionPatch 只提交改动的字段', () => {
    const p = { id: 'p1', code: 'CFO', name: '财务总监', level: 7, status: 'active' }
    expect(positionPatch(p, { code: 'CFO', name: '首席财务官', level: 7 })).toEqual({ id: 'p1', name: '首席财务官' })
    expect(positionPatch(p, { code: 'CFO', name: '财务总监', level: 7 })).toEqual({ id: 'p1' })
  })
})

describe('用户岗位', () => {
  it('没有主岗位时第一个为主岗位；只保留一个主岗位；去掉重复与未选岗位的行', () => {
    expect(
      userPositionsInput('u1', [
        { positionId: 'p1', departmentId: 'd1', isPrimary: false },
        { positionId: '', isPrimary: true },
        { positionId: 'p2', isPrimary: false },
        { positionId: 'p1', departmentId: 'd1', isPrimary: false },
      ]),
    ).toEqual({
      userId: 'u1',
      positions: [
        { positionId: 'p1', departmentId: 'd1', isPrimary: true },
        { positionId: 'p2', isPrimary: false },
      ],
    })
    expect(
      userPositionsInput('u1', [
        { positionId: 'p1', isPrimary: true },
        { positionId: 'p2', isPrimary: true },
      ]).positions.map((p) => p.isPrimary),
    ).toEqual([true, false])
  })
})

describe('汇报线', () => {
  const users = new Map([
    ['u1', { id: 'u1', displayName: '张三', managerId: 'u2' }],
    ['u2', { id: 'u2', displayName: '李四', managerId: 'u3' }],
    ['u3', { id: 'u3', displayName: '王五', managerId: 'u1' }],
  ])
  it('从直属上级逐级向上，遇到循环或超过上限即停止', () => {
    expect(reportingLine('u2', (id) => users.get(id)).map((u) => u.displayName)).toEqual(['李四', '王五', '张三'])
    expect(reportingLine('u2', (id) => users.get(id), 2).map((u) => u.displayName)).toEqual(['李四', '王五'])
    expect(reportingLine(null, (id) => users.get(id))).toEqual([])
  })
})

describe('LDAP 同步配置表单', () => {
  const config = {
    url: 'ldaps://ldap.corp',
    baseDn: 'dc=corp',
    bindDn: 'cn=svc,dc=corp',
    userFilter: '(uid={username})',
    attributes: { subject: 'entryUUID', manager: 'manager', leader: 'managedBy' },
    syncUserFilter: '(objectClass=person)',
    positionMap: { 经理: 'MGR' },
    linkEmail: true,
    departmentFrom: 'group',
    groupFilter: '(objectClass=groupOfNames)',
    pageSize: 200,
  }
  const sync = {
    provider: 'ldap',
    enabled: true,
    schedule: '0 3 * * *',
    handoverTo: 'manager',
    managerFrom: 'explicit',
  }

  it('ldapForm 读出连接、属性映射与同步设置；缺省值按后端默认', () => {
    const f = ldapForm(config, sync)
    expect(f).toMatchObject({
      url: 'ldaps://ldap.corp',
      departmentFrom: 'group',
      groupFilter: '(objectClass=groupOfNames)',
      managerAttr: 'manager',
      leaderAttr: 'managedBy',
      syncUserFilter: '(objectClass=person)',
      titleAttr: '',
      pageSize: 200,
      syncEnabled: true,
      schedule: '0 3 * * *',
      handoverTo: 'manager',
      managerFrom: 'explicit',
    })
    expect(ldapForm({}, null)).toMatchObject({ departmentFrom: 'ou', syncEnabled: false, handoverTo: 'none' })
  })

  it('ldapInput 保留未在表单中的配置项，空值不写入；关闭同步时 sync 为 null', () => {
    const f = { ...ldapForm(config, sync), titleAttr: 'title', groupFilter: '' }
    const out = ldapInput(f, config)
    expect(out.config).toMatchObject({
      url: 'ldaps://ldap.corp',
      linkEmail: true,
      departmentFrom: 'group',
      pageSize: 200,
      syncUserFilter: '(objectClass=person)',
      positionMap: { 经理: 'MGR' },
      attributes: { subject: 'entryUUID', manager: 'manager', leader: 'managedBy', title: 'title' },
    })
    expect(out.config).not.toHaveProperty('groupFilter')
    expect(out.sync).toEqual({
      provider: 'ldap',
      enabled: true,
      schedule: '0 3 * * *',
      handoverTo: 'manager',
      managerFrom: 'explicit',
    })
    expect(ldapInput({ ...f, syncEnabled: false }, config).sync).toBeNull()
  })
})

describe('离职交接参数', () => {
  it('handoverInput：只选部分应用时带 apps；预览时带 preview', () => {
    const f = { fromUser: 'u1', toUser: 'u2', owner: true, tasks: true, shares: false, roleBindings: false }
    expect(handoverInput(f)).toEqual({
      userId: 'u1',
      toUserId: 'u2',
      scope: { owner: true, tasks: true, shares: false, roleBindings: false },
    })
    expect(handoverInput({ ...f, apps: ['crm'] }, true)).toEqual({
      userId: 'u1',
      toUserId: 'u2',
      scope: { owner: true, tasks: true, shares: false, roleBindings: false },
      apps: ['crm'],
      preview: true,
    })
  })
})

describe('LDAP 岗位映射（positionMap）', () => {
  it('ldapForm 把 positionMap 读成按职务排序的行', () => {
    const f = ldapForm({ positionMap: { 经理: 'MGR', 财务总监: 'CFO', bad: 1 } }, null)
    expect(f.positionMap).toEqual([
      { title: '经理', code: 'MGR' },
      { title: '财务总监', code: 'CFO' },
    ])
    expect(ldapForm({}, null).positionMap).toEqual([])
  })

  it('ldapInput 写回 positionMap：去空格、丢弃不完整的行；为空时删除该键', () => {
    const base = ldapForm({ positionMap: { 经理: 'MGR' } }, null)
    const out = ldapInput(
      {
        ...base,
        positionMap: [
          { title: ' 总监 ', code: ' DIR ' },
          { title: '', code: 'X' },
          { title: '顾问', code: '' },
        ],
      },
      { positionMap: { 经理: 'MGR' } },
    )
    expect(out.config.positionMap).toEqual({ 总监: 'DIR' })
    expect(ldapInput({ ...base, positionMap: [] }, { positionMap: { 经理: 'MGR' } }).config).not.toHaveProperty(
      'positionMap',
    )
  })
})

describe('企业微信 / 钉钉组织同步表单', () => {
  it('oidcSyncForm 读出同步设置；缺省值按后端默认', () => {
    expect(
      oidcSyncForm({
        provider: 'wecom',
        enabled: true,
        corpId: 'ww1',
        schedule: '0 3 * * *',
        handoverTo: 'manager',
        managerFrom: 'deptLeader',
      }),
    ).toEqual({
      syncEnabled: true,
      provider: 'wecom',
      corpId: 'ww1',
      rootDepartment: '',
      schedule: '0 3 * * *',
      handoverTo: 'manager',
      managerFrom: 'deptLeader',
    })
    expect(oidcSyncForm(null)).toMatchObject({
      syncEnabled: false,
      provider: 'wecom',
      handoverTo: 'none',
      managerFrom: 'explicit',
    })
  })

  it('oidcSyncInput 生成 sync；钉钉不带 corpId；关闭时为 null', () => {
    const f = oidcSyncForm({ provider: 'wecom', enabled: true, corpId: ' ww1 ', rootDepartment: '2' })
    expect(oidcSyncInput({ ...f, handoverTo: 'manager', managerFrom: 'deptLeader' })).toEqual({
      provider: 'wecom',
      enabled: true,
      corpId: 'ww1',
      rootDepartment: '2',
      handoverTo: 'manager',
      managerFrom: 'deptLeader',
    })
    expect(oidcSyncInput({ ...f, provider: 'dingtalk' })).toEqual({
      provider: 'dingtalk',
      enabled: true,
      rootDepartment: '2',
      handoverTo: 'none',
      managerFrom: 'explicit',
    })
    expect(oidcSyncInput({ ...f, syncEnabled: false })).toBeNull()
  })
})

describe('交接失败后的重试', () => {
  it('任务已失败时重试原任务；任务仍在自动重试时等待；没有任务时重新发起', () => {
    expect(handoverRetryMode('failed', 'failed')).toBe('retry')
    expect(handoverRetryMode('failed', 'cancelled')).toBe('retry')
    expect(handoverRetryMode('failed', 'queued')).toBe('auto')
    expect(handoverRetryMode('failed', 'running')).toBe('auto')
    expect(handoverRetryMode('failed', undefined)).toBe('restart')
    expect(handoverRetryMode('failed', 'succeeded')).toBe('restart')
    expect(handoverRetryMode('succeeded', 'succeeded')).toBe('none')
    expect(handoverRetryMode('running', 'running')).toBe('none')
  })
})
