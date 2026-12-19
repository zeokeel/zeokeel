// 发布到正式版（第 6.20.7 节）：差异、计划与风险、测试状态、外部副作用提示；确认后 dsl.publish {contentHash}。

import { CopyOutlined, RocketOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { Migration, PublishOutput, TestEnvEffectsOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { copyText, EmptyState, ErrorState, Section, tokens } from '@zeokeel/ui'
import { Alert, Button, Collapse, Skeleton, Space, Typography } from 'antd'
import { useEffect, useMemo, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { canPublish } from '../app-admin/DslPage.tsx'
import { MigrationView, PlanSummary, PlanView } from '../app-admin/migration/MigrationViews.tsx'
import { pollInterval } from '../app-admin/migration/poll.ts'
import { testEnvEffectsQuery, testEnvExists, useDraft, useDraftPlan, useDraftValidation, useTestEnv } from './api.ts'
import { DraftChanges } from './DraftChanges.tsx'
import { CopyTestMembers, InviteMembers } from './Members.tsx'

/** 被拦截的外部副作用按 kind / target 汇总（上线后会真实执行）。 */
export function summarizeEffects(
  items: TestEnvEffectsOutput['items'],
): { kind: string; target: string; count: number }[] {
  const m = new Map<string, { kind: string; target: string; count: number }>()
  for (const e of items) {
    const k = `${e.kind}\u0000${e.target}`
    const v = m.get(k) ?? { kind: e.kind, target: e.target, count: 0 }
    v.count++
    m.set(k, v)
  }
  return [...m.values()].sort((a, b) => b.count - a.count)
}

export interface PublishPanelProps {
  app: string
  /** 发布已提交（迁移开始）。省略时在本面板内显示迁移进度。 */
  onPublished?: (migrationId: string) => void
  /** 迁移完成（向导结束）。 */
  onLaunched?: () => void
}

/** 迁移进度 + 发布后的 "邀请使用者"、"从测试版复制成员"、"复制应用地址"。 */
export function AfterPublish({
  app,
  migrationId,
  onLaunched,
}: {
  app: string
  migrationId: string
  onLaunched?: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const key = ['migration.get', app, migrationId]
  const act = (verb: 'resume' | 'abort') =>
    void run(async () => {
      await client.call(`${app}.migration.${verb}`, { id: migrationId }, idem())
      await qc.invalidateQueries({ queryKey: key })
    })
  const q = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => client.call<Migration>(`${app}.migration.get`, { id: migrationId }, { signal }),
    refetchInterval: (query) => pollInterval(query.state.data?.status),
  })
  const done = q.data?.status === 'completed'
  useEffect(() => {
    // 上线后刷新应用信息（launchedAt）、草稿与测试版状态
    if (done) void qc.invalidateQueries({ predicate: (x) => String(x.queryKey[0]).startsWith('builder.') })
  }, [done, qc])
  const url = `${window.location.origin}/a/${encodeURIComponent(app)}/`
  return (
    <div style={{ display: 'grid', gap: tokens.layout.cardGap }}>
      <Section title={t('builder.publish.progress')}>
        {q.error ? (
          <ErrorState error={q.error} />
        ) : q.data ? (
          <MigrationView migration={q.data} busy={busy} onResume={() => act('resume')} onAbort={() => act('abort')} />
        ) : (
          <Skeleton active />
        )}
      </Section>
      {done && (
        <Section
          title={t('builder.publish.inviteTitle')}
          extra={
            <Space wrap>
              <CopyTestMembers app={app} />
              <Button
                icon={<CopyOutlined />}
                onClick={() => void copyText(url).then((ok) => ok && message.success(t('builder.publish.copied')))}
                data-action="copy-url"
              >
                {t('builder.publish.copyUrl')}
              </Button>
              {onLaunched && (
                <Button type="primary" onClick={onLaunched} data-action="finish">
                  {t('builder.publish.finish')}
                </Button>
              )}
            </Space>
          }
        >
          <Typography.Paragraph type="secondary">{t('builder.publish.inviteHint', { url })}</Typography.Paragraph>
          <InviteMembers app={app} env="prod" />
        </Section>
      )}
    </div>
  )
}

export function PublishPanel({ app, onPublished, onLaunched }: PublishPanelProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run } = useAction()
  const draft = useDraft(app)
  const hasDraft = !!draft.data?.fromDraft
  const hash = draft.data?.version.contentHash
  const plan = useDraftPlan(app, hash, hasDraft)
  const validation = useDraftValidation(app, hash, hasDraft)
  const te = useTestEnv(app)
  const effects = useQuery({ ...testEnvEffectsQuery(client, app), enabled: testEnvExists(te.data) })
  const summary = useMemo(() => summarizeEffects(effects.data?.items ?? []), [effects.data])
  const [migrationId, setMigrationId] = useState<string>()

  if (migrationId) return <AfterPublish app={app} migrationId={migrationId} {...(onLaunched ? { onLaunched } : {})} />
  const err = draft.error ?? plan.error
  if (err) return <ErrorState error={err} onRetry={() => void Promise.all([draft.refetch(), plan.refetch()])} />
  if (draft.isPending || (hasDraft && plan.isPending)) return <Skeleton active />
  if (!hasDraft || !plan.data)
    return (
      <EmptyState
        illustration="start"
        title={t('builder.publish.nothing')}
        description={t('builder.publish.nothingHint')}
      />
    )

  const p = plan.data
  const errors = validation.data?.diagnostics?.filter((d) => d.severity !== 'warning').length ?? 0
  const publish = () =>
    run(async () => {
      const r = await client.call<PublishOutput>(`${app}.dsl.publish`, { contentHash: p.contentHash }, idem())
      await qc.invalidateQueries({ predicate: (q) => String(q.queryKey[0]).startsWith('builder.') })
      if (onPublished) onPublished(r.migrationId)
      else setMigrationId(r.migrationId)
    })
  const info = te.data
  return (
    <div data-zk="publish" style={{ display: 'grid', gap: tokens.layout.cardGap }}>
      {errors > 0 && <Alert type="error" showIcon title={t('builder.publish.invalid', { count: errors })} />}
      {info && !info.inSync && <Alert type="warning" showIcon title={t('builder.publish.notSynced')} />}
      {info?.inSync && info.usage.mutations7d === 0 && (
        <Alert type="warning" showIcon title={t('builder.publish.notTried')} />
      )}
      <Section title={t('builder.publish.changes')} flush>
        <DraftChanges app={app} readOnly />
      </Section>
      <Section title={t('builder.publish.plan')}>
        <Space direction="vertical" style={{ width: '100%' }}>
          <PlanSummary plan={p} />
          {/* 迁移步骤与 SQL 属于 "高级" 信息（第 12.10.5 节）：默认收起 */}
          <Collapse
            ghost
            items={[{ key: 'plan', label: t('builder.publish.planDetail'), children: <PlanView plan={p} /> }]}
          />
        </Space>
      </Section>
      {summary.length > 0 && (
        <Section title={t('builder.publish.effects')}>
          <Alert
            type="info"
            showIcon
            title={t('builder.publish.effectsHint')}
            description={
              <ul style={{ margin: 0, paddingLeft: tokens.space[4] }}>
                {summary.map((s) => (
                  <li key={`${s.kind}/${s.target}`}>
                    {t(`builder.effect.${s.kind}`, { defaultValue: s.kind })} · {s.target}（{s.count}）
                  </li>
                ))}
              </ul>
            }
          />
        </Section>
      )}
      <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
        <Button
          type="primary"
          size="large"
          icon={<RocketOutlined />}
          disabled={!canPublish(p) || errors > 0}
          loading={busy}
          onClick={() => void publish()}
          data-action="publish"
        >
          {t('builder.studio.publish')}
        </Button>
      </div>
    </div>
  )
}
