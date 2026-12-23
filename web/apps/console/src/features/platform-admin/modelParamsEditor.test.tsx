import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { ModelParamsEditor } from './AiModelDialogs.tsx'

const count = (html: string, s: string) => html.split(s).length - 1

// 模型参数表格（ADR-520）：每行参数名、值与删除；保留字段与重复立即提示（带协议的保留清单）。
describe('ModelParamsEditor', () => {
  it('每行参数名与值；保留字段与重复立即提示', async () => {
    const rows = [
      { key: 'temperature', value: '0.7' },
      { key: 'temperature', value: '0.8' },
      { key: 'input', value: 'x' },
    ]
    const html = await renderHtml(
      <ModelParamsEditor rows={rows} provider="openai_responses" showErrors={false} onChange={() => {}} />,
    )
    expect(count(html, 'data-param-row=')).toBe(3)
    expect(count(html, 'data-action="ai-param-remove"')).toBe(3)
    expect(html).toContain('data-action="ai-param-add"')
    expect(html).toContain('参数 temperature 重复了')
    expect(html).toContain('input 由平台填写')
    expect(html).toContain('instructions')
  })
  it('参数名为空只在提交后提示；英文文案', async () => {
    const rows = [{ key: '', value: '1' }]
    const quiet = await renderHtml(
      <ModelParamsEditor rows={rows} provider="anthropic" showErrors={false} onChange={() => {}} />,
    )
    expect(quiet).not.toContain('请填写参数名')
    const shown = await renderHtml(
      <ModelParamsEditor rows={rows} provider="anthropic" showErrors onChange={() => {}} />,
      'en-US',
    )
    expect(shown).toContain('Enter a parameter name')
    expect(shown).toContain('Add parameter')
  })
})
