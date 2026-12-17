import { describe, expect, it } from 'vitest'
import { skillStepLookup } from './confirmSkillStep.ts'

// N1（ADR-373）：技能步骤确认卡按 "我的技能" 列表与详情显示技能名称和步骤标题
describe('skillStepLookup', () => {
  const items = [
    { id: 's1', name: 'personal-24b52a5238fe', title: '质数统计报告' },
    { id: 's2', name: 'monthly-report', title: '月度报销汇总' },
  ]
  it('按技能标识找到名称，按第几步找到步骤标题', () => {
    const look = skillStepLookup(items, { id: 's1', steps: [{ title: '统计' }, { title: '交付报告' }] })
    expect(look('personal-24b52a5238fe', 2)).toEqual({ skillTitle: '质数统计报告', stepTitle: '交付报告' })
    expect(look('personal-24b52a5238fe', 9)).toEqual({ skillTitle: '质数统计报告' })
  })
  it('团队技能没有步骤详情：只给名称；找不到时 undefined', () => {
    const look = skillStepLookup(items, undefined)
    expect(look('monthly-report', 1)).toEqual({ skillTitle: '月度报销汇总' })
    expect(look('unknown', 1)).toBeUndefined()
  })
  it('详情属于别的技能时不用它的步骤', () => {
    const look = skillStepLookup(items, { id: 's2', steps: [{ title: 'x' }] })
    expect(look('personal-24b52a5238fe', 1)).toEqual({ skillTitle: '质数统计报告' })
  })
})
