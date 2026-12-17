import { createI18n } from '@zeokeel/i18n'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { BuildEmpty, buildExamples } from './BuildEmpty.tsx'

describe('AI 构建页的空对话（ADR-134）', () => {
  it('按应用当前的对象生成 4 条示例提问', async () => {
    const i18n = await createI18n('zh-CN')
    const ex = buildExamples(i18n.t.bind(i18n), ['客户', '商机'])
    expect(ex).toHaveLength(4)
    expect(ex[0]).toContain('客户')
    expect(ex.some((x) => x.includes('商机'))).toBe(true)
  })
  it('空白应用（没有对象）给出描述业务的示例', async () => {
    const i18n = await createI18n('zh-CN')
    const ex = buildExamples(i18n.t.bind(i18n), [])
    expect(ex).toHaveLength(4)
    expect(ex.join()).toContain('请假审批')
  })
  it('说明能力、给出示例芯片与 "草稿 + 本人确认" 的说明', async () => {
    const html = await renderHtml(<BuildEmpty objects={['客户']} onPick={() => {}} />)
    expect(html).toContain('data-zk="build-empty"')
    expect(html).toContain('告诉 AI 你想怎么改这个应用')
    expect(html).toContain('试试这样说')
    expect(html.match(/class="zk-chip"/g)?.length).toBe(4)
    expect(html).toContain('发布到正式版需要你本人确认')
  })
  it('空白应用的说明', async () => {
    const html = await renderHtml(<BuildEmpty objects={[]} onPick={() => {}} />)
    expect(html).toContain('这个应用还是空的')
  })
})
