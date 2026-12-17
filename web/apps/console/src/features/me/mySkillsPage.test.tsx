import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import type { SkillDetail, SkillItem } from '../platform-admin/skillsAdmin.ts'
import { SkillDetailView } from './SkillDetailView.tsx'

const item = (over: Partial<SkillItem> = {}): SkillItem => ({
  id: 's1',
  name: 'contract-review',
  version: 2,
  title: '合同审核',
  scopeLevel: 'org',
  ownerDeptId: null,
  enabled: true,
  createdBy: 'u-admin',
  updatedAt: '2026-12-14T08:00:00Z',
  ...over,
})

const detail = (over: Partial<SkillDetail> = {}): SkillDetail => ({
  ...item(),
  spec: `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: contract-review
  title:
    zh: 合同审核
spec:
  when: 用户要求审核合同、检查条款
  capabilities: [crm.contract.get, file.read]
  resources: [checklist.pdf]
`,
  grants: [],
  ...over,
})

// 「我的技能」页面的测试见 ../assistant/skills/mySkillsPage.test.tsx（ADR-335～338）
describe('Skill 详情（只读展示，不执行）', () => {
  it('普通用户：业务说明（适用场景、会用到的应用），不显示能力 ID、内部名与 YAML', async () => {
    const html = await renderHtml(
      <SkillDetailView
        detail={detail()}
        deptName={() => '法务部'}
        appName={(k) => (k === 'crm' ? '客户管理' : undefined)}
      />,
    )
    expect(html).toContain('合同审核')
    expect(html).toContain('组织')
    expect(html).toContain('适用场景')
    expect(html).toContain('用户要求审核合同、检查条款')
    expect(html).toContain('客户管理')
    expect(html).not.toContain('crm.contract.get')
    expect(html).not.toContain('contract-review')
    expect(html).not.toContain('kind: Skill')
    expect(html).not.toContain('data-zk="skill-spec"')
  })

  it('管理员：折叠的技术详情里有能力清单、参考资源与 YAML 原文', async () => {
    const html = await renderHtml(<SkillDetailView detail={detail()} deptName={() => '法务部'} technical />)
    expect(html).toContain('data-zk="skill-technical"')
    expect(html).toContain('contract-review')
    expect(html).toContain('v2')
    expect(html).toContain('crm.contract.get')
    expect(html).toContain('checklist.pdf')
    expect(html).toContain('kind: Skill')
    expect(html).toContain('data-zk="skill-spec"')
  })

  it('未声明能力时给出说明；部门级技能显示部门名', async () => {
    const html = await renderHtml(
      <SkillDetailView
        detail={detail({
          scopeLevel: 'department',
          ownerDeptId: 'd1',
          spec: 'kind: Skill\nspec:\n  capabilities: []\n',
        })}
        deptName={(id) => (id === 'd1' ? '法务部' : id)}
        technical
      />,
    )
    expect(html).toContain('部门 · 法务部')
    expect(html).toContain('未声明能力')
    expect(html).not.toContain('参考资源')
    // 没写适用场景：给出业务化的兜底说明
    expect(html).toContain('助理会在合适的时候自动使用')
  })

  it('未知范围不展示原始枚举值', async () => {
    const html = await renderHtml(
      <SkillDetailView detail={detail({ scopeLevel: 'weird-scope', ownerDeptId: null })} deptName={() => '法务部'} />,
    )
    expect(html).not.toContain('weird-scope')
  })
})
