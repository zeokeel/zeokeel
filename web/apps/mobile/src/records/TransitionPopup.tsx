import { useTranslation } from '@zeokeel/i18n'
import { createAjv } from '@zeokeel/jsonforms-antd'
import { defaultUiSchema, type ObjectSchema, type TransitionInfo, transitionSchema } from '@zeokeel/renderer'
import { Button, Popup } from 'antd-mobile'
import { useMemo, useState } from 'react'
import { formErrors, MobileForm } from '../form/MobileForm.tsx'

const ajv = createAjv()

/** 需要填写信息的流转（requiredFields / input）：弹层表单（同桌面端流转对话框，第 12.3.2 节）。 */
export function TransitionPopup({
  schema,
  object,
  transition,
  onClose,
  onSubmit,
}: {
  schema: ObjectSchema
  object: string
  transition: TransitionInfo
  onClose: () => void
  onSubmit: (values: Record<string, unknown>) => Promise<void>
}) {
  const { t } = useTranslation()
  const s = useMemo(() => transitionSchema(schema, transition), [schema, transition])
  const ui = useMemo(() => defaultUiSchema(s), [s])
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [submitted, setSubmitted] = useState(false)
  const [busy, setBusy] = useState(false)
  return (
    <Popup visible onMaskClick={onClose} bodyStyle={{ maxHeight: '85vh', overflowY: 'auto' }}>
      <div className="m-popup-title">{transition.title ?? transition.name}</div>
      <MobileForm
        schema={s}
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
          onClick={async () => {
            setSubmitted(true)
            if (formErrors(ajv, s, values).length > 0) return
            setBusy(true)
            try {
              await onSubmit(values)
            } finally {
              setBusy(false)
            }
          }}
        >
          {transition.title ?? t('runtime.detail.confirm')}
        </Button>
      </div>
    </Popup>
  )
}
