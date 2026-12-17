import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { beforeAll, describe, expect, it, vi } from 'vitest'
import { ZkThemeProvider } from '../theme/index.ts'
import { CrashView } from './CrashView.tsx'
import { ZkErrorBoundary } from './ErrorBoundary.tsx'

let i18n: Awaited<ReturnType<typeof createI18n>>
beforeAll(async () => {
  i18n = await createI18n('zh-CN')
})
const html = (n: ReactNode) =>
  renderToString(
    <I18nextProvider i18n={i18n}>
      <ZkThemeProvider>{n}</ZkThemeProvider>
    </I18nextProvider>,
  )

describe('CrashView（ADR-260）', () => {
  it('整页：业务化标题 + 诊断编号 + 重试 / 返回 / 复制诊断信息，不出现英文默认错误页与原始堆栈', () => {
    const s = html(
      <CrashView
        error={new TypeError('x.map is not a function')}
        id="ZK-ABC-1234"
        onRetry={() => {}}
        onBack={() => {}}
      />,
    )
    expect(s).toContain('页面出了点问题')
    expect(s).toContain('诊断编号 ZK-ABC-1234')
    expect(s).toContain('data-action="crash-retry"')
    expect(s).toContain('data-action="crash-back"')
    expect(s).toContain('data-action="crash-copy"')
    expect(s).toContain('role="alert"')
    expect(s).toContain('data-zk="crash"')
    expect(s).not.toContain('Unexpected Application Error')
    expect(s).not.toContain('x.map is not a function')
  })

  it('区块：一行说明 "这一块没有显示出来"，页面其他部分不受影响', () => {
    const s = html(<CrashView size="block" error={new Error('boom')} id="ZK-1-AAAA" onRetry={() => {}} />)
    expect(s).toContain('这一块没有显示出来')
    expect(s).toContain('data-size="block"')
    expect(s).toContain('data-action="crash-retry"')
    expect(s).not.toContain('data-action="crash-back"')
  })

  it('模块下载失败：提示页面已更新并给 "刷新页面"', () => {
    const s = html(
      <CrashView error={new TypeError('Failed to fetch dynamically imported module: /assets/x.js')} id="ZK-1-AAAA" />,
    )
    expect(s).toContain('页面已更新')
    expect(s).toContain('data-action="crash-reload"')
    expect(s).not.toContain('data-action="crash-copy"')
  })
})

describe('ZkErrorBoundary（ADR-260）', () => {
  it('捕获渲染异常：生成诊断编号并显示区块级错误', () => {
    const st = ZkErrorBoundary.getDerivedStateFromError(new Error('boom'))
    expect(st.error).toBeInstanceOf(Error)
    expect(st.id).toMatch(/^ZK-/)
    const b = new ZkErrorBoundary({ children: <span>内容</span> })
    b.state = st
    const s = html(<div>{b.render()}</div>)
    expect(s).toContain('这一块没有显示出来')
    expect(s).toContain(st.id)
    expect(s).not.toContain('内容')
  })

  it('没有错误时原样渲染子元素', () => {
    expect(html(<ZkErrorBoundary>内容</ZkErrorBoundary>)).toContain('内容')
  })

  it('自定义 fallback 与 componentDidCatch 写控制台（带编号）', () => {
    const b = new ZkErrorBoundary({ children: null, fallback: (p) => <em>{`自定义 ${p.id}`}</em> })
    b.state = { error: new Error('x'), id: 'ZK-9-ZZZZ' }
    expect(html(<div>{b.render()}</div>)).toContain('自定义 ZK-9-ZZZZ')
    const spy = vi.spyOn(console, 'error').mockImplementation(() => {})
    b.componentDidCatch(new Error('x'), { componentStack: '\n at X' })
    expect(spy.mock.calls[0]?.[0]).toContain('ZK-9-ZZZZ')
    spy.mockRestore()
  })

  it('resetKey 变化时清除错误（例如切换了对话或记录）', () => {
    const b = new ZkErrorBoundary({ children: null, resetKey: 'a' })
    b.state = { error: new Error('x'), id: 'ZK-1-AAAA' }
    const set = vi.fn()
    b.setState = set as never
    Object.assign(b, { props: { children: null, resetKey: 'b' } })
    b.componentDidUpdate({ children: null, resetKey: 'a' })
    expect(set).toHaveBeenCalledWith({ error: undefined, id: '' })
  })
})
