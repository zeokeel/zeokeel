// DSL 编辑器的 Schema 与错误标记（规格第 12.5 节）。

export type KindSchema = Record<string, unknown>

export interface DslSchema {
  type: 'object'
  required: string[]
  properties: { kind: { enum: string[] } }
  allOf: Array<{ if: { properties: { kind: { const: string } }; required: ['kind'] }; then: KindSchema }>
}

/** combinedDslSchema 把 <app>.dsl.schema 返回的各 kind 的 JSON Schema 合成一个按 kind 分派的 Schema，供 monaco-yaml 补全和校验。 */
export function combinedDslSchema(kinds: Readonly<Record<string, KindSchema>>): DslSchema {
  const names = Object.keys(kinds)
  return {
    type: 'object',
    required: ['apiVersion', 'kind', 'metadata'],
    properties: { kind: { enum: names } },
    allOf: names.map((k) => ({
      if: { properties: { kind: { const: k } }, required: ['kind'] as ['kind'] },
      then: kinds[k] ?? {},
    })),
  }
}

/** draft.validate 返回的一条错误（行列号从 1 开始；缺失时标在第一行）。 */
export interface DslError {
  line?: number
  column?: number
  message: string
}

/** Monaco 的 IMarkerData 子集；severity 8 = MarkerSeverity.Error。 */
export interface Marker {
  startLineNumber: number
  startColumn: number
  endLineNumber: number
  endColumn: number
  message: string
  severity: 8
}

export function toMarkers(errors: readonly DslError[]): Marker[] {
  return errors.map((e) => {
    const line = e.line && e.line > 0 ? e.line : 1
    const col = e.column && e.column > 0 ? e.column : 1
    return {
      startLineNumber: line,
      startColumn: col,
      endLineNumber: line,
      endColumn: 1000,
      message: e.message,
      severity: 8,
    }
  })
}
