import { useQuery } from '@tanstack/react-query'
import { type ApiClient, getTimeZone } from '@zeokeel/api-client'
import { type Cel, type CelUser, createCel } from '@zeokeel/cel'
import { useTranslation } from '@zeokeel/i18n'
import { type Option, type PickerSource, usePickerSource } from '@zeokeel/ui'
import { useCallback, useMemo } from 'react'
import { withCompositions } from './composition.ts'
import { type HistoryItem, historyLabelTargets } from './history.ts'
import { entityIds, withLabels } from './labels.ts'
import { loadManifest } from './loaders.ts'
import { localizeManifest } from './localize.ts'
import type { UiManifest } from './manifest.ts'
import { createPickerSource } from './picker.ts'
import type { ObjectSchema } from './schema.ts'

/** manifest 查询：显示名按当前界面语言本地化（ADR-052），注入组成明细；切换语言不重新请求。 */
export function useManifestQuery(client: ApiClient, app: string, opts: { enabled?: boolean } = {}) {
  const { t, i18n } = useTranslation()
  const locale = i18n.language
  // 组成明细作为数组属性注入单据 schema（ADR-060，第 12.3.3 节），在本地化之后（明细字段用本地化的显示名）
  const select = useCallback(
    (m: UiManifest) => withCompositions(localizeManifest(m, locale), { lookupLater: t('lines.lookupLater') }),
    [locale, t],
  )
  return useQuery({
    queryKey: ['manifest', app],
    queryFn: ({ signal }) => loadManifest(client, app, signal),
    enabled: opts.enabled ?? true,
    select,
  })
}

/** 当前用户在应用中可调用的能力 ID（/api/capabilities，第 12.1 节第 4 条）。 */
export function useCapabilitySet(client: ApiClient, app: string): ReadonlySet<string> | undefined {
  const q = useQuery({
    queryKey: ['capabilities', app],
    queryFn: async () => new Set((await client.capabilities(app)).map((c) => c.id)),
  })
  return q.data
}

const NO_USER: CelUser = { id: '', roles: [], departments: [] }

export interface CelEnv {
  cel: Cel
  user: CelUser
  timeZone: string
}

export function useCelEnv(m: UiManifest | undefined): CelEnv {
  const timeZone = m?.timeZone ?? getTimeZone()
  const cel = useMemo(() => createCel({ timeZone }), [timeZone])
  return { cel, user: m?.user ?? NO_USER, timeZone }
}

export function usePicker(client: ApiClient, app: string, m: UiManifest | undefined): PickerSource | undefined {
  return useMemo(() => (m ? createPickerSource(client, app, m) : undefined), [client, app, m])
}

/** 列表、看板、详情显示用的行：人员、部门字段换成 {id, title}（解析完成前显示原值）。 */
export function useLabeledRows<R extends Record<string, unknown>>(rows: readonly R[], schema: ObjectSchema): R[] {
  return useLabeledRowsFrom(usePickerSource(), rows, schema)
}

/**
 * useLabeledRowsFrom：同 useLabeledRows，数据来源由调用方给出（不要求外层有 PickerSourceProvider，移动端用）；
 * source 未就绪时原样返回。
 */
export function useLabeledRowsFrom<R extends Record<string, unknown>>(
  source: PickerSource | undefined,
  rows: readonly R[],
  schema: ObjectSchema,
): R[] {
  const ids = entityIds(rows, schema)
  const q = useQuery({
    queryKey: ['entity-names', ids.user, ids.department],
    enabled: !!source && ids.user.length + ids.department.length > 0,
    staleTime: 300_000,
    retry: false,
    queryFn: async ({ signal }) => {
      if (!source) return new Map<string, string>()
      const [users, depts] = await Promise.all([
        source.resolve('user', ids.user, undefined, signal),
        source.resolve('department', ids.department, undefined, signal),
      ])
      return new Map([...users, ...depts].map((o) => [String(o.value), String(o.label)]))
    },
  })
  return source ? withLabels(rows, schema, q.data ?? new Map()) : (rows as R[])
}

/**
 * useHistoryLabels：变更历史中操作人、人员、部门、引用记录的显示名（ID → 名称）。
 * source 缺省或未解析完成时返回空表（显示原值）。
 */
export function useHistoryLabels(
  source: PickerSource | undefined,
  items: readonly HistoryItem[],
): ReadonlyMap<string, string> {
  const t = historyLabelTargets(items)
  const q = useQuery({
    queryKey: ['history-labels', t],
    enabled: !!source && t.user.length + t.department.length + t.records.length > 0,
    staleTime: 300_000,
    retry: false,
    queryFn: async ({ signal }) => {
      if (!source) return new Map<string, string>()
      const safe = (p: Promise<Option[]>) => p.catch(() => [] as Option[])
      const all = await Promise.all([
        safe(source.resolve('user', t.user, undefined, signal)),
        safe(source.resolve('department', t.department, undefined, signal)),
        ...t.records.map((r) =>
          safe(source.resolve('record', r.ids, { object: r.object, ...(r.app ? { app: r.app } : {}) }, signal)),
        ),
      ])
      return new Map(all.flat().map((o) => [String(o.value), String(o.label)]))
    },
  })
  return q.data ?? EMPTY_NAMES
}

const EMPTY_NAMES: ReadonlyMap<string, string> = new Map()
