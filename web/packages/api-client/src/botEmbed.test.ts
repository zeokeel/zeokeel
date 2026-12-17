import { describe, expect, it } from 'vitest'
import { botEmbedIframe, botEmbedLink, getBotEmbed, getBotMp, resetBotEmbedKey } from './botEmbed.ts'
import type { createApiClient } from './client.ts'

function fakeClient(result: unknown = {}) {
  const calls: { cap: string; args: unknown }[] = []
  const client = {
    async call(cap: string, args?: unknown) {
      calls.push({ cap, args })
      return result
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

describe('网页嵌入与服务号 api-client（第 23.6.3.2 节，ADR-409～411）', () => {
  it('读取、重置访问密钥与服务号回调信息', async () => {
    const { client, calls } = fakeClient({})
    await getBotEmbed(client, 'b1')
    await resetBotEmbedKey(client, 'b1', { idempotencyKey: 'k' })
    await getBotMp(client, 'b1')
    expect(calls).toEqual([
      { cap: 'platform.bot.embed.get', args: { botId: 'b1' } },
      { cap: 'platform.bot.embed.reset', args: { botId: 'b1' } },
      { cap: 'platform.bot.mp.get', args: { botId: 'b1' } },
    ])
  })

  it('嵌入链接：有对外地址用它，没有时用当前站点补全；还没有密钥时为空', () => {
    expect(botEmbedLink({ url: 'https://ai.example.com/bot/web/k', path: '/bot/web/k' }, 'http://localhost:5173')).toBe(
      'https://ai.example.com/bot/web/k',
    )
    expect(botEmbedLink({ url: '', path: '/bot/web/k' }, 'http://localhost:5173/')).toBe(
      'http://localhost:5173/bot/web/k',
    )
    expect(botEmbedLink({ url: '', path: '' }, 'http://x')).toBe('')
  })

  it('iframe 代码：转义标题与地址', () => {
    expect(botEmbedIframe('https://a/bot/web/k?x=1&y=2', '人事"小助手"<')).toBe(
      '<iframe src="https://a/bot/web/k?x=1&amp;y=2" title="人事&quot;小助手&quot;&lt;" style="width:100%;height:600px;border:0;border-radius:12px" allow="clipboard-write"></iframe>',
    )
  })
})
