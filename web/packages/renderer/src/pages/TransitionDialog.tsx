import { useTranslation } from '@zeokeel/i18n'
import { SchemaForm } from '@zeokeel/jsonforms-antd'
import type { ErrorObject } from 'ajv'
import { Modal } from 'antd'
import { useMemo, useState } from 'react'
import type { TransitionInfo } from '../manifest.ts'
import type { ObjectSchema } from '../schema.ts'
import { transitionSchema } from '../viewmodel.ts'

function TransitionDialog({
  schema,
  object,
  transition,
  onCancel,
  onSubmit,
}: {
  schema: ObjectSchema
  object: string
  transition: TransitionInfo
  onCancel: () => void
  onSubmit: (values: Record<string, unknown>) => Promise<void>
}) {
  const { t } = useTranslation()
  const commentTitle = t('form.comment')
  const s = useMemo(() => transitionSchema(schema, transition, commentTitle), [schema, transition, commentTitle])
  const [values, setValues] = useState<Record<string, unknown>>({})
  const [errs, setErrs] = useState<ErrorObject[]>([])
  const [busy, setBusy] = useState(false)
  return (
    <Modal
      open
      title={transition.title ?? transition.name}
      confirmLoading={busy}
      onCancel={onCancel}
      onOk={async () => {
        if (errs.length > 0) return
        setBusy(true)
        try {
          await onSubmit(values)
        } finally {
          setBusy(false)
        }
      }}
      okText={transition.title ?? t('runtime.detail.confirm')}
    >
      <SchemaForm
        schema={s}
        data={values}
        config={{ object, mode: 'edit' }}
        onChange={(d, e) => {
          setValues(d)
          setErrs(e)
        }}
      />
    </Modal>
  )
}

export { TransitionDialog }
