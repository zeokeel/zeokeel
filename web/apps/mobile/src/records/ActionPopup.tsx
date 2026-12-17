// 移动端自定义动作（ADR-050）：参数弹层 → 确认 → 调用能力 → 结果 / 失败提示（ADR-041），规则同桌面端。
import { useTranslation } from '@zeokeel/i18n'
import { createAjv } from '@zeokeel/jsonforms-antd'
import {
  actionArgs,
  capabilityId,
  confirmMessage,
  defaultUiSchema,
  formatValue,
  isPendingApproval,
  type NamedAction,
  needsInput,
  outputItems,
  type UiManifest,
  useApiClient,
  useFormatOptions as useFormat,
} from '@zeokeel/renderer'
import { errorText } from '@zeokeel/ui'
import { Button, Dialog, Popup, Toast } from 'antd-mobile'
import { type ReactNode, useMemo, useState } from 'react'
import { idem } from '../client.ts'
import { formErrors, MobileForm } from '../form/MobileForm.tsx'
import { ConversionPopup } from './RecordOpsPopups.tsx'

const ajv = createAjv()

/**
 * useMobileActionRunner：start(动作) 对当前记录执行；element 为参数弹层。
 * 单据转换（kind = conversion）打开转换弹层，成功后提示 "已生成<目标对象>" 并经 onOpen 打开新单据（ADR-118）。
 */
export function useMobileActionRunner({
  app,
  object,
  id,
  onDone,
  m,
  onOpen,
}: {
  app: string
  object: string
  id: string
  onDone: () => void
  m?: UiManifest | undefined
  onOpen?: (object: string, id: string) => void
}): { start: (a: NamedAction) => void; element: ReactNode } {
  const { t } = useTranslation()
  const client = useApiClient()
  const fmt = useFormat()
  const [input, setInput] = useState<NamedAction | null>(null)
  const [convert, setConvert] = useState<NamedAction | null>(null)

  const execute = async (a: NamedAction, values: Record<string, unknown>) => {
    try {
      const r = await client.call(
        capabilityId(app, object, a.name),
        actionArgs(id, values),
        a.kind === 'mutation' ? idem() : {},
      )
      setInput(null)
      const items = outputItems(a, r)
      if (isPendingApproval(r)) Toast.show({ icon: 'success', content: t('form.approvalSubmitted') })
      else if (items.length > 0) {
        void Dialog.alert({
          title: t('runtime.action.resultTitle', { action: a.title }),
          confirmText: t('runtime.action.close'),
          content: (
            <div data-action-output>
              {items.map(({ field, value }) => (
                <div key={field.name} className="m-row">
                  <span>{field.title}</span>
                  <span className="m-value">{formatValue(field, value, fmt) || '—'}</span>
                </div>
              ))}
            </div>
          ),
        })
      } else Toast.show({ icon: 'success', content: t('runtime.action.done', { action: a.title }) })
      onDone()
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    }
  }

  const confirmThen = async (a: NamedAction, values: Record<string, unknown>) => {
    const text = confirmMessage(a, (action) => t('runtime.action.confirmGeneric', { action }))
    if (text) {
      const ok = await Dialog.confirm({
        title: t('runtime.action.confirmTitle'),
        content: <span data-action-confirm-text>{text}</span>,
        confirmText: a.title,
        cancelText: t('common.cancel'),
      })
      if (!ok) return
    }
    await execute(a, values)
  }

  const start = (a: NamedAction) => {
    if (a.kind === 'conversion') {
      if (m) setConvert(a)
      return
    }
    if (needsInput(a)) setInput(a)
    else void confirmThen(a, {})
  }

  const element = (
    <>
      {input && (
        <ActionInputPopup
          object={object}
          action={input}
          onClose={() => setInput(null)}
          onSubmit={(values) => confirmThen(input, values)}
        />
      )}
      {convert && m && (
        <ConversionPopup
          app={app}
          m={m}
          action={convert}
          id={id}
          onClose={() => setConvert(null)}
          onDone={(to, newId) => {
            setConvert(null)
            Toast.show({
              icon: 'success',
              content: t('lines.convertSucceeded', { target: m.objects[to]?.title ?? to }),
            })
            onDone()
            if (newId && onOpen) onOpen(to, newId)
          }}
        />
      )}
    </>
  )
  return { start, element }
}

function ActionInputPopup({
  object,
  action,
  onClose,
  onSubmit,
}: {
  object: string
  action: NamedAction
  onClose: () => void
  onSubmit: (values: Record<string, unknown>) => Promise<void>
}) {
  const { t } = useTranslation()
  const schema = useMemo(() => action.input ?? { type: 'object' as const, properties: {} }, [action])
  const ui = useMemo(() => defaultUiSchema(schema), [schema])
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [submitted, setSubmitted] = useState(false)
  const [busy, setBusy] = useState(false)
  return (
    <Popup visible onMaskClick={onClose} bodyStyle={{ maxHeight: '85vh', overflowY: 'auto' }}>
      <div className="m-popup-title">{action.title}</div>
      {action.description && <div className="m-hint">{action.description}</div>}
      <MobileForm
        schema={schema}
        uischema={ui}
        data={values}
        onChange={setValues}
        ajv={ajv}
        object={object}
        showErrors={submitted}
      />
      <div className="m-footer">
        <Button
          block
          color="primary"
          loading={busy}
          data-action="action-submit"
          onClick={async () => {
            setSubmitted(true)
            if (formErrors(ajv, schema, values).length > 0) return
            setBusy(true)
            try {
              await onSubmit(values)
            } finally {
              setBusy(false)
            }
          }}
        >
          {t('runtime.action.run')}
        </Button>
      </div>
    </Popup>
  )
}
