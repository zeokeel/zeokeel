// 助理设置抽屉 "在微信里使用助理"（第 21.12.5 节，ADR-306）：扫码绑定微信 ClawBot、提醒开关、解除绑定。
// 管理员未开启且本人没有绑定时整节不显示（不给员工看到用不了的入口）。

import { WechatOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  bindWechat,
  getWechat,
  unbindWechat,
  updateWechat,
  WECHAT_KEY,
  type WechatBinding,
  type WechatView,
  wechatPhase,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ConfirmButton, cssVar, errorText, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Modal, QRCode, Switch } from 'antd'
import { type CSSProperties, useEffect, useRef, useState } from 'react'
import { useDateTime } from '../../shared/datetime.ts'
import { idem } from '../../shared/useAction.ts'

const section: CSSProperties = { display: 'flex', flexDirection: 'column', gap: tokens.space[2] }
const label: CSSProperties = { fontWeight: tokens.font.weight.medium, color: cssVar('color.text') }
const hint: CSSProperties = { fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }
const row: CSSProperties = { display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }

/** 已挂载在助理设置抽屉里的入口：读取绑定、扫码弹窗（扫码中每 2 秒刷新进度）。 */
export function WechatSection() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [scanOpen, setScanOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const q = useQuery({
    queryKey: WECHAT_KEY,
    queryFn: ({ signal }) => getWechat(client, { signal }),
    refetchOnMount: 'always', // 打开设置时总是看到最新的连接状态
    refetchInterval: (query) => (scanOpen || query.state.data?.binding?.status === 'pending' ? 2000 : false),
  })
  const phase = q.data ? wechatPhase(q.data) : undefined
  // 扫码弹窗里绑定完成：提示并关闭
  const wasScanning = useRef(false)
  useEffect(() => {
    if (!scanOpen) return
    if (phase === 'scanning' || phase === 'scanned') wasScanning.current = true
    if (phase === 'bound' && wasScanning.current) {
      wasScanning.current = false
      setScanOpen(false)
      void message.success(t('assistantWechat.success'))
    }
    if (phase === 'unbound' && wasScanning.current) {
      wasScanning.current = false
      setScanOpen(false) // 二维码多次过期等：回到面板显示原因
    }
  }, [phase, scanOpen, message, t])

  const run = async (fn: () => Promise<WechatView>, ok?: string) => {
    setBusy(true)
    try {
      const next = await fn()
      qc.setQueryData(WECHAT_KEY, next)
      if (ok) void message.success(ok)
      return next
    } catch (e) {
      void message.error(errorText(t, e))
      return undefined
    } finally {
      setBusy(false)
    }
  }

  if (!q.data) return null
  const pending = q.data.binding?.status === 'pending' ? q.data.binding : undefined
  return (
    <>
      <WechatPanelView
        view={q.data}
        busy={busy}
        onBind={() =>
          void run(() => bindWechat(client, idem())).then((v) => {
            if (v?.binding?.status === 'pending') {
              wasScanning.current = true
              setScanOpen(true)
            }
          })
        }
        onUnbind={() => void run(() => unbindWechat(client, idem()), t('assistantWechat.unbound'))}
        onNotify={(notify) => void run(() => updateWechat(client, { notify }, idem()))}
      />
      <Modal
        open={scanOpen}
        title={t('assistantWechat.dialogTitle')}
        footer={null}
        width={360}
        destroyOnHidden
        onCancel={() => {
          setScanOpen(false)
          wasScanning.current = false
          if (pending) void run(() => unbindWechat(client, idem())) // 取消扫码；已绑定的旧微信只在新绑定确认后才替换，不受影响
        }}
      >
        {pending ? <WechatScanView binding={pending} /> : null}
      </Modal>
    </>
  )
}

