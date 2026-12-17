// 校验诊断（规格第 5.16 节）定位到资源与资源内行号。后端诊断结构见 internal/schema/dsl.Diagnostic。
import { listResources } from './source.ts'
import type { Path } from './yamledit.ts'

export interface Diagnostic {
  severity: 'error' | 'warning'
  step: number
  code: string
  /** 文档序号（0 起）；-1 表示与具体文档无关。 */
  doc: number
  kind?: string
  name?: string
  /** JSON Pointer，相对资源根。 */
  path: string
  line?: number
  column?: number
  message: string
}

export interface LocalDiagnostic extends Diagnostic {
  /** 归属的资源 "<kind>/<name>"；全局诊断没有。 */
  resource?: string
  /** 资源内行号（1 起，对应 YAML 视图中的行）。 */
  localLine?: number
}

/** localizeDiagnostics 把诊断归属到 text 中的资源；text 必须是产生这些诊断的源文本。 */
export function localizeDiagnostics(text: string, diags: readonly Diagnostic[]): LocalDiagnostic[] {
  const rs = listResources(text)
  return diags.map((d) => {
    const r =
      d.kind && d.name ? rs.find((x) => x.kind === d.kind && x.name === d.name) : d.doc >= 0 ? rs[d.doc] : undefined
    const out: LocalDiagnostic = { ...d }
    if (!r) return out
    out.resource = `${r.kind}/${r.name}`
    if (d.line && d.line >= r.startLine) out.localLine = d.line - r.startLine + 1
    return out
  })
}

/** diagnosticsOf 返回一个资源的诊断（DslEditor 的 errors 格式）。 */
export function diagnosticsOf(
  ds: readonly LocalDiagnostic[],
  kind: string,
  name: string,
): { line?: number; column?: number; message: string }[] {
  return ds
    .filter((d) => d.resource === `${kind}/${name}`)
    .map((d) => {
      const e: { line?: number; column?: number; message: string } = { message: d.message }
      if (d.localLine) e.line = d.localLine
      if (d.column) e.column = d.column
      return e
    })
}

/** pointer 把路径转换为 JSON Pointer（RFC 6901）。 */
export function pointer(path: Path): string {
  return path.map((p) => `/${String(p).replace(/~/g, '~0').replace(/\//g, '~1')}`).join('')
}

/** atPointer 返回资源中 path 处及其下级的诊断。 */
export function atPointer(ds: readonly LocalDiagnostic[], kind: string, name: string, path: Path): LocalDiagnostic[] {
  const p = pointer(path)
  return ds.filter((d) => d.resource === `${kind}/${name}` && (d.path === p || d.path.startsWith(`${p}/`)))
}

export function summarize(ds: readonly Pick<Diagnostic, 'severity'>[]): { errors: number; warnings: number } {
  let errors = 0
  let warnings = 0
  for (const d of ds) {
    if (d.severity === 'error') errors++
    else warnings++
  }
  return { errors, warnings }
}
