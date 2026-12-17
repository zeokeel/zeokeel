// 站点上的自定义动作按钮（Action，规格第 5.9.1 节、第 12.3.4 节，ADR-050）：显示哪些、执行前要什么、结果怎么列。
import type { ActionInfo, UiManifest, ViewDef } from './manifest.ts'
import { type FieldMeta, fieldsOf } from './schema.ts'

/** 带名字的动作。 */
export interface NamedAction extends ActionInfo {
  name: string
}

/** objectActions：对象的对象级动作（manifest 已按权限过滤）；视图给出 actions 时只取其中列出的，按列出的顺序。 */
export function objectActions(m: UiManifest, object: string, view?: Pick<ViewDef, 'spec'>): NamedAction[] {
  const all = Object.entries(m.actions ?? {})
    .filter(([, a]) => a.object === object)
    .map(([name, a]) => ({ ...a, name }))
  const listed = view?.spec.actions
  if (!listed) return all
  return listed.flatMap((n) => all.filter((a) => a.name === n))
}

/** needsInput：input 有属性时执行前弹出参数表单。 */
export function needsInput(a: ActionInfo): boolean {
  return Object.keys(a.input?.properties ?? {}).length > 0
}

/** confirmMessage：执行前的确认文案：ui.confirmText；risk 为 high / critical 时为通用文案；否则不确认。 */
export function confirmMessage(a: ActionInfo, generic: (title: string) => string): string | undefined {
  if (a.confirmText) return a.confirmText
  return a.risk === 'high' || a.risk === 'critical' ? generic(a.title) : undefined
}

/** canRunOn：选中 count 条记录时能否执行（bulk 的动作 ≥ 1 条，否则恰好 1 条）。 */
export function canRunOn(a: ActionInfo, count: number): boolean {
  return a.bulk ? count >= 1 : count === 1
}

/** actionArgs：对象级动作的输入 {id, ...填写的值}（第 5.9.1 节），省略空值。 */
export function actionArgs(id: string, values: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = { id }
  for (const [k, v] of Object.entries(values)) if (v !== undefined && v !== null && v !== '') out[k] = v
  return out
}

/** outputItems：按 output 的字段顺序列出结果中出现的值（字段显示名来自 output）。 */
export function outputItems(a: ActionInfo, result: unknown): Array<{ field: FieldMeta; value: unknown }> {
  if (!a.output || !result || typeof result !== 'object') return []
  const r = result as Record<string, unknown>
  return fieldsOf(a.output)
    .filter((f) => r[f.name] !== undefined && r[f.name] !== null)
    .map((f) => ({ field: f, value: r[f.name] }))
}

/** 多条执行的结果。 */
export interface BulkResult {
  ok: number
  failures: Array<{ id: string; error: unknown }>
}

/** runEach：逐条（顺序）执行，汇总成功条数与失败原因；一条失败不影响其余。 */
export async function runEach(ids: readonly string[], fn: (id: string) => Promise<unknown>): Promise<BulkResult> {
  const out: BulkResult = { ok: 0, failures: [] }
  for (const id of ids) {
    try {
      await fn(id)
      out.ok++
    } catch (error) {
      out.failures.push({ id, error })
    }
  }
  return out
}

/** summarizeBulk：提示文案的计数。 */
export function summarizeBulk(r: BulkResult): { ok: number; failed: number } {
  return { ok: r.ok, failed: r.failures.length }
}
