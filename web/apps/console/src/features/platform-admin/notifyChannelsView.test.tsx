import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { NotifyChannelsEditor } from './NotifyChannelsCard.tsx'
import { emptyChannel } from './notifyChannels.ts'

const noop = () => {}

describe('通知渠道编辑（第 15.1.2 节）', () => {
  it('列出渠道：类型、地址、通知类别；已保存的密钥显示为 *** 并提示沿用', async () => {
    const html = await renderHtml(
      <NotifyChannelsEditor
        drafts={[
          {
            ...emptyChannel(),
            name: '销售群',
            type: 'dingtalk',
            url: 'https://oapi.example.com/x',
            hasSecret: true,
            savedName: '销售群',
          },
          { ...emptyChannel(), name: '运维群', type: 'wecom', url: 'https://qyapi.example.com/y' },
        ]}
        errors={[]}
        onChange={noop}
      />,
    )
    expect(html).toContain('销售群')
    expect(html).toContain('https://oapi.example.com/x')
    expect(html).toContain('钉钉')
    expect(html).toContain('企业微信')
    expect(html).toContain('***')
    expect(html).toContain('留空沿用已保存的密钥')
    // 企业微信没有加签密钥：只有一个密钥输入框
    expect(html.match(/data-field="secret"/g)?.length).toBe(1)
    expect(html).toContain('data-action="add-channel"')
  })

  it('校验错误显示在对应字段；英文界面', async () => {
    const html = await renderHtml(
      <NotifyChannelsEditor
        drafts={[{ ...emptyChannel(), name: '', url: 'ftp://x' }]}
        errors={[
          { index: 0, field: 'name', reason: 'required' },
          { index: 0, field: 'url', reason: 'url' },
        ]}
        onChange={noop}
      />,
      'en-US',
    )
    expect(html).toContain('Name is required')
    expect(html).toContain('http(s)')
    expect(html).toContain('WeCom')
  })

  it('没有渠道时显示空状态：添加按钮在居中空状态块内，不单独落在左下角', async () => {
    const html = await renderHtml(<NotifyChannelsEditor drafts={[]} errors={[]} onChange={noop} />)
    expect(html).toContain('尚未配置通知渠道')
    // 空状态块（data-zk="empty"）里带添加渠道按钮；整页只有一个添加按钮
    expect(html).toMatch(/data-zk="empty"[\s\S]*?data-action="add-channel"/)
    expect((html.match(/data-action="add-channel"/g) ?? []).length).toBe(1)
  })
})
