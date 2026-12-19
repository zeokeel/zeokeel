import {
  type DraftPlanOutput,
  type DslReleaseOutput,
  type Migration,
  type MigrationStep,
  migrationProgress,
  type Risk,
  stepBackfill,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  ConfirmButton,
  RISK_TONE,
  SectionTitle,
  StatusTag,
  type StatusTone,
  tokens,
  useDateTimeFormat,
} from '@zeokeel/ui'
import { Alert, Button, Collapse, Descriptions, List, Progress, Space, Table, Tag, Typography } from 'antd'
import { Link } from 'react-router'
import { canRollback, migrationPath, stepKindLabel, type VersionRow } from './history.ts'
import { canAbort, canResume } from './poll.ts'

export function RiskTag({ risk }: { risk: Risk }) {
  const { t } = useTranslation()
  return (
    <StatusTag tone={RISK_TONE[risk] ?? 'warning'}>{t(`confirm.riskLevel.${risk}`, { defaultValue: risk })}</StatusTag>
  )
}

function usePhase() {
  const { t } = useTranslation()
  return (p: string | null | undefined) => (p ? t(`migration.phaseName.${p}`, { defaultValue: p }) : '')
}

/** 计划的业务摘要与风险（ADR-040）：发布前最先展示的内容。 */
export function PlanSummary({ plan }: { plan: Pick<DraftPlanOutput, 'summary' | 'risk'> }) {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      {plan.summary && (
        <Typography.Paragraph strong data-plan-summary style={{ marginBottom: 0 }}>
          {plan.summary}
        </Typography.Paragraph>
      )}
      <Descriptions
        size="small"
        column={1}
        items={[{ key: 'risk', label: t('publish.risk'), children: <RiskTag risk={plan.risk} /> }]}
      />
    </Space>
  )
}

/**
 * 发布前展示的迁移计划（<app>.dsl.draft.plan 的输出，第 12.5 节）。业务摘要、风险、资源差异与说明在前；
 * 迁移步骤与计划说明（含 SQL）属于技术详情，默认折叠（ADR-040）。计划文本按纯文本显示。
 */
export function PlanView({ plan }: { plan: DraftPlanOutput }) {
  const { t } = useTranslation()
  const phase = usePhase()
  const changes = plan.changes ?? []
  const steps = plan.plan?.steps ?? []
  const notes = plan.plan?.notes ?? []
  const blocked = plan.plan?.blocked ?? []
  const details = (
    <Space orientation="vertical" style={{ width: '100%' }}>
      {steps.length > 0 && (
        <Table
          size="small"
          pagination={false}
          rowKey="seq"
          dataSource={steps}
          columns={[
            { key: 'seq', title: '#', dataIndex: 'seq', width: 56 },
            { key: 'phase', title: t('migration.phase'), render: (_, s) => phase(s.phase) },
            {
              key: 'kind',
              title: t('publish.steps'),
              render: (_, s) => (s.table ? `${stepKindLabel(t, s.kind)} · ${s.table}` : stepKindLabel(t, s.kind)),
            },
          ]}
        />
      )}
      {plan.text && (
        <Typography.Paragraph style={{ whiteSpace: 'pre-wrap', fontSize: tokens.font.size.xs, marginBottom: 0 }}>
          {plan.text}
        </Typography.Paragraph>
      )}
    </Space>
  )
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <PlanSummary plan={plan} />
      {blocked.length > 0 && (
        <div data-plan-blocked>
          <Alert
            type="error"
            showIcon
            title={t('publish.blocked')}
            description={
              <ul style={{ margin: 0 }}>
                {blocked.map((b) => (
                  <li key={b}>{b}</li>
                ))}
              </ul>
            }
          />
        </div>
      )}
      {!plan.executable && blocked.length === 0 && (
        <div data-plan-blocked>
          <Alert type="error" showIcon title={t('publish.notExecutable')} />
        </div>
      )}
      <SectionTitle>{t('publish.changes')}</SectionTitle>
      {changes.length === 0 ? (
        <Typography.Text type="secondary">{t('publish.noChanges')}</Typography.Text>
      ) : (
        <List
          size="small"
          dataSource={changes}
          renderItem={(c) => (
            <List.Item key={`${c.kind}/${c.id}`}>
              <Tag>{t(`publish.change.${c.change}`, { defaultValue: c.change })}</Tag>
              {`${t(`publish.kind.${c.kind}`, { defaultValue: c.kind })} · ${c.name}`}
            </List.Item>
          )}
        />
      )}
      {notes.length > 0 && (
        <>
          <SectionTitle>{t('publish.notes')}</SectionTitle>
          <ul>
            {notes.map((n) => (
              <li key={n}>{n}</li>
            ))}
          </ul>
        </>
      )}
      {(steps.length > 0 || plan.text) && (
        <Collapse
          size="small"
          ghost
          data-plan-details
          items={[{ key: 'details', label: t('publish.details'), children: details }]}
        />
      )}
    </Space>
  )
}

