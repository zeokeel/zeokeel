// 整理记录（第 22.4 节，ADR-356）：每次整理的状态、处理了几份资料、改了哪些页面（可点开）、整理过程与用量。

import { useQuery } from '@tanstack/react-query'
import { type KbCompile, listKbCompiles } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, formatCount, hairline, px, StatusTag, tokens } from '@zeokeel/ui'
import { Collapse, Skeleton } from 'antd'
import { Link } from 'react-router'
import { useDateTime } from '../../../shared/datetime.ts'
import { compileTone, kbHumanText } from './kbLogic.ts'

export function KbCompilesTab({ kbId }: { kbId: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.kb.compile.list', kbId],
    queryFn: ({ signal }) => listKbCompiles(client, kbId, { signal }),
    refetchInterval: (query) =>
      (query.state.data?.items ?? []).some((c) => c.status === 'queued' || c.status === 'running') ? 3000 : false,
  })
  if (q.isPending) return <Skeleton active />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  if (q.data.items.length === 0)
    return (
      <EmptyState
        illustration="list"
        title={t('knowledgeBase.compileRun.empty')}
        description={t('knowledgeBase.compileRun.emptyHint')}
      />
    )
  return (
    <ol
      data-zk="kb-compiles"
      style={{
        listStyle: 'none',
        margin: 0,
        padding: 0,
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[3],
      }}
    >
      {q.data.items.map((c) => (
        <CompileItem key={c.id} kbId={kbId} c={c} />
      ))}
    </ol>
  )
}

function CompileItem({ kbId, c }: { kbId: string; c: KbCompile }) {
  const { t } = useTranslation()
  const fmt = useDateTime()
  const changes = c.changes ?? []
  return (
    <li
      data-zk="kb-compile"
      data-status={c.status}
      style={{
        padding: px(tokens.space[4]),
        border: hairline(cssVar('color.border')),
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
      }}
    >
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
        <StatusTag tone={compileTone(c.status)} label={t(`knowledgeBase.compile.${c.status}`)} />
        <strong>
          {t(c.mode === 'rebuild' ? 'knowledgeBase.compileRun.rebuildMode' : 'knowledgeBase.compileRun.incremental')}
        </strong>
        <span style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
          {[
            fmt(c.createdAt),
            c.requesterName ? t('knowledgeBase.compileRun.by', { who: c.requesterName }) : '',
            c.sourceIds.length ? t('knowledgeBase.compileRun.sourcesCount', { count: c.sourceIds.length }) : '',
          ]
            .filter(Boolean)
            .join(' · ')}
        </span>
      </div>
      {c.summary && <p style={{ margin: `${px(tokens.space[2])} 0 0` }}>{kbHumanText(c.summary)}</p>}
      {c.status === 'failed' && c.error && (
        <p style={{ margin: `${px(tokens.space[2])} 0 0`, color: cssVar('color.error') }}>{c.error}</p>
      )}
      {changes.length > 0 && (
        <div style={{ marginTop: tokens.space[2] }}>
          <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
            {t('knowledgeBase.compileRun.changes')}
          </div>
          <ul style={{ margin: `${px(tokens.space[1])} 0 0`, paddingLeft: tokens.space[5] }}>
            {changes.map((ch) => (
              <li key={`${ch.op}:${ch.path}`}>
                <span style={{ color: cssVar('color.textSecondary') }}>
                  {t(`knowledgeBase.compileRun.op.${ch.op}`)}{' '}
                </span>
                {ch.op === 'delete' ? (
                  <span>{ch.title}</span>
                ) : (
                  <Link to={`/assistant/knowledge/${kbId}?page=${encodeURIComponent(ch.path)}`}>{ch.title}</Link>
                )}
                {ch.mergedInto && (
                  <span style={{ color: cssVar('color.textTertiary') }}>
                    {' '}
                    · {t('knowledgeBase.compileRun.mergedInto', { path: kbHumanText(ch.mergedInto) })}
                  </span>
                )}
                {ch.humanEdited && (
                  <StatusTag
                    style={{ marginLeft: tokens.space[2] }}
                    tone="warning"
                    label={t('knowledgeBase.compileRun.reviewHuman')}
                  />
                )}
              </li>
            ))}
          </ul>
        </div>
      )}
      {(c.log ?? []).length > 0 && (
        <Collapse
          ghost
          size="small"
          style={{ marginTop: tokens.space[2] }}
          items={[
            {
              key: 'log',
              label: t('knowledgeBase.compileRun.log'),
              children: (
                <>
                  <ol
                    data-zk="kb-compile-log"
                    style={{
                      margin: 0,
                      paddingLeft: tokens.space[5],
                      fontSize: tokens.font.size.xs,
                      color: cssVar('color.textSecondary'),
                    }}
                  >
                    {c.log.map((l, i) => (
                      // biome-ignore lint/suspicious/noArrayIndexKey: 日志只追加
                      <li key={i}>{kbHumanText(l.text)}</li>
                    ))}
                  </ol>
                  {c.modelCalls > 0 && (
                    <div
                      style={{
                        marginTop: tokens.space[2],
                        fontSize: tokens.font.size.xs,
                        color: cssVar('color.textTertiary'),
                      }}
                    >
                      {t('knowledgeBase.compileRun.usage', {
                        calls: c.modelCalls,
                        tokens: formatCount(c.inputTokens + c.outputTokens),
                      })}
                    </div>
                  )}
                </>
              ),
            },
          ]}
        />
      )}
    </li>
  )
}
