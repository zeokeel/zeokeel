import type { ConfirmationParam } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { confirmIntro, objectOfCapability, paramRows } from './confirmParams.ts'

const fmt = { locale: 'zh-CN', timeZone: 'Asia/Shanghai', yes: '是', no: '否' }
const p = (name: string, value: unknown, title = name): ConfirmationParam => ({ name, title, value })

const dict: Record<string, string> = {
  'confirmParam.title.role': '角色',
  'confirmParam.title.subjectType': '授予对象类型',
  'confirmParam.title.subjectId': '授予对象',
  'confirmParam.title.userId': '人员',
  'confirmParam.title.app': '应用',
  'confirmParam.title.reason': '原因',
  'confirmParam.title.scopeDepartmentId': '管理范围',
  'confirmParam.title.includeSubDepartments': '含下级部门',
  'confirmParam.subjectType.user': '用户',
  'confirmParam.subjectType.department': '部门',
  'confirmParam.subjectType.group': '用户组',
  'confirmParam.platformRole.org_admin': '分级管理员',
}
const label = (k: string) => dict[k]
const look = {
  label,
  userName: (id: string) => ({ 'u-1': '张三' })[id] ?? id.slice(0, 8),
  deptName: (id: string) => ({ 'd-1': '华东分公司' })[id],
  appName: (k: string) => ({ crm: '客户管理' })[k],
  roleTitle: (r: string) => ({ sales: '销售' })[r],
}

describe('确认卡通用参数（ADR-263）：没有对象字段时按常见参数名业务化', () => {
  it('<app>.role.bind：角色名称、主体类型、人员姓名、含下级部门', () => {
    const rows = paramRows(
      [p('role', 'sales'), p('subjectType', 'user'), p('subjectId', 'u-1'), p('includeSubDepartments', true)],
      [],
      fmt,
      { ...look, capabilityId: 'crm.role.bind' },
    )
    expect(rows.map((r) => [r.title, r.text])).toEqual([
      ['角色', '销售'],
      ['授予对象类型', '用户'],
      ['授予对象', '张三'],
      ['含下级部门', '是'],
    ])
  })

  it('主体为部门时显示部门名称；平台角色取固定中文名', () => {
    const rows = paramRows(
      [p('role', 'org_admin'), p('subjectType', 'department'), p('subjectId', 'd-1'), p('scopeDepartmentId', 'd-1')],
      [],
      fmt,
      { ...look, capabilityId: 'platform.role.bind' },
    )
    expect(rows.map((r) => r.text)).toEqual(['分级管理员', '部门', '华东分公司', '华东分公司'])
  })

  it('platform.app.assign_owner：应用名、人员姓名、原因原文', () => {
    const rows = paramRows([p('app', 'crm'), p('userId', 'u-1'), p('reason', '原负责人离职')], [], fmt, {
      ...look,
      capabilityId: 'platform.app.assign_owner',
    })
    expect(rows.map((r) => [r.title, r.text])).toEqual([
      ['应用', '客户管理'],
      ['人员', '张三'],
      ['原因', '原负责人离职'],
    ])
  })

  it('输入 Schema 已有标题时不覆盖；名称查不到时退回原值；未知参数按纯文本', () => {
    const rows = paramRows([p('role', 'x', '目标角色'), p('app', 'zzz'), p('extra', { a: 1 })], [], fmt, {
      ...look,
      capabilityId: 'crm.role.bind',
    })
    expect(rows.map((r) => [r.title, r.text])).toEqual([
      ['目标角色', 'x'],
      ['应用', 'zzz'],
      ['extra', '{"a":1}'],
    ])
  })

  it('没有查找函数时（旧调用方）行为不变', () => {
    expect(paramRows([p('role', 'sales')], [], fmt).map((r) => [r.title, r.text])).toEqual([['role', 'sales']])
  })

  it('objectOfCapability：平台能力与 role 等非对象能力', () => {
    expect(objectOfCapability('crm.opportunity.update')).toEqual({ app: 'crm', object: 'opportunity' })
    expect(objectOfCapability('platform.app.assign_owner')).toBeUndefined()
  })
})

