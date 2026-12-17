import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { BotEmbedPanelView } from './BotEmbedPanel.tsx'
import { BotMpPanelView } from './BotMpPanel.tsx'

const info = {
  botId: 'b1',
  channelId: 'c1',
  enabled: true,
  botEnabled: true,
  key: 'k'.repeat(32),
  path: `/bot/web/${'k'.repeat(32)}`,
  url: `https://ai.example.com/bot/web/${'k'.repeat(32)}`,
  iframe: '',
}

describe('网页嵌入面板', () => {
  it('启用后：链接、嵌入代码、复制、预览、重置', async () => {
    const html = await renderHtml(
      <BotEmbedPanelView
        botName="人事小助手"
        info={info}
        origin="http://localhost"
        onReset={() => {}}
        onPreview={() => {}}
      />,
    )
    expect(html).toContain(info.url)
    expect(html).toContain('&lt;iframe src=&quot;https://ai.example.com/bot/web/')
    expect(html).toContain('title=&quot;人事小助手&quot;')
    expect(html).toContain('复制链接')
    expect(html).toContain('复制代码')
    expect(html).toContain('预览')
    expect(html).toContain('重置访问密钥')
    expect(html).toContain('不需要登录')
  })

  it('还没有密钥：提示启用后生成，不显示链接', async () => {
    const html = await renderHtml(
      <BotEmbedPanelView
        botName="人事小助手"
        info={{ ...info, enabled: false, key: '', path: '', url: '' }}
        origin="http://localhost"
        onReset={() => {}}
        onPreview={() => {}}
      />,
    )
    expect(html).toContain('启用并保存后')
    expect(html).not.toContain('复制链接')
  })

  it('没有对外地址：用当前站点补全；渠道或机器人停用时提醒访客会看到什么', async () => {
    const html = await renderHtml(
      <BotEmbedPanelView
        botName="人事小助手"
        info={{ ...info, url: '', enabled: false, botEnabled: false }}
        origin="http://10.0.0.5:8080"
        onReset={() => {}}
        onPreview={() => {}}
      />,
    )
    expect(html).toContain(`http://10.0.0.5:8080/bot/web/${'k'.repeat(32)}`)
    expect(html).toContain('暂时停用')
  })
})

describe('服务号面板', () => {
  const mp = { botId: 'b1', callbackUrl: 'https://ai.example.com/bot/mp/b1', callbackPath: '/bot/mp/b1', problem: '' }

  it('始终提示需要公网可访问的地址，并给出服务器地址与填写说明', async () => {
    const html = await renderHtml(
      <BotMpPanelView info={mp} channel={{ enabled: true, status: 'pending', lastError: '' }} />,
    )
    expect(html).toContain('需要公网可访问的地址')
    expect(html).toContain('https://ai.example.com/bot/mp/b1')
    expect(html).toContain('复制')
    expect(html).toContain('Token')
    expect(html).toContain('EncodingAESKey')
    expect(html).toContain('IP 白名单')
    expect(html).toContain('等待微信验证')
  })

  it('没有公网：未连通并说明原因', async () => {
    const html = await renderHtml(
      <BotMpPanelView
        info={{ ...mp, problem: '平台的对外访问地址 10.0.0.5 是内网地址' }}
        channel={{ enabled: true, status: 'pending', lastError: '' }}
      />,
    )
    expect(html).toContain('未连通')
    expect(html).toContain('是内网地址')
    expect(html).toContain('data-state="unreachable"')
  })

  it('已连通、出错', async () => {
    expect(
      await renderHtml(<BotMpPanelView info={mp} channel={{ enabled: true, status: 'connected', lastError: '' }} />),
    ).toContain('已连通')
    const err = await renderHtml(
      <BotMpPanelView
        info={mp}
        channel={{ enabled: true, status: 'error', lastError: '服务号没有客服消息接口权限' }}
      />,
    )
    expect(err).toContain('出错')
    expect(err).toContain('没有客服消息接口权限')
  })

  it('读取失败时显示原因', async () => {
    const html = await renderHtml(<BotMpPanelView channel={undefined} loadError="没有权限" />)
    expect(html).toContain('读取服务号信息失败')
  })
})
