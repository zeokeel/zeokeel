import { useQuery } from '@tanstack/react-query'
import { type ApprovalListInstancesOutput, idem, type RecordHistoryOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  cssVar,
  EmptyState,
  PageHeader,
  StatusTag,
  spaClick,
  statusColor,
  tokens,
  usePickerSource,
  useZkNavigate,
} from '@zeokeel/ui'
import { Alert, App, Button, List, Skeleton, Space, Tag } from 'antd'
import { type ReactNode, useMemo, useState } from 'react'
import { ActionButtons, useActionRunner } from '../ActionButtons.tsx'
import { objectActions } from '../actions.ts'
import { compositionOf } from '../composition.ts'
import { useApiClient } from '../context.tsx'
import { conversionUnavailable } from '../conversion.ts'
import { type DetailSection, DetailView } from '../DetailView.tsx'
import { capabilityId, type QueryResult } from '../data.ts'
import { formatValue } from '../format.ts'
import { HistoryTimeline } from '../HistoryTimeline.tsx'
import { historyItems } from '../history.ts'
import { useCelEnv, useHistoryLabels, useLabeledRows } from '../hooks.ts'
import { LinesTable } from '../LinesTable.tsx'
import { loadRecord, objectSchema } from '../loaders.ts'
import type { TransitionInfo, UiManifest } from '../manifest.ts'
import { ObjectListView } from '../ObjectViews.tsx'
import { PrintButton } from '../PrintDialog.tsx'
import { usePublishPageContext } from '../pageContext.ts'
import { AssignDialog, RecordMoreMenu, useDeleteRecord } from '../RecordOps.tsx'
import { detailHighlights } from '../recordHeading.ts'
import { recordOps } from '../recordOps.ts'
import { SlaSection } from '../SlaPanel.tsx'
import type { FieldMeta, ObjectSchema } from '../schema.ts'
import { fieldsOf } from '../schema.ts'
import { classifySubmitError, isPendingApproval } from '../submit.ts'
import { statusColors } from '../TableView.tsx'
import { availableTransitions, TransitionButtons } from '../TransitionButtons.tsx'
import { useFormatOptions } from '../useFormat.ts'
import { detailSections, needsDialog, relatedQuery, transitionArgs } from '../viewmodel.ts'
import { ErrorBox, RecordErrorBox, Scoped, useAppScope } from './common.tsx'
import { TransitionDialog } from './TransitionDialog.tsx'

// ---------- 详情 ----------

function HistorySection({ app, object, id, m }: { app: string; object: string; id: string; m: UiManifest }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const fmt = useFormatOptions()
  const q = useQuery({
    queryKey: ['history', app, object, id],
    queryFn: ({ signal }) =>
      client.call<RecordHistoryOutput>(capabilityId(app, object, 'history'), { id, limit: 50 }, { signal }),
  })
  const items = useMemo(
    () =>
      historyItems(q.data?.items ?? [], objectSchema(m, object), m.objects[object]?.stateMachine, {
        ownerTitle: t('runtime.history.owner'),
      }),
    [q.data, m, object, t],
  )
  const names = useHistoryLabels(usePickerSource(), items)
  if (q.error) return <ErrorBox error={q.error} />
  if (!q.data) return <Skeleton active />
  return <HistoryTimeline items={items} names={names} fmt={fmt} />
}

