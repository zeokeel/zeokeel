import { useColorScheme } from '@zeokeel/ui'
import type { CSSProperties, ReactNode } from 'react'
import { sceneVars } from './authScene.ts'
import './auth.css'

/** 卡片 / 页面状态：提交中、成功离场。 */
export type AuthState = 'idle' | 'busy' | 'done'

/**
 * 认证页的液态玻璃场景：微渐变底色 + 缓慢漂移、呼吸的环境光斑（装饰，aria-hidden）；
 * 卡片的边缘透镜由 @zeokeel/ui 的玻璃运行时按卡片尺寸生成（ADR-478）。
 * - variant="split"：登录页（左侧品牌区、右侧表单区，窄屏只留表单区）；"center"：确认 / 授权页（居中一张卡片）。
 * - scheme="light"：登录页固定浅色（第 12.10.1 节，不读偏好）；"follow"：跟随当前明暗（确认 / 授权页在登录之后）。
 */
export function AuthScene({
  variant,
  scheme,
  state = 'idle',
  region,
  children,
}: {
  variant: 'split' | 'center'
  scheme: 'light' | 'follow'
  state?: AuthState
  /** 场景根的 data-region（端到端与布局测试用）。 */
  region?: string
  children: ReactNode
}) {
  const current = useColorScheme()
  const vars = sceneVars(scheme === 'follow' ? current : 'light') as CSSProperties
  return (
    <div
      className="zk-auth"
      data-variant={variant}
      data-scheme={scheme}
      data-state={state}
      data-region={region}
      style={vars}
    >
      <div className="zk-auth-backdrop" aria-hidden="true">
        <span className="zk-auth-blob zk-auth-blob-1" />
        <span className="zk-auth-blob zk-auth-blob-2" />
      </div>
      {children}
    </div>
  )
}
