import { describeError, isTransientError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { EmptyState, errorText } from '@zeokeel/ui'
import { Button, NavBar, Skeleton } from 'antd-mobile'
import type { ReactNode } from 'react'
import { useNavigate } from 'react-router'

/** 页面框架：顶部导航栏（返回 + 标题 + 右侧操作）与内容区。 */
export function Page({
  title,
  back = true,
  right,
  children,
}: {
  title?: ReactNode
  back?: boolean
  right?: ReactNode
  children: ReactNode
}) {
  const navigate = useNavigate()
  const { t } = useTranslation()
  return (
    <div className="m-page">
      <NavBar
        className="m-navbar"
        backIcon={back}
        {...(back ? { back: t('common.back'), onBack: () => navigate(-1) } : { back: null })}
        right={right}
      >
        {title}
      </NavBar>
      <main className="m-body">{children}</main>
    </div>
  )
}

export function Loading() {
  return (
    <div className="m-pad">
      <Skeleton.Title animated />
      <Skeleton.Paragraph lineCount={5} animated />
    </div>
  )
}

/**
 * 错误提示：经 describeError 归类（平台缺陷显示统一文案与编号）；错误可重试或是瞬时故障（网络、5xx）时才提供
 * "重试"（ADR-041、ADR-130）。插画与桌面端同一套线稿（@zeokeel/ui 的 EmptyState，ADR-146）；
 * inline 用于弹层等区块内。
 */
export function ErrorView({ error, onRetry, inline }: { error: unknown; onRetry?: () => void; inline?: boolean }) {
  const { t } = useTranslation()
  const v = describeError(error)
  return (
    <EmptyState
      illustration="error"
      size={inline ? 'inline' : 'default'}
      title={errorText(t, error)}
      {...(!v.defect && v.hint ? { description: v.hint } : {})}
      {...(onRetry && (v.retryable || isTransientError(error))
        ? {
            action: (
              <Button data-action="retry" onClick={onRetry}>
                {t('common.retry')}
              </Button>
            ),
          }
        : {})}
    />
  )
}
