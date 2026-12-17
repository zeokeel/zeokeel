import { Component, type ErrorInfo, type ReactNode } from 'react'
import { CrashView } from './CrashView.tsx'
import { newDiagnosticId } from './crash.ts'

export interface CrashFallbackProps {
  error: unknown
  id: string
  reset: () => void
}

export interface ZkErrorBoundaryProps {
  children: ReactNode
  /** 自定义错误显示（移动端用 antd-mobile 外观）；缺省为区块级 CrashView。 */
  fallback?: (p: CrashFallbackProps) => ReactNode
  /** 变化时清除错误（例如切换了对话、记录）。 */
  resetKey?: unknown
}

interface State {
  error: unknown
  id: string
}

/**
 * 区块级错误边界（第 12.10.6 节、ADR-260）：对话消息流、记录表单、列表等关键区块各包一层，
 * 一块渲染异常时只替换这一块，页面其他部分照常可用；诊断编号写入浏览器控制台。
 */
export class ZkErrorBoundary extends Component<ZkErrorBoundaryProps, State> {
  override state: State = { error: undefined, id: '' }

  static getDerivedStateFromError(error: unknown): State {
    return { error: error ?? new Error('未知错误'), id: newDiagnosticId() }
  }

  override componentDidCatch(error: unknown, info: ErrorInfo): void {
    console.error(`[${this.state.id}] 区块渲染异常`, error, info.componentStack)
  }

  override componentDidUpdate(prev: ZkErrorBoundaryProps): void {
    if (this.state.error !== undefined && !Object.is(prev.resetKey, this.props.resetKey)) this.reset()
  }

  reset = (): void => {
    this.setState({ error: undefined, id: '' })
  }

  override render(): ReactNode {
    if (this.state.error === undefined) return this.props.children
    const p = { error: this.state.error, id: this.state.id, reset: this.reset }
    return this.props.fallback ? (
      this.props.fallback(p)
    ) : (
      <CrashView size="block" error={p.error} id={p.id} onRetry={p.reset} />
    )
  }
}
