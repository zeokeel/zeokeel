// 应用基本信息：Application 的 metadata.title（名称）与 metadata.description（描述），第 5.4 节。
// 写入草稿，发布后生效；平台应用记录中的名称与描述只在创建时写入（第 10.13 节），工作室以草稿中的值为准。
import { editResource, listResources, setMetadata } from '@zeokeel/designer'

export interface BasicInfo {
  title: string
  description: string
}

export const TITLE_MAX = 64
export const DESCRIPTION_MAX = 1024

/** 源文本中 Application 的名称与描述（没有时为空串）。 */
export function basicInfoOf(source: string): BasicInfo {
  const app = listResources(source).find((r) => r.kind === 'Application')
  const meta = (app?.value.metadata ?? {}) as { title?: unknown; description?: unknown }
  return {
    title: typeof meta.title === 'string' ? meta.title : '',
    description: typeof meta.description === 'string' ? meta.description : '',
  }
}

/** 把名称与描述写回 Application 文档（保留注释与键顺序；描述为空时删除该键），其他文档原样保留。 */
export function applyBasicInfo(source: string, v: BasicInfo): string {
  const app = listResources(source).find((r) => r.kind === 'Application')
  if (!app) throw new Error('草稿中没有 Application 资源')
  return editResource(source, app.index, (doc) => {
    setMetadata(doc, 'title', v.title.trim())
    setMetadata(doc, 'description', v.description.trim())
  })
}

export type BasicInfoProblem = 'required' | 'tooLong'

export function basicInfoErrors(v: BasicInfo): Partial<Record<keyof BasicInfo, BasicInfoProblem>> {
  const out: Partial<Record<keyof BasicInfo, BasicInfoProblem>> = {}
  const title = v.title.trim()
  if (!title) out.title = 'required'
  else if ([...title].length > TITLE_MAX) out.title = 'tooLong'
  if ([...v.description.trim()].length > DESCRIPTION_MAX) out.description = 'tooLong'
  return out
}
