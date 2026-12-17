import { createApiClient } from '@zeokeel/api-client'
import { RendererProvider } from '@zeokeel/renderer'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { AnswerCard } from '../assistant/AssistantAnswerCard.tsx'
import { ConnectorStepNoticeList } from './ConnectorThreadCards.tsx'
import { OrgDisabledPanel } from './ConnectorViews.tsx'

// 对话里的连接器卡片（第 23.5.3 节，ADR-404）：员工侧不出现技术词。
const never = createApiClient({ transport: () => new Promise<Response>(() => {}) })
const withClient = (n: ReactNode) => <RendererProvider client={never}>{n}</RendererProvider>
const TECH = /token|OAuth|scope|CLI|MCP|connector_|platform\./i

const connectQ = (kind = 'connector_connect') => ({
  id: 'connect_dingtalk',
  text: '助理要用你的钉钉，需要你先授权一次。',
  kind,
  connector: 'dingtalk',
  connectorTitle: '钉钉',
  options: ['已连接，继续', '这次不用'],
})

describe('需要连接 / 重新授权卡片', () => {
  it('需要连接：标题、说明、授权与这次不用两个按钮', async () => {
    const html = await renderHtml(withClient(<AnswerCard taskId="t1" questions={[connectQ()]} />))
    expect(html).toContain('data-zk="connector-connect-card"')
    expect(html).toContain('data-reauth="false"')
    expect(html).toContain('需要连接钉钉')
    expect(html).toContain('授权后助理会自动继续')
    expect(html).toContain('授权钉钉')
    expect(html).toContain('data-action="connector-connect-skip"')
    expect(html).toContain('这次不用')
    expect(html.replace(/data-[a-z-]+="[^"]*"/g, '')).not.toMatch(TECH)
  })

  it('授权过期：重新授权', async () => {
    const html = await renderHtml(withClient(<AnswerCard taskId="t1" questions={[connectQ('connector_reauth')]} />))
    expect(html).toContain('data-reauth="true"')
    expect(html).toContain('钉钉的授权已过期')
    expect(html).toContain('重新授权')
  })

  it('已处理：折叠为一行状态', async () => {
    const done = await renderHtml(
      withClient(<AnswerCard taskId="t1" questions={[connectQ()]} answered answerSummary="已连接，继续" />),
    )
    expect(done).toContain('data-choice="connected"')
    expect(done).toContain('已连接钉钉，助理继续中')
    expect(done).not.toContain('data-action="connector-connect-authorize"')
    const skipped = await renderHtml(
      withClient(<AnswerCard taskId="t1" questions={[connectQ()]} answered answerSummary="这次不用" />),
    )
    expect(skipped).toContain('data-choice="skipped"')
  })

  it('英文', async () => {
    const html = await renderHtml(withClient(<AnswerCard taskId="t1" questions={[connectQ()]} />), 'en-US')
    expect(html).toContain('Authorize 钉钉')
    expect(html).toContain('Not this time')
  })
})

describe('步骤提示', () => {
  it('公司没开通：只有说明，没有按钮；你关掉了：去打开', async () => {
    const html = await renderHtml(
      <ConnectorStepNoticeList
        steps={[
          { connector: { name: 'dingtalk', title: '钉钉', status: 'not_enabled' } },
          { connector: { name: 'lark', title: '飞书', status: 'off' } },
          {
            reauth: {
              kind: 'mcp',
              connectionId: 'c1',
              connection: '我的笔记',
              url: '/me/mcp-connections?reauthorize=c1',
            },
          },
        ]}
      />,
    )
    expect(html).toContain('公司还没有开通钉钉，需要管理员开通后助理才能使用')
    expect(html).toContain('你关掉了飞书连接器')
    expect(html).toContain('href="/me/connectors"')
    expect(html).toContain('我的笔记的授权已过期')
    expect(html).toContain('href="/me/mcp-connections?reauthorize=c1"')
    expect(html).not.toContain('<button')
    expect(html.replace(/data-[a-z-]+="[^"]*"/g, '').replace(/href="[^"]*"/g, '')).not.toMatch(TECH)
  })

  it('没有需要提示的连接时不渲染', async () => {
    const html = await renderHtml(
      <ConnectorStepNoticeList steps={[{ connector: { name: 'lark', title: '飞书', status: 'available' } }]} />,
    )
    expect(html).toBe('')
  })
})

describe('公司还没有开通（授权弹窗）', () => {
  it('通知管理员按钮；已通知后变为状态', async () => {
    const html = await renderHtml(<OrgDisabledPanel title="钉钉" notice="idle" onNotify={() => {}} />)
    expect(html).toContain('data-status="org_disabled"')
    expect(html).toContain('公司还没有开通钉钉')
    expect(html).toContain('你自己完成不了')
    expect(html).toContain('通知管理员')
    expect(html).not.toMatch(TECH)
    const sent = await renderHtml(<OrgDisabledPanel title="钉钉" notice="sent" onNotify={() => {}} />)
    expect(sent).toContain('已通知管理员')
    expect(sent).not.toContain('data-action="connector-notify-admin"')
    const before = await renderHtml(<OrgDisabledPanel title="钉钉" notice="before" onNotify={() => {}} />)
    expect(before).toContain('已经通知过管理员了')
  })
})
