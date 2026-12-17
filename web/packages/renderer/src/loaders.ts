import { type ApiClient, ApiError, type CallOptions } from '@zeokeel/api-client'
import { capabilityId, type QueryResult, queryArgs } from './data.ts'
import type { UiManifest } from './manifest.ts'
import { type FieldMeta, fieldsOf, listColumns, type ObjectSchema } from './schema.ts'

const refFields = (fields: readonly FieldMeta[]): string[] => fields.filter((f) => f.type === 'ref').map((f) => f.name)

function opts(signal?: AbortSignal): CallOptions {
  return signal ? { signal } : {}
}

export async function loadManifest(client: ApiClient, app: string, signal?: AbortSignal): Promise<UiManifest> {
  let m: UiManifest
  try {
    m = await client.call<UiManifest>(capabilityId(app, 'ui', 'manifest'), {}, opts(signal))
  } catch (e) {
    // 应用标识不合法时客户端直接拒绝（TypeError，没发请求）：对用户来说就是应用不存在（第八轮审计：/a/does-not-exist 显示成网络错误）
    if (e instanceof TypeError) throw new ApiError(404, { code: 'not_found', message: '应用不存在', retryable: false })
    throw e
  }
  if (!m || typeof m !== 'object' || typeof m.objects !== 'object' || m.objects === null) {
    throw new Error('ui.manifest 响应无效')
  }
  return m
}

export function objectSchema(manifest: UiManifest, object: string): ObjectSchema {
  const o = Object.hasOwn(manifest.objects, object) ? manifest.objects[object] : undefined
  if (!o) throw new Error(`对象不存在或无权访问：${object}`)
  return o.schema
}

/** 自动生成的列表页的一页数据（列表列 + 展开引用字段）。 */
export async function loadObjectPage(
  client: ApiClient,
  manifest: UiManifest,
  app: string,
  object: string,
  cursor?: string,
  signal?: AbortSignal,
): Promise<QueryResult> {
  const cols = listColumns(objectSchema(manifest, object))
  const args = queryArgs({ fields: cols.map((f) => f.name), expand: refFields(cols), ...(cursor ? { cursor } : {}) })
  return client.call<QueryResult>(capabilityId(app, object, 'query'), args, opts(signal))
}

export async function loadRecord(
  client: ApiClient,
  manifest: UiManifest,
  app: string,
  object: string,
  id: string,
  signal?: AbortSignal,
): Promise<Record<string, unknown>> {
  // 组成明细随单据一起读取（ADR-060）；expand 最多 5 项，明细优先
  const lines = (manifest.objects[object]?.compositions ?? [])
    .filter((c) => manifest.objects[c.object] !== undefined)
    .map((c) => c.name)
  const refs = [...lines, ...refFields(fieldsOf(objectSchema(manifest, object)))].slice(0, 5)
  const args: Record<string, unknown> = { id }
  if (refs.length) args.expand = refs
  return client.call(capabilityId(app, object, 'get'), args, opts(signal))
}
