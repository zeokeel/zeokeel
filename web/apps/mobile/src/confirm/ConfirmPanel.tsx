import {
  ApiError,
  type ConfirmationDecideOutput,
  type ConfirmationOutcome,
  type ConfirmationViewData,
  type ConfirmationViewOutput,
  mergeDecision,
  outcomeOf,
  type ReauthChoices,
  reauthChoices,
  reauthErrorKey,
  toConfirmationView,
  verifySecurityKey,
  webauthnSupported,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, useNow } from '@zeokeel/ui'
import { NoticeBar, Skeleton } from 'antd-mobile'
import { useCallback, useEffect, useState } from 'react'
import { BASENAME } from '../paths.ts'
import { BatchConfirmView, type BatchDecision } from './BatchConfirmView.tsx'
import { ConfirmView } from './ConfirmView.tsx'
import { useMobileConfirmDisplay } from './paramRows.ts'
import { ReauthPanel } from './ReauthPanel.tsx'

const POLL_MS = 1000
/** 待决定时低频刷新：在微信里处理后（ADR-389）这里随之更新。 */
const PENDING_POLL_MS = 5000

export interface ConfirmPanelProps {
  id: string
  /** 确认到达最终状态时回调（弹层据此关闭并返回结果）。 */
  onFinished?: (o: ConfirmationOutcome) => void
}

/** 通过 platform.confirmation.view 加载、platform.confirmation.decide 决定（只在界面暴露，第 10.12 节）。 */
export function ConfirmPanel({ id, onFinished }: ConfirmPanelProps) {
  const client = useApiClient()
  const { t } = useTranslation()
  const now = new Date(useNow())
  const [data, setData] = useState<ConfirmationViewData>()
  // 错误对象在渲染时经 errorText 归类显示（平台缺陷不显示原始消息，ADR-041）
  const [error, setError] = useState<unknown>()
  const [deciding, setDeciding] = useState(false)
  const { rows, intro } = useMobileConfirmDisplay(data)
  // 重新验证方式（ADR-089）：打开时按 /auth/session 的 reauth 取得；身份源验证失败回到确认页时带 ?reauth_error=
  const [reauthing, setReauthing] = useState<ReauthChoices>()
  const [reauthFailed] = useState(() => new URLSearchParams(window.location.search).get('reauth_error'))

  const startReauth = useCallback(async () => {
    let session: Awaited<ReturnType<typeof client.auth.session>> | undefined
    try {
      session = await client.auth.session()
    } catch {
      // 读取失败时退回密码方式
    }
    setReauthing(reauthChoices(session, `${BASENAME}/confirm/${encodeURIComponent(id)}`))
  }, [client, id])

  // 通行密钥重新验证（ADR-551）：与桌面端同一仪式，returnTo 为移动端确认页
  const reauthPasskey = async () => {
    try {
      const ok = await verifySecurityKey(client.auth, `${BASENAME}/confirm/${encodeURIComponent(id)}`, (o) =>
        navigator.credentials.get(o),
      )
      if (!ok) return
      setReauthing(undefined)
      await load()
    } catch (e) {
      setError(e)
    }
  }

  const reauth = async (v: { password: string; code?: string }) => {
    try {
      await client.auth.reauth(v)
      setReauthing(undefined)
      await load()
    } catch (e) {
      setError(e)
    }
  }

  const load = useCallback(async () => {
    try {
      const v = toConfirmationView(await client.call<ConfirmationViewOutput>('platform.confirmation.view', { id }))
      setData(v)
      setError(undefined)
    } catch (e) {
      setError(e)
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
      if (data?.kind === 'batch') await load()
    } catch (e) {
      // conflict（重复点击、其他标签页已处理、已过期）：刷新为当前状态，不再显示操作按钮（第 12.4 节）
      if (e instanceof ApiError && e.code === 'conflict') await load()
      else setError(e)
    } finally {
      setDeciding(false)
    }
  }

  // 批量确认 "重试失败的"（ADR-387）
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

  if (error !== undefined && !data) return <NoticeBar color="error" content={errorText(t, error)} wrap />
  if (!data) return <Skeleton.Paragraph lineCount={6} animated />
  return (
    <div>
      {error !== undefined && <NoticeBar color="error" content={errorText(t, error)} wrap />}
      {reauthFailed !== null && data.status === 'pending' && (
        <NoticeBar color="alert" content={t(reauthErrorKey(reauthFailed))} wrap />
      )}
      {data.kind === 'batch' && data.batch ? (
        <BatchConfirmView
          data={data}
          now={now}
          deciding={deciding}
          onDecide={(d, o) => void decide(d, o)}
          onRetry={() => void retryFailed()}
          retrying={retrying}
          modified={modified}
        />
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
          rows={rows}
          intro={intro}
          now={now}
          deciding={deciding}
          onDecide={(d) => void decide(d)}
          onReauth={() => void startReauth()}
        />
      )}
      {data.kind !== 'batch' && data.decidedVia === 'wechat' && data.status !== 'pending' && (
        <div className="m-confirm-status">{t('batchConfirm.viaWechat')}</div>
      )}
    </div>
  )
}
