import { describe, expect, it } from 'vitest'
import type { AppUse, EnterpriseApp } from '../../shared/connectors.ts'
import { alsoUses, imLoginApps, loginOn, otherUses, passwordOffAction, passwordState } from './loginMethods.ts'

const use = (key: AppUse['key'], state: AppUse['state'] = 'off'): AppUse => ({ key, label: key, state, detail: '' })
const app = (kind: EnterpriseApp['kind'], o: Partial<EnterpriseApp> = {}): EnterpriseApp => ({
  kind,
  title: kind,
  configured: true,
  appId: 'x',
  hasSecret: true,
  idpId: `idp-${kind}`,
  uses: [use('login'), use('directory'), use('notify'), use('connector'), use('bot', 'na')],
  ...o,
})

describe('登录方式页：飞书、钉钉、企业微信三行（用户追加 3）', () => {
  it('按 飞书、钉钉、企业微信 排列；公众号不在登录方式里（它的凭据在企业机器人渠道里填）', () => {
    const got = imLoginApps([app('wecom'), app('wechat_mp'), app('feishu'), app('dingtalk')])
    expect(got.map((a) => a.kind)).toEqual(['feishu', 'dingtalk', 'wecom'])
  })
  it('登录开关取 login 用途的状态', () => {
    expect(loginOn(app('feishu', { uses: [use('login', 'on')] }))).toBe(true)
    expect(loginOn(app('feishu'))).toBe(false)
  })
  it('"这份凭据还用于" 只有通讯录同步与消息通知两个开关', () => {
    expect(alsoUses(app('feishu')).map((u) => u.key)).toEqual(['directory', 'notify'])
  })
  it('员工连接器、企业机器人只显示使用情况（不适用的不显示）', () => {
    expect(otherUses(app('feishu')).map((u) => u.key)).toEqual(['connector'])
  })
})

describe('账号密码一行', () => {
  it('开启时显示有密码的账号数；关闭时说明登录页不显示账号密码', () => {
    expect(passwordState({ on: true, accounts: 3 })).toEqual({ on: true, detail: 'loginMethods.password.onDetail' })
    expect(passwordState({ on: false, accounts: 3 })).toEqual({ on: false, detail: 'loginMethods.password.offDetail' })
    expect(passwordState(undefined)).toEqual({ on: true, detail: 'loginMethods.password.onDetail' })
  })
})

describe('关闭账号密码（r8 复走查）', () => {
  it('它是最后一个可用的登录方式时直接说明不能关闭，不先问 "确定关闭吗"', () => {
    expect(passwordOffAction({ on: true, accounts: 2, canTurnOff: false })).toBe('blocked')
  })
  it('还有其他登录方式时照常二次确认', () => {
    expect(passwordOffAction({ on: true, accounts: 2, canTurnOff: true })).toBe('confirm')
  })
  it('旧版本服务端没有返回 canTurnOff 时照常确认，由服务端兜底拦住', () => {
    expect(passwordOffAction({ on: true, accounts: 2 })).toBe('confirm')
    expect(passwordOffAction(undefined)).toBe('confirm')
    // 没有设了本地密码的平台管理员：单独说明先给管理员设密码（ADR-551）
    expect(passwordOffAction({ on: true, accounts: 2, adminAccounts: 0, canTurnOff: false })).toBe('noAdmin')
    expect(passwordOffAction({ on: true, accounts: 2, adminAccounts: 1, canTurnOff: false })).toBe('blocked')
  })
})
