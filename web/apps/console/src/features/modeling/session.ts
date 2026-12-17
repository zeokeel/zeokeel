// 可视化建模会话：调用 <app>.dsl.* 能力（第 5.16、5.17 节）。整份源文本是唯一状态。
import {
  type ApiClient,
  type DraftPlanOutput,
  type DraftSaveOutput,
  type DraftValidateOutput,
  type DslDiagnostic,
  type DslPublishArgs,
  type DslSchemaOutput,
  type DslVersion,
  isApiErrorCode,
  type PublishOutput,
} from '@zeokeel/api-client'
import type { KindSchema } from '@zeokeel/dsl-editor'
import { idem } from '../../shared/useAction.ts'

/**
 * draftExists：应用是否有未发布的草稿（platform.app.get 的 hasDraft）；读不到时为 undefined。
 * 没有草稿是正常状态：据此跳过 draft.get，避免每个页面都产生一次 404（第 12.10.6 节）。
 */
export async function draftExists(client: ApiClient, app: string): Promise<boolean | undefined> {
  try {
    const a = await client.call<{ hasDraft?: boolean }>('platform.app.get', { key: app })
    return typeof a?.hasDraft === 'boolean' ? a.hasDraft : undefined
  } catch {
    return undefined
  }
}

/**
 * loadSource：草稿的拼接源文本；没有草稿时从当前发布版本开始；都没有时为空。
 * hasDraft 为 false（已知没有草稿）时不请求 draft.get；未给出时先经 draftExists 判断。
 * hasDraft 为 false 也可能是 "草稿与正式版内容相同"，此时读正式版得到的是同样的内容。
 */
export async function loadSource(
  client: ApiClient,
  app: string,
  hasDraft?: boolean,
): Promise<{ source: string; fromDraft: boolean }> {
  const exists = hasDraft ?? (await draftExists(client, app))
  if (exists !== false) {
    try {
      const d = await client.call<DslVersion>(`${app}.dsl.draft.get`)
      return { source: d.source ?? '', fromDraft: true }
    } catch (e) {
      if (!isApiErrorCode(e, 'not_found')) throw e
    }
  }
  try {
    const v = await client.call<DslVersion>(`${app}.dsl.get`)
    return { source: v.source ?? '', fromDraft: false }
  } catch (e) {
    if (!isApiErrorCode(e, 'not_found')) throw e
    return { source: '', fromDraft: false }
  }
}

export interface SaveResult {
  /** 保存后读回的草稿文本（平台可能写入了分配的稳定 ID）。诊断的行号对应提交的文本。 */
  source: string
  valid: boolean
  diagnostics: DslDiagnostic[]
}

/** saveSource：整份保存草稿（带幂等键），再读回平台改写后的文本。 */
export async function saveSource(client: ApiClient, app: string, source: string): Promise<SaveResult> {
  const r = await client.call<DraftSaveOutput>(`${app}.dsl.draft.save`, { source }, idem())
  const d = await client.call<DslVersion>(`${app}.dsl.draft.get`)
  return { source: d.source ?? source, valid: r.valid, diagnostics: r.diagnostics ?? [] }
}

export async function validateDraft(
  client: ApiClient,
  app: string,
): Promise<{ valid: boolean; diagnostics: DslDiagnostic[] }> {
  const r = await client.call<DraftValidateOutput>(`${app}.dsl.draft.validate`)
  return { valid: r.valid, diagnostics: r.diagnostics ?? [] }
}

export function planDraft(client: ApiClient, app: string): Promise<DraftPlanOutput> {
  return client.call<DraftPlanOutput>(`${app}.dsl.draft.plan`)
}

/** publishDraft：发布计划对应的草稿（contentHash 取自 draft.plan，防止发布与所见不同的草稿）。 */
export function publishDraft(client: ApiClient, app: string, contentHash: string): Promise<PublishOutput> {
  const args: DslPublishArgs = { contentHash }
  return client.call<PublishOutput>(`${app}.dsl.publish`, { ...args }, idem())
}

/** kindSchemasOf：<app>.dsl.schema 输出中的各 kind Schema。 */
export function kindSchemasOf(out: DslSchemaOutput | undefined): Record<string, KindSchema> {
  return (out?.schemas ?? {}) as Record<string, KindSchema>
}