/** 记录的审批：后端 list_instances 不支持按记录过滤，取我发起的与我参与的，按 recordId 过滤。 */
function ApprovalsSection({ app, object, id }: { app: string; object: string; id: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['approvals-of', app, object, id],
    queryFn: async ({ signal }) => {
      const cap = capabilityId(app, 'approval', 'list_instances')
      const [a, b] = await Promise.all(
        (['initiated', 'involved'] as const).map((role) =>
          client.call<ApprovalListInstancesOutput>(cap, { role }, { signal }),
        ),
      )
      const seen = new Set<string>()
      const items = [...(a?.items ?? []), ...(b?.items ?? [])].filter(
        (x) => x.recordId === id && !seen.has(x.id) && seen.add(x.id) !== undefined,
      )
      return { items }
    },
  })
  if (q.error) return <ErrorBox error={q.error} />
  if (!q.data) return <Skeleton active />
  if (q.data.items.length === 0)
    return <EmptyState size="compact" illustration="inbox" title={t('runtime.detail.approvalsEmpty')} />
  return (
    <List
      dataSource={q.data.items}
      renderItem={(a) => (
        <List.Item key={a.id}>
          {a.title ?? a.approval ?? ''} <Tag>{t(`approval.status.${a.status}`, { defaultValue: a.status })}</Tag>{' '}
          {a.currentStep ?? ''}
        </List.Item>
      )}
    />
  )
}

const EMPTY_SCHEMA: ObjectSchema = { type: 'object', properties: {} }

const FALLBACK_META: FieldMeta = {
  name: '',
  title: '',
  type: 'text',
  access: 'read',
  required: false,
  readOnly: true,
  options: [],
  schema: {},
}