const STEP_TONE: Record<MigrationStep['status'], StatusTone> = {
  pending: 'neutral',
  running: 'processing',
  done: 'success',
  failed: 'error',
  skipped: 'neutral',
}

type UserName = (id: string | null | undefined) => string

export interface MigrationViewProps {
  migration: Migration
  busy?: boolean
  /** 用户 ID → 显示名（发布人）；缺省时不显示发布人。 */
  userName?: UserName
  onResume: () => void
  onAbort: () => void
}

/**
 * 发布详情（<app>.migration.get）：版本、状态、阶段、风险、进度、当前或失败的步骤（中文名、回填行数、错误）；
 * 失败或暂停可续跑，未结束可中止。迁移 ID、步骤表与计划说明在默认折叠的 "技术详情" 中（ADR-040）。
 */
export function MigrationView({ migration: m, busy, userName, onResume, onAbort }: MigrationViewProps) {
  const { t, i18n } = useTranslation()
  const phase = usePhase()
  const nf = new Intl.NumberFormat(i18n.language)
  const df = useDateTimeFormat()
  const steps = m.steps ?? []
  const prog = migrationProgress(steps)
  const active = steps.find((s) => s.status === 'failed') ?? steps.find((s) => s.status === 'running')
  const backfill = active ? stepBackfill(active) : undefined
  const by = userName && m.createdBy ? userName(m.createdBy) : ''
  const details = (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Descriptions
        size="small"
        column={1}
        items={[{ key: 'id', label: t('migration.id'), children: <Typography.Text code>{m.id}</Typography.Text> }]}
      />
      <Table
        size="small"
        pagination={false}
        rowKey="seq"
        dataSource={steps}
        columns={[
          { key: 'seq', title: '#', dataIndex: 'seq', width: 56 },
          { key: 'phase', title: t('migration.phase'), render: (_, s) => phase(s.phase) },
          { key: 'kind', title: t('migration.steps'), render: (_, s) => stepKindLabel(t, s.kind) },
          {
            key: 'status',
            title: t('migration.status'),
            render: (_, s) => (
              <StatusTag tone={STEP_TONE[s.status]}>
                {t(`migration.stepStatus.${s.status}`, { defaultValue: s.status })}
              </StatusTag>
            ),
          },
          {
            key: 'detail',
            title: t('migration.progress'),
            render: (_, s) => {
              const b = stepBackfill(s)
              return (
                <Space orientation="vertical" size={0}>
                  {b && <span>{t('migration.rows', { rows: nf.format(b.rows) })}</span>}
                  {s.attempts > 1 && (
                    <Typography.Text type="secondary">{t('migration.attempts', { n: s.attempts })}</Typography.Text>
                  )}
                  {s.lastError && <Typography.Text type="danger">{s.lastError}</Typography.Text>}
                </Space>
              )
            },
          },
        ]}
      />
      {m.planText && (
        <>
          <SectionTitle>{t('migration.plan')}</SectionTitle>
          <Typography.Paragraph style={{ whiteSpace: 'pre-wrap', fontSize: tokens.font.size.xs }}>
            {m.planText}
          </Typography.Paragraph>
        </>
      )}
    </Space>
  )
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Descriptions
        bordered
        size="small"
        column={2}
        items={[
          ...(m.toVersionNo
            ? [
                {
                  key: 'version',
                  label: t('migration.version'),
                  children: t('migration.versionNo', { version: m.toVersionNo }),
                },
              ]
            : []),
          ...(m.kind !== 'publish'
            ? [
                {
                  key: 'kind',
                  label: t('migration.kind'),
                  children: t(`migration.kindName.${m.kind}`, { defaultValue: m.kind }),
                },
              ]
            : []),
          {
            key: 'status',
            label: t('migration.status'),
            children: t(`migration.statusName.${m.status}`, { defaultValue: m.status }),
          },
          // 阶段只在进行中 / 失败时有意义；已完成的发布不显示内部阶段名（ADR-132）
          ...(m.status !== 'completed' && m.phase
            ? [{ key: 'phase', label: t('migration.phase'), children: phase(m.phase) }]
            : []),
          { key: 'risk', label: t('migration.risk'), children: <RiskTag risk={m.risk} /> },
          ...(by ? [{ key: 'by', label: t('migration.publishedBy'), children: by }] : []),
          { key: 'at', label: t('migration.createdAt'), children: df.dateTime(m.createdAt) },
          {
            key: 'progress',
            label: t('migration.progress'),
            span: 2,
            children: (
              <Progress
                percent={prog.percent}
                status={m.status === 'failed' ? 'exception' : m.status === 'completed' ? 'success' : 'active'}
                format={(p) => `${p}%`}
              />
            ),
          },
          ...(active
            ? [
                {
                  key: 'step',
                  label: t('migration.currentStep'),
                  span: 2,
                  children: (
                    <Space wrap>
                      <span data-current-step>{stepKindLabel(t, active.kind)}</span>
                      <StatusTag tone={STEP_TONE[active.status]}>
                        {t(`migration.stepStatus.${active.status}`, { defaultValue: active.status })}
                      </StatusTag>
                      {backfill && <span>{t('migration.rows', { rows: nf.format(backfill.rows) })}</span>}
                      {active.attempts > 1 && (
                        <Typography.Text type="secondary">
                          {t('migration.attempts', { n: active.attempts })}
                        </Typography.Text>
                      )}
                      {active.lastError && <Typography.Text type="danger">{active.lastError}</Typography.Text>}
                    </Space>
                  ),
                },
              ]
            : []),
        ]}
      />
      {m.error && <Alert type="error" showIcon title={t('migration.error')} description={m.error} />}
      {(canResume(m.status) || canAbort(m.status)) && (
        <Space>
          {canResume(m.status) && (
            <Button type="primary" data-action="resume" loading={busy} onClick={onResume}>
              {t('migration.resume')}
            </Button>
          )}
          {canAbort(m.status) && (
            <ConfirmButton
              danger
              data-action="abort"
              loading={busy}
              confirm={{ title: t('migration.abortConfirm') }}
              onConfirm={onAbort}
            >
              {t('migration.abort')}
            </ConfirmButton>
          )}
        </Space>
      )}
      <Collapse
        size="small"
        ghost
        data-migration-details
        items={[{ key: 'details', label: t('migration.details'), children: details }]}
      />
    </Space>
  )
}

