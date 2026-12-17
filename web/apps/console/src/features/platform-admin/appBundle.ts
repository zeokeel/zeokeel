import type { AppExportJobResult, AppImportInput, JobItem } from '@zeokeel/api-client'
import { brandIds } from '@zeokeel/brand'
import { downloadText } from '@zeokeel/ui'

/** platform.app.import 的 content 上限（第 10.13 节：UTF-8 ≤ 10 MiB）。 */
export const BUNDLE_MAX_BYTES = 10 * 1024 * 1024

const V1 = brandIds.bundleFormat('v1')
const ZSTD_MAGIC = [0x28, 0xb5, 0x2f, 0xfd]

/** 导入前对导出包的预检结果（ADR-122）。 */
export type BundleCheck =
  | {
      kind: 'v1'
      /** 原文，作为 platform.app.import 的 content 提交。 */
      content: string
      app: { key: string; name: string }
      versionNo?: number
      exportedAt?: string
      /** DSL 中的定义（资源）数量。 */
      resources: number
    }
  /** 含数据与附件的导出包（.zeokeel.tar.zst）：二进制，不能经 content 提交。 */
  | { kind: 'data' }
  | { kind: 'invalid'; reason: 'notBundle' | 'tooLarge' }

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)

/** 读取并预检用户选择的导出包（第 15.2 节 v1 兼容包：UTF-8 JSON，只含应用定义）。 */
export function readBundle(bytes: Uint8Array): BundleCheck {
  if (ZSTD_MAGIC.every((b, i) => bytes[i] === b)) return { kind: 'data' }
  if (bytes.length > BUNDLE_MAX_BYTES) return { kind: 'invalid', reason: 'tooLarge' }
  let text: string
  let doc: unknown
  try {
    text = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
    doc = JSON.parse(text)
  } catch {
    return { kind: 'invalid', reason: 'notBundle' }
  }
  if (!isObj(doc) || doc.format !== V1 || !isObj(doc.app) || typeof doc.dsl !== 'string' || !doc.dsl.trim())
    return { kind: 'invalid', reason: 'notBundle' }
  const key = typeof doc.app.key === 'string' ? doc.app.key : ''
  const name = typeof doc.app.name === 'string' ? doc.app.name : key
  return {
    kind: 'v1',
    content: text,
    app: { key, name },
    ...(typeof doc.versionNo === 'number' ? { versionNo: doc.versionNo } : {}),
    ...(typeof doc.exportedAt === 'string' ? { exportedAt: doc.exportedAt } : {}),
    resources: doc.dsl.match(/^kind:\s*\S+/gm)?.length ?? 0,
  }
}

const isExportResult = (r: unknown): r is AppExportJobResult =>
  isObj(r) && typeof r.format === 'string' && typeof r.versionNo === 'number'

/** 导出结果的下载方式：file 为完整导出包（应用中的文件），definition 为只含定义的文本（浏览器直接保存）。 */
export interface ExportDownloads {
  file?: { app: string; fileId: string; bytes: number }
  definition?: { name: string; text: string }
}

/** 导出任务结果 → 可下载的文件（缺口 5：结果不再只以 JSON 显示）。 */
export function exportDownloads(app: string, result: unknown): ExportDownloads {
  if (!isExportResult(result)) return {}
  const out: ExportDownloads = {}
  if (result.fileId) {
    // fileId 为 <应用 key>/<文件 ID>（第 10.13 节）
    const [fileApp, id] = result.fileId.includes('/') ? result.fileId.split('/', 2) : [app, result.fileId]
    out.file = { app: fileApp || app, fileId: id ?? '', bytes: result.bytes }
  }
  if (result.content) out.definition = { name: `${app}-v${result.versionNo}.${brandIds.id}.json`, text: result.content }
  return out
}

/** 从本人导出记录中可选的导出包。 */
export interface ExportChoice {
  jobId: string
  app: string
  versionNo: number
  bytes: number
  createdAt: string
  fileId?: string
  content?: string
}

/** 本人成功的导出任务（platform.job.list kind = app.export）→ 导入时可选的导出包，新的在前。 */
export function exportFileChoices(jobs: readonly JobItem[]): ExportChoice[] {
  const out: ExportChoice[] = []
  for (const j of jobs) {
    if (j.kind !== 'app.export' || j.status !== 'succeeded' || !isExportResult(j.result)) continue
    const r = j.result
    const base = { jobId: j.id, app: j.app ?? '', versionNo: r.versionNo, bytes: r.bytes }
    if (r.fileId) out.push({ ...base, fileId: r.fileId, createdAt: j.createdAt })
    else if (r.content) out.push({ ...base, content: r.content, createdAt: j.createdAt })
  }
  return out.sort((a, b) => b.createdAt.localeCompare(a.createdAt))
}

/** 在浏览器中保存一段文本为文件（SSR 守卫在 @zeokeel/ui 的 downloadBlob 中）。 */
export function saveText(name: string, text: string): void {
  downloadText(name, text, 'application/json')
}

/** 导入来源：上传的 v1 导出包文本，或本人导出任务结果中的文件。 */
export type ImportSource = { content: string } | { fileId: string }

/** 新建导入的 platform.app.import 输入（第 10.13 节：fileId 与 content 必须且只能给出一个）。 */
export function appImportInput(f: { key: string; name: string }, src: ImportSource): AppImportInput {
  return { key: f.key.trim(), name: f.name.trim(), ...src }
}

/** 升级导入（targetApp，ADR-097）：只取导出包中的定义存为目标应用的草稿，不给 key / name。 */
export function upgradeImportInput(
  targetApp: string,
  content: string,
  replaceDraft: boolean,
): { targetApp: string; content: string; replaceDraft?: true } {
  return { targetApp, content, ...(replaceDraft ? { replaceDraft: true as const } : {}) }
}
