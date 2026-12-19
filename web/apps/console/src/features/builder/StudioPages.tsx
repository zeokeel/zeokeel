// 构建工作室页面（第 12.11.3 节）：概览、AI 构建、测试版、发布。

import { ApartmentOutlined, ArrowRightOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import type { MigrationListOutput } from '@zeokeel/api-client'
import { AssistantPanel } from '@zeokeel/assistant'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import {
  cssVar,
  ErrorState,
  hairline,
  LinkButton,
  PageHeader,
  px,
  Section,
  StatusTag,
  TimeText,
  tokens,
} from '@zeokeel/ui'
import { Descriptions, Skeleton, Space, Typography } from 'antd'
import { useEffect } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { useStore } from 'zustand'
import { migrationPath } from '../app-admin/migration/MigrationPage.tsx'
import { RiskTag } from '../app-admin/migration/MigrationViews.tsx'
import { useAssistantPanel } from '../assistant/useAssistantPanel.tsx'
import { AppUsagePanel } from './AppUsagePanel.tsx'
import { useAppInfo, useDraft, useDraftValidation, usePublished, useTestEnv } from './api.ts'
import { BuildEmpty } from './BuildEmpty.tsx'
import { basicInfoOf } from './basicInfo.ts'
import { DraftChanges } from './DraftChanges.tsx'
import { nextSuggestions, objectTitles, type Suggestion, versionChanges } from './logic.ts'
import { InviteMembers, useEnvMembers } from './Members.tsx'
import { PublishPanel } from './PublishPanel.tsx'
import { TestEnvPanel, testEnvSummaryKey } from './TestEnvPanel.tsx'
import { UpgradeImportButton } from './UpgradeImport.tsx'
import './build.css'

const enc = encodeURIComponent

/** 草稿错误数（草稿不存在时为 0）。 */
function useDraftErrors(app: string): number {
  const draft = useDraft(app)
  const v = useDraftValidation(app, draft.data?.version.contentHash, draft.data?.fromDraft)
  return v.data?.diagnostics?.filter((d) => d.severity !== 'warning').length ?? 0
}

function SuggestionCard({ s, app }: { s: Suggestion; app: string }) {
  const { t } = useTranslation()
  const base = `/studio/${enc(app)}`
  const to = {
    fix: `${base}/build`,
    seed: `${base}/test`,
    publish: `${base}/publish`,
    invite: `${base}/roles`,
    build: `${base}/build`,
  }[s.key]
  return (
    <Link to={to} className="zk-card zk-card-interactive zk-card-link" data-suggestion={s.key}>
      <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[3] }}>
        <div style={{ flex: 1, minWidth: 0 }}>
          <div style={{ fontWeight: tokens.font.weight.semibold }}>
            {t(`builder.suggest.${s.key}`, s.key === 'fix' ? { count: s.count } : {})}
          </div>
          <div style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
            {t(`builder.suggest.${s.key}Hint`)}
          </div>
        </div>
        <ArrowRightOutlined aria-hidden="true" style={{ color: cssVar('color.textTertiary') }} />
      </div>
    </Link>
  )
}

type MigrationItem = NonNullable<MigrationListOutput['items']>[number]

/** 正式版最近一次迁移：时间（链接到迁移进度）、状态（中文）与风险。 */
export function LastMigration({
  app,
  migration,
}: {
  app: string
  migration: Pick<MigrationItem, 'id' | 'status' | 'risk' | 'createdAt'>
}) {
  const { t } = useTranslation()
  return (
    <Space size={tokens.space[2]} wrap>
      <Link to={migrationPath(app, migration.id)}>
        <TimeText value={migration.createdAt} />
      </Link>
      <StatusTag
        value={migration.status}
        label={t(`migration.statusName.${migration.status}`, { defaultValue: migration.status })}
      />
      <span>
        {t('builder.overview.riskPrefix')}
        <RiskTag risk={migration.risk} />
      </span>
    </Space>
  )
}

