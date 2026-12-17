import type { Option } from '@zeokeel/ui'

/** 传给 JSON Forms 的 config（控件通过 props.config 读取）。 */
export interface FormConfig {
  /** 表单所属对象名（附件上传的 object）。 */
  object: string
  mode: 'create' | 'edit' | 'view'
  /** 已选值的显示名：字段名 → 选项（来自 get 的 expand 或文件信息）。 */
  labels?: Readonly<Record<string, readonly Option[]>>
  /** 拍照水印中的用户名与时区（ADR-098）；省略时水印不含用户、时区取浏览器时区。 */
  device?: { user?: string; timeZone?: string }
}

/** fieldName 取 JSON Forms 数据路径的第一段（对象的字段名）。 */
export function fieldName(path: string): string {
  return path.split('.')[0] ?? path
}

/**
 * labelsFor：path 上已选值的显示名。明细行中的字段（"lines.3.product"）按 "<关系>.<字段>" 查找（同一列共用，
 * 见 @zeokeel/renderer 的 linesFromRecord）。
 */
export function labelsFor(config: unknown, path: string): readonly Option[] | undefined {
  const c = config as Partial<FormConfig> | undefined
  const segs = path.split('.')
  if (segs.length > 2 && /^\d+$/.test(segs[1] ?? '')) {
    return c?.labels?.[segs.filter((x) => !/^\d+$/.test(x)).join('.')]
  }
  return c?.labels?.[fieldName(path)]
}

export function objectOf(config: unknown): string {
  const c = config as Partial<FormConfig> | undefined
  return c?.object ?? ''
}

export function deviceOf(config: unknown): FormConfig['device'] {
  return (config as Partial<FormConfig> | undefined)?.device
}
