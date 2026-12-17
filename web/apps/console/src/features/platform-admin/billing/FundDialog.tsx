import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, FormField, tokens } from '@zeokeel/ui'
import { App, Input, Modal } from 'antd'
import { useId, useState } from 'react'
import { idem } from '../../../shared/useAction.ts'
import { adjustAccount, type FundFormErrors, formatCost, fundPayload, topupAccount } from '../billingLogic.ts'
import { DialogButtons, DialogError, type FundDialogState, StatCell } from './dialogParts.tsx'

/** 充值 / 调整预算：金额与备注校验；提交走 428 全局确认；失败保留输入并展示行内错误。 */
function FundDialog({ state, onClose, onSaved }: { state: FundDialogState; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const [amountText, setAmountText] = useState('')
  const [note, setNote] = useState('')
  const [errors, setErrors] = useState<FundFormErrors>({})
  const [serverErrors, setServerErrors] = useState<{ amount?: string; note?: string }>({})
  const [submitError, setSubmitError] = useState<unknown>(undefined)
  const [submitting, setSubmitting] = useState(false)
  const amountId = useId()
  const noteId = useId()

  const amountError =
    serverErrors.amount ??
    (errors.amount
      ? t(
          errors.amount === 'required'
            ? 'billing.dialog.amountRequired'
            : errors.amount === 'positive'
              ? 'billing.dialog.topupPositive'
              : errors.amount === 'zero'
                ? 'billing.dialog.adjustZero'
                : 'billing.dialog.amountInvalid',
        )
      : undefined)
  const noteError = serverErrors.note ?? (errors.note === 'tooLong' ? t('billing.dialog.noteTooLong') : undefined)
  const hint = state.mode === 'topup' ? t('billing.dialog.topupHint') : t('billing.dialog.adjustHint')

  const submit = async () => {
    setSubmitError(undefined)
    setServerErrors({})
    const built = fundPayload(state.mode, state.account.id, amountText, note)
    if (!built.ok) {
      setErrors(built.errors)
      return
    }
    setErrors({})
    setSubmitting(true)
    try {
      if (state.mode === 'topup') await topupAccount(client, built.input, idem())
      else await adjustAccount(client, built.input, idem())
      void message.success(state.mode === 'topup' ? t('billing.dialog.topupDone') : t('billing.dialog.adjustDone'))
      onSaved()
      onClose()
    } catch (e) {
      if (e instanceof ApiError && e.fieldErrors.length > 0) {
        const next: { amount?: string; note?: string } = {}
        let leftover = false
        for (const fe of e.fieldErrors) {
          if (fe.field === 'amount') next.amount = fe.message
          else if (fe.field === 'note') next.note = fe.message
          else leftover = true
        }
        setServerErrors(next)
        if (leftover || (!next.amount && !next.note)) setSubmitError(e)
      } else {
        setSubmitError(e)
      }
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Modal open title={state.title} width={520} onCancel={onClose} footer={null} destroyOnHidden maskClosable={false}>
      <div data-zk="fund-dialog" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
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
          <StatCell zk="fund-dialog-account" label={t('billing.dialog.budgetAccountLabel')} value={state.label} />
          <StatCell
            zk="fund-dialog-budget"
            label={t('billing.dialog.budgetLabel')}
            value={formatCost(state.account.budget, 'CNY')}
          />
        </div>
        <FormField
          label={state.mode === 'topup' ? t('billing.dialog.topupAmount') : t('billing.dialog.adjustAmount')}
          required
          error={amountError}
          hint={hint}
          htmlFor={amountId}
        >
          <Input
            id={amountId}
            data-zk="fund-amount"
            value={amountText}
            onChange={(e) => {
              setAmountText(e.target.value)
              setErrors((prev) => ({ ...prev, amount: undefined }))
              setServerErrors((prev) => ({ ...prev, amount: undefined }))
            }}
            disabled={submitting}
            autoComplete="off"
            placeholder="0.00"
            inputMode="decimal"
          />
        </FormField>
        <FormField
          label={t('billing.dialog.note')}
          error={noteError}
          hint={t('billing.dialog.noteHint')}
          htmlFor={noteId}
        >
          <Input
            id={noteId}
            data-zk="fund-note"
            value={note}
            onChange={(e) => {
              setNote(e.target.value)
              setErrors((prev) => ({ ...prev, note: undefined }))
              setServerErrors((prev) => ({ ...prev, note: undefined }))
            }}
            disabled={submitting}
            autoComplete="off"
            maxLength={500}
          />
        </FormField>
        <DialogError error={submitError} />
        <DialogButtons
          submitting={submitting}
          submitLabel={state.mode === 'topup' ? t('billing.dialog.topupSubmit') : t('billing.dialog.adjustSubmit')}
          action="fund-save"
          onCancel={onClose}
          onSubmit={() => void submit()}
        />
      </div>
    </Modal>
  )
}

export { FundDialog }
