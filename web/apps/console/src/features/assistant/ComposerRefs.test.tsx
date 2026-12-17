import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { RefChips, RefPicker } from './ComposerRefs.tsx'

const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })

function wrap(node: ReactNode) {
  return (
    <QueryClientProvider client={new QueryClient()}>
      <RendererProvider client={never}>{node}</RendererProvider>
    </QueryClientProvider>
  )
}

describe('输入框引用组件（ADR-346）', () => {
  it('标签：显示类别与名称，每个都能移除；没有引用时不渲染', async () => {
    const html = await renderHtml(
      wrap(
        <RefChips
          refs={[
            { type: 'app', app: 'crm', label: '客户关系管理' },
            { type: 'record', app: 'crm', object: 'customer', id: 'r1', label: '张三' },
          ]}
          onRemove={() => {}}
        />,
      ),
    )
    expect(html).toContain('data-zk="assistant-ref-chips"')
    expect(html).toContain('客户关系管理')
    expect(html).toContain('张三')
    expect(html.match(/data-action="assistant-ref-remove"/g)).toHaveLength(2)
    expect(html).toContain('移除 张三')
    expect(await renderHtml(wrap(<RefChips refs={[]} onRemove={() => {}} />))).not.toContain('assistant-ref-chips')
  })

  it('/ 弹层：列出常用指令（业务文字）与键盘提示，第一项高亮', async () => {
    const html = await renderHtml(
      wrap(<RefPicker trigger={{ char: '/', at: 0, query: '' }} apps={[]} onPick={() => {}} onClose={() => {}} />),
    )
    expect(html).toContain('data-zk="assistant-ref-picker"')
    expect(html).toContain('总结这段对话')
    expect(html).toContain('常用指令')
    expect(html).toContain('回车确认')
    expect(html).toContain('aria-selected="true"')
    expect(html.replace(/<[^>]*>/g, ' ')).not.toMatch(/summary|skill/)
  })

  it('@ 弹层：只输入一个字时提示再输入可搜索记录', async () => {
    const html = await renderHtml(
      wrap(<RefPicker trigger={{ char: '@', at: 0, query: '' }} apps={[]} onPick={() => {}} onClose={() => {}} />),
    )
    expect(html).toContain('再输入两个字可以搜索记录')
  })
})
