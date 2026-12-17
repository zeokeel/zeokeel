import { useApiClient } from '@zeokeel/renderer'
import { useCallback, useEffect, useReducer, useRef } from 'react'
import { idem } from '../../shared/useAction.ts'
import {
  type AuthFlow,
  type AuthStatus,
  authPending,
  authReducer,
  initialAuth,
  isAuthMessage,
  popupFeatures,
} from './mcpAuth.ts'
import type { PersonalMcpServer } from './myMcp.ts'

const WINDOW_NAME = 'zk-mcp-auth'
const POLL_MS = 2000
const WATCH_MS = 1000

/**
 * 自定义连接的登录授权窗口（ADR-379）：打开对方授权页（被拦截时给出链接），
 * 每 2 秒查一次进度、收到回调页的消息时立即查；窗口被关掉而仍在等待时进入 "还没有完成授权"。
 */
export function useMcpAuthWindow(onDone?: (c: PersonalMcpServer | undefined) => void) {
  const client = useApiClient()
  const [state, dispatch] = useReducer(authReducer, initialAuth)
  const win = useRef<Window | null>(null)
  const done = useRef(onDone)
  done.current = onDone

  /** 在点击事件里同步打开一个空白窗口（请求返回后再填入授权地址，避免被浏览器拦截）。 */
  const preopen = useCallback((): Window | null => {
    try {
      return window.open('about:blank', WINDOW_NAME, popupFeatures())
    } catch {
      return null
    }
  }, [])

  /** 打开授权页：给出预先打开的窗口时在其中导航，否则新开窗口；打不开时进入 blocked。 */
  const begin = useCallback((flow: AuthFlow, pre?: Window | null) => {
    let w: Window | null = null
    if (pre && !pre.closed) {
      try {
        pre.location.href = flow.authorizeUrl
        w = pre
      } catch {
        w = null
      }
    } else {
      try {
        w = window.open(flow.authorizeUrl, WINDOW_NAME, popupFeatures())
      } catch {
        w = null
      }
    }
    win.current = w
    dispatch({ type: 'opened', flow, popup: w !== null })
  }, [])

  const { phase, flowId } = state
  useEffect(() => {
    if (!flowId || !authPending(phase)) return
    let stopped = false
    const check = async (): Promise<AuthStatus | undefined> => {
      try {
        const st = await client.call<AuthStatus>('platform.federation.mine.auth.status', { flowId })
        if (!stopped) dispatch({ type: 'status', status: st })
        return st
      } catch {
        return undefined // 网络抖动：下一次轮询再查
      }
    }
    const poll = window.setInterval(() => void check(), POLL_MS)
    const watch = window.setInterval(() => {
      if (phase !== 'waiting' || !win.current?.closed) return
      win.current = null
      void check().then((st) => {
        if (!stopped && st?.status === 'waiting') dispatch({ type: 'closed' })
      })
    }, WATCH_MS)
    const onMessage = (e: MessageEvent) => {
      if (e.origin === window.location.origin && isAuthMessage(e.data)) void check()
    }
    window.addEventListener('message', onMessage)
    return () => {
      stopped = true
      window.clearInterval(poll)
      window.clearInterval(watch)
      window.removeEventListener('message', onMessage)
    }
  }, [client, flowId, phase])

  useEffect(() => {
    if (phase === 'done') done.current?.(state.connection)
  }, [phase, state.connection])

  /** 取消：仍在等待时让流程过期（不留下任何连接），关掉授权窗口。 */
  const cancel = useCallback(async () => {
    if (flowId && authPending(phase)) {
      await client.call('platform.federation.mine.auth.cancel', { flowId }, idem()).catch(() => undefined)
    }
    try {
      win.current?.close()
    } catch {
      // 跨源窗口可能不允许关闭
    }
    win.current = null
    dispatch({ type: 'reset' })
  }, [client, flowId, phase])

  /** 重新打开授权页（同一流程，未过期时有效）。 */
  const reopen = useCallback(() => {
    if (state.flowId && state.authorizeUrl) begin({ flowId: state.flowId, authorizeUrl: state.authorizeUrl })
  }, [begin, state.flowId, state.authorizeUrl])

  const reset = useCallback(() => dispatch({ type: 'reset' }), [])

  return { state, preopen, begin, reopen, cancel, reset }
}
