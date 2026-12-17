import { renameField } from '../object.ts'
import { findManualRefs, type ManualRef, renameFieldEverywhere } from '../references.ts'
import type { DesignerProps } from './types.ts'

/** renameFieldVia 字段改名：有 editSource 时同步整份源文本中的引用并报告需要手动确认的位置，否则只改对象自身。 */
export function renameFieldVia(
  p: Pick<DesignerProps, 'edit' | 'editSource'>,
  object: string,
  from: string,
  to: string,
  onManualRefs?: (refs: ManualRef[]) => void,
): boolean {
  if (p.editSource) {
    let refs: ManualRef[] = []
    const ok = p.editSource((text) => {
      const out = renameFieldEverywhere(text, object, from, to)
      refs = findManualRefs(out, from)
      return out
    })
    if (ok) onManualRefs?.(refs)
    return ok
  }
  return p.edit((d) => renameField(d, from, to))
}