/** /studio/:app：概览。 */
export function OverviewPage() {
  const { t } = useTranslation()
  const { app = '' } = useParams()
  const client = useApiClient()
  const info = useAppInfo(app)
  const draft = useDraft(app)
  const hasDraft = !!draft.data?.fromDraft
  const errors = useDraftErrors(app)
  const te = useTestEnv(app)
  const published = usePublished(app)
  const launched = !!info.data?.launchedAt
  const prodMembers = useEnvMembers(app, 'prod', launched)
  const migrations = useQuery({
    queryKey: ['migration.list', app],
    retry: false,
    queryFn: ({ signal }) => client.call<MigrationListOutput>(`${app}.migration.list`, {}, { signal }),
  })
  if (info.error) return <ErrorState error={info.error} onRetry={() => void info.refetch()} />
  const memberCount = prodMembers.data?.members.reduce((n, r) => n + r.members.length, 0)
  const suggestions = nextSuggestions({
    draftErrors: errors,
    launched,
    hasChanges: hasDraft && versionChanges(draft.data?.version, published.data).length > 0,
    ...(te.data ? { testenv: te.data } : {}),
    ...(memberCount !== undefined ? { prodMembers: memberCount } : {}),
  })
  const last = migrations.data?.items?.[0]
  return (
    <div data-page="studio-overview">
      <PageHeader
        title={t('builder.overview.title')}
        description={
          (draft.data ? basicInfoOf(draft.data.version.source ?? '').description : '') ||
          info.data?.description ||
          t('builder.overview.noDescription')
        }
      />
      <div className="zk-wb-columns">
        <div style={{ display: 'grid', gap: tokens.layout.cardGap, alignContent: 'start', minWidth: 0 }}>
          {suggestions.length > 0 && (
            <section aria-label={t('builder.overview.next')}>
              <h2 className="zk-wb-title" style={{ marginBottom: tokens.space[3] }}>
                {t('builder.overview.next')}
              </h2>
              <div className="zk-grid">
                {suggestions.map((s) => (
                  <SuggestionCard key={s.key} s={s} app={app} />
                ))}
              </div>
            </section>
          )}
          <Section
            title={t('builder.overview.changes')}
            flush
            extra={
              hasDraft && (
                <Link to={`/studio/${enc(app)}/publish`} className="zk-wb-more">
                  {t('builder.overview.reviewPublish')} <ArrowRightOutlined aria-hidden="true" />
                </Link>
              )
            }
          >
            <DraftChanges app={app} />
          </Section>
          {/* 使用情况（ADR-291）：上线后显示活跃、审批、数据增长、助理调用与错误 */}
          <Section
            title={t('appUsage.title')}
            extra={
              launched && (
                <Link to={`/studio/${enc(app)}/usage`} className="zk-wb-more">
                  {t('builder.overview.manage')} <ArrowRightOutlined aria-hidden="true" />
                </Link>
              )
            }
          >
            <AppUsagePanel app={app} launched={launched} />
          </Section>
        </div>
        <aside style={{ display: 'grid', gap: tokens.layout.cardGap, alignContent: 'start', minWidth: 0 }}>
          <Section
            title={t('builder.test.title')}
            extra={
              <Link to={`/studio/${enc(app)}/test`} className="zk-wb-more">
                {t('builder.overview.manage')} <ArrowRightOutlined aria-hidden="true" />
              </Link>
            }
          >
            {te.isPending ? (
              <Skeleton active paragraph={{ rows: 2 }} />
            ) : te.data ? (
              <Descriptions
                size="small"
                column={1}
                items={[
                  {
                    key: 's',
                    label: t('builder.test.status'),
                    children: t(`builder.test.state.${te.data.status}`, { defaultValue: te.data.status }),
                  },
                  {
                    key: 'h',
                    label: t('builder.test.version'),
                    children: t(testEnvSummaryKey(te.data), { defaultValue: te.data.status }),
                  },
                  {
                    key: 'r',
                    label: t('builder.test.records'),
                    children: Object.values(te.data.records).reduce((a, b) => a + b, 0),
                  },
                  { key: 'm', label: t('builder.test.members'), children: te.data.members },
                ]}
              />
            ) : (
              <Typography.Text type="secondary">{t('builder.test.unavailable')}</Typography.Text>
            )}
          </Section>
          <Section
            title={t('builder.overview.prod')}
            extra={
              <Link to={`/studio/${enc(app)}/versions`} className="zk-wb-more">
                {t('builder.overview.versions')} <ArrowRightOutlined aria-hidden="true" />
              </Link>
            }
          >
            <Descriptions
              size="small"
              column={1}
              items={[
                {
                  key: 'v',
                  label: t('builder.overview.version'),
                  children:
                    launched && published.data?.versionNo
                      ? `v${published.data.versionNo}`
                      : t('builder.overview.notLaunched'),
                },
                {
                  key: 'l',
                  label: t('builder.overview.launchedAt'),
                  children: <TimeText value={info.data?.launchedAt} />,
                },
                {
                  key: 'm',
                  label: t('builder.overview.lastMigration'),
                  children: last ? <LastMigration app={app} migration={last} /> : '—',
                },
              ]}
            />
          </Section>
        </aside>
      </div>
    </div>
  )
}

