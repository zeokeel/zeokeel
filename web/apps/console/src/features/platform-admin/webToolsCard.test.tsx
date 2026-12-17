import type { AssistantWebSettings } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { WebToolsView, type WebToolsViewProps } from './WebToolsCard.tsx'
import { formFromWebSettings } from './webTools.ts'

const view: AssistantWebSettings = {
  search: { enabled: true, provider: 'bing', count: 5, timeoutSec: 10, apiKeySet: true, ready: true },
  fetch: { enabled: true, timeoutSec: 20, maxBytes: 5 * 1024 * 1024 },
  defaultEndpoints: { bing: 'https://api.bing.microsoft.com/v7.0/search' },
}

function props(p: Partial<WebToolsViewProps> = {}): WebToolsViewProps {
  return {
    data: view,
    form: formFromWebSettings(view),
    errors: {},
    dirty: false,
    busy: false,
    testing: false,
    testQuery: '',
    onChange: () => {},
    onTestQuery: () => {},
    onTest: () => {},
    onSave: () => {},
    ...p,
  }
}

describe('"联网搜索与网页读取" 卡片', () => {
  it('业务化文案；API Key 不回显，只显示已设置；网页读取说明不限地址', async () => {
    const html = await renderHtml(<WebToolsView {...props()} />)
    expect(html).toContain('联网搜索与网页读取')
    expect(html).toContain('Bing 搜索')
    expect(html).toContain('已设置（留空保持不变）')
    expect(html).toContain('搜索可用')
    expect(html).toContain('包括内网系统')
    expect(html).toContain('https://api.bing.microsoft.com/v7.0/search')
    expect(html).not.toContain('agent.web_search')
  })

  it('自定义接口显示模板与字段映射；错误就地提示', async () => {
    const f = { ...formFromWebSettings(view), provider: 'custom' as const }
    const html = await renderHtml(<WebToolsView {...props({ form: f, errors: { custom: 'required' } })} />)
    expect(html).toContain('URL 模板')
    expect(html).toContain('结果数组路径')
    expect(html).toContain('请填写 URL 模板、结果数组路径、标题字段与链接字段')
  })

  it('测试结果：成功列出链接；失败给出原因', async () => {
    const ok = await renderHtml(
      <WebToolsView {...props({ testResult: { results: [{ title: '新闻一', url: 'https://n.example/1' }] } })} />,
    )
    expect(ok).toContain('搜索成功，前 1 条结果')
    expect(ok).toContain('href="https://n.example/1"')
    const bad = await renderHtml(
      <WebToolsView {...props({ testResult: { error: '搜索服务拒绝了请求（HTTP 401）' } })} />,
    )
    expect(bad).toContain('搜索失败：搜索服务拒绝了请求（HTTP 401）')
  })
})
