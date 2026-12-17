import { useQuery } from '@tanstack/react-query'
import type { PublicStatus } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { errorText, formatDate, formatDateTime } from '@zeokeel/ui'
import { Button } from 'antd-mobile'
import { useParams } from 'react-router'
import { usePublicApi } from './api.tsx'
import { failureKind } from './model.ts'
import { PublicLoading, PublicNotice, PublicShell } from './PublicShell.tsx'

/** 时间值按浏览器语言与时区显示（统一规则见 @zeokeel/ui 的 datetime.ts）；不是时间时原样返回。 */
export function showTime(v: unknown, locale: string, dateOnly = false): string {
  if (typeof v !== 'string' || v === '') return ''
  // 纯日期值（YYYY-MM-DD）没有时区，按 UTC 取日期，避免跨时区差一天
  if (dateOnly)
    return formatDate(v, { locale, empty: '', ...(/^\d{4}-\d{2}-\d{2}$/.test(v) ? { timeZone: 'UTC' } : {}) })
  return formatDateTime(v, { locale, empty: '' })
}

/** /p/s/:token：凭签名链接查看处理进度（第 12.13 节）。 */
export function PublicStatusPage() {
  const { token = '' } = useParams()
  const api = usePublicApi()
  const { t } = useTranslation()
  const q = useQuery({
    queryKey: ['public-status', token],
    queryFn: ({ signal }) => api.status(token, signal),
    retry: false,
  })
  if (q.isPending) {
    return (
      <PublicShell>
        <PublicLoading />
      </PublicShell>
    )
  }
  if (q.error) {
    return (
      <PublicShell>
        {failureKind(q.error) === 'notFound' ? (
          <PublicNotice
            icon="missing"
            title={t('publicForm.statusInvalidTitle')}
            desc={t('publicForm.statusInvalidDesc')}
          />
        ) : (
          <PublicNotice
            icon="error"
            title={t('publicForm.loadFailed')}
            desc={errorText(t, q.error)}
            action={
              <Button color="primary" fill="outline" onClick={() => void q.refetch()}>
                {t('publicForm.retry')}
              </Button>
            }
          />
        )}
      </PublicShell>
    )
  }
  return (
    <PublicShell brand={q.data.brand}>
      <StatusView status={q.data} />
    </PublicShell>
  )
}

/** 进度内容：标题、提交与更新时间、字段列表（状态显示为标签）。 */
export function StatusView({ status }: { status: PublicStatus }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.language
  const value = (f: PublicStatus['fields'][number]) => {
    if (f.type === 'datetime' || f.name === 'created_at' || f.name === 'updated_at') return showTime(f.value, lng)
    if (f.type === 'date') return showTime(f.value, lng, true)
    return f.display
  }
  return (
    <section className="pf-status" data-testid="pf-status">
      <p className="pf-eyebrow">{t('publicForm.statusTitle')}</p>
      <h1 className="pf-title">{status.title}</h1>
      <dl className="pf-times">
        {status.submittedAt && (
          <div>
            <dt>{t('publicForm.submittedAt')}</dt>
            <dd>{showTime(status.submittedAt, lng)}</dd>
          </div>
        )}
        {status.updatedAt && (
          <div>
            <dt>{t('publicForm.updatedAt')}</dt>
            <dd>{showTime(status.updatedAt, lng)}</dd>
          </div>
        )}
      </dl>
      <dl className="pf-fields">
        {status.fields
          .filter((f) => f.name !== 'created_at' && f.name !== 'updated_at')
          .map((f) => (
            <div key={f.name} className="pf-field">
              <dt>{f.title}</dt>
              <dd>
                {f.type === 'enum' && f.display ? (
                  <span className="pf-tag">{f.display}</span>
                ) : (
                  value(f) || <span className="pf-empty">—</span>
                )}
              </dd>
            </div>
          ))}
      </dl>
    </section>
  )
}
