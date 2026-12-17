// 分步构建第 1 步的 "常用对象" 片段库（第 14.7 节）：片段来自模板的对象定义。
import { brandIds } from '@zeokeel/brand'
import { listResources } from '@zeokeel/designer'

export interface ObjectSnippet {
  name: string
  title: string
  /** 可直接以 addResource 插入的 Object 资源。 */
  value: Record<string, unknown>
}

const isRecord = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === 'object' && !Array.isArray(v)

// 依赖其他对象的字段：插入单个对象时去掉，避免引用不存在的对象
const DEPENDENT = [`${brandIds.dslPrefix}ref`, `${brandIds.dslPrefix}rollup`]

function standalone(value: Record<string, unknown>): Record<string, unknown> {
  const v = structuredClone(value)
  if (isRecord(v.metadata)) delete v.metadata.id
  const spec = isRecord(v.spec) ? v.spec : undefined
  const schema = spec && isRecord(spec.schema) ? spec.schema : undefined
  const props = schema && isRecord(schema.properties) ? schema.properties : undefined
  if (props) {
    for (const [k, p] of Object.entries(props)) {
      if (isRecord(p) && DEPENDENT.some((d) => d in p)) delete props[k]
    }
    if (Array.isArray(schema?.required))
      schema.required = schema.required.filter((r) => typeof r === 'string' && r in props)
  }
  return v
}

/** 从若干模板的源文本中取出对象片段；按名称去重，排除当前草稿已有的对象。 */
export function objectSnippets(sources: readonly string[], existing: readonly string[]): ObjectSnippet[] {
  const seen = new Set(existing)
  const out: ObjectSnippet[] = []
  for (const s of sources) {
    for (const r of listResources(s)) {
      if (r.kind !== 'Object' || seen.has(r.name)) continue
      seen.add(r.name)
      const md = isRecord(r.value.metadata) ? r.value.metadata : {}
      out.push({ name: r.name, title: typeof md.title === 'string' ? md.title : r.name, value: standalone(r.value) })
    }
  }
  return out
}
