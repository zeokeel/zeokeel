// 新建 / 编辑表单的公共接线（桌面端 pages.tsx 与移动端 RecordFormPage 共用，第 12.3.4 节）。
import { type Ajv, schemaErrors, type Translate } from '@zeokeel/jsonforms-antd'
import type { Option } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import type { Access, ObjectSchema } from './schema.ts'
import { toFormData } from './submit.ts'
import { createDefaults, type FormShapeOptions, formSchema } from './uischema.ts'

export interface FormSetup {
  mode: 'create' | 'edit'
  /** 表单形状：状态机字段不出现在表单中（第 5.5.7 节）。 */
  shape: { exclude: string[]; defaultAccess?: Access }
  /** 表单用的 schema：create 时有默认值的字段不必填（与 create 的 inputSchema 一致）。 */
  schema: ObjectSchema
  /** 初始数据：新建时为常量默认值，编辑时取自记录。 */
  initial: { data: Record<string, unknown>; labels: Record<string, Option[]> }
}

/** formSetup：按对象 schema、状态机字段与（编辑时的）记录得到表单 schema 与初始数据。 */
export function formSetup(
  raw: ObjectSchema,
  o: {
    stateMachineField?: string | undefined
    record?: Record<string, unknown> | undefined
    /** 新建时预填的字段值（如从详情页关联区块新建时的关联字段）；不在 schema 中的字段忽略。 */
    prefill?: Record<string, unknown> | undefined
    /** 字段缺少 x-zeokeel-access 时的访问级别（缺省 read，ADR-238）；公开表单等没有用户上下文时传 write。 */
    defaultAccess?: Access | undefined
  },
): FormSetup {
  const mode = o.record ? 'edit' : 'create'
  const shape: FormSetup['shape'] & FormShapeOptions = {
    exclude: o.stateMachineField ? [o.stateMachineField] : [],
    ...(o.defaultAccess ? { defaultAccess: o.defaultAccess } : {}),
  }
  return {
    mode,
    shape,
    schema: formSchema(raw, { ...shape, mode }),
    initial: o.record
      ? toFormData(raw, o.record)
      : { data: { ...createDefaults(raw, shape), ...knownFields(raw, o.prefill) }, labels: {} },
  }
}

/**
 * formBlockers：阻止提交的错误：CEL 规则错误 + JSON Schema（ajv）错误（必填、pattern、长度、范围等，message 已本地化）。
 * 为空才提交；不必等后端报错。
 */
export function formBlockers(
  ajv: Ajv,
  schema: ObjectSchema,
  data: Record<string, unknown>,
  ruleErrors: readonly ErrorObject[],
  t: Translate,
): ErrorObject[] {
  return [...ruleErrors, ...schemaErrors(ajv, schema as Record<string, unknown>, data, t)]
}

function knownFields(raw: ObjectSchema, v: Record<string, unknown> | undefined): Record<string, unknown> {
  if (!v) return {}
  return Object.fromEntries(Object.entries(v).filter(([k]) => Object.hasOwn(raw.properties ?? {}, k)))
}
