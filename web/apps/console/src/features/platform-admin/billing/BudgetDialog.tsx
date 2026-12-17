import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, FormField, tokens } from '@zeokeel/ui'
import { Alert, App, Input, Modal, Radio } from 'antd'
import { useId, useState } from 'react'
import { DepartmentSelect, UserSearchSelect } from '../../../shared/pickers.tsx'
import { idem } from '../../../shared/useAction.ts'
import {
  type BillingRole,
  type BudgetFormErrors,
  type BudgetTarget,
  budgetPayload,
  periodMonth,
  setAccountBudget,
} from '../billingLogic.ts'
import { type BudgetDialogState, DialogButtons, DialogError, StatCell } from './dialogParts.tsx'

/** 设置预算：组织（当前账期）、已有账户（沿用其账期）、新账户（部门/用户，当前账期）；错误行内展示，失败保留输入。 */
function BudgetDialog({
  state,
  currentPeriod,
  role,
  scopeDepts,
  onClose,
  onSaved,
}: {
  state: BudgetDialogState
  currentPeriod: string
  role: BillingRole
  scopeDepts: ReadonlySet<string> | undefined
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const [ownerType, setOwnerType] = useState<'department' | 'user'>(
    state.target.kind === 'new' ? state.target.ownerType : 'department',
  )
  const [ownerId, setOwnerId] = useState<string | undefined>(
    state.target.kind === 'new' ? state.target.ownerId : undefined,
  )
  const [budgetText, setBudgetText] = useState(state.initialBudget !== undefined ? String(state.initialBudget) : '')
  const [errors, setErrors] = useState<BudgetFormErrors>({})
  const [serverErrors, setServerErrors] = useState<{ budget?: string; owner?: string }>({})
  const [submitError, setSubmitError] = useState<unknown>(undefined)
  const [submitting, setSubmitting] = useState(false)
  const deptId = useId()
  const budgetId = useId()

  const target: BudgetTarget = state.target.kind === 'new' ? { kind: 'new', ownerType, ownerId } : state.target
  const period = state.target.kind === 'account' ? state.target.account.period : currentPeriod
  const effectivePeriodMonth = periodMonth(period)
  const budgetError =
    serverErrors.budget ??
    (errors.budget
      ? t(
          errors.budget === 'required'
            ? 'billing.dialog.budgetRequired'
            : errors.budget === 'negative'
              ? 'billing.dialog.budgetNegative'
              : 'billing.dialog.amountInvalid',
        )
      : undefined)
  const ownerError = serverErrors.owner ?? (errors.owner === 'required' ? t('billing.dialog.ownerRequired') : undefined)
  const hint = role === 'dept' ? t('billing.dialog.budgetOrgAdminHint') : t('billing.dialog.budgetHint')

  const submit = async () => {
    setSubmitError(undefined)
    setServerErrors({})
    const built = budgetPayload(target, budgetText, currentPeriod)
    if (!built.ok) {
      setErrors(built.errors)
      return
    }
    setErrors({})
    setSubmitting(true)
    try {
      await setAccountBudget(client, built.input, idem())
      void message.success(t('billing.dialog.budgetDone'))
      onSaved()
      onClose()
    } catch (e) {
      if (e instanceof ApiError && e.fieldErrors.length > 0) {
        const next: { budget?: string; owner?: string } = {}
        let leftover = false
        for (const fe of e.fieldErrors) {
          if (fe.field === 'budget') next.budget = fe.message
          else if (fe.field === 'ownerId' || fe.field === 'ownerType') next.owner = fe.message
          else leftover = true
        }
        setServerErrors(next)
        if (leftover || (!next.budget && !next.owner)) setSubmitError(e)
      } else {
        setSubmitError(e)
      }
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Modal open title={state.title} width={560} onCancel={onClose} footer={null} destroyOnHidden maskClosable={false}>
      <div data-zk="budget-dialog" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
        {state.notice && <Alert type="info" showIcon data-zk="budget-dialog-notice" title={state.notice} />}
        {state.target.kind === 'new' ? (
          <>
            <FormField label={t('billing.dialog.ownerType')}>
              <Radio.Group
                aria-label={t('billing.dialog.ownerType')}
                value={ownerType}
                options={[
                  { value: 'department', label: t('billing.accounts.ownerDepartment') },
                  ...(role === 'full' ? [{ value: 'user', label: t('billing.accounts.ownerUser') }] : []),
                ]}
                onChange={(e) => {
                  setOwnerType(e.target.value as 'department' | 'user')
                  setOwnerId(undefined)
                  setErrors((prev) => ({ ...prev, owner: undefined }))
                  setServerErrors((prev) => ({ ...prev, owner: undefined }))
                }}
              />
            </FormField>
            <FormField label={t('billing.dialog.owner')} required error={ownerError} htmlFor={deptId}>
              {ownerType === 'department' ? (
                <DepartmentSelect
                  id={deptId}
                  aria-label={t('billing.dialog.owner')}
                  placeholder={t('billing.dialog.owner')}
                  value={ownerId ?? null}
                  onChange={(v) => {
                    setOwnerId(typeof v === 'string' ? v : undefined)
                    setErrors((prev) => ({ ...prev, owner: undefined }))
                    setServerErrors((prev) => ({ ...prev, owner: undefined }))
                  }}
                  {...(scopeDepts ? { allowed: scopeDepts } : {})}
                />
              ) : (
                <UserSearchSelect
                  value={ownerId ?? null}
                  onChange={(v) => {
                    setOwnerId(v)
                    setErrors((prev) => ({ ...prev, owner: undefined }))
                    setServerErrors((prev) => ({ ...prev, owner: undefined }))
                  }}
                  placeholder={t('billing.dialog.owner')}
                  aria-label={t('billing.dialog.owner')}
                />
              )}
            </FormField>
          </>
        ) : (
          <div
            style={{
              display: 'flex',
              flexWrap: 'wrap',
              gap: tokens.space[4],
              padding: tokens.space[3],
              borderRadius: tokens.radius.control,
              border: `solid ${cssVar('color.border')}`,
              borderWidth: 1,
              background: cssVar('color.bgLayout'),
            }}
          >
            <StatCell
              zk="budget-dialog-account"
              label={t('billing.dialog.budgetAccountLabel')}
              value={state.label ?? ''}
            />
            <StatCell
              zk="budget-dialog-period"
              label={t('billing.dialog.budgetPeriodLabel')}
              value={effectivePeriodMonth}
            />
          </div>
        )}
        {state.target.kind === 'new' && (
          <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>
            {t('billing.dialog.budgetPeriodLabel')}：{effectivePeriodMonth}
          </div>
        )}
        <FormField label={t('billing.dialog.budgetLabel')} required error={budgetError} hint={hint} htmlFor={budgetId}>
          <Input
            id={budgetId}
            data-zk="budget-input"
            value={budgetText}
            onChange={(e) => {
              setBudgetText(e.target.value)
              setErrors((prev) => ({ ...prev, budget: undefined }))
              setServerErrors((prev) => ({ ...prev, budget: undefined }))
            }}
            disabled={submitting}
            autoComplete="off"
            placeholder="0.00"
            inputMode="decimal"
          />
        </FormField>
        <DialogError error={submitError} />
        <DialogButtons
          submitting={submitting}
          submitLabel={t('billing.dialog.budgetSave')}
          action="budget-save"
          onCancel={onClose}
          onSubmit={() => void submit()}
        />
      </div>
    </Modal>
  )
}

export { BudgetDialog }