/** 绑定面板（纯展示，便于测试）。 */
export function WechatPanelView({
  view,
  busy,
  onBind,
  onUnbind,
  onNotify,
}: {
  view: WechatView
  busy: boolean
  onBind: () => void
  onUnbind: () => void
  onNotify: (notify: boolean) => void
}) {
  const { t } = useTranslation()
  const fmt = useDateTime()
  const phase = wechatPhase(view)
  const b = view.binding
  const hasBinding = b?.status === 'active'
  // 管理员未开启：仍显示入口并说明原因（员工否则不知道有这个功能）
  if (phase === 'unavailable' && !hasBinding) {
    return (
      <section data-zk="assistant-settings-wechat" style={section}>
        <span style={label}>
          <WechatOutlined style={{ color: cssVar('color.textTertiary'), marginInlineEnd: tokens.space[1] }} />
          {t('assistantWechat.title')}
        </span>
        <span style={hint}>{t('assistantWechat.notEnabled')}</span>
      </section>
    )
  }

  const unbindButton = (
    <ConfirmButton
      size="small"
      danger
      type="text"
      data-action="assistant-wechat-unbind"
      disabled={busy}
      confirm={{ title: t('assistantWechat.unbindConfirm') }}
      onConfirm={onUnbind}
    >
      {t('assistantWechat.unbind')}
    </ConfirmButton>
  )
  const problem = b?.problem ? t(`assistantWechat.problem.${b.problem}`) : ''

  return (
    <section data-zk="assistant-settings-wechat" style={section}>
      <span style={label}>
        <WechatOutlined style={{ color: cssVar('color.success'), marginInlineEnd: tokens.space[1] }} />
        {t('assistantWechat.title')}
      </span>
      {phase === 'unavailable' ? (
        <>
          <Alert type="info" showIcon title={t('assistantWechat.paused')} />
          <div>{unbindButton}</div>
        </>
      ) : phase === 'bound' && b ? (
        <>
          <div style={row} data-zk="assistant-wechat-bound">
            <span>{t('assistantWechat.bound')}</span>
            {b.boundAt && <span style={hint}>{t('assistantWechat.boundAt', { time: fmt(b.boundAt) })}</span>}
            <span style={{ marginInlineStart: 'auto' }}>{unbindButton}</span>
          </div>
          {b.lastInboundAt && (
            <span style={hint}>{t('assistantWechat.lastActive', { time: fmt(b.lastInboundAt) })}</span>
          )}
          <div style={row}>
            <Switch
              size="small"
              data-action="assistant-wechat-notify"
              aria-labelledby="assistant-wechat-notify-label"
              checked={b.notify}
              disabled={busy}
              onChange={onNotify}
            />
            <span id="assistant-wechat-notify-label">{t('assistantWechat.notify')}</span>
          </div>
          <span style={hint}>{t('assistantWechat.notifyHint')}</span>
          {problem && <Alert type="warning" showIcon title={problem} data-zk="assistant-wechat-problem" />}
          <span style={hint}>{t('assistantWechat.safety')}</span>
        </>
      ) : (
        <>
          <span style={hint}>{t('assistantWechat.intro')}</span>
          <span style={hint}>{t('assistantWechat.safety')}</span>
          {problem && <Alert type="warning" showIcon title={problem} data-zk="assistant-wechat-problem" />}
          <div>
            <Button data-action="assistant-wechat-bind" icon={<WechatOutlined />} loading={busy} onClick={onBind}>
              {phase === 'expired' ? t('assistantWechat.rebind') : t('assistantWechat.bind')}
            </Button>
          </div>
        </>
      )}
    </section>
  )
}

/** 扫码弹窗内容：二维码 + 进度。 */
export function WechatScanView({ binding }: { binding: WechatBinding }) {
  const { t } = useTranslation()
  const state = binding.qrState
  const text =
    state === 'scaned'
      ? t('assistantWechat.scanDone')
      : state === 'need_verify'
        ? t('assistantWechat.scanVerify')
        : t('assistantWechat.scanWait')
  return (
    <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', gap: tokens.space[3] }}>
      <div data-zk="assistant-wechat-qr" data-qr-state={state ?? 'wait'}>
        <QRCode value={binding.qrUrl ?? ''} size={220} status={state === 'scaned' ? 'scanned' : 'active'} />
      </div>
      <span data-zk="assistant-wechat-scan-state" style={{ fontWeight: tokens.font.weight.medium }}>
        {text}
      </span>
      <span style={hint}>{state === 'scaned' ? t('assistantWechat.tryIt') : t('assistantWechat.qrExpires')}</span>
    </div>
  )
}
