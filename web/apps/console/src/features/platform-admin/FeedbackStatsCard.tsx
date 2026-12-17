import { useQuery } from '@tanstack/react-query'
import { getAssistantFeedbackStats } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, formatCount, px, tokens } from '@zeokeel/ui'
import { Card, Progress, Skeleton, Table, Typography } from 'antd'
import { useDateTime } from '../../shared/datetime.ts'

// 管理员 "回答反馈" 卡片（/admin/assistant，第 21.3.4.5 节，ADR-331）：近 30 天赞 / 踩、满意度、踩的原因分布、最近带说明的踩。

const DAYS = 30
export const FEEDBACK_STATS_KEY = ['platform.assistant.feedback.stats', DAYS] as const
const REASON_KEYS = ['inaccurate', 'incomplete', 'verbose', 'unsafe', 'other', 'none'] as const

/** 满意度（%）= 赞 /（赞 + 踩），没有评价时 undefined。 */
export function satisfaction(up: number, down: number): number | undefined {
  const n = up + down
  return n === 0 ? undefined : Math.round((up / n) * 100)
}

export function FeedbackStatsCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const fmt = useDateTime()
  const q = useQuery({
    queryKey: FEEDBACK_STATS_KEY,
    queryFn: ({ signal }) => getAssistantFeedbackStats(client, DAYS, { signal }),
  })
  const reasonText = (r: string | undefined) =>
    t(`feedbackStats.reason.${(REASON_KEYS as readonly string[]).includes(r ?? 'none') ? (r ?? 'none') : 'other'}`)
  const d = q.data
  const rate = d ? satisfaction(d.up, d.down) : undefined
  const maxReason = Math.max(1, ...(d?.reasons.map((r) => r.count) ?? [1]))
  const stat = (label: string, value: string, zk: string) => (
    <div data-zk={zk} style={{ minWidth: 96 }}>
      <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>{label}</div>
      <div style={{ fontSize: tokens.font.size.xl, fontWeight: tokens.font.weight.semibold }} className="zk-tabular">
        {value}
      </div>
    </div>
  )
  return (
    <Card data-zk="feedback-stats" title={t('feedbackStats.title')}>
      <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
        {t('feedbackStats.desc', { days: DAYS })}
      </Typography.Paragraph>
      {q.isPending ? (
        <Skeleton active paragraph={{ rows: 4 }} />
      ) : q.isError || !d ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : d.up + d.down === 0 ? (
        <Typography.Text type="secondary" data-zk="feedback-stats-empty">
          {t('feedbackStats.empty', { days: d.days })}
        </Typography.Text>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[6] }}>
            {stat(t('feedbackStats.up'), formatCount(d.up), 'feedback-up')}
            {stat(t('feedbackStats.down'), formatCount(d.down), 'feedback-down')}
            {stat(
              t('feedbackStats.rate'),
              rate === undefined ? t('feedbackStats.rateEmpty') : `${rate}%`,
              'feedback-rate',
            )}
          </div>
          {d.reasons.length > 0 && (
            <div>
              <Typography.Text strong>{t('feedbackStats.reasons')}</Typography.Text>
              <div
                style={{
                  display: 'flex',
                  flexDirection: 'column',
                  gap: tokens.space[1],
                  marginTop: tokens.space[2],
                  maxWidth: 480,
                }}
              >
                {d.reasons.map((r) => (
                  <div
                    key={r.reason}
                    data-zk="feedback-reason"
                    style={{
                      display: 'grid',
                      gridTemplateColumns: '8em 1fr 3em',
                      gap: tokens.space[2],
                      alignItems: 'center',
                    }}
                  >
                    <span>{reasonText(r.reason)}</span>
                    <Progress
                      percent={(r.count / maxReason) * 100}
                      showInfo={false}
                      size="small"
                      strokeColor={cssVar('color.warning')}
                    />
                    <span className="zk-num">{formatCount(r.count)}</span>
                  </div>
                ))}
              </div>
            </div>
          )}
          <div>
            <Typography.Text strong>{t('feedbackStats.recent')}</Typography.Text>
            {d.recent.length === 0 ? (
              <div style={{ marginTop: px(tokens.space[2]), color: cssVar('color.textTertiary') }}>
                {t('feedbackStats.noRecent')}
              </div>
            ) : (
              <Table
                style={{ marginTop: tokens.space[2] }}
                size="small"
                rowKey="taskId"
                pagination={false}
                scroll={{ x: 'max-content' }}
                dataSource={d.recent}
                columns={[
                  { key: 'at', title: t('feedbackStats.col.at'), render: (_, r) => fmt(r.updatedAt), width: 150 },
                  { key: 'user', title: t('feedbackStats.col.user'), dataIndex: 'userName', width: 100 },
                  { key: 'question', title: t('feedbackStats.col.question'), dataIndex: 'question', ellipsis: true },
                  {
                    key: 'reason',
                    title: t('feedbackStats.col.reason'),
                    render: (_, r) => reasonText(r.reason),
                    width: 120,
                  },
                  { key: 'comment', title: t('feedbackStats.col.comment'), dataIndex: 'comment', ellipsis: true },
                ]}
              />
            )}
          </div>
        </div>
      )}
    </Card>
  )
}
