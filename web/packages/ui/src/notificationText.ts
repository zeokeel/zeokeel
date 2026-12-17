import type { useTranslation } from '@zeokeel/i18n'

/** useTranslation() 的 t（只用到 "键 + 插值" 这一种形式）。 */
type TFunc = ReturnType<typeof useTranslation>['t']

export interface NotificationTextInput {
  title: string
  body: string | null
}

/** 旧格式的后台任务失败通知：标题 "后台任务失败：<内部任务名>"（ADR-102 之前写入库中的通知）。 */
const LEGACY_JOB_TITLE = /^后台任务(?:执行)?失败[：:]\s*([a-z][a-z0-9_]*(?:\.[a-z0-9_]+)+)\s*$/
/** 正文开头的 "<应用>[@test]: "。 */
const APP_PREFIX = /^([a-z][a-z0-9_]*)(@test)?:\s/
/** 技术细节的特征：SQLSTATE、数据库驱动前缀、Go 运行时堆栈、SQL 报错原文。 */
const TECHNICAL =
  /SQLSTATE|\bpq: |\bpgx?: |^ERROR: |: ERROR: |\bpanic: |\bgoroutine \d+|\.go:\d+|\bruntime error\b|violates (?:foreign key|unique|not-null|check) constraint/m

/**
 * notificationText：通知的显示文本（ADR-132）。通知由后端以业务语言写入（ADR-102）；
 * 库中已有的旧格式通知（标题含内部任务名、正文含 SQL 原文）在展示层换成业务化文本，其余原样显示。
 */
export function notificationText(
  t: TFunc,
  n: NotificationTextInput,
  /** 应用标识 → 应用名称（已知时正文写应用名，ADR-140）。 */
  appName?: (key: string) => string | undefined,
): { title: string; body: string | null } {
  const legacy = LEGACY_JOB_TITLE.exec(n.title)
  const technical = n.body !== null && TECHNICAL.test(n.body)
  if (!legacy && !technical) return { title: n.title, body: n.body }
  const title = legacy ? t('states.notice.jobFailedTitle', { task: jobKindLabel(t, legacy[1] ?? '') }) : n.title
  if (!technical || n.body === null) return { title, body: n.body }
  if (!legacy) return { title, body: t('states.notice.technicalBody') }
  const app = APP_PREFIX.exec(n.body)
  const named = app?.[1] ? appName?.(app[1]) : undefined
  const where = app
    ? named
      ? t(app[2] ? 'states.notice.whereTestAppNamed' : 'states.notice.whereAppNamed', { app: named })
      : t(app[2] ? 'states.notice.whereTestApp' : 'states.notice.whereApp', { app: app[1] })
    : ''
  return { title, body: t('states.notice.jobFailedBody', { where }) }
}

/** 任务类型的业务名（与后端 workflow.JobKindLabel 一致）；没有登记的类型为 "系统维护任务"，不显示内部类型名。 */
export function jobKindLabel(t: TFunc, kind: string): string {
  const label = t(`states.jobKind.${kind}`, { defaultValue: '' })
  return typeof label === 'string' && label !== '' ? label : t('states.notice.unknownJob')
}