/** /studio/:app/build：AI 构建（左侧对话，右侧草稿变更）；未配置 AI 时对话区显示配置入口，并提供 "可视化建模"。 */
export function BuildPage() {
  const { t } = useTranslation()
  const { app = '' } = useParams()
  const b = useAssistantPanel(app)
  // 空对话：按草稿中的对象给出示例提问（ADR-134）；点击填入输入框，用户可以再改或按回车发送
  const draft = useDraft(app)
  const objects = [...objectTitles(draft.data?.version.content).values()]
  const pick = (text: string) => {
    b.store.getState().setInputContext(text)
    requestAnimationFrame(() => document.querySelector<HTMLElement>('[data-page="studio-build"] textarea')?.focus())
  }
  return (
    <div data-page="studio-build">
      <PageHeader
        title={t('builder.build.title')}
        description={t('builder.build.hint')}
        actions={
          <LinkButton to={`/studio/${enc(app)}/model`} icon={<ApartmentOutlined />}>
            {t('builder.build.visual')}
          </LinkButton>
        }
      />
      <div className="zk-build-columns" style={{ gap: tokens.layout.cardGap }}>
        <div style={{ ...panelBox, height: `calc(100vh - ${px(240)})`, minHeight: 480 }}>
          <AssistantPanel
            store={b.store}
            actions={b.actions}
            settingsHref={b.settingsHref}
            onError={b.onError}
            empty={<BuildEmpty objects={objects} onPick={pick} />}
          />
        </div>
        <Section title={t('builder.overview.changes')} flush>
          <div style={{ maxHeight: `calc(100vh - ${px(310)})`, overflowY: 'auto' }}>
            <DraftChanges app={app} />
          </div>
        </Section>
      </div>
    </div>
  )
}

const panelBox = {
  display: 'flex',
  flexDirection: 'column',
  padding: tokens.space[4],
  background: cssVar('color.bgContainer'),
  border: hairline(cssVar('color.border')),
  borderRadius: tokens.radius.card,
} as const

/** 让 AI 在测试版生成更真实的示例数据（allowTestWrites，第 14.6 节第 ④ 步）：转到 AI 构建页发出消息。 */
export function useAiSeed(app: string): (() => void) | undefined {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const b = useAssistantPanel(app)
  const status = useStore(b.store, (s) => s.status)
  useEffect(() => {
    if (b.store.getState().status === 'idle') void b.store.getState().init()
  }, [b.store])
  if (status !== 'ready') return undefined
  return () => {
    void b.store.getState().send(t('builder.test.aiSeedMessage'), { allowTestWrites: true })
    navigate(`/studio/${enc(app)}/build`)
  }
}

/** "让助手修复"（ADR-468）：把测试版的失败原因作为消息发给应用搭建助手，并转到 AI 构建页。 */
export function useAiFix(app: string): ((message: string) => void) | undefined {
  const navigate = useNavigate()
  const b = useAssistantPanel(app)
  const status = useStore(b.store, (s) => s.status)
  useEffect(() => {
    if (b.store.getState().status === 'idle') void b.store.getState().init()
  }, [b.store])
  if (status !== 'ready') return undefined
  return (message: string) => {
    void b.store.getState().send(message)
    navigate(`/studio/${enc(app)}/build`)
  }
}

/** /studio/:app/test：测试版。 */
export function TestPage() {
  const { t } = useTranslation()
  const { app = '' } = useParams()
  const aiSeed = useAiSeed(app)
  const aiFix = useAiFix(app)
  return (
    <div data-page="studio-test">
      <PageHeader title={t('builder.test.title')} description={t('builder.test.hint')} />
      <TestEnvPanel app={app} full {...(aiSeed ? { onAiSeed: aiSeed } : {})} {...(aiFix ? { onAiFix: aiFix } : {})}>
        <Section title={t('builder.test.membersTitle')}>
          <Typography.Paragraph type="secondary">{t('builder.test.membersHint')}</Typography.Paragraph>
          <InviteMembers app={app} env="test" />
        </Section>
      </TestEnvPanel>
    </div>
  )
}

/** /studio/:app/publish：发布到正式版。 */
export function PublishPage() {
  const { t } = useTranslation()
  const { app = '' } = useParams()
  const navigate = useNavigate()
  return (
    <div data-page="studio-publish">
      <PageHeader
        title={t('builder.publish.title')}
        description={t('builder.publish.hint')}
        actions={<UpgradeImportButton app={app} />}
      />
      <PublishPanel app={app} onLaunched={() => navigate(`/studio/${enc(app)}`)} />
    </div>
  )
}