// N1（ADR-373）：确认卡不显示英文键名与内部 ID
describe('确认卡业务化：技能步骤确认与通用兜底（N1）', () => {
  const zh: Record<string, string> = {
    ...dict,
    'confirmParam.title.skill': '技能',
    'confirmParam.title.step': '步骤',
    'confirmParam.title.summary': '说明',
    'confirmParam.title.taskId': '任务',
    'confirmParam.title.password': '密码',
    'confirmParam.title.name': '名称',
    'confirmParam.resource.group': '用户组',
    'confirmParam.resource.user': '人员',
    'confirmParam.resource.user_session': '登录会话',
    'confirmParam.resource.app': '应用',
    'confirmParam.skillStep.unnamed': '你的个人技能',
    'confirmParam.skillStep.step': '第 {{n}} 步',
    'confirmParam.skillStep.stepTitled': '第 {{n}} 步：{{title}}',
    'confirmParam.skillStep.intro': '技能「{{skill}}」执行到第 {{step}} 步，需要你确认后继续。',
    'confirmParam.masked': '（已填写，不显示）',
  }
  const tl = (k: string, params?: Record<string, unknown>) => {
    const v = zh[k]
    if (v === undefined) return undefined
    return v.replace(/\{\{(\w+)\}\}/g, (_, n: string) => String(params?.[n] ?? ''))
  }
  const SKILL = 'platform.skill.step.confirm'
  const stepParams = [
    p('skill', 'personal-24b52a5238fe'),
    p('step', 6),
    p('summary', '把《1到100万质数统计报告.md》交付给你'),
  ]

  it('技能步骤确认：技能名称、"第 6 步：交付报告"、步骤说明；不出现内部 ID 与英文键名', () => {
    const rows = paramRows(stepParams, [], fmt, {
      label: tl,
      capabilityId: SKILL,
      skillStep: (skill, step) =>
        skill === 'personal-24b52a5238fe' && step === 6
          ? { skillTitle: '质数统计报告', stepTitle: '交付报告' }
          : undefined,
    })
    expect(rows.map((r) => [r.title, r.text])).toEqual([
      ['技能', '质数统计报告'],
      ['步骤', '第 6 步：交付报告'],
      ['说明', '把《1到100万质数统计报告.md》交付给你'],
    ])
  })

  it('技能步骤确认：技能还没查到 / 查不到时不显示内部标识', () => {
    const rows = paramRows(stepParams, [], fmt, { label: tl, capabilityId: SKILL })
    expect(rows.map((r) => [r.title, r.text])).toEqual([
      ['技能', '你的个人技能'],
      ['步骤', '第 6 步'],
      ['说明', '把《1到100万质数统计报告.md》交付给你'],
    ])
    expect(JSON.stringify(rows)).not.toContain('personal-')
  })

  it('confirmIntro：技能步骤确认的一句话说明', () => {
    const look = { label: tl, capabilityId: SKILL, skillStep: () => ({ skillTitle: '质数统计报告' }) }
    expect(confirmIntro(stepParams, look)).toBe('技能「质数统计报告」执行到第 6 步，需要你确认后继续。')
    expect(confirmIntro(stepParams, { ...look, skillStep: undefined })).toBe(
      '技能「你的个人技能」执行到第 6 步，需要你确认后继续。',
    )
    expect(confirmIntro([p('id', 'x')], { label: tl, capabilityId: 'platform.group.delete' })).toBeUndefined()
  })

  it('id / key 按能力所属的对象命名（用户组、登录会话、应用）', () => {
    const title = (cap: string, name: string) =>
      paramRows([p(name, 'v')], [], fmt, { label: tl, capabilityId: cap })[0]?.title
    expect(title('platform.group.delete', 'id')).toBe('用户组')
    expect(title('platform.user.session.revoke', 'id')).toBe('登录会话')
    expect(title('platform.user.disable', 'id')).toBe('人员')
    expect(title('platform.app.disable', 'key')).toBe('应用')
  })

  it('查不到名称的系统编号（UUID）归入技术详情；查到名称的照常显示', () => {
    const id = '0193a5c0-0000-7000-8000-00000000e101'
    const rows = paramRows([p('taskId', id), p('userId', 'u-1'), p('name', '每日简报')], [], fmt, {
      ...look,
      label: tl,
      capabilityId: 'platform.agent.task.cancel',
    })
    expect(rows.map((r) => [r.name, r.internal === true])).toEqual([
      ['taskId', true],
      ['userId', false],
      ['name', false],
    ])
  })

  it('密码与密钥不显示原文', () => {
    const rows = paramRows([p('password', 'Secret-123456')], [], fmt, {
      label: tl,
      capabilityId: 'platform.user.create',
    })
    expect(rows[0]?.text).toBe('（已填写，不显示）')
  })

  it('没有中文标题时用输入 Schema 的简短说明，而不是英文键名', () => {
    const rows = paramRows([{ name: 'fooBar', title: 'fooBar', value: 1, description: '保留天数（1–90）' }], [], fmt, {
      label: tl,
      capabilityId: 'platform.x.y',
    })
    expect(rows[0]?.title).toBe('保留天数')
  })
})

describe('平台设置确认卡（第八轮审计）：业务名称 + 可读的值，不显示原始 JSON', () => {
  const dict2: Record<string, string> = {
    'confirmParam.setting.assistant_supports_vision': '支持读图',
    'confirmParam.setting.assistant_model': '模型名',
    'confirmParam.title.value': '设置值',
  }
  const tl2 = (k: string) => dict2[k]
  it('批量 values：逐项展开（布尔为 是/否）', () => {
    const rows = paramRows(
      [p('values', { 'assistant.supports_vision': true, 'assistant.model': 'deepseek-v4' })],
      [],
      fmt,
      { label: tl2, capabilityId: 'platform.settings.update' },
    )
    expect(rows.map((r) => [r.title, r.text])).toEqual([
      ['支持读图', '是'],
      ['模型名', 'deepseek-v4'],
    ])
    expect(rows.map((r) => r.text).join(' ')).not.toContain('{')
  })
  it('单项 key + value：合并成一行；未登记的键用 "设置值" 作标题', () => {
    const rows = paramRows([p('key', 'assistant.supports_vision'), p('value', false)], [], fmt, {
      label: tl2,
      capabilityId: 'platform.settings.update',
    })
    expect(rows.map((r) => [r.title, r.text])).toEqual([['支持读图', '否']])
    const other = paramRows([p('key', 'some.unknown_key'), p('value', 'x')], [], fmt, {
      label: tl2,
      capabilityId: 'platform.settings.update',
    })
    expect(other.map((r) => [r.title, r.text])).toEqual([['设置值', 'x']])
  })
})
