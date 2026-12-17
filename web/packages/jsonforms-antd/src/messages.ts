// ajv 错误本地化（规格第 12.7 节）：按关键字与参数生成当前语言的文案，代替 ajv 自带的英文 message。
import type { ErrorObject } from 'ajv'

export type Translate = (key: string, options: Record<string, unknown>) => string

const LIMITED = new Set([
  'minLength',
  'maxLength',
  'minimum',
  'maximum',
  'exclusiveMinimum',
  'exclusiveMaximum',
  'multipleOf',
  'minItems',
  'maxItems',
])

const SIMPLE = new Set(['required', 'type', 'pattern', 'uniqueItems', 'enum', 'const', 'additionalProperties'])

const FORMATS = new Set(['email', 'uri', 'date', 'date-time', 'time', 'uuid'])

/** ajvMessage 返回错误的本地化文案；非 ajv 关键字（CEL 规则、后端 fieldErrors 等）保留原 message。 */
export function ajvMessage(e: ErrorObject, t: Translate): string {
  const params = (e.params ?? {}) as Record<string, unknown>
  if (LIMITED.has(e.keyword)) {
    const limit = params.limit ?? params.multipleOf
    return t(`validation.${e.keyword}`, { limit })
  }
  if (SIMPLE.has(e.keyword)) return t(`validation.${e.keyword}`, {})
  if (e.keyword === 'format') {
    const f = String(params.format ?? '')
    return FORMATS.has(f) ? t(`validation.formats.${f}`, {}) : t('validation.format', {})
  }
  return e.message ?? t('validation.invalid', {})
}
