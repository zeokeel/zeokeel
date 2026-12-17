import { describe, expect, it } from 'vitest'
import type { StateMachineInfo } from './manifest.ts'
import { availableTransitions, TransitionButtons } from './TransitionButtons.tsx'
import { render } from './testing.tsx'

const sm: StateMachineInfo = {
  field: 'stage',
  transitions: [
    { name: 'qualify', title: '确认需求', from: ['lead'], to: 'requirement' },
    { name: 'win', title: '赢单', from: ['quoting'], to: 'won' },
    { name: 'lose', title: '输单', from: ['*'], to: 'lost' },
  ],
}

describe('availableTransitions（按当前状态与能力显示流转按钮，第 12.3.2 节）', () => {
  it('from 匹配当前状态（含 *）且有能力', () => {
    expect(availableTransitions(sm, 'lead', new Set(['qualify', 'win', 'lose'])).map((t) => t.name)).toEqual([
      'qualify',
      'lose',
    ])
    expect(availableTransitions(sm, 'lost', new Set(['lose']))).toEqual([])
    expect(availableTransitions(sm, 'lead', new Set(['lose'])).map((t) => t.name)).toEqual(['lose'])
  })
})

describe('TransitionButtons', () => {
  it('按钮文字为流转显示名；锁定时禁用', async () => {
    const html = await render(
      <TransitionButtons stateMachine={sm} state="lead" available={new Set(['qualify', 'lose'])} onRun={() => {}} />,
    )
    expect(html).toContain('确认需求')
    expect(html).toContain('输单')
    expect(html).not.toContain('赢单')
    const locked = await render(
      <TransitionButtons stateMachine={sm} state="lead" available={new Set(['qualify'])} onRun={() => {}} locked />,
    )
    expect(locked).toMatch(/disabled/)
  })
})

describe('TransitionButtons（按钮层级，第 12.10 节：一个视图至多一个主色按钮，主操作在最右）', () => {
  it('emphasize：第一个非否定性流转为主按钮且排在最后；否定性流转（输单等）为次要按钮', async () => {
    const html = await render(
      <TransitionButtons
        stateMachine={sm}
        state="lead"
        available={new Set(['qualify', 'lose'])}
        onRun={() => {}}
        emphasize
      />,
    )
    expect(html.match(/ant-btn-primary/g)).toHaveLength(1)
    expect(html).toMatch(/data-transition="qualify"[^>]*>/)
    expect(html.indexOf('data-transition="lose"')).toBeLessThan(html.indexOf('data-transition="qualify"'))
    expect(html).toMatch(
      /class="[^"]*ant-btn-primary[^"]*"[^>]*data-transition="qualify"|data-transition="qualify"[^>]*class="[^"]*ant-btn-primary/,
    )
  })
})