/** 详情页的关联区块：关联记录列表；可新建时右上角 "新建<对象>"（新记录的关联字段预填为本记录）。 */
export function RelatedSection({
  app,
  m,
  relation,
  parent,
  id,
  onOpen,
  onCreate,
}: {
  app: string
  m: UiManifest
  relation: string
  parent: string
  id: string
  onOpen?: (object: string, id: string) => void
  /** 新建关联记录；省略时不显示（没有新建权限）。 */
  onCreate?: (object: string, field: string, parentId: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const rel = m.objects[parent]?.relations?.[relation]
  const target = rel ? m.objects[rel.object] : undefined
  // 不显示指回本记录的关联列；其他 ref 列 expand、人员与部门换成显示名（不显示 ID）
  const related = rel && target ? relatedQuery(target.schema, rel.field, id) : undefined
  const q = useQuery({
    queryKey: ['related', app, parent, relation, id],
    enabled: !!rel && !!related,
    queryFn: ({ signal }) => {
      if (!rel || !related) throw new Error('关系不存在')
      return client.call<QueryResult>(capabilityId(app, rel.object, 'query'), related.args, { signal })
    },
  })
  const rows = useLabeledRows(q.data?.items ?? [], target?.schema ?? EMPTY_SCHEMA)
  if (!rel || !target || !related) return null
  if (q.error) return <ErrorBox error={q.error} />
  return (
    <>
      {onCreate && (
        <div style={{ display: 'flex', justifyContent: 'flex-end', marginBottom: 8 }}>
          <Button size="small" data-action="related-create" onClick={() => onCreate(rel.object, rel.field, id)}>
            {t('runtime.create', { object: target.title ?? target.schema.title ?? rel.object })}
          </Button>
        </div>
      )}
      <ObjectListView
        schema={target.schema}
        fields={related.columns}
        rows={rows}
        loading={q.isPending}
        onOpen={(r) => typeof r.id === 'string' && onOpen?.(rel.object, r.id)}
      />
    </>
  )
}

/** /apps/:app/objects/:object/:id：详情（字段区 + 关联 + 历史 + 附件 + 审批记录）、编辑与流转按钮。 */
export function ObjectDetailPage(
  p: DetailExtensionProps & {
    app: string
    object: string
    id: string
    onEdit?: () => void
    onOpen?: (object: string, id: string) => void
    /** 在关联区块新建关联记录（ObjectFormPage 的 prefill 带入关联字段）。 */
    onCreateRelated?: (object: string, field: string, parentId: string) => void
    /** 对象列表地址：面包屑 "对象 › 记录"（详情为三级页面，第 12.10.4 节）。 */
    listHref?: string
  },
) {
  const scope = useAppScope(p.app)
  return (
    <Scoped scope={scope} resetKey={`${p.object}/${p.id}`}>
      {(m) => <DetailContainer {...p} m={m} caps={scope.caps} />}
    </Scoped>
  )
}

/** 详情页头的关键字段摘要（ADR-138）：标签次要色、值正文色，一行排开，窄屏换行。 */
function RecordHighlights({ fields, record }: { fields: readonly FieldMeta[]; record: Record<string, unknown> }) {
  const fmt = useFormatOptions()
  return (
    <dl
      data-zk="detail-highlights"
      style={{ display: 'flex', flexWrap: 'wrap', columnGap: tokens.space[6], rowGap: tokens.space[1], margin: 0 }}
    >
      {fields.map((f) => (
        <div key={f.name} style={{ display: 'flex', gap: tokens.space[2], minWidth: 0 }}>
          <dt style={{ color: cssVar('color.textSecondary') }}>{f.title}</dt>
          <dd style={{ margin: 0, color: cssVar('color.text'), fontWeight: tokens.font.weight.medium }}>
            {formatValue(f, record[f.name], fmt)}
          </dd>
        </div>
      ))}
    </dl>
  )
}

/** 详情页扩展点：由 console 提供附件、评论、共享等区块（渲染器不关心其实现）。 */
export interface DetailContext {
  app: string
  object: string
  id: string
  record: Record<string, unknown>
  schema: ObjectSchema
  caps?: ReadonlySet<string>
  /** 重新加载记录。 */
  reload: () => void
}

export interface DetailExtensionProps {
  /** 返回 undefined 时使用默认渲染；返回 null 时不显示该区块。 */
  renderSection?: (s: DetailSection, ctx: DetailContext) => ReactNode | undefined
  /** 右上角额外按钮（编辑之后）。 */
  actions?: (ctx: DetailContext) => ReactNode
  /** 详情区块之后的内容。 */
  footer?: (ctx: DetailContext) => ReactNode
}

function DetailContainer({
  app,
  object,
  id,
  onEdit,
  onOpen,
  m,
  caps,
  renderSection: renderExt,
  actions,
  footer,
  listHref,
  onCreateRelated,
}: DetailExtensionProps & {
  app: string
  object: string
  id: string
  onEdit?: () => void
  onOpen?: (object: string, id: string) => void
  onCreateRelated?: (object: string, field: string, parentId: string) => void
  listHref?: string
  m: UiManifest
  caps?: ReadonlySet<string>
}) {
  const navigate = useZkNavigate()
  const { t } = useTranslation()
  const { message } = App.useApp()
  const client = useApiClient()
  const fmt = useFormatOptions()
  usePublishPageContext({ app, object, recordId: id })
  const [locked, setLocked] = useState(false)
  const [running, setRunning] = useState<string>()
  const [dialog, setDialog] = useState<TransitionInfo | null>(null)
  const rec = useQuery({
    queryKey: ['get', app, object, id],
    queryFn: ({ signal }) => loadRecord(client, m, app, object, id, signal),
  })
  const o = m.objects[object]
  const schema = objectSchema(m, object)
  const sm = o?.stateMachine
  const available = useMemo(
    () => new Set((sm?.transitions ?? []).map((x) => x.name).filter((n) => caps?.has(capabilityId(app, object, n)))),
    [sm, caps, app, object],
  )
  const [shown] = useLabeledRows(rec.data ? [rec.data] : [], schema)
  // 自定义动作（ADR-050）：详情视图给出 actions 时按其限定
  const actionList = useMemo(() => {
    const dv = Object.values(m.views ?? {}).find((v) => v.spec.object === object && v.spec.type === 'detail')
    return objectActions(m, object, dv)
  }, [m, object])
  const runner = useActionRunner({
    app,
    object,
    m,
    onDone: () => void rec.refetch(),
    ...(onOpen ? { onOpen } : {}),
  })
  const env = useCelEnv(m)
  const ops = recordOps(app, object, caps)
  const [assigning, setAssigning] = useState(false)
  const detailHref = listHref ? `${listHref}/${encodeURIComponent(id)}` : undefined
  const remove = useDeleteRecord({
    app,
    m,
    object,
    canRestore: ops.restore,
    onDeleted: () => {
      if (listHref && navigate) navigate(listHref)
      else void rec.refetch()
    },
    onRestored: () => {
      if (detailHref && navigate) navigate(detailHref)
      else void rec.refetch()
    },
  })
  if (rec.error) return <RecordErrorBox error={rec.error} onRetry={() => void rec.refetch()} listHref={listHref} />
  if (!rec.data) return <Skeleton active />
  const record = rec.data

  const run = async (tr: TransitionInfo, values: Record<string, unknown> = {}) => {
    setRunning(tr.name)
    try {
      const r = await client.call(capabilityId(app, object, tr.name), transitionArgs(record, values), idem())
      if (isPendingApproval(r)) void message.info(t('form.approvalSubmitted'))
      await rec.refetch()
    } catch (e) {
      const f = classifySubmitError(e)
      if (f.kind === 'locked') {
        setLocked(true)
        void message.warning(t('form.locked'))
      } else if (f.kind === 'conflict') {
        void message.warning(t('form.conflictTitle'))
        await rec.refetch()
      } else {
        void message.error(
          f.kind === 'validation' ? [f.message, ...f.errors.map((x) => x.message)].join('；') : f.message,
        )
      }
    } finally {
      setRunning(undefined)
    }
  }

  const ctx: DetailContext = {
    app,
    object,
    id,
    record,
    schema,
    ...(caps ? { caps } : {}),
    reload: () => void rec.refetch(),
  }
  const fileFields = fieldsOf(schema).filter((f) => f.type === 'file' || f.type === 'multifile')
  const objectTitle = o?.title ?? schema.title ?? object
  const titleMeta = o?.titleField ? fieldsOf(schema).find((f) => f.name === o.titleField) : undefined
  const titleRaw = o?.titleField ? (shown ?? record)[o.titleField] : undefined
  const recordTitle =
    (titleMeta ? formatValue(titleMeta, titleRaw, fmt) : titleRaw ? String(titleRaw) : '') || objectTitle
  const stateMeta = sm ? fieldsOf(schema).find((f) => f.name === sm.field) : undefined
  const stateColors = stateMeta ? statusColors(stateMeta) : undefined
  const state = sm && typeof record[sm.field] === 'string' ? (record[sm.field] as string) : undefined
  const hasPrimary =
    !!sm && availableTransitions(sm, state, available).some((x) => statusColor(x.to, { stateMachine: sm }) !== 'red')
  // 页头摘要：3–4 个关键字段（ADR-138），在字段区之前就能看到等级、负责人、金额等
  const highlights = detailHighlights(fieldsOf(schema), shown ?? record, {
    titleField: o?.titleField,
    stateField: sm?.field,
  })
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <PageHeader
        title={recordTitle}
        {...(highlights.length > 0
          ? { description: <RecordHighlights fields={highlights} record={shown ?? record} /> }
          : {})}
        breadcrumb={[
          {
            key: 'object',
            title: listHref ? (
              <a href={listHref} onClick={spaClick(navigate, listHref)}>
                {objectTitle}
              </a>
            ) : (
              objectTitle
            ),
          },
          { key: 'record', title: recordTitle },
        ]}
        {...(sm && typeof record[sm.field] === 'string'
          ? {
              tags: (
                <StatusTag
                  value={record[sm.field] as string}
                  label={formatValue(stateMeta ?? FALLBACK_META, record[sm.field], fmt)}
                  stateMachine={sm}
                  {...(stateColors ? { colors: stateColors } : {})}
                />
              ),
            }
          : {})}
        actions={
          <>
            {actions?.(ctx)}
            <ActionButtons
              actions={actionList}
              running={runner.running}
              disabled={locked}
              unavailable={
                new Set(actionList.filter((a) => conversionUnavailable(a, record, schema, env)).map((a) => a.name))
              }
              onRun={(a) => runner.start(a, [id])}
            />
            <PrintButton app={app} m={m} object={object} ids={[id]} {...(caps ? { caps } : {})} />
            <RecordMoreMenu
              disabled={locked}
              {...(ops.assign ? { assign: () => setAssigning(true) } : {})}
              {...(ops.delete ? { remove: () => remove(record) } : {})}
            />
            {onEdit && caps?.has(capabilityId(app, object, 'update')) && (
              <Button data-action="edit" type={hasPrimary ? 'default' : 'primary'} disabled={locked} onClick={onEdit}>
                {t('view.edit')}
              </Button>
            )}
            {sm && (
              <TransitionButtons
                stateMachine={sm}
                state={typeof record[sm.field] === 'string' ? (record[sm.field] as string) : undefined}
                available={available}
                locked={locked}
                emphasize
                {...(running ? { running } : {})}
                onRun={(tr) => (needsDialog(tr) ? setDialog(tr) : void run(tr))}
              />
            )}
          </>
        }
      />
      {locked && <Alert type="info" showIcon title={t('form.locked')} />}
      {!!o?.sla?.length && caps?.has(capabilityId(app, 'sla', 'get')) && (
        <SlaSection app={app} object={object} id={id} version={record.row_version} />
      )}
      <DetailView
        schema={schema}
        record={shown ?? record}
        sections={detailSections(m, object)}
        renderSection={(s) => {
          const ext = renderExt?.(s, ctx)
          if (ext !== undefined) return ext
          switch (s.type) {
            case 'related': {
              // 组成明细（ADR-060）：get 已随单据读取，显示只读明细表格与合计
              const lines = s.relation ? schema.properties?.[s.relation] : undefined
              const rows = s.relation ? record[s.relation] : undefined
              if (lines && compositionOf(lines) && Array.isArray(rows)) {
                return (
                  <LinesTable
                    lines={lines}
                    rows={rows.filter((r): r is Record<string, unknown> => !!r && typeof r === 'object')}
                  />
                )
              }
              {
                // 有关联对象的新建权限时显示 "新建<对象>"（关联字段预填为本记录）
                const relObject = s.relation ? m.objects[object]?.relations?.[s.relation]?.object : undefined
                const canCreate =
                  !!onCreateRelated && !!relObject && !!caps?.has(capabilityId(app, relObject, 'create'))
                return s.relation ? (
                  <RelatedSection
                    app={app}
                    m={m}
                    relation={s.relation}
                    parent={object}
                    id={id}
                    {...(onOpen ? { onOpen } : {})}
                    {...(canCreate && onCreateRelated ? { onCreate: onCreateRelated } : {})}
                  />
                ) : null
              }
            }
            case 'history':
              return caps?.has(capabilityId(app, object, 'history')) ? (
                <HistorySection app={app} object={object} id={id} m={m} />
              ) : null
            case 'approvals':
              return caps?.has(capabilityId(app, 'approval', 'list_instances')) ? (
                <ApprovalsSection app={app} object={object} id={id} />
              ) : null
            case 'files':
              return fileFields.length ? (
                <List
                  dataSource={fileFields}
                  renderItem={(f) => (
                    <List.Item key={f.name}>
                      {f.title}：{formatValue(f, record[f.name], fmt) || '—'}
                    </List.Item>
                  )}
                />
              ) : null
            default:
              return null
          }
        }}
      />
      {footer?.(ctx)}
      {runner.element}
      {assigning && (
        <AssignDialog
          app={app}
          object={object}
          records={[record]}
          onCancel={() => setAssigning(false)}
          onDone={() => {
            setAssigning(false)
            void rec.refetch()
          }}
        />
      )}
      {dialog && (
        <TransitionDialog
          schema={schema}
          object={object}
          transition={dialog}
          onCancel={() => setDialog(null)}
          onSubmit={async (values) => {
            await run(dialog, values)
            setDialog(null)
          }}
        />
      )}
    </Space>
  )
}
