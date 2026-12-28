import type { ConfirmationViewData } from '@zeokeel/api-client'
import {
  ApiError,
  type ConfirmationDecideOutput,
  type ConfirmationOutcome,
  type ConfirmationViewOutput,
  mergeDecision,
  outcomeOf,
  type ReauthChoices,
  reauthChoices,
  toConfirmationView,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, useNow } from '@zeokeel/ui'
import { Alert, Skeleton, Space, Typography } from 'antd'
import { lazy, type ReactNode, Suspense, useCallback, useEffect, useState } from 'react'
import { verifySecurityKey, webauthnSupported } from '../features/me/webauthn.ts'
import type { BatchDecision } from './BatchConfirmView.tsx'
import { ConfirmView } from './ConfirmView.tsx'
import { ReauthPanel, reauthErrorKey } from './ReauthPanel.tsx'
import { useConfirmDisplay } from './useParamRows.ts'

// 批量确认卡只在对外批量发送时用到，按需加载（全局确认面板随首屏加载，首屏预算）。
const BatchConfirmView = lazy(() => import('./BatchConfirmView.tsx').then((m) => ({ default: m.BatchConfirmView })))

const POLL_MS = 1000
/** 待决定时也低频刷新：在微信里处理后（ADR-389），平台上的卡片随之更新。 */
const PENDING_POLL_MS = 5000

export interface ConfirmPanelProps {
  id: string
  /** 确认到达最终状态时回调（对话框据此关闭并返回结果）。 */
  onFinished?: (o: ConfirmationOutcome) => void
  /** 版式与按钮文案（助理对话内嵌时用 inline，ADR-243）。 */
  variant?: 'page' | 'inline'
  labels?: { approve: string; reject: string }
  /** 按钮行末尾的附加操作（助理对话里的 "总是允许…"）；approve 以本面板的决定流程允许执行。 */
  renderExtra?: (ctx: { approve: () => Promise<void>; deciding: boolean }) => ReactNode
  /** 内容上方的提示行（对话内确认卡，ADR-373）：intro 是这类确认的一句话说明（如技能步骤确认），没有时为 undefined。 */
  renderHint?: (intro: string | undefined) => ReactNode
}