export interface VersionHistoryProps {
  app: string
  rows: readonly VersionRow[]
  loading?: boolean
  userName: UserName
  /** 点击 "恢复到此版本"（ADR-097）；省略时不显示该操作（没有应用管理权限）。 */
  onRollback?: (versionNo: number) => void
  /** 正在生成恢复计划的版本号（按钮显示加载中）。 */
  rollingBack?: number
}

/** 恢复计划（ADR-097）：说明、计划摘要与回收站提示；历史版本在当前环境下有错误时列出诊断。计划详情默认收起。 */
export function RollbackPlan({ version, result }: { version: number; result: DslReleaseOutput }) {
  const { t } = useTranslation()
  const errors = (result.draft.diagnostics ?? []).filter((d) => d.severity !== 'warning')
  return (
    <Space orientation="vertical" style={{ width: '100%' }} data-rollback-plan>
      <Typography.Paragraph style={{ marginBottom: 0 }}>{t('release.rollbackIntro', { version })}</Typography.Paragraph>
      {result.replacesDraft && (
        <Alert data-rollback-replaces type="warning" showIcon title={t('release.rollbackReplacesDraft')} />
      )}
      {!result.draft.valid && (
        <Alert
          type="error"
          showIcon
          title={t('release.rollbackInvalid', { count: errors.length })}
          description={
            <ul style={{ margin: 0, paddingLeft: tokens.space[5] }}>
              {errors.slice(0, 10).map((d) => (
                <li key={`${d.doc}-${d.path}-${d.code}-${d.message}`}>{d.message}</li>
              ))}
            </ul>
          }
        />
      )}
      {result.plan && (
        <>
          <PlanSummary plan={result.plan} />
          <Alert type="warning" showIcon title={t('release.rollbackTrash', { days: result.trashDays })} />
          <Collapse
            ghost
            items={[{ key: 'plan', label: t('builder.publish.planDetail'), children: <PlanView plan={result.plan} /> }]}
          />
        </>
      )}
    </Space>
  )
}

