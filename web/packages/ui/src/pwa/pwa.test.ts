import { beforeEach, describe, expect, it, vi } from 'vitest'
import { capturePwa, pwaState, requestInstall, resetPwa, setPwa, subscribePwa } from './pwa.ts'

/** 浏览器的 beforeinstallprompt：prompt() 之后 userChoice 给出用户的选择。 */
function promptEvent(outcome: 'accepted' | 'dismissed') {
  const e = new Event('beforeinstallprompt', { cancelable: true }) as Event & {
    prompt: () => Promise<void>
    userChoice: Promise<{ outcome: string }>
  }
  e.prompt = vi.fn(async () => {})
  e.userChoice = Promise.resolve({ outcome })
  return e
}

beforeEach(() => resetPwa())

describe('入口里的安装状态（只含必须随首屏的部分，第 12.14 节）', () => {
  it('初始为空：没有安装入口、没有提示', () => {
    expect(pwaState()).toEqual({ install: null, guide: false, update: false })
  })

  it('Chromium 发出 beforeinstallprompt 后出现安装入口，且拦下浏览器自带的小横幅', () => {
    const target = new EventTarget()
    capturePwa(target)
    const ev = promptEvent('accepted')
    target.dispatchEvent(ev)
    expect(ev.defaultPrevented).toBe(true)
    expect(pwaState().install).toBe('prompt')
  })

  it('requestInstall：调起浏览器对话框；无论接受还是取消，入口都先消失（同一事件只能用一次，浏览器会再发）', async () => {
    const target = new EventTarget()
    capturePwa(target)
    const accepted = promptEvent('accepted')
    target.dispatchEvent(accepted)
    await expect(requestInstall()).resolves.toBe(true)
    expect(accepted.prompt).toHaveBeenCalledOnce()
    expect(pwaState().install).toBeNull()

    target.dispatchEvent(promptEvent('dismissed'))
    await expect(requestInstall()).resolves.toBe(false)
    expect(pwaState().install).toBeNull()
    target.dispatchEvent(promptEvent('accepted'))
    expect(pwaState().install).toBe('prompt')
  })

  it('requestInstall：没有浏览器接口但有手工步骤（iOS / Mac Safari）时打开步骤说明', async () => {
    setPwa({ install: 'ios' })
    await requestInstall()
    expect(pwaState().guide).toBe(true)
  })

  it('setPwa 通知订阅者，取消订阅后不再通知；没有变化时状态保持同一引用', () => {
    const fn = vi.fn()
    const off = subscribePwa(fn)
    const before = pwaState()
    expect(pwaState()).toBe(before)
    setPwa({ update: true })
    expect(fn).toHaveBeenCalledOnce()
    off()
    setPwa({ guide: true })
    expect(fn).toHaveBeenCalledOnce()
    expect(pwaState()).toEqual({ install: null, guide: true, update: true })
  })
})
