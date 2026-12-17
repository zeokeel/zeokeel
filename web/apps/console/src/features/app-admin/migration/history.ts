// 版本历史（/studio/:app/versions，第 12.2 节）：dsl.versions 的已发布版本 + migration.list 的发布迁移。
import type { DslVersionItem, Migration } from '@zeokeel/api-client'

const enc = encodeURIComponent

/** 版本（发布迁移）详情页地址。 */
export function migrationPath(app: string, id: string): string {
  return `/studio/${enc(app)}/versions/${enc(id)}`
}

/** 迁移步骤种类（后端 plan.Step* 常量，migration_step.kind）。 */
export const STEP_KINDS = [
  'create_table',
  'add_foreign_key',
  'add_column',
  'cic',
  'drop_index',
  'validate',
  'check_duplicates',
  'check_dangling',
  'check_nulls',
  'check_enum',
  'check_conversion',
  'check_values',
  'transition_trigger',
  'add_not_null',
  'backfill',
  'backfill_calc',
  'backup',
  'set_default',
  'drop_default',
  'drop_not_null',
  'drop_constraint',
  'rename',
  'alter_type',
  'alter_policy',
  'trash_column',
  'drop_column',
  'backfill_bidx',
  'trash_table',
  'drop_trigger',
  'purge',
  'restore',
  'rollup_function',
  'drop_function',
  'publish',
  'bi_drop_views',
  'bi_enable',
  'bi_create_views',
] as const

/** 迁移步骤的中文名称；未知种类原样显示。 */
export function stepKindLabel(t: (key: string, opts: { defaultValue: string }) => string, kind: string): string {
  return t(`migration.stepKind.${kind}`, { defaultValue: kind })
}

/** 版本历史中的一行：已发布版本（versionNo），或尚未生效的发布迁移（versionNo 为空）。 */
export interface VersionRow {
  key: string
  versionNo?: number
  current: boolean
  publishedBy?: string
  publishedAt?: string
  summary?: string
  migration?: Migration
}

/**
 * versionRows 合并版本与发布迁移：版本号降序，当前版本（status = published，缺省为最大版本号）标记 current；
 * 未结束且还没有目标版本的发布迁移排在最前。没有 dsl.versions 时由已完成的发布迁移推出版本号。
 */
export function versionRows(
  versions: readonly DslVersionItem[] | undefined,
  migrations: readonly Migration[],
): VersionRow[] {
  const publishes = migrations.filter((m) => m.kind === 'publish')
  const byId = new Map(publishes.map((m) => [m.id, m]))
  const byVersion = new Map(publishes.filter((m) => m.toVersionNo).map((m) => [m.toVersionNo as number, m]))
  const rows: VersionRow[] = []
  for (const m of publishes) {
    if (!m.toVersionNo && m.status !== 'completed' && m.status !== 'aborted') {
      rows.push({ key: m.id, current: false, migration: m, publishedBy: m.createdBy, publishedAt: m.createdAt })
    }
  }
  const items: readonly DslVersionItem[] =
    versions ??
    publishes
      .filter((m) => m.toVersionNo && m.status === 'completed')
      .map((m) => ({
        id: m.id,
        versionNo: m.toVersionNo as number,
        status: '',
        contentHash: '',
        migrationId: m.id,
        ...(m.createdBy ? { publishedBy: m.createdBy } : {}),
        publishedAt: m.finishedAt ?? m.createdAt,
      }))
  const sorted = [...items].sort((a, b) => b.versionNo - a.versionNo)
  const hasStatus = sorted.some((v) => v.status === 'published')
  sorted.forEach((v, i) => {
    const m = (v.migrationId ? byId.get(v.migrationId) : undefined) ?? byVersion.get(v.versionNo)
    rows.push({
      key: v.id,
      versionNo: v.versionNo,
      current: hasStatus ? v.status === 'published' : i === 0,
      ...(v.publishedBy ? { publishedBy: v.publishedBy } : {}),
      ...(v.publishedAt ? { publishedAt: v.publishedAt } : {}),
      ...(v.summary ? { summary: v.summary } : {}),
      ...(m ? { migration: m } : {}),
    })
  })
  return rows
}

/** 可以 "恢复到此版本" 的行：已发布、不是当前版本（ADR-097）。 */
export function canRollback(r: VersionRow): boolean {
  return !!r.versionNo && !r.current
}
