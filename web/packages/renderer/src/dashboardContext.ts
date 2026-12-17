import { useTranslation } from '@zeokeel/i18n'
import { useMemo } from 'react'
import type { DashboardContext, DashboardLabels } from './dashboard.ts'
import type { FormatOptions } from './format.ts'
import { fieldsOf, type ObjectSchema } from './schema.ts'
import { useFormatOptions } from './useFormat.ts'

type T = (key: string) => string

/** dashboardLabels：仪表盘与透视表的通用文案。 */
export function dashboardLabels(t: T): DashboardLabels {
  return {
    empty: t('dashboard.empty'),
    other: t('dashboard.other'),
    count: t('dashboard.count'),
    fn: {
      count: t('dashboard.fn.count'),
      count_distinct: t('dashboard.fn.count_distinct'),
      sum: t('dashboard.fn.sum'),
      avg: t('dashboard.fn.avg'),
      min: t('dashboard.fn.min'),
      max: t('dashboard.fn.max'),
    },
  }
}

/** dashboardContextOf：某个对象的仪表盘上下文（多来源部件每个来源一个）。 */
export function dashboardContextOf(
  schema: ObjectSchema,
  fmt: FormatOptions,
  labels: DashboardLabels,
): DashboardContext {
  return { fields: new Map(fieldsOf(schema).map((f) => [f.name, f])), fmt, labels }
}

/** useDashboardContext：仪表盘、透视表显示分组值与指标名所需的字段、格式与文案。 */
export function useDashboardContext(schema: ObjectSchema): DashboardContext {
  const { t } = useTranslation()
  const fmt = useFormatOptions()
  return useMemo(() => dashboardContextOf(schema, fmt, dashboardLabels(t)), [schema, fmt, t])
}
