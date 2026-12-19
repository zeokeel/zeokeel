import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { FormField, tokens } from '@zeokeel/ui'
import { Alert, App, Input, Modal } from 'antd'
import { useId, useState } from 'react'
import { idem } from '../../../shared/useAction.ts'
import { type BillingPrice, type PriceFormErrors, pricePayload, setModelPrice } from '../billingLogic.ts'
import { DialogButtons, DialogError } from './dialogParts.tsx'

/** 新增/改价：模型 + 输入/输出/缓存单价 + 币种；只立即生效；失败保留输入并行内报错。 */
function PriceDialog({
  price,
  initialModel,
  lockModel = false,
  onClose,
  onSaved,
}: {
  price: BillingPrice | null
  initialModel?: string | undefined
  /** 从模型行打开（"模型与用途" 页，ADR-491）：模型 ID 固定为该模型名，不可修改。 */
  lockModel?: boolean
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const [modelId, setModelId] = useState(price?.modelId ?? initialModel ?? '')
  const [inputPerMtok, setInputPerMtok] = useState(price ? String(price.inputPerMtok) : '')
  const [outputPerMtok, setOutputPerMtok] = useState(price ? String(price.outputPerMtok) : '')
  const [cacheReadPerMtok, setCacheReadPerMtok] = useState(
    price?.cacheReadPerMtok !== null && price?.cacheReadPerMtok !== undefined ? String(price.cacheReadPerMtok) : '',
  )
  const [cacheWritePerMtok, setCacheWritePerMtok] = useState(
    price?.cacheWritePerMtok !== null && price?.cacheWritePerMtok !== undefined ? String(price.cacheWritePerMtok) : '',
  )
  const [currency, setCurrency] = useState(price?.currency ?? 'CNY')
  const [errors, setErrors] = useState<PriceFormErrors>({})
  const [serverErrors, setServerErrors] = useState<Partial<Record<keyof PriceFormErrors, string>>>({})
  const [submitError, setSubmitError] = useState<unknown>(undefined)
  const [submitting, setSubmitting] = useState(false)
  const modelFieldId = useId()
  const inputId = useId()
  const outputId = useId()
  const cacheId = useId()
  const cacheWriteId = useId()
  const currencyId = useId()

  const errFor = (field: keyof PriceFormErrors): string | undefined => {
    if (serverErrors[field]) return serverErrors[field]
    const code = errors[field]
    if (!code) return undefined
    switch (field) {
      case 'modelId':
        return t('billing.priceDialog.modelRequired')
      case 'currency':
        return t('billing.priceDialog.currencyInvalid')
      default:
        return code === 'required' ? t('billing.priceDialog.rateRequired') : t('billing.priceDialog.rateInvalid')
    }
  }
  const clear = (field: keyof PriceFormErrors) => {
    setErrors((prev) => ({ ...prev, [field]: undefined }))
    setServerErrors((prev) => ({ ...prev, [field]: undefined }))
  }

  const submit = async () => {
    setSubmitError(undefined)
    setServerErrors({})
    const built = pricePayload({ modelId, inputPerMtok, outputPerMtok, cacheReadPerMtok, cacheWritePerMtok, currency })
    if (!built.ok) {
      setErrors(built.errors)
      return
    }
    setErrors({})
    setSubmitting(true)
    try {
      await setModelPrice(client, built.input, idem())
      void message.success(t('billing.priceDialog.done'))
      onSaved()
      onClose()
    } catch (e) {
      if (e instanceof ApiError && e.fieldErrors.length > 0) {
        const next: Partial<Record<keyof PriceFormErrors, string>> = {}
        let leftover = false
        for (const fe of e.fieldErrors) {
          if (
            fe.field === 'modelId' ||
            fe.field === 'inputPerMtok' ||
            fe.field === 'outputPerMtok' ||
            fe.field === 'cacheReadPerMtok' ||
            fe.field === 'cacheWritePerMtok' ||
            fe.field === 'currency'
          ) {
            next[fe.field] = fe.message
          } else leftover = true
        }
        setServerErrors(next)
        if (leftover || Object.keys(next).length === 0) setSubmitError(e)
      } else {
        setSubmitError(e)
      }
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <Modal
      open
      title={price ? t('billing.priceDialog.titleEdit') : t('billing.priceDialog.titleNew')}
      width={600}
      onCancel={onClose}
      footer={null}
      destroyOnHidden
      maskClosable={false}
    >
      <div data-zk="price-dialog" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
        <Alert type="info" showIcon title={t('billing.priceDialog.hint')} />
        <FormField
          label={t('billing.priceDialog.model')}
          required
          error={errFor('modelId')}
          hint={t('billing.priceDialog.modelHint')}
          htmlFor={modelFieldId}
        >
          <Input
            id={modelFieldId}
            data-zk="price-model"
            value={modelId}
            onChange={(e) => {
              setModelId(e.target.value)
              clear('modelId')
            }}
            disabled={submitting || lockModel}
            autoComplete="off"
            placeholder="deepseek-v4"
          />
        </FormField>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[3] }}>
          <div style={{ flex: '1 1 0', minWidth: 0 }}>
            <FormField label={t('billing.priceDialog.input')} required error={errFor('inputPerMtok')} htmlFor={inputId}>
              <Input
                id={inputId}
                data-zk="price-input"
                value={inputPerMtok}
                onChange={(e) => {
                  setInputPerMtok(e.target.value)
                  clear('inputPerMtok')
                }}
                disabled={submitting}
                autoComplete="off"
                placeholder="0.00"
                inputMode="decimal"
              />
            </FormField>
          </div>
          <div style={{ flex: '1 1 0', minWidth: 0 }}>
            <FormField
              label={t('billing.priceDialog.output')}
              required
              error={errFor('outputPerMtok')}
              htmlFor={outputId}
            >
              <Input
                id={outputId}
                data-zk="price-output"
                value={outputPerMtok}
                onChange={(e) => {
                  setOutputPerMtok(e.target.value)
                  clear('outputPerMtok')
                }}
                disabled={submitting}
                autoComplete="off"
                placeholder="0.00"
                inputMode="decimal"
              />
            </FormField>
          </div>
        </div>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[3] }}>
          <div style={{ flex: '1 1 0', minWidth: 0 }}>
            <FormField
              label={t('billing.priceDialog.cache')}
              error={errFor('cacheReadPerMtok')}
              hint={t('billing.priceDialog.cacheHint')}
              htmlFor={cacheId}
            >
              <Input
                id={cacheId}
                data-zk="price-cache"
                value={cacheReadPerMtok}
                onChange={(e) => {
                  setCacheReadPerMtok(e.target.value)
                  clear('cacheReadPerMtok')
                }}
                disabled={submitting}
                autoComplete="off"
                placeholder="0.00"
                inputMode="decimal"
              />
            </FormField>
          </div>
          <div style={{ flex: '1 1 0', minWidth: 0 }}>
            <FormField
              label={t('billing.priceDialog.cacheWrite')}
              error={errFor('cacheWritePerMtok')}
              hint={t('billing.priceDialog.cacheWriteHint')}
              htmlFor={cacheWriteId}
            >
              <Input
                id={cacheWriteId}
                data-zk="price-cache-write"
                value={cacheWritePerMtok}
                onChange={(e) => {
                  setCacheWritePerMtok(e.target.value)
                  clear('cacheWritePerMtok')
                }}
                disabled={submitting}
                autoComplete="off"
                placeholder="0.00"
                inputMode="decimal"
              />
            </FormField>
          </div>
          <div style={{ flex: '0 1 28%', minWidth: 0 }}>
            <FormField
              label={t('billing.priceDialog.currency')}
              required
              error={errFor('currency')}
              hint={t('billing.priceDialog.currencyHint')}
              htmlFor={currencyId}
            >
              <Input
                id={currencyId}
                data-zk="price-currency"
                value={currency}
                onChange={(e) => {
                  setCurrency(e.target.value)
                  clear('currency')
                }}
                disabled={submitting}
                autoComplete="off"
                maxLength={3}
                placeholder="CNY"
              />
            </FormField>
          </div>
        </div>
        <DialogError error={submitError} />
        <DialogButtons
          submitting={submitting}
          submitLabel={t('billing.priceDialog.save')}
          action="price-save"
          onCancel={onClose}
          onSubmit={() => void submit()}
        />
      </div>
    </Modal>
  )
}

export { PriceDialog }
