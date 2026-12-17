import type { LocalDiagnostic } from '../diagnostics.ts'
import type { ManualRef } from '../references.ts'
import type { ResourceEntry, YamlDoc } from '../source.ts'

/** 各设计器的公共属性：resource 来自 DSL 文本，edit 修改该资源（写回文本，保留注释与顺序）。 */
export interface DesignerProps<T = Record<string, unknown>> {
  resource: ResourceEntry<T>
  /** 全部资源，用于引用（对象、角色、审批、流转……）。 */
  resources: readonly ResourceEntry[]
  /** 修改该资源；出错时（例如名称冲突）提示并返回 false。 */
  edit: (fn: (doc: YamlDoc) => void) => boolean
  diagnostics: readonly LocalDiagnostic[]
  /** 修改整份源文本（跨资源的修改，例如字段改名同步引用）；出错时提示并返回 false。 */
  editSource?: (fn: (text: string) => string) => boolean
  /** 跨资源修改后报告需要手动确认的位置（例如字段改名后 "*" 权限条目、流程表达式中的旧名）。 */
  onManualRefs?: (refs: ManualRef[]) => void
  /** 跳转到另一个资源（例如关系图中点击对象）。 */
  onOpen?: (kind: string, name: string) => void
}
