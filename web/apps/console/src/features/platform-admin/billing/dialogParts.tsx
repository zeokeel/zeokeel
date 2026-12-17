import { useTranslation } from '@zeokeel/i18n'
import { cssVar, errorText, tokens } from '@zeokeel/ui'
import { Alert, Button } from 'antd'
import type { BillingAccount, BillingPrice, BudgetTarget } from '../billingLogic.ts'

function StatCell({ zk, label, value }: { zk: string; label: string; value: string }) {
  return (
    <div data-zk={zk}>
      <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>{label}</div>
      <div
        style={{
          marginTop: tokens.space[1],
          fontSize: tokens.font.size.md,
          fontWeight: tokens.font.weight.semibold,
          color: cssVar('color.text'),
          fontVariantNumeric: 'tabular-nums',
        }}
      >
        {value}
      </div>
    </div>
  )
}

// ---------- 弹窗：设置预算 / 充值 / 调整 / 价目 ----------

type BudgetDialogState = {
  kind: 'budget'
  target: BudgetTarget
  title: string
  label?: string | undefined
  initialBudget?: number | undefined
  /** 计费关闭时的说明（「当前只记录用量，额度在开启计费后生效」）。 */
  notice?: string | undefined
}
type FundDialogState = {
  kind: 'fund'
  mode: 'topup' | 'adjust'
  account: BillingAccount
  title: string
  label: string
}
type PriceDialogState = { kind: 'price'; price: BillingPrice | null; initialModel?: string | undefined }
type DialogState = BudgetDialogState | FundDialogState | PriceDialogState | null

function DialogButtons({
  submitting,
  submitLabel,
  action,
  onCancel,
  onSubmit,
}: {
  submitting: boolean
  submitLabel: string
  action: string
  onCancel: () => void
  onSubmit: () => void
}) {
  const { t } = useTranslation()
  return (
    <div style={{ display: 'flex', justifyContent: 'flex-end', gap: tokens.space[2], marginTop: tokens.space[4] }}>
      <Button onClick={onCancel} disabled={submitting}>
        {t('billing.dialog.cancel')}
      </Button>
      <Button type="primary" data-action={action} loading={submitting} onClick={onSubmit}>
        {submitLabel}
      </Button>
    </div>
  )
}

function DialogError({ error }: { error: unknown }) {
  const { t } = useTranslation()
  if (error === undefined) return null
  return <Alert type="error" showIcon data-zk="billing-dialog-error" title={errorText(t, error)} />
}

export {
  type BudgetDialogState,
  DialogButtons,
  DialogError,
  type DialogState,
  type FundDialogState,
  type PriceDialogState,
  StatCell,
}
