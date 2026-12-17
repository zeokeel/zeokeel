import { describe, expect, it } from 'vitest'
import { apiVersionFromError, buildSkillSpec, newSkillName, parseSkillBasic, skillBasicProblems } from './skillBasic.ts'
import { validSkillName } from './skillLogic.ts'

// U6（ADR-370）：管理员用业务表单写技能（名称、什么时候用、怎么做、可用的操作），YAML 只作为高级选项。
const basic = {
  title: '合同审核',
  when: '员工要审核合同时',
  prompt: '1. 读合同\n\n2. 标出风险：\n  - 付款条款',
  capabilities: ['crm.contract.get'],
}

describe('技能业务表单 ⇄ 定义（U6，ADR-370）', () => {
  it('生成的定义包含必填字段，文字安全转义', () => {
    const spec = buildSkillSpec('contract-review', basic, 'corp.example.com/v1')
    expect(spec).toContain('apiVersion: corp.example.com/v1\nkind: Skill\nmetadata:\n  name: contract-review\n')
    expect(spec).toContain('  title: "合同审核"\n')
    expect(spec).toContain('  when: "员工要审核合同时"\n')
    expect(spec).toContain('  capabilities: ["crm.contract.get"]\n')
    expect(spec).toContain('  prompt: |-\n    1. 读合同\n\n    2. 标出风险：\n      - 付款条款\n')
    const tricky = buildSkillSpec('x', { ...basic, title: '含 "引号" 与 #: 冒号', capabilities: [] }, 'a/v1')
    expect(tricky).toContain('  title: "含 \\"引号\\" 与 #: 冒号"\n')
    expect(tricky).toContain('  capabilities: []\n')
  })

  it('自己生成的定义能还原成业务表单（编辑时用业务表单打开）', () => {
    const spec = buildSkillSpec('contract-review', basic, 'corp.example.com/v1')
    expect(parseSkillBasic(spec)).toEqual({ basic, apiVersion: 'corp.example.com/v1', name: 'contract-review' })
  })

  it('手写的、含业务表单不支持字段（steps、resources 等）的定义：不能还原，只能在高级选项里改', () => {
    const hand = `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: t
  title:
    zh: 示例技能
spec:
  when: 用户需要……时使用
  capabilities: []
  prompt: |
    在这里写清助手的角色。
  resources: [a]
`
    expect(parseSkillBasic(hand)).toBeUndefined()
    expect(parseSkillBasic('')).toBeUndefined()
  })

  it('必填检查', () => {
    expect(skillBasicProblems({ title: ' ', when: '', prompt: '', capabilities: [] })).toEqual({
      title: true,
      when: true,
      prompt: true,
    })
    expect(skillBasicProblems(basic)).toEqual({})
  })

  it('自动生成合法的英文标识', () => {
    const n = newSkillName(new Date('2026-12-16T00:00:00Z'))
    expect(validSkillName(n)).toBe(true)
    expect(n).toMatch(/^skill-/)
  })

  it('保存时服务端提示正确的 API 组：取出来自动重试', () => {
    expect(
      apiVersionFromError(
        'spec.apiVersion 必须是 corp.example.com/v1（本部署的 dsl.api_group 为 corp.example.com；不得硬编码组名）',
      ),
    ).toBe('corp.example.com/v1')
    expect(apiVersionFromError('spec.when 不能为空')).toBeUndefined()
  })
})
