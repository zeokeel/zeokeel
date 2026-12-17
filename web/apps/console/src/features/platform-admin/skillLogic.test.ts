import { describe, expect, it } from 'vitest'
import { parseSkillSpec, skillSpecTemplate, subjectTypeKey, validSkillName } from './skillLogic.ts'

const SPEC = `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: contract-review
  title:
    zh: 合同审核
    en: Contract Review
spec:
  when: 用户要求审核合同、检查条款、对比版本
  capabilities: [crm.contract.get, crm.contract.update, file.read]
  prompt: |
    你是合同审核专家。检查：金额与付款条件是否匹配、违约责任是否对等。
  resources: [checklist.pdf, clause-templates.md]
  scope: {departments: [法务部], roles: [contract_reviewer]}
`

describe('Skill spec 解析（只读展示用，不执行）', () => {
  it('内联 capabilities / resources 与 when', () => {
    expect(parseSkillSpec(SPEC)).toEqual({
      capabilities: ['crm.contract.get', 'crm.contract.update', 'file.read'],
      when: '用户要求审核合同、检查条款、对比版本',
      resources: ['checklist.pdf', 'clause-templates.md'],
    })
  })

  it('块列表（每行 - 条目）与引号 / 行内注释', () => {
    const spec = `kind: Skill
spec:
  when: 审核合同 # 行内注释
  capabilities:
    - crm.contract.get
    - "file.read"   # 读文件
    - 'crm.x'
  resources:
    - a.pdf
    - b.md
  prompt: |
    这里不是列表
`
    expect(parseSkillSpec(spec)).toEqual({
      capabilities: ['crm.contract.get', 'file.read', 'crm.x'],
      when: '审核合同',
      resources: ['a.pdf', 'b.md'],
    })
  })

  it('when 块文本（|）合并为一行；缺失/空数组返回空清单', () => {
    const spec = `kind: Skill
spec:
  when: |
    用户要求审核合同
    并对比版本
  capabilities: []
`
    expect(parseSkillSpec(spec)).toEqual({
      capabilities: [],
      when: '用户要求审核合同 并对比版本',
      resources: [],
    })
    expect(parseSkillSpec('kind: Skill\nspec:\n  prompt: hi\n')).toEqual({ capabilities: [], resources: [] })
    expect(parseSkillSpec('')).toEqual({ capabilities: [], resources: [] })
  })

  it('名称校验与示例模板', () => {
    expect(validSkillName('contract-review')).toBe(true)
    expect(validSkillName('a')).toBe(true)
    expect(validSkillName('skill_1-2')).toBe(true)
    expect(validSkillName('Contract')).toBe(false)
    expect(validSkillName('1skill')).toBe(false)
    expect(validSkillName('bad name')).toBe(false)
    expect(validSkillName('a'.repeat(65))).toBe(false)
    const tpl = skillSpecTemplate('contract-review')
    expect(tpl).toContain('kind: Skill')
    expect(tpl).toContain('name: contract-review')
    expect(tpl).toContain('capabilities: []')
    // 名称非法时用安全的占位名，避免生成无法通过校验的示例
    expect(skillSpecTemplate('Bad Name')).toContain('name: my-skill')
  })

  it('subjectTypeKey：未知主体类型不直接展示原始枚举', () => {
    expect(subjectTypeKey('user')).toBe('user')
    expect(subjectTypeKey('group')).toBe('group')
    expect(subjectTypeKey('department')).toBe('department')
    expect(subjectTypeKey('weird')).toBe('other')
  })
})
