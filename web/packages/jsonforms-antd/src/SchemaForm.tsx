import type { JsonSchema, UISchemaElement, ValidationMode } from '@jsonforms/core'
import { JsonForms } from '@jsonforms/react'
import { useTranslation } from '@zeokeel/i18n'
import type { ErrorObject } from 'ajv'
import { Form } from 'antd'
import { useMemo, useState } from 'react'
import { createAjv } from './ajv.ts'
import type { FormConfig } from './config.ts'
import { ajvMessage } from './messages.ts'
import { antdRenderers } from './renderers.ts'
import { createDataSync } from './sync.ts'

export interface SchemaFormProps {
  schema: JsonSchema | Record<string, unknown>
  uischema?: UISchemaElement | Record<string, unknown>
  data: Record<string, unknown>
  onChange?: (data: Record<string, unknown>, errors: ErrorObject[]) => void
  config: FormConfig
  /** 后端 fieldErrors 与 CEL 规则错误（instancePath 为 /<字段>）。 */
  additionalErrors?: ErrorObject[]
  readonly?: boolean
  /** 默认 ValidateAndShow。新建表单在首次提交前可用 ValidateAndHide。 */
  validationMode?: ValidationMode
}

const EMPTY: ErrorObject[] = []

/** SchemaForm：JSON Forms（@jsonforms/core 3.9）+ antd 6 渲染器集合 + ajv 2020（第 12.3.2、12.3.3 节）。 */
export function SchemaForm({
  schema,
  uischema,
  data,
  onChange,
  config,
  additionalErrors = EMPTY,
  readonly,
  validationMode = 'ValidateAndShow',
}: SchemaFormProps) {
  const ajv = useMemo(() => createAjv(), [])
  const { t, i18n: lang } = useTranslation()
  // 父组件的 data 落后于表单内部状态时不覆盖控件刚写入的值（见 sync.ts）
  const [sync] = useState(() => createDataSync(data))
  const i18n = useMemo(
    () => ({
      locale: lang.language,
      translate: (_id: string, fallback: string | undefined) => fallback as string,
      translateError: (e: ErrorObject) => ajvMessage(e, (k, o) => t(k, o)),
    }),
    [t, lang.language],
  )
  return (
    <Form layout="vertical" component="div">
      <JsonForms
        schema={schema as JsonSchema}
        uischema={uischema as UISchemaElement | undefined}
        data={data}
        renderers={antdRenderers}
        cells={[]}
        ajv={ajv as never}
        config={config}
        readonly={readonly}
        validationMode={validationMode}
        additionalErrors={additionalErrors}
        i18n={i18n as never}
        middleware={sync.middleware}
        onChange={({ data: d, errors }) => {
          sync.emitted(d)
          onChange?.(d as Record<string, unknown>, (errors ?? []) as ErrorObject[])
        }}
      />
    </Form>
  )
}
