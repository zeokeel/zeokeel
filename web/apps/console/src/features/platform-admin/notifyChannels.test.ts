import { describe, expect, it } from 'vitest'
import {
  type ChannelDraft,
  channelDrafts,
  channelsValue,
  emptyChannel,
  supportsSecret,
  validateChannels,
} from './notifyChannels.ts'

const draft = (o: Partial<ChannelDraft>): ChannelDraft => ({ ...emptyChannel(), ...o })

describe('通知渠道设置 notify.channels（第 15.1.2 节）', () => {
  it('channelDrafts：读取已保存的渠道；密钥显示为 *** 时标记为已保存', () => {
    expect(
      channelDrafts([
        { name: '销售群', type: 'dingtalk', url: 'https://oapi.example.com/x', secret: '***', kinds: ['approval'] },
        { name: '运维群', type: 'wecom', url: 'https://qyapi.example.com/y' },
      ]),
    ).toEqual([
      {
        name: '销售群',
        type: 'dingtalk',
        url: 'https://oapi.example.com/x',
        secret: '',
        hasSecret: true,
        savedName: '销售群',
        kinds: ['approval'],
      },
      {
        name: '运维群',
        type: 'wecom',
        url: 'https://qyapi.example.com/y',
        secret: '',
        hasSecret: false,
        savedName: '运维群',
        kinds: [],
      },
    ])
    expect(channelDrafts(undefined)).toEqual([])
    expect(channelDrafts('bad')).toEqual([])
  })

  it('channelsValue：新密钥原样提交；未修改时传 *** 沿用；企业微信不带密钥；kinds 为空时省略', () => {
    expect(
      channelsValue([
        draft({
          name: 'a',
          type: 'dingtalk',
          url: 'https://x',
          secret: 'NEW',
          hasSecret: true,
          savedName: 'a',
          kinds: ['system'],
        }),
        draft({ name: 'b', type: 'feishu', url: 'https://y', hasSecret: true, savedName: 'b' }),
        draft({ name: 'c', type: 'feishu', url: 'https://z' }),
        draft({ name: 'd', type: 'wecom', url: 'https://w', secret: 'ignored', hasSecret: true, savedName: 'd' }),
      ]),
    ).toEqual([
      { name: 'a', type: 'dingtalk', url: 'https://x', secret: 'NEW', kinds: ['system'] },
      { name: 'b', type: 'feishu', url: 'https://y', secret: '***' },
      { name: 'c', type: 'feishu', url: 'https://z' },
      { name: 'd', type: 'wecom', url: 'https://w' },
    ])
  })

  it('改名后的渠道不能沿用旧密钥（后端按名称匹配）：hasSecret 只在名称与保存时相同时有效', () => {
    const [d] = channelDrafts([{ name: 'a', type: 'dingtalk', url: 'https://x', secret: '***' }])
    expect(channelsValue([{ ...(d as ChannelDraft), name: 'b' }])).toEqual([
      { name: 'b', type: 'dingtalk', url: 'https://x' },
    ])
  })

  it('validateChannels：名称必填、≤ 64 字符、不重复；URL 为 http(s) 绝对地址', () => {
    expect(validateChannels([draft({ name: 'a', url: 'https://x.example.com' })])).toEqual([])
    expect(
      validateChannels([
        draft({ name: '', url: 'https://x' }),
        draft({ name: 'x'.repeat(65), url: 'https://x' }),
        draft({ name: 'dup', url: 'ftp://x' }),
        draft({ name: 'dup', url: 'not a url' }),
      ]),
    ).toEqual([
      { index: 0, field: 'name', reason: 'required' },
      { index: 1, field: 'name', reason: 'tooLong' },
      { index: 2, field: 'url', reason: 'url' },
      { index: 3, field: 'name', reason: 'duplicate' },
      { index: 3, field: 'url', reason: 'url' },
    ])
  })

  it('supportsSecret：只有钉钉、飞书有加签密钥', () => {
    expect(supportsSecret('wecom')).toBe(false)
    expect(supportsSecret('dingtalk')).toBe(true)
    expect(supportsSecret('feishu')).toBe(true)
  })
})
