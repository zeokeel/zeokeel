import type { WechatAdminView, WechatView } from '@zeokeel/api-client'
import { App } from 'antd'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { WechatChannelView } from '../platform-admin/WechatChannelCard.tsx'
import { WechatPanelView, WechatScanView } from './WechatSection.tsx'

const noop = () => {}
const view = (v: WechatView) => (
  <App>
    <WechatPanelView view={v} busy={false} onBind={noop} onUnbind={noop} onNotify={noop} />
  </App>
)

describe('助理设置 "在微信里使用助理"（ADR-306）', () => {
  it('管理员未开启且未绑定：仍显示入口，说明需要管理员开启，不给绑定按钮', async () => {
    const html = await renderHtml(view({ available: false }))
    expect(html).toContain('assistant-settings-wechat')
    expect(html).toContain('在微信里使用助理')
    expect(html).toContain('管理员还没有开启微信助理')
    expect(html).not.toContain('data-action="assistant-wechat-bind"')
    expect(html).not.toContain('data-action="assistant-wechat-unbind"')
  })

  it('未绑定：说明 + 确认规则 + 绑定按钮；二维码过期提示', async () => {
    const html = await renderHtml(
      view({ available: true, binding: { status: 'none', notify: true, problem: 'qr_expired' } }),
    )
    expect(html).toContain('在微信里使用助理')
    // 第七轮起微信里可以直接回复"同意"完成确认（第 23.5.5 节），不能再说"微信里不能批准"（r7 走查）
    expect(html).toContain('直接回复')
    expect(html).not.toContain('不能直接批准')
    expect(html).toContain('data-action="assistant-wechat-bind"')
    expect(html).toContain('上次的二维码已过期')
    expect(html).not.toContain('事情办完时')
    // 说明与确认规则不重复说两遍 "需要你确认的事…发到微信"（r8 复走查）
    expect(html.match(/需要你确认的事/g)?.length ?? 0).toBeLessThanOrEqual(1)
  })

  it('已绑定：绑定时间、提醒开关、解除绑定；提醒发不出去时给出做法', async () => {
    const html = await renderHtml(
      view({
        available: true,
        binding: { status: 'active', notify: true, boundAt: '2026-12-15T01:00:00Z', problem: 'need_message' },
      }),
    )
    expect(html).toContain('已绑定微信')
    expect(html).toContain('在微信里提醒我')
    expect(html).toContain('data-action="assistant-wechat-notify"')
    expect(html).toContain('data-action="assistant-wechat-unbind"')
    expect(html).toContain('请先在微信里给助理发一条消息')
    expect(html).not.toContain('assistant-wechat-bind"')
    // 微信只推三类（ADR-429）：开关说明写清推什么、网页上发起的对话不推
    expect(html).toContain('需要你确认的事和定时任务的结果')
    expect(html).toContain('在网页或手机上发起的对话不会发到微信')
    expect(html).not.toContain('任务完成时')
  })

  it('失效：提示并可重新绑定；管理员关闭后已绑定的人看到暂停说明并可解除', async () => {
    const expired = await renderHtml(
      view({ available: true, binding: { status: 'expired', notify: true, problem: 'session_expired' } }),
    )
    expect(expired).toContain('微信连接已失效')
    expect(expired).toContain('重新绑定')
    const paused = await renderHtml(view({ available: false, binding: { status: 'active', notify: true } }))
    expect(paused).toContain('管理员已暂停微信助理')
    expect(paused).toContain('data-action="assistant-wechat-unbind"')
  })

  it('扫码弹窗：二维码 + 进度文案', async () => {
    const wait = await renderHtml(
      <WechatScanView
        binding={{ status: 'pending', notify: true, qrUrl: 'https://liteapp.weixin.qq.com/q/1', qrState: 'wait' }}
      />,
    )
    expect(wait).toContain('用微信扫一扫')
    expect(wait).toContain('data-zk="assistant-wechat-qr"')
    const scanned = await renderHtml(
      <WechatScanView binding={{ status: 'pending', notify: true, qrUrl: 'x', qrState: 'scaned' }} />,
    )
    expect(scanned).toContain('已扫码，请在手机上确认')
  })
})

describe('管理员 "微信 ClawBot" 卡片（ADR-306）', () => {
  it('开关、绑定人数、出网前提、接口地址', async () => {
    const data: WechatAdminView = {
      enabled: true,
      baseUrl: '',
      defaultBaseUrl: 'https://ilinkai.weixin.qq.com',
      available: true,
      counts: { active: 12, pending: 1, problem: 2 },
    }
    const html = await renderHtml(
      <App>
        <WechatChannelView data={data} busy={false} onToggle={noop} onSaveBaseUrl={noop} />
      </App>,
    )
    expect(html).toContain('微信 ClawBot')
    expect(html).toContain('连接器')
    expect(html).not.toContain('一律回到平台确认')
    expect(html).toContain('data-action="wechat-channel-toggle"')
    expect(html).toContain('已绑定')
    expect(html).toContain('12')
    expect(html).toContain('连接异常')
    expect(html).toContain('ilinkai.weixin.qq.com')
    expect(html).toContain('高级：接口地址')
  })
})
