import { ExclamationCircleOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { Button } from 'antd'
import { useState } from 'react'
import { cssVar, hairline, px, tokens } from '../theme/index.ts'
import { CopyButton } from './CopyButton.tsx'
import { diagnosticText, isChunkLoadError } from './crash.ts'
import { Illustration } from './illustrations.tsx'

export interface CrashViewProps {
  error: unknown
  /** 诊断编号（ZkErrorBoundary / 路由错误页生成）。 */
  id: string
  /** page：整页（路由级）；block：区块级（对话、表单、列表），一块出错不影响页面其他部分。 */
  size?: 'page' | 'block'
  /** 重新渲染出错的路由或区块。 */
  onRetry?: () => void
  /** 返回上一页（整页才有）。 */
  onBack?: () => void
  /** 返回按钮文案（无历史时为 "回到首页"）。 */
  backLabel?: string
}

type CopyState = 'idle' | 'copied' | 'failed'

/**
 * 渲染异常的业务化错误页（第 12.10.6 节、ADR-260）：不显示原始错误与堆栈，只给诊断编号；
 * 操作为重试、返回、复制诊断信息。前端模块下载失败（新版本发布）时改为 "页面已更新" + 刷新。
 */
export function CrashView({ error, id, size = 'page', onRetry, onBack, backLabel }: CrashViewProps) {
  const { t } = useTranslation()
  const [copy, setCopy] = useState<CopyState>('idle')
  const updated = isChunkLoadError(error)
  const block = size === 'block'
  const onCopied = (ok: boolean) => setCopy(ok ? 'copied' : 'failed')
  const title = updated ? t('crash.updatedTitle') : block ? t('crash.blockTitle') : t('crash.title')
  const desc = updated ? t('crash.updatedDesc') : block ? t('crash.blockDesc') : t('crash.desc')
  const actions = updated ? (
    <Button autoInsertSpace={false} type="primary" data-action="crash-reload" onClick={() => location.reload()}>
      {t('crash.reload')}
    </Button>
  ) : (
    <>
      {onRetry && (
        <Button
          autoInsertSpace={false}
          type={block ? 'default' : 'primary'}
          size={block ? 'small' : 'middle'}
          data-action="crash-retry"
          onClick={onRetry}
        >
          {t('crash.retry')}
        </Button>
      )}
      {!block && onBack && (
        <Button autoInsertSpace={false} data-action="crash-back" onClick={onBack}>
          {backLabel ?? t('crash.back')}
        </Button>
      )}
      <CopyButton
        variant="text"
        action="crash-copy"
        label={t('crash.copy')}
        text={() =>
          diagnosticText({
            id,
            error,
            at: new Date(),
            href: typeof location === 'undefined' ? '' : location.href,
            userAgent: typeof navigator === 'undefined' ? '' : navigator.userAgent,
          })
        }
        resetMs={0}
        onCopied={onCopied}
        {...(block ? { style: { minHeight: 24, fontSize: tokens.font.size.xs + 1 } } : {})}
      />
    </>
  )
  const ref = (
    <span data-zk="crash-ref" style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs }}>
      {t('crash.ref', { id })}
    </span>
  )
  const feedback = copy !== 'idle' && (
    <span
      data-zk="crash-copied"
      role="status"
      style={{ color: cssVar(copy === 'copied' ? 'color.success' : 'color.error') }}
    >
      {copy === 'copied' ? t('crash.copied') : t('crash.copyFailed')}
    </span>
  )
  if (block) {
    return (
      <div
        role="alert"
        data-zk="crash"
        data-size="block"
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          columnGap: tokens.space[2],
          rowGap: tokens.space[1],
          padding: `${px(tokens.space[3])} ${px(tokens.space[4])}`,
          border: hairline(cssVar('color.border')),
          borderRadius: tokens.radius.card,
          background: cssVar('color.bgContainer'),
          color: cssVar('color.textSecondary'),
          fontSize: tokens.font.size.base,
          lineHeight: px(tokens.font.lineHeight.base),
        }}
      >
        <ExclamationCircleOutlined aria-hidden="true" style={{ color: cssVar('color.error') }} />
        <span style={{ color: cssVar('color.text'), fontWeight: tokens.font.weight.medium }}>{title}</span>
        <span>{desc}</span>
        {!updated && ref}
        <span style={{ display: 'inline-flex', gap: tokens.space[1], alignItems: 'center' }}>{actions}</span>
        {feedback}
      </div>
    )
  }
  return (
    <div
      role="alert"
      data-zk="crash"
      data-size="page"
      style={{
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        textAlign: 'center',
        paddingBlock: tokens.space[16],
        paddingInline: tokens.space[6],
      }}
    >
      <Illustration name="error" width={160} />
      <h1
        style={{
          margin: `${px(tokens.space[4])} 0 0`,
          fontSize: tokens.font.size.xl,
          lineHeight: px(tokens.font.lineHeight.xl),
          fontWeight: tokens.font.weight.semibold,
          color: cssVar('color.text'),
        }}
      >
        {title}
      </h1>
      <p
        style={{
          margin: `${px(tokens.space[2])} 0 0`,
          maxWidth: 480,
          color: cssVar('color.textSecondary'),
          textWrap: 'pretty',
        }}
      >
        {desc}
      </p>
      {!updated && <p style={{ margin: `${px(tokens.space[2])} 0 0`, color: cssVar('color.textTertiary') }}>{ref}</p>}
      <div
        style={{
          marginTop: tokens.space[6],
          display: 'flex',
          gap: tokens.space[2],
          flexWrap: 'wrap',
          justifyContent: 'center',
        }}
      >
        {actions}
      </div>
      {feedback && <div style={{ marginTop: tokens.space[2] }}>{feedback}</div>}
    </div>
  )
}
