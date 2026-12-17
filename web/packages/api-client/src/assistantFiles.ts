// 工作区文件下载、打包与保存为记录附件（第 21.11.3、21.11.4 节，ADR-299～301）。桌面工作台与手机端共用。
import type { ApiClient } from './client.ts'

type Caller = Pick<ApiClient, 'call'>

/** platform.assistant.file.download 的结果：url 为 10 分钟有效的下载地址（相对路径）。 */
export interface AssistantFileDownload {
  url: string
  name: string
  bytes: number
  files: number
  zip: boolean
  expiresAt: string
}

export type AssistantDownloadTarget = { path: string } | { paths: string[] } | { dir: string }

/** 签发下载地址：单个文件流式下载（支持断点续传）；多选或文件夹打包为 zip。 */
export async function requestAssistantDownload(
  client: Caller,
  target: AssistantDownloadTarget,
  opts: { signal?: AbortSignal } = {},
): Promise<AssistantFileDownload> {
  return client.call<AssistantFileDownload>(
    'platform.assistant.file.download',
    { ...target },
    opts.signal ? { signal: opts.signal } : {},
  )
}

export interface AssistantFileAttachInput {
  path: string
  app: string
  object: string
  recordId: string
  field: string
}

export interface AssistantFileAttachResult extends AssistantFileAttachInput {
  fileId: string
  name: string
  bytes: number
  recordTitle?: string
}

/** 把工作区文件保存为记录附件（以本人身份，服务端校验字段可写）。 */
export async function attachAssistantFile(
  client: Caller,
  input: AssistantFileAttachInput,
  opts: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<AssistantFileAttachResult> {
  return client.call<AssistantFileAttachResult>('platform.assistant.file.attach', { ...input }, opts)
}

/** 可保存到的附件字段。 */
export interface AttachField {
  name: string
  title: string
  multiple: boolean
}

/** 有可写附件字段的对象。 */
export interface AttachObject {
  object: string
  title: string
  titleField?: string
  fields: AttachField[]
}

interface ManifestLike {
  objects?: Record<
    string,
    {
      title?: string
      titleField?: string
      schema?: { properties?: Record<string, Record<string, unknown>> }
    }
  >
}

/** 从 <app>.ui.manifest 取出本人可写（x-zeokeel-access = write）的 file / multifile 字段，按清单顺序。 */
export function fileFieldTargets(manifest: ManifestLike | undefined): AttachObject[] {
  const out: AttachObject[] = []
  for (const [object, o] of Object.entries(manifest?.objects ?? {})) {
    const fields: AttachField[] = []
    for (const [name, s] of Object.entries(o.schema?.properties ?? {})) {
      const type = s['x-zeokeel-type']
      if ((type !== 'file' && type !== 'multifile') || s['x-zeokeel-access'] !== 'write') continue
      fields.push({
        name,
        title: typeof s.title === 'string' && s.title ? s.title : name,
        multiple: type === 'multifile',
      })
    }
    if (fields.length === 0) continue
    const t: AttachObject = { object, title: o.title || object, fields }
    if (o.titleField) t.titleField = o.titleField
    out.push(t)
  }
  return out
}

/** 记录搜索结果项。 */
export interface AttachRecordOption {
  id: string
  title: string
}

/** 按标题字段 contains 搜索记录（每次 20 条；关键字为空时取最近的 20 条）。 */
export async function searchAttachRecords(
  client: Caller,
  app: string,
  object: string,
  titleField: string | undefined,
  q: string,
  opts: { signal?: AbortSignal } = {},
): Promise<AttachRecordOption[]> {
  const field = titleField || 'id'
  const args: Record<string, unknown> = { fields: [field], limit: 20 }
  const kw = q.trim()
  if (kw) args.filter = { field, op: 'contains', value: kw }
  const r = await client.call<{ items: Array<Record<string, unknown>> }>(
    `${app}.${object}.query`,
    args,
    opts.signal ? { signal: opts.signal } : {},
  )
  return (r.items ?? []).map((it) => {
    const id = String(it.id)
    const t = it[field]
    return { id, title: typeof t === 'string' && t !== '' ? t : id }
  })
}

/** 保存到该字段的效果：多文件追加，单文件替换原附件。 */
export function attachValueHint(f: AttachField): 'append' | 'replace' {
  return f.multiple ? 'append' : 'replace'
}

/** 用浏览器原生下载打开下载地址（流式、可断点续传；不经内存）。 */
export function startBrowserDownload(url: string, name: string): void {
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
}

/** 可保存到的应用。 */
export interface AttachApp {
  key: string
  name: string
  objects: AttachObject[]
}

interface AppLike {
  key: string
  name: string
  myAccess?: { prod?: boolean } | null
}

/** 需要读取清单的应用：本人有正式版访问权（myAccess.prod 不为 false）。 */
export function attachableAppKeys(apps: readonly AppLike[]): string[] {
  return apps.filter((a) => a.myAccess?.prod !== false).map((a) => a.key)
}

/** 合并应用列表与各应用清单：只保留有可写附件字段的应用（清单未加载的暂不列出）。 */
export function attachAppsFrom(
  apps: readonly AppLike[],
  manifests: Readonly<Record<string, ManifestLike | undefined>>,
): AttachApp[] {
  const keys = new Set(attachableAppKeys(apps))
  const out: AttachApp[] = []
  for (const a of apps) {
    if (!keys.has(a.key)) continue
    const objects = fileFieldTargets(manifests[a.key])
    if (objects.length > 0) out.push({ key: a.key, name: a.name || a.key, objects })
  }
  return out
}
