import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ConfirmHint } from './ThreadView.tsx'

// N1（ADR-373）：对话内确认卡的提示行
describe('ConfirmHint', () => {
  it('技能步骤确认：说清是哪个技能的第几步', async () => {
    const h = await renderHtml(<ConfirmHint intro="技能「质数统计报告」执行到第 6 步，需要你确认后继续。" />)
    expect(h).toContain('技能「质数统计报告」执行到第 6 步，需要你确认后继续。')
    expect(h).not.toContain('修改数据')
  })
  it('其他确认：通用说明，不再一律说 "要修改数据"', async () => {
    const h = await renderHtml(<ConfirmHint intro={undefined} />)
    expect(h).toContain('助理要执行下面的操作，需要你确认')
    expect(h).not.toContain('修改数据')
  })
})
