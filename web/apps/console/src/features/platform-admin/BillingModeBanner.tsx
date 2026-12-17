import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, tokens } from '@zeokeel/ui'
import { Alert, Button, Modal, Skeleton, Typography } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { setBillingEnabled, useReadiness } from './aiAdminQueries.ts'
import { billingEnableCheck, READINESS_KEY, type ReadinessOutput } from './readinessLogic.ts'

/** 开启 / 关闭计费的确认弹窗：开启前列出检查结果，阻塞项未处理时「开启」不可点（ADR-210）。 */
export function BillingModeDialog({
  mode,
  readiness,
  onClose,
}: {
  mode: 'enable' | 'disable'
  readiness: ReadinessOutput | undefined
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, busy, message } = useAction()
  const check = readiness ? billingEnableCheck(readiness) : undefined
  const submit = () =>
    void run(async () => {
      await setBillingEnabled(client, mode === 'enable', idem())
      void message.success(t(mode === 'enable' ? 'billingView.enable.done' : 'billingView.enable.disabled'))
      void qc.invalidateQueries({ queryKey: READINESS_KEY })
      onClose()
    })
  if (mode === 'disable') {
    return (
      <Modal
        open
        title={t('billingView.enable.disableTitle')}
        onCancel={onClose}
        okText={t('billingView.enable.disableConfirm')}
        okButtonProps={{ loading: busy, 'data-action': 'billing-disable-confirm' } as never}
        onOk={submit}
        destroyOnHidden
      >
        <Typography.Paragraph>{t('billingView.enable.disableDesc')}</Typography.Paragraph>
      </Modal>
    )
  }
  return (
    <Modal open title={t('billingView.enable.title')} onCancel={onClose} footer={null} destroyOnHidden>
      <div data-zk="billing-enable-dialog" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
        <Typography.Text strong>{t('billingView.enable.checkTitle')}</Typography.Text>
        {!check ? (
          <Skeleton active paragraph={{ rows: 2 }} />
        ) : check.problems.length === 0 ? (
          <Alert type="success" showIcon title={t('billingView.enable.allGood')} data-zk="billing-enable-ok" />
        ) : (
          check.problems.map((p) => (
            <Alert
              key={p.key}
              type="error"
              showIcon
              data-zk={`billing-enable-problem-${p.key}`}
              title={
                p.key === 'price'
                  ? p.models?.length
                    ? t('billingView.enable.priceProblem', { models: p.models.join('、') })
                    : t('billingView.enable.priceProblemNoName')
                  : t('billingView.enable.budgetProblem')
              }
              action={
                <Link to={p.href} onClick={onClose}>
                  {t('billingView.enable.fix')}
                </Link>
              }
            />
          ))
        )}
        <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
          {t('billingView.enable.consequence')} {t('billingView.enable.deptHint')}
        </Typography.Paragraph>
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: tokens.space[2] }}>
          <Button onClick={onClose}>{t('billing.dialog.cancel')}</Button>
          <Button
            type="primary"
            data-action="billing-enable-confirm"
            disabled={!check?.canEnable}
            title={check && !check.canEnable ? t('billingView.enable.blocked') : undefined}
            loading={busy}
            onClick={submit}
          >
            {t('billingView.enable.confirm')}
          </Button>
        </div>
      </div>
    </Modal>
  )
}

/**
 * 计费模式横幅：关闭时常驻「当前只记录用量，不拦截」+ 开启入口；开启时一行说明 + 关闭入口。
 * 只有平台管理员能读到模式（platform.agent.readiness）；其他角色不显示。
 */
export function BillingModeBanner({ enabled }: { enabled: boolean }) {
  const { t } = useTranslation()
  const q = useReadiness(enabled)
  const [dialog, setDialog] = useState<'enable' | 'disable' | null>(null)
  if (!enabled) return null
  if (q.isPending) return <Skeleton active title={false} paragraph={{ rows: 1 }} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  const metering = q.data.billingMode !== 'enforcing'
  return (
    <>
      <Alert
        data-zk="billing-mode"
        data-mode={metering ? 'metering' : 'enforcing'}
        type={metering ? 'info' : 'success'}
        showIcon
        title={t(metering ? 'billingView.mode.meteringTitle' : 'billingView.mode.enforcingTitle')}
        description={
          // 按钮放在说明下方：窄屏（375）时说明不会被右侧按钮挤成一列
          <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', gap: tokens.space[3] }}>
            <span style={{ color: cssVar('color.textSecondary') }}>
              {t(metering ? 'billingView.mode.meteringDesc' : 'billingView.mode.enforcingDesc')}
            </span>
            {metering ? (
              <Button type="primary" data-action="billing-enable" onClick={() => setDialog('enable')}>
                {t('billingView.mode.enable')}
              </Button>
            ) : (
              <Button data-action="billing-disable" onClick={() => setDialog('disable')}>
                {t('billingView.mode.disable')}
              </Button>
            )}
          </div>
        }
      />
      {dialog && <BillingModeDialog mode={dialog} readiness={q.data} onClose={() => setDialog(null)} />}
    </>
  )
}
