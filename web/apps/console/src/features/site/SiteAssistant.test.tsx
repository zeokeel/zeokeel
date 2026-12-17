import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { createConsoleI18n } from '../../shared/i18n.ts'
import { renderHtml } from '../../shared/testing.tsx'
import { dataExamples } from './askData.ts'
import { SiteAssistantButton } from './SiteAssistant.tsx'
import { DataAssistantNotConfigured } from './SiteAssistantPanel.tsx'

// 应用站点的数据问答入口（第 12.3.5 节、第 14.10 节、ADR-056）。

function wrap(node: ReactNode, caps: string[]) {
  const qc = new QueryClient()
  qc.setQueryData(['capabilities', 'crm'], new Set(caps))
  return renderHtml(
    <QueryClientProvider client={qc}>
      <RendererProvider client={createApiClient({ transport: async () => new Response('{}') })}>
        {node}
      </RendererProvider>
    </QueryClientProvider>,
  )
}

describe('问数据入口', () => {
  it('正式版站点且可调用 <app>.assistant.chat 时显示按钮', async () => {
    const html = await wrap(<SiteAssistantButton app="crm" env="prod" />, ['crm.assistant.chat'])
    expect(html).toContain('data-action="ask-data"')
    expect(html).toContain('问数据')
    expect(html).toContain('aria-expanded="false"')
  })

  it('没有助手能力（未启用 AI）或测试版站点：不显示', async () => {
    expect(await wrap(<SiteAssistantButton app="crm" env="prod" />, ['crm.search'])).not.toContain('ask-data')
    expect(await wrap(<SiteAssistantButton app="crm" env="test" />, ['crm.assistant.chat'])).not.toContain('ask-data')
  })
})

describe('未配置模型', () => {
  it('提示联系平台管理员；平台管理员另有 "前往配置"', async () => {
    const html = await renderHtml(<DataAssistantNotConfigured />)
    expect(html).toContain('AI 助手尚未配置')
    expect(html).toContain('请联系平台管理员')
    expect(html).not.toContain('前往配置')
    expect(await renderHtml(<DataAssistantNotConfigured settingsHref="/admin/models" />)).toContain('前往配置')
  })
})

describe('dataExamples', () => {
  it('按本应用对象生成 3 个示例问题；没有对象时用 "记录"', async () => {
    const i18n = await createConsoleI18n('zh-CN')
    const t = i18n.t.bind(i18n)
    expect(dataExamples(t, ['合同', '客户'])).toEqual([
      '本月新增了多少合同？',
      '列出最近 5 条合同',
      '今年每个月新增的客户数量',
    ])
    expect(dataExamples(t, ['合同'])).toEqual(['本月新增了多少合同？', '列出最近 5 条合同', '今年每个月新增的合同数量'])
    expect(dataExamples(t, [])[0]).toBe('本月新增了多少记录？')
  })
})
