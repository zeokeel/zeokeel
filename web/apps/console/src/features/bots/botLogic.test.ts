import type { BotChannel, BotChannelKindDef, BotEnterpriseApp, BotListItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  answerRate,
  botCredentialArgs,
  botCredentialSource,
  botKbNotice,
  channelAppChoices,
  channelReadiness,
  channelStatusTone,
  channelSummary,
  citationHref,
  draftValid,
  emptyDraft,
  wizardCreateInput,
} from './botLogic.ts'

const mp: BotChannelKindDef = {
  kind: 'mp',
  title: '微信服务号',
  summary: '',
  appKind: 'wechat_mp',
  fields: [
    { key: 'token', label: '令牌', secret: true, required: true },
    { key: 'aesKey', label: '消息加密密钥', secret: true },
  ],
  steps: ['a'],
  streaming: false,
}
const feishu: BotChannelKindDef = {
  kind: 'feishu',
  title: '飞书',
  summary: '',
  appKind: 'feishu',
  fields: [],
  steps: [],
  streaming: true,
}
const web: BotChannelKindDef = { kind: 'web', title: '网页', summary: '', fields: [], steps: [], streaming: true }

const apps: BotEnterpriseApp[] = [
  { kind: 'feishu', id: 'f1', name: '飞书（总部）', configured: true, enabled: true },
  { kind: 'feishu', id: 'f2', name: '飞书（停用）', configured: true, enabled: false },
  { kind: 'wechat_mp', name: '微信服务号', configured: false, enabled: false },
]

describe('企业机器人界面逻辑（第 23 章 5.7.5，ADR-394）', () => {
  it('绑定知识库的提示：没绑定不提示；内部机器人提示可见范围；面向外部再加一层提醒', () => {
    expect(botKbNotice('internal', 0)).toBe('none')
    expect(botKbNotice('internal', 2)).toBe('visible')
    expect(botKbNotice('external', 1)).toBe('external')
    expect(botKbNotice('external', 0)).toBe('none')
  })

  it('渠道状态配色', () => {
    expect(channelStatusTone('connected')).toBe('success')
    expect(channelStatusTone('pending')).toBe('processing')
    expect(channelStatusTone('error')).toBe('error')
    expect(channelStatusTone('off')).toBe('neutral')
  })

  it('渠道可选的企业应用：只列同类且已配置的；已停用的排在后面', () => {
    expect(channelAppChoices(feishu, apps).map((a) => a.id)).toEqual(['f1', 'f2'])
    expect(channelAppChoices(web, apps)).toEqual([])
  })

  it('渠道能否开启：缺企业应用、缺必填项时给出原因', () => {
    expect(channelReadiness(web, undefined, apps, {}, {})).toEqual({ ok: true })
    expect(channelReadiness(feishu, undefined, apps, {}, {})).toEqual({ ok: false, reason: 'chooseApp' })
    expect(channelReadiness(feishu, undefined, apps, {}, {}, 'f1')).toEqual({ ok: true })
    expect(channelReadiness(mp, undefined, apps, {}, {})).toEqual({ ok: false, reason: 'appMissing' })
    const configured = apps.map((a) => (a.kind === 'wechat_mp' ? { ...a, configured: true } : a))
    expect(channelReadiness(mp, undefined, configured, {}, {})).toEqual({
      ok: false,
      reason: 'fieldMissing',
      field: '令牌',
    })
    expect(channelReadiness(mp, undefined, configured, {}, { token: 't' })).toEqual({ ok: true })
    const saved = { secretsSet: ['token'] } as unknown as BotChannel
    expect(channelReadiness(mp, saved, configured, {}, {})).toEqual({ ok: true })
  })

  it('列表里的渠道摘要：已开启的渠道按状态计数', () => {
    const item = {
      channels: [
        { kind: 'web', enabled: true, status: 'connected' },
        { kind: 'feishu', enabled: true, status: 'error' },
        { kind: 'mp', enabled: false, status: 'off' },
      ],
    } as unknown as BotListItem
    expect(channelSummary(item)).toEqual({ enabled: ['web', 'feishu'], errors: 1 })
  })

  it('答复率：没有提问时为空', () => {
    expect(answerRate({ questions: 0, answered: 0 })).toBeUndefined()
    expect(answerRate({ questions: 4, answered: 3 })).toBe(75)
  })

  it('引用链接：优先用服务端给的站内链接，否则按页面路径拼', () => {
    expect(citationHref({ kbId: 'k', path: 'a/b', title: 'b', link: '/x' })).toBe('/x')
    expect(citationHref({ kbId: 'k', path: 'a b', title: 'b', link: '' })).toBe('/assistant/knowledge/k?page=a+b')
  })

  it('向导草稿：名称与没答上来时的回复必填；提交时去掉首尾空白，未选部门不发送', () => {
    const d = emptyDraft('没查到')
    expect(draftValid(d)).toBe(false)
    const filled = { ...d, name: ' 人事小助手 ', kbIds: ['k1'] }
    expect(draftValid(filled)).toBe(true)
    expect(draftValid({ ...filled, fallbackText: ' ' })).toBe(false)
    const input = wizardCreateInput(filled)
    expect(input).toMatchObject({ name: '人事小助手', kbIds: ['k1'], audience: 'internal', fallbackText: '没查到' })
    expect('departmentId' in input).toBe(false)
    expect(wizardCreateInput({ ...filled, departmentId: 'd1' }).departmentId).toBe('d1')
  })
})

describe('渠道里的应用凭据（用户追加 3，ADR-421）', () => {
  it('企业微信智能机器人：保存 BotID 与 Bot Secret（企业微信企业应用的 bot 项）', () => {
    expect(botCredentialArgs('wecom_bot', { id: ' bot-1 ', secret: ' s ' })).toEqual({
      kind: 'wecom',
      botId: 'bot-1',
      botSecret: 's',
    })
  })
  it('微信服务号：保存 AppID 与 AppSecret；Secret 留空表示不修改', () => {
    expect(botCredentialArgs('wechat_mp', { id: 'wx1', secret: '' })).toEqual({ kind: 'wechat_mp', appId: 'wx1' })
  })
  it('飞书、钉钉用登录方式里的应用凭据：说明来源，没配置时去登录方式', () => {
    expect(botCredentialSource('feishu')).toBe('login')
    expect(botCredentialSource('dingtalk')).toBe('login')
    expect(botCredentialSource('wecom_bot')).toBe('channel')
    expect(botCredentialSource('wechat_mp')).toBe('channel')
  })
})
