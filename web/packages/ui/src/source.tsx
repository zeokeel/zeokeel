import { createContext, type ReactNode, useContext } from 'react'
import type { Option } from './options.ts'

/** 选择器的对象：人员、部门、记录。 */
export type EntityKind = 'user' | 'department' | 'record'

/** 记录选择的目标对象（x-zeokeel-ref）。 */
export interface RecordTarget {
  object: string
  /** 跨应用引用的应用 key（P1）。 */
  app?: string
  /** 级联选择的等值条件：<目标对象字段> → 值（x-zeokeel-ref.match，ADR-051）；与搜索条件同时满足。 */
  where?: Readonly<Record<string, unknown>>
}

/** 附件字段（<app>.file.upload 的 object 与 field，第 13.1.3 节）。 */
export interface FileTarget {
  object: string
  field: string
}

/**
 * 选择器与上传的数据来源。界面组件不直接调用能力，由渲染器注入实现（规格第 12.2 节 packages/ui）。
 */
export interface PickerSource {
  /** 按关键字搜索。 */
  search(kind: EntityKind, q: string, target?: RecordTarget, signal?: AbortSignal): Promise<Option[]>
  /** 把已选 ID 解析为显示名。 */
  resolve(kind: EntityKind, ids: readonly string[], target?: RecordTarget, signal?: AbortSignal): Promise<Option[]>
  /** 上传文件，返回文件 ID。 */
  upload(target: FileTarget, file: File, signal?: AbortSignal): Promise<{ id: string; name: string }>
}

const Ctx = createContext<PickerSource | null>(null)

export function PickerSourceProvider({ source, children }: { source: PickerSource; children: ReactNode }) {
  return <Ctx.Provider value={source}>{children}</Ctx.Provider>
}

export function usePickerSource(): PickerSource {
  const s = useContext(Ctx)
  if (!s) throw new Error('缺少 PickerSourceProvider')
  return s
}