/** 版本历史（第 12.2 节 /versions）：版本号、发布人、时间与业务语言的变更摘要；点击版本号进入发布详情。 */
export function VersionHistory({ app, rows, loading, userName, onRollback, rollingBack }: VersionHistoryProps) {
  const { t } = useTranslation()
  const df = useDateTimeFormat()
  return (
    <Table<VersionRow>
      size="small"
      rowKey="key"
      loading={loading}
      dataSource={[...rows]}
      pagination={false}
      locale={{ emptyText: t('migration.noVersions') }}
      columns={[
        {
          key: 'version',
          title: t('migration.version'),
          width: 140,
          render: (_, r) => {
            const label = r.versionNo ? t('migration.versionNo', { version: r.versionNo }) : t('migration.pending')
            return (
              <Space size={4} data-version={r.versionNo ?? ''}>
                {r.migration ? <Link to={migrationPath(app, r.migration.id)}>{label}</Link> : <span>{label}</span>}
                {r.current && <StatusTag tone="success">{t('migration.current')}</StatusTag>}
              </Space>
            )
          },
        },
        {
          key: 'summary',
          title: t('migration.summary'),
          render: (_, r) => (
            <Space orientation="vertical" size={0}>
              <span>{r.summary || t('migration.noSummary')}</span>
              {r.migration && r.migration.status !== 'completed' && (
                <Typography.Text type={r.migration.status === 'failed' ? 'danger' : 'secondary'}>
                  {t(`migration.statusName.${r.migration.status}`, { defaultValue: r.migration.status })}
                </Typography.Text>
              )}
            </Space>
          ),
        },
        { key: 'by', title: t('migration.publishedBy'), width: 140, render: (_, r) => userName(r.publishedBy) || '—' },
        {
          key: 'at',
          title: t('migration.publishedAt'),
          width: 180,
          render: (_, r) => df.dateTime(r.publishedAt),
        },
        ...(onRollback
          ? [
              {
                key: 'actions',
                title: '',
                width: 140,
                render: (_: unknown, r: VersionRow) =>
                  canRollback(r) && r.versionNo ? (
                    <Button
                      size="small"
                      data-action="rollback"
                      data-rollback-version={r.versionNo}
                      loading={rollingBack === r.versionNo}
                      onClick={() => onRollback(r.versionNo as number)}
                    >
                      {t('release.rollback')}
                    </Button>
                  ) : null,
              },
            ]
          : []),
      ]}
    />
  )
}
