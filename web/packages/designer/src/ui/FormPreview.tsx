// 表单预览：用 renderer 的 RecordForm 按 DSL 中的 UI Schema 渲染（与运行时一致）。数据只保存在本地，
// 选择器（人员、关联记录、附件）不访问后端。
import { createCel } from '@zeokeel/cel'
import {
  defaultUiSchema,
  fieldTypes,
  formSchema,
  type ObjectSchema,
  prepareUiSchema,
  RecordForm,
} from '@zeokeel/renderer'
import { errorText, type PickerSource, PickerSourceProvider } from '@zeokeel/ui'
import { Alert } from 'antd'
import { useMemo, useState } from 'react'
import { useT } from './i18n.ts'

const NO_DATA: PickerSource = {
  search: async () => [],
  resolve: async () => [],
  upload: async () => {
    throw new Error('预览中不能上传文件')
  },
}
const PREVIEW_USER = { id: '00000000-0000-0000-0000-000000000000', roles: [], departments: [] }

export interface FormPreviewProps {
  object: string
  /** 对象的 JSON Schema（DSL 中的 spec.schema）。 */
  schema: Record<string, unknown>
  /** 表单的 UI Schema；省略时为默认布局。 */
  uischema?: unknown
  purpose: 'create' | 'edit' | 'view'
  timeZone?: string
}

export function FormPreview({ object, schema, uischema, purpose, timeZone = 'UTC' }: FormPreviewProps) {
  const t = useT()
  const [data, setData] = useState<Record<string, unknown>>({})
  const raw = schema as unknown as ObjectSchema
  const cel = useMemo(() => createCel({ timeZone }), [timeZone])
  const [error, ui] = useMemo(() => {
    try {
      const src = uischema ?? defaultUiSchema(raw)
      const ctx = { cel, user: PREVIEW_USER, types: fieldTypes(raw), now: () => new Date(), timeZone }
      return [undefined, prepareUiSchema(src, raw, ctx)] as const
    } catch (e) {
      return [errorText(t, e), undefined] as const
    }
  }, [uischema, raw, cel, timeZone, t])
  // 设计器预览没有用户上下文、DSL 字段不带 x-zeokeel-access：显式按可写预览（ADR-238）
  const shaped = useMemo(() => formSchema(raw, { defaultAccess: 'write' }), [raw])
  return (
    <div data-testid="form-preview">
      {error !== undefined || !ui ? (
        <Alert type="error" showIcon title={error} />
      ) : (
        <PickerSourceProvider source={NO_DATA}>
          <RecordForm
            schema={shaped}
            uischema={ui}
            data={data}
            onChange={setData}
            object={object}
            mode={purpose === 'create' ? 'create' : 'edit'}
            onSubmit={() => {}}
          />
        </PickerSourceProvider>
      )}
    </div>
  )
}
