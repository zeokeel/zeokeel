// 计费「预算与账户」页签的默认额度卡（第 20.6.6 节；设置键由计费引擎定义：billing.default_user_budget /
// billing.default_department_budget，ADR-196）。新员工 / 新部门第一次使用时按默认额度懒开通本月账户。

import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ErrorState, formatMoney, px, tokens } from '@zeokeel/ui'
import { Button, Card, InputNumber, Modal, Skeleton, Typography } from 'antd'
import { useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { BILLING_DEFAULTS_KEY, billingDefaultsFrom, saveBillingDefaults, useBillingDefaults } from './aiAdminQueries.ts'
import { READINESS_KEY } from './readinessLogic.ts'

export function BillingDefaultsCard({
  editable,
  currency = 'CNY',
  metering,
}: {
  /** 只有平台管理员能改（settings.update）。 */
  editable: boolean
  currency?: string
  metering: boolean
}) {
  const { t } = useTranslation()
  const q = useBillingDefaults(editable)
  const [open, setOpen] = useState(false)
  if (!editable) return null
  const v = billingDefaultsFrom(q.data?.settings)
  const show = (n: number | undefined) => (n === undefined ? t('billingView.defaults.none') : formatMoney(n, currency))
  return (
    <Card
      data-zk="billing-defaults"
      title={t('billingView.defaults.title')}
      extra={
        <Button data-action="billing-defaults-edit" disabled={q.isPending} onClick={() => setOpen(true)}>
          {t('billingView.defaults.edit')}
        </Button>
      }
    >
      <Typography.Paragraph type="secondary" style={{ marginTop: 0, fontSize: tokens.font.size.xs }}>
        {t('billingView.defaults.hint')}
        {metering && ` ${t('billingView.defaults.meteringHint')}`}
      </Typography.Paragraph>
      {q.isPending ? (
        <Skeleton active title={false} paragraph={{ rows: 1 }} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: `${px(tokens.space[3])} ${px(tokens.space[6])}` }}>
          <div>
            <Typography.Text type="secondary">{t('billingView.defaults.user')}</Typography.Text>
            <div className="zk-tabular" data-zk="billing-default-user" style={{ fontSize: tokens.font.size.lg }}>
              {show(v.user)}
            </div>
          </div>
          <div>
            <Typography.Text type="secondary">{t('billingView.defaults.department')}</Typography.Text>
            <div className="zk-tabular" data-zk="billing-default-department" style={{ fontSize: tokens.font.size.lg }}>
              {show(v.department)}
            </div>
          </div>
        </div>
      )}
      {open && <DefaultsDialog initial={v} onClose={() => setOpen(false)} />}
    </Card>
  )
}

function DefaultsDialog({
  initial,
  onClose,
}: {
  initial: { user?: number; department?: number }
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { run, busy, message } = useAction()
  const [user, setUser] = useState<number | null>(initial.user ?? null)
  const [dept, setDept] = useState<number | null>(initial.department ?? null)
  const submit = () =>
    void run(async () => {
      await saveBillingDefaults(client, { user: user ?? 0, department: dept ?? 0 }, idem())
      void message.success(t('billingView.defaults.saved'))
      void qc.invalidateQueries({ queryKey: BILLING_DEFAULTS_KEY })
      void qc.invalidateQueries({ queryKey: READINESS_KEY })
      onClose()
    })
  return (
    <Modal
      open
      title={t('billingView.defaults.title')}
      onCancel={onClose}
      onOk={submit}
      okText={t('billingView.defaults.save')}
      okButtonProps={{ loading: busy, 'data-action': 'billing-defaults-save' } as never}
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
          {t('billingView.defaults.user')}
          <InputNumber
            data-field="default-user-budget"
            aria-label={t('billingView.defaults.user')}
            min={0}
            precision={2}
            style={{ width: '100%' }}
            value={user}
            onChange={(n) => setUser(n)}
            placeholder={t('billingView.defaults.none')}
          />
        </div>
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
          {t('billingView.defaults.department')}
          <InputNumber
            data-field="default-department-budget"
            aria-label={t('billingView.defaults.department')}
            min={0}
            precision={2}
            style={{ width: '100%' }}
            value={dept}
            onChange={(n) => setDept(n)}
            placeholder={t('billingView.defaults.none')}
          />
        </div>
      </div>
    </Modal>
  )
}
