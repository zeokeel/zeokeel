import { errorFromResponse } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { ErrorView, Page } from './Page.tsx'

describe('ErrorView（统一错误显示，ADR-041）', () => {
  it('平台缺陷：统一文案与编号，不显示能力 ID，不提供重试', async () => {
    const e = errorFromResponse(
      404,
      {
        code: 'not_found',
        message: '能力 crm.role.list 不存在',
        retryable: false,
        details: { reason: 'capability_not_found' },
      },
      'req-8',
    )
    const html = await renderHtml(<ErrorView error={e} onRetry={() => {}} />)
    expect(html).toContain('平台内部错误，已记录，编号 req-8')
    expect(html).not.toContain('crm.role.list')
    expect(html).not.toContain('重试')
  })
  it('可重试的错误显示消息与重试', async () => {
    const e = errorFromResponse(503, { code: 'unavailable', message: '应用迁移中', retryable: true })
    const html = await renderHtml(<ErrorView error={e} onRetry={() => {}} />)
    expect(html).toContain('应用迁移中')
    expect(html).toContain('重试')
  })
})

describe('Page（页面框架）', () => {
  it('内容区是页面唯一的 <main> 地标', async () => {
    const html = await renderHtml(
      <Page title="客户">
        <p>内容</p>
      </Page>,
    )
    expect(html.match(/<main\b/g)).toHaveLength(1)
    expect(html).toMatch(/<main[^>]*class="m-body"/)
  })
})