/** 通过 platform.confirmation.view 加载、platform.confirmation.decide 决定（只在界面暴露，第 10.12 节）。 */
export function ConfirmPanel({ id, onFinished, variant, labels, renderExtra, renderHint }: ConfirmPanelProps) {
  const client = useApiClient()
  const { t } = useTranslation()
  const now = new Date(useNow())
  const [data, setData] = useState<ConfirmationViewData>()
  // 错误对象在渲染时经 errorText 归类显示（平台缺陷不显示原始消息，ADR-041）
  const [error, setError] = useState<unknown>()
  const [deciding, setDeciding] = useState(false)
  // 重新验证方式（ADR-089）：打开时按 /auth/session 的 reauth 取得；身份源验证失败回到确认页时带 ?reauth_error=
  const [reauthing, setReauthing] = useState<ReauthChoices>()
  const [reauthFailed] = useState<string | null>(() =>
    typeof window !== 'undefined' ? new URLSearchParams(window.location.search).get('reauth_error') : null,
  )

  const startReauth = useCallback(async () => {
    let session: Awaited<ReturnType<typeof client.auth.session>> | undefined
    try {
      session = await client.auth.session()
    } catch {
      // 读取失败时退回密码方式
    }
    setReauthing(reauthChoices(session, `/confirm/${encodeURIComponent(id)}`))
  }, [client, id])

  const load = useCallback(async () => {
    try {
      const v = toConfirmationView(await client.call<ConfirmationViewOutput>('platform.confirmation.view', { id }))
      setData(v)
      setError(undefined)
      return v
    } catch (e) {
      setError(e)
      return undefined
    }
  }, [client, id])

  useEffect(() => {
    void load()
  }, [load])

  // approved 是执行中的过渡状态：轮询到最终状态
  useEffect(() => {
    if (!data) return
    const o = outcomeOf(data)
    if (o) {
      onFinished?.(o)
      return
    }
    if (data.status !== 'approved' && data.status !== 'pending') return
    const timer = setTimeout(() => void load(), data.status === 'approved' ? POLL_MS : PENDING_POLL_MS)
    return () => clearTimeout(timer)
  }, [data, load, onFinished])

  const [modified, setModified] = useState(false)
  const [retrying, setRetrying] = useState(false)

  const decide = async (decision: BatchDecision, opts: { rememberRule?: boolean; instruction?: string } = {}) => {
    setDeciding(true)
    try {
      const out = await client.call<ConfirmationDecideOutput>(
        'platform.confirmation.decide',
        { id, decision, ...opts },
        { confirm: false },
      )
      if (decision === 'modify') setModified(true)
      setData((prev) => (prev ? mergeDecision(prev, out) : prev))
      // 批量确认批准后逐项执行：立即刷新以显示进度（ADR-387）
      if (data?.kind === 'batch') await load()
    } catch (e) {
      // conflict（重复点击、其他标签页已处理、已过期）：刷新为当前状态，不再显示操作按钮（第 12.4 节）
      if (e instanceof ApiError && e.code === 'conflict') await load()
      else setError(e)
    } finally {
      setDeciding(false)
    }
  }

  // 批量确认 "重试失败的"（ADR-387）：只重新执行失败的几项，内容不变
  const retryFailed = async () => {
    setRetrying(true)
    try {
      await client.call('platform.confirmation.retry_failed', { id }, { confirm: false })
      await load()
    } catch (e) {
      if (e instanceof ApiError && e.code === 'conflict') await load()
      else setError(e)
    } finally {
      setRetrying(false)
    }
  }

  const reauthPasskey = async () => {
    try {
      const ok = await verifySecurityKey(client.auth, `/confirm/${encodeURIComponent(id)}`, (o) =>
        navigator.credentials.get(o),
      )
      if (!ok) return
      setReauthing(undefined)
      await load()
    } catch (e) {
      setError(e)
    }
  }

  const reauth = async (values: { password: string; code?: string }) => {
    try {
      await client.auth.reauth(values)
      setReauthing(undefined)
      await load()
    } catch (e) {
      setError(e)
    }
  }

  const { rows: paramRows, intro } = useConfirmDisplay(data)

  if (error !== undefined && !data) return <Alert type="error" showIcon title={errorText(t, error)} />
  if (!data) return <Skeleton active />
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      {error !== undefined && <Alert type="error" showIcon title={errorText(t, error)} />}
      {reauthFailed !== null && data.status === 'pending' && (
        <Alert type="warning" showIcon title={t(reauthErrorKey(reauthFailed))} />
      )}
      {renderHint?.(intro)}
      {data.kind === 'batch' && data.batch ? (
        <Suspense fallback={<Skeleton active />}>
          <BatchConfirmView
            data={data}
            now={now}
            deciding={deciding}
            onDecide={(d, o) => void decide(d, o)}
            onRetry={() => void retryFailed()}
            retrying={retrying}
            modified={modified}
          />
        </Suspense>
      ) : reauthing ? (
        <ReauthPanel
          choices={reauthing}
          onSubmit={(v) => void reauth(v)}
          onCancel={() => setReauthing(undefined)}
          {...(webauthnSupported() ? { onPasskey: () => void reauthPasskey() } : {})}
        />
      ) : (
        <ConfirmView
          data={data}
          now={now}
          deciding={deciding}
          paramRows={paramRows}
          intro={intro}
          onDecide={(d) => void decide(d)}
          onReauth={() => void startReauth()}
          {...(variant ? { variant } : {})}
          {...(labels ? { labels } : {})}
          {...(renderExtra ? { extra: renderExtra({ approve: () => decide('approve'), deciding }) } : {})}
        />
      )}
      {data.kind !== 'batch' && data.decidedVia === 'wechat' && data.status !== 'pending' && (
        <Typography.Text type="secondary" data-zk="confirm-via-wechat">
          {t('batchConfirm.viaWechat')}
        </Typography.Text>
      )}
    </Space>
  )
}
