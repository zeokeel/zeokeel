import {
  AppstoreOutlined,
  ExclamationCircleOutlined,
  InboxOutlined,
  NotificationOutlined,
  PlusCircleOutlined,
  SearchOutlined,
  UnorderedListOutlined,
} from '@ant-design/icons'
import { describeError, isTransientError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { Button } from 'antd'
import type { ReactNode } from 'react'
import { cssVar, px, tokens } from '../theme/index.ts'
import { CopyButton } from './CopyButton.tsx'
import { Illustration, type IllustrationName } from './illustrations.tsx'

export interface EmptyStateProps {
  illustration?: IllustrationName
  /** 一句话说明（必填：不允许只显示 "暂无数据"）。 */
  title: ReactNode
  description?: ReactNode
  /** 一个主操作（整页级通常是 type="primary" 的按钮；区块级用文字链接或小按钮）。 */
  action?: ReactNode
  /** 次要入口（文字按钮或链接）。 */
  secondary?: ReactNode
  /**
   * 两档（第 12.10.4 节、ADR-131）：
   * - 整页级：large（页面主体为空，标题 30/38，每页至多一处）、default（卡片 / 列表占满内容区）——插画 + 标题 + 说明 + 主操作；
   * - 区块级：inline——一行小图标 + 一句话 + 可选操作，高约 48px，用于卡片内区块、关联表、详情页分区、下拉与表格的默认空状态。
   * compact 为旧写法，按 inline 显示。
   */
  size?: 'large' | 'default' | 'compact' | 'inline'
}

/** 区块级空状态的小图标（与插画同一语义）。 */
const GLYPHS: Record<IllustrationName, ReactNode> = {
  apps: <AppstoreOutlined />,
  inbox: <InboxOutlined />,
  list: <UnorderedListOutlined />,
  search: <SearchOutlined />,
  error: <ExclamationCircleOutlined />,
  start: <PlusCircleOutlined />,
  channel: <NotificationOutlined />,
}

/** 空状态（第 12.10.4 节）：整页级为插图 + 一句话说明 + 一个主操作；区块级为一行（ADR-131）。 */
export function EmptyState(props: EmptyStateProps) {
  const size = props.size ?? 'default'
  if (size === 'inline' || size === 'compact') return <InlineEmpty {...props} />
  return <PageEmpty {...props} large={size === 'large'} />
}

/** 错误态是 role="alert"（读屏立即播报、测试按语义定位），空状态是 role="status"。 */
function stateAttrs(error: boolean) {
  return error
    ? ({ role: 'alert', 'data-state': 'error' } as const)
    : ({ role: 'status', 'data-state': 'empty' } as const)
}

function InlineEmpty({ illustration = 'list', title, description, action, secondary }: EmptyStateProps) {
  const error = illustration === 'error'
  return (
    <div
      {...stateAttrs(error)}
      data-zk="empty"
      data-size="inline"
      style={{
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        flexWrap: 'wrap',
        columnGap: tokens.space[2],
        rowGap: tokens.space[1],
        minHeight: 48,
        paddingBlock: tokens.space[3],
        paddingInline: tokens.space[4],
        color: cssVar('color.textSecondary'),
        fontSize: tokens.font.size.base,
        lineHeight: px(tokens.font.lineHeight.base),
        textAlign: 'center',
      }}
    >
      <span
        aria-hidden="true"
        style={{
          display: 'inline-flex',
          fontSize: tokens.font.size.md,
          color: error ? cssVar('color.error') : cssVar('color.textTertiary'),
        }}
      >
        {GLYPHS[illustration]}
      </span>
      <span>{title}</span>
      {description && <span style={{ color: cssVar('color.textTertiary') }}>{description}</span>}
      {action}
      {secondary}
    </div>
  )
}

function PageEmpty({
  illustration = 'list',
  title,
  description,
  action,
  secondary,
  large,
}: EmptyStateProps & { large: boolean }) {
  const f = tokens.font
  const titleSize = large ? f.size.xxl : f.size.md
  const titleLine = large ? f.lineHeight.xxl : f.lineHeight.md
  return (
    <div
      {...stateAttrs(illustration === 'error')}
      data-zk="empty"
      data-size="page"
      style={{
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        textAlign: 'center',
        paddingBlock: large ? tokens.space[16] : tokens.space[10],
        paddingInline: tokens.space[6],
      }}
    >
      <Illustration name={illustration} width={large ? 200 : 140} />
      <div
        style={{
          marginTop: tokens.space[4],
          fontSize: titleSize,
          lineHeight: px(titleLine),
          fontWeight: f.weight.semibold,
          color: cssVar('color.text'),
          maxWidth: 520,
          textWrap: 'balance',
        }}
      >
        {title}
      </div>
      {description && (
        <div
          style={{
            marginTop: tokens.space[2],
            color: cssVar('color.textSecondary'),
            maxWidth: 480,
            textWrap: 'pretty',
          }}
        >
          {description}
        </div>
      )}
      {(action || secondary) && (
        <div
          style={{
            marginTop: tokens.space[6],
            display: 'flex',
            gap: tokens.space[2],
            flexWrap: 'wrap',
            justifyContent: 'center',
          }}
        >
          {action}
          {secondary}
        </div>
      )}
    </div>
  )
}

export interface ErrorStateProps {
  /** 出错的原因：经 describeError 归类后显示（平台缺陷显示统一文案与编号）。 */
  error?: unknown
  title?: ReactNode
  /** 重试；只在错误可重试或是瞬时故障（网络、5xx）时显示按钮（ADR-041、ADR-130）。 */
  onRetry?: () => void
  /** 另一个去处（例如 403 / 404 的 "返回列表"）。 */
  action?: ReactNode
  size?: EmptyStateProps['size']
}

/** useTranslation() 的 t（只用到 "键 + 插值" 这一种形式）。 */
type TFunc = ReturnType<typeof useTranslation>['t']

/** 平台缺陷的统一文案："平台内部错误，已记录，编号 <ref>"。 */
function defectText(t: TFunc, ref?: string): string {
  return ref ? t('error.defect', { ref }) : t('error.defectNoRef')
}

/**
 * errorText 返回错误的一句话说明（操作失败提示用，第 12.10.6 节、ADR-041）：
 * 平台缺陷显示统一文案与编号，其余显示后端消息（无消息时为通用提示）。
 */
export function errorText(t: TFunc, e: unknown): string {
  const v = describeError(e)
  if (v.defect) return defectText(t, v.ref)
  return v.message || t('common.unknownError')
}

/**
 * 平台缺陷的说明：统一文案 + "复制编号"（便于报告给管理员按编号查日志，ADR-467）；
 * 有应用加载原因（能力不存在时 details.appLoadError）时放在折叠的 "技术详情" 里，默认收起。
 */
function DefectDescription({ t, traceRef, cause }: { t: TFunc; traceRef?: string; cause?: string }) {
  return (
    <>
      <span data-zk="error-defect">{defectText(t, traceRef)}</span>
      {traceRef && (
        <CopyButton
          variant="text"
          text={traceRef}
          label={t('error.copyRef')}
          copiedLabel={t('error.copiedRef')}
          failedLabel={t('error.copyRefFailed')}
          action="copy-error-ref"
          style={{ marginInlineStart: tokens.space[1], minHeight: 0, fontSize: 'inherit' }}
        />
      )}
      {cause && (
        <details data-zk="error-cause" style={{ marginTop: tokens.space[2], textAlign: 'start' }}>
          <summary style={{ cursor: 'pointer' }}>{t('error.technicalDetails')}</summary>
          <pre
            style={{
              margin: `${px(tokens.space[1])} 0 0`,
              whiteSpace: 'pre-wrap',
              wordBreak: 'break-word',
              font: 'inherit',
            }}
          >
            {cause}
          </pre>
        </details>
      )}
    </>
  )
}

/**
 * EmptyState 的错误变体（第 12.10.6 节、ADR-041）：说明 "发生了什么"；错误可重试时才提供 "重试"。
 * 平台缺陷（internal、能力不存在等）统一显示 "平台内部错误，已记录，编号 …"，不显示原始消息。
 * 加载失败若是瞬时故障（网络、5xx，ADR-130）同样提供 "重试"：重新读取没有副作用。
 */
export function ErrorState({ error, title, onRetry, action, size }: ErrorStateProps) {
  const { t } = useTranslation()
  const v = describeError(error)
  const description = v.defect ? (
    <DefectDescription t={t} traceRef={v.ref} cause={v.cause} />
  ) : v.hint ? (
    <>
      {v.message}
      <br />
      {v.hint}
    </>
  ) : (
    v.message
  )
  return (
    <EmptyState
      illustration="error"
      size={size}
      title={title ?? t('zk.empty.errorTitle')}
      description={description}
      action={
        onRetry && (v.retryable || isTransientError(error)) ? (
          <Button onClick={onRetry} data-action="retry">
            {t('zk.empty.retry')}
          </Button>
        ) : undefined
      }
      secondary={action}
    />
  )
}
