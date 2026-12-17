import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { BotChannelConnectionView } from './BotChannelConnection.tsx'
import { BotChannelGuide } from './BotChannelGuide.tsx'

const base = { enabled: true, lastError: '', running: true } as const

describe('机器人渠道连接组件', () => {
  it('已连接：状态与测试按钮', async () => {
    const html = await renderHtml(
      <BotChannelConnectionView kind="feishu" status={{ ...base, status: 'connected' }} onTest={() => {}} />,
    )
    expect(html).toContain('已连接')
    expect(html).toContain('测试连接')
    expect(html).toContain('data-state="connected"')
  })

  it('出错：显示原因', async () => {
    const html = await renderHtml(
      <BotChannelConnectionView
        kind="wecom"
        status={{ ...base, status: 'error', lastError: '企业微信智能机器人的 BotID 或 Secret 不对' }}
        onTest={() => {}}
      />,
    )
    expect(html).toContain('出错')
    expect(html).toContain('BotID 或 Secret 不对')
  })

  it('连接中、没有实例在连接、未启用', async () => {
    expect(
      await renderHtml(
        <BotChannelConnectionView kind="dingtalk" status={{ ...base, status: 'pending' }} onTest={() => {}} />,
      ),
    ).toContain('连接中')
    const noWorker = await renderHtml(
      <BotChannelConnectionView
        kind="dingtalk"
        status={{ ...base, status: 'pending', running: false }}
        onTest={() => {}}
      />,
    )
    expect(noWorker).toContain('后台服务')
    const off = await renderHtml(<BotChannelConnectionView kind="dingtalk" status={undefined} onTest={() => {}} />)
    expect(off).toContain('未启用')
    expect(off).toMatch(/<button[^>]*disabled/)
  })

  it('测试结果：成功与失败', async () => {
    const ok = await renderHtml(
      <BotChannelConnectionView
        kind="feishu"
        status={{ ...base, status: 'connected' }}
        result={{ ok: true, status: 'connected', message: '连接成功。' }}
        onTest={() => {}}
      />,
    )
    expect(ok).toContain('连接成功')
    const bad = await renderHtml(
      <BotChannelConnectionView
        kind="feishu"
        status={{ ...base, status: 'error' }}
        result={{ ok: false, status: 'error', message: '飞书应用的 App ID 或 App Secret 不对' }}
        onTest={() => {}}
      />,
    )
    expect(bad).toContain('App ID 或 App Secret 不对')
  })

  it('测试失败时不重复显示同一个出错原因', async () => {
    const msg = '飞书应用的 App ID 或 App Secret 不对'
    const html = await renderHtml(
      <BotChannelConnectionView
        kind="feishu"
        status={{ ...base, status: 'error', lastError: msg }}
        result={{ ok: false, status: 'error', message: msg }}
        onTest={() => {}}
      />,
    )
    expect(html.split(msg).length - 1).toBe(1)
  })

  it('读不到状态（例如没有权限）：提示原因，不当成未启用', async () => {
    const html = await renderHtml(
      <BotChannelConnectionView
        kind="wecom"
        status={undefined}
        loadError="没有权限：需要平台管理员"
        onTest={() => {}}
      />,
    )
    expect(html).toContain('读取连接状态失败')
    expect(html).toContain('没有权限')
    expect(html).not.toContain('启用并保存渠道后会自动连接')
    expect(html).toMatch(/<button[^>]*disabled/)
  })

  it('读取中不显示成未启用', async () => {
    const html = await renderHtml(
      <BotChannelConnectionView kind="wecom" status={undefined} loading onTest={() => {}} />,
    )
    expect(html).toContain('正在读取')
    expect(html).not.toContain('未启用')
  })

  it('英文', async () => {
    const html = await renderHtml(
      <BotChannelConnectionView kind="feishu" status={{ ...base, status: 'connected' }} onTest={() => {}} />,
      'en-US',
    )
    expect(html).toContain('Connected')
    expect(html).toContain('Test connection')
  })

  it('设置指引：步骤与权限点；可用传入的步骤替换', async () => {
    const html = await renderHtml(<BotChannelGuide kind="feishu" />)
    expect(html).toContain('使用长连接接收事件')
    expect(html).toContain('im:message.group_at_msg:readonly')
    expect(html).toContain('发布')
    const custom = await renderHtml(<BotChannelGuide kind="wecom" steps={['第一步自定义']} />)
    expect(custom).toContain('第一步自定义')
    expect(custom).toContain('BotID')
  })
})
