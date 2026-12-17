import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { ApprovalListInstancesOutput, RecordHistoryOutput, SLAGetOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  capabilityId,
  classifySubmitError,
  conversionUnavailable,
  type DetailSection,
  fieldsOf,
  formatAt,
  formatValue,
  type HistoryChangeLine,
  historyItems,
  isPendingApproval,
  labelHistoryValue,
  loadRecord,
  needsDialog,
  type ObjectSchema,
  objectSchema,
  printTemplatesFor,
  type QueryResult,
  recordOps,
  relatedQuery,
  type TransitionInfo,
  transitionArgs,
  type UiManifest,
  useApiClient,
  useFormatOptions as useFormat,
  useHistoryLabels,
  useLabeledRowsFrom,
  useSiteEnv,
  useUserNames,
} from '@zeokeel/renderer'
import type { PickerSource } from '@zeokeel/ui'
import { errorText, PickerSourceProvider, StatusTag } from '@zeokeel/ui'
import { ActionSheet, Button, List, NoticeBar, PullToRefresh, SafeArea, Tag, Toast } from 'antd-mobile'
import { useMemo, useState } from 'react'
import { useNavigate, useParams } from 'react-router'
import { recordApprovals } from '../approvals/model.ts'
import { idem } from '../client.ts'
import { useAppScope } from '../hooks.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { recordTitle } from '../list/model.ts'
import { approvalPath, objectPath, recordPath } from '../paths.ts'
import { useAppAccess } from '../permissions.ts'
import { useMobileActionRunner } from '../records/ActionPopup.tsx'
import {
  footerLayout,
  mobileSections,
  recordActions,
  recordTransitions,
  relatedLine,
  sectionFields,
  sheetItems,
} from '../records/model.ts'
import { AssignPopup, confirmDelete, PrintPopup } from '../records/RecordOpsPopups.tsx'
import { CommentsSection, FilesSection } from '../records/RecordSections.tsx'
import { TransitionPopup } from '../records/TransitionPopup.tsx'
import { SlaCard } from '../sla/SlaCard.tsx'

const NO_SCHEMA: ObjectSchema = { type: 'object', properties: {} }

const SECTION_TITLE: Record<DetailSection['type'], string> = {
  fields: 'view.fields',
  related: 'view.related',
  history: 'view.history',
  files: 'view.files',
  approvals: 'view.approvals',
  comments: 'view.comments',
}

/** /apps/:app/objects/:object/:id：详情（字段、关联、历史、审批记录）、编辑与流转。 */
export function RecordDetailPage() {
  const { app = '', object = '', id = '' } = useParams()
  const { t } = useTranslation()
  const navigate = useNavigate()
  const env = useSiteEnv()
  const client = useApiClient()
  const fmt = useFormat()
  const scope = useAppScope(app)
  // 删除他人评论：负责人或业务管理员（权限集 apps[].manage，第 8.3.1 节）；不再用 "能否列角色" 推断
  const access = useAppAccess(app)
  const qc = useQueryClient()
  const m = scope.manifest.data
  const [locked, setLocked] = useState(false)
  const [sheet, setSheet] = useState(false)
  const [dialog, setDialog] = useState<TransitionInfo | null>(null)
  const rec = useQuery({
    queryKey: ['get', app, object, id],
    enabled: !!m,
    queryFn: ({ signal }) => loadRecord(client, m as UiManifest, app, object, id, signal),
  })
  const actionRunner = useMobileActionRunner({
    app,
    object,
    id,
    m,
    onDone: () => void rec.refetch(),
    onOpen: (o, rid) => navigate(recordPath(app, o, rid, env)),
  })
  // 更换负责人、打印（ADR-115、118）
  const [assigning, setAssigning] = useState(false)
  const [printing, setPrinting] = useState(false)
  // 服务时限（ADR-091）：对象有 sla 且有 <app>.sla.get 时显示；记录版本变化或每分钟刷新
  const hasSla = !!m?.objects[object]?.sla?.length && !!scope.caps?.has(capabilityId(app, 'sla', 'get'))
  const sla = useQuery({
    queryKey: ['sla', app, object, id, rec.data?.row_version],
    enabled: hasSla && !!rec.data,
    queryFn: ({ signal }) => client.call<SLAGetOutput>(capabilityId(app, 'sla', 'get'), { object, id }, { signal }),
    refetchInterval: 60_000,
  })
  // 字段区的人员、部门显示名称而不是 ID（与桌面端相同，第 12.3 节）
  const [shown] = useLabeledRowsFrom(scope.picker, rec.data ? [rec.data] : [], m?.objects[object]?.schema ?? NO_SCHEMA)
  const error = scope.manifest.error ?? rec.error
  if (error) {
    return (
      <Page>
        <ErrorView error={error} onRetry={() => void rec.refetch()} />
      </Page>
    )
  }
  if (!m || !rec.data) {
    return (
      <Page>
        <Loading />
      </Page>
    )
  }
  const record = rec.data
  const schema = objectSchema(m, object)
  const transitions = recordTransitions(app, object, m, record, scope.caps)
  const actions = recordActions(m, object)
  const ops = recordOps(app, object, scope.caps)
  const printable = !!scope.caps?.has(capabilityId(app, object, 'print')) && printTemplatesFor(m, object).length > 0
  const notNow = new Set(
    actions.filter((a) => conversionUnavailable(a, record, schema, scope.env)).map((a) => `action:${a.name}`),
  )
  const items = sheetItems(transitions, actions, [
    ...(ops.assign ? [{ key: 'op:assign', text: t('recordOps.assign') }] : []),
    ...(printable ? [{ key: 'op:print', text: t('print.button') }] : []),
    ...(ops.delete ? [{ key: 'op:delete', text: t('recordOps.delete'), danger: true }] : []),
  ]).map((x) =>
    notNow.has(x.key) ? { ...x, disabled: true, description: t('lines.convertNotNow', { action: x.text }) } : x,
  )
  const fileFields = fieldsOf(schema).filter((f) => f.type === 'file' || f.type === 'multifile')
  // 有附件区块时附件只在附件区块显示（字段区不显示文件编号）
  const sections = mobileSections(m, object)
  const hasFiles = fileFields.length > 0 && sections.some((s) => s.type === 'files')
  const canEdit = !!scope.caps?.has(capabilityId(app, object, 'update'))
  // 底栏主次（ADR-145）：主按钮在右侧（拇指区），其余进次要按钮打开的面板
  const footer = footerLayout(canEdit, items)

  const run = async (tr: TransitionInfo, values: Record<string, unknown> = {}) => {
    try {
      const r = await client.call(capabilityId(app, object, tr.name), transitionArgs(record, values), idem())
      Toast.show({
        icon: 'success',
        content: isPendingApproval(r) ? t('form.approvalSubmitted') : t('mobile.actionDone'),
      })
      setDialog(null)
      await rec.refetch()
    } catch (e) {
      const f = classifySubmitError(e)
      if (f.kind === 'locked') {
        setLocked(true)
        Toast.show({ content: t('form.locked') })
      } else if (f.kind === 'conflict') {
        Toast.show({ content: t('form.conflictTitle') })
        await rec.refetch()
      } else {
        Toast.show({
          icon: 'fail',
          content: f.kind === 'validation' ? [f.message, ...f.errors.map((x) => x.message)].join('；') : f.message,
        })
      }
    }
  }

  /** 操作面板与底栏主按钮共用：按项的键执行流转、动作或记录操作。 */
  const onSheetAction = (key: string) => {
    if (key === 'op:assign') {
      setAssigning(true)
      return
    }
    if (key === 'op:print') {
      setPrinting(true)
      return
    }
    if (key === 'op:delete') {
      void confirmDelete(t, (cap, args) => client.call(cap, args, idem()), {
        app,
        m,
        object,
        record,
        canRestore: ops.restore,
      }).then((ok) => {
        if (!ok) return
        void qc.invalidateQueries({ queryKey: ['query', app, object] })
        navigate(objectPath(app, object, env), { replace: true })
      })
      return
    }
    const act = actions.find((x) => `action:${x.name}` === key)
    if (act) {
      actionRunner.start(act)
      return
    }
    const tr = transitions.find((x) => `transition:${x.name}` === key)
    if (!tr) return
    if (needsDialog(tr)) setDialog(tr)
    else void run(tr)
  }

  const section = (s: DetailSection, i: number) => {
    const title = s.title ?? t(SECTION_TITLE[s.type])
    switch (s.type) {
      case 'fields':
        return (
          <List key={i} header={title} mode="card">
            {sectionFields(schema, s)
              .filter((f) => !hasFiles || (f.type !== 'file' && f.type !== 'multifile'))
              .map((f) => (
                <List.Item
                  key={f.name}
                  extra={<span className="m-value">{formatValue(f, (shown ?? record)[f.name], fmt) || '—'}</span>}
                >
                  {f.title}
                </List.Item>
              ))}
          </List>
        )
      case 'related':
        return s.relation ? (
          <RelatedSection
            key={i}
            app={app}
            m={m}
            parent={object}
            relation={s.relation}
            id={id}
            title={title}
            picker={scope.picker}
          />
        ) : null
      case 'history':
        return scope.caps?.has(capabilityId(app, object, 'history')) ? (
          <HistorySection key={i} app={app} object={object} id={id} m={m} title={title} picker={scope.picker} />
        ) : null
      case 'approvals':
        return scope.caps?.has(capabilityId(app, 'approval', 'list_instances')) ? (
          <ApprovalsSection key={i} app={app} id={id} title={title} />
        ) : null
      case 'files':
        return fileFields.length ? (
          <FilesSection key={i} app={app} fields={fileFields} record={record} title={title} />
        ) : null
      case 'comments':
        return scope.caps?.has(`${app}.comment.list`) ? (
          <CommentsSection
            key={i}
            app={app}
            object={object}
            id={id}
            meId={m.user?.id}
            isAdmin={access.manage}
            title={title}
          />
        ) : null
      default:
        return null
    }
  }

  return (
    <Page title={recordTitle(m, object, record)}>
      <PullToRefresh onRefresh={async () => void (await rec.refetch())}>
        {locked && <NoticeBar color="info" content={t('form.locked')} wrap />}
        {sla.data && <SlaCard items={sla.data.items} timeZone={fmt.timeZone} />}
        {sections.map(section)}
      </PullToRefresh>
      {(footer.primary || footer.rest.length > 0) && (
        <div className="m-footer m-row">
          {footer.rest.length > 0 && (
            <Button block data-action="transitions" disabled={locked} onClick={() => setSheet(true)}>
              {footer.rest.length === 1 ? footer.rest[0]?.text : t('mobile.more')}
            </Button>
          )}
          {footer.primary === 'edit' ? (
            <Button
              block
              color="primary"
              data-action="edit"
              disabled={locked}
              onClick={() => navigate(`${recordPath(app, object, id, env)}/edit`)}
            >
              {t('view.edit')}
            </Button>
          ) : footer.primary ? (
            <Button
              block
              color="primary"
              data-action="primary-transition"
              data-key={footer.primary.key}
              disabled={locked}
              onClick={() => {
                if (footer.primary && footer.primary !== 'edit') onSheetAction(footer.primary.key)
              }}
            >
              {footer.primary.text}
            </Button>
          ) : null}
          <SafeArea position="bottom" />
        </div>
      )}
      <ActionSheet
        visible={sheet}
        onClose={() => setSheet(false)}
        cancelText={t('common.cancel')}
        actions={footer.rest}
        onAction={(a) => {
          setSheet(false)
          onSheetAction(String(a.key))
        }}
      />
      {scope.picker && <PickerSourceProvider source={scope.picker}>{actionRunner.element}</PickerSourceProvider>}
      {assigning && scope.picker && (
        <PickerSourceProvider source={scope.picker}>
          <AssignPopup
            app={app}
            object={object}
            record={record}
            onClose={() => setAssigning(false)}
            onDone={() => {
              setAssigning(false)
              void rec.refetch()
            }}
          />
        </PickerSourceProvider>
      )}
      {printing && <PrintPopup app={app} m={m} object={object} id={id} onClose={() => setPrinting(false)} />}
      {dialog && (
        <TransitionPopup
          schema={schema}
          object={object}
          transition={dialog}
          onClose={() => setDialog(null)}
          onSubmit={(v) => run(dialog, v)}
        />
      )}
    </Page>
  )
}

/** 关联区块：列出关联记录；没有时显示空状态文字（不留空白），加载中显示 “加载中”。 */
export function RelatedSection({
  app,
  m,
  parent,
  relation,
  id,
  title,
  picker,
}: {
  app: string
  m: UiManifest
  parent: string
  relation: string
  id: string
  title: string
  picker: PickerSource | undefined
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const env = useSiteEnv()
  const fmt = useFormat()
  const rel = m.objects[parent]?.relations?.[relation]
  const target = rel ? m.objects[rel.object] : undefined
  // 引用列 expand、人员与部门换成显示名：行显示记录标题与摘要，不显示 ID（与桌面端 relatedQuery 相同）
  const related = rel && target ? relatedQuery(target.schema, rel.field, id) : undefined
  const q = useQuery({
    queryKey: ['related', app, parent, relation, id],
    enabled: !!rel && !!related,
    queryFn: ({ signal }) => {
      if (!rel || !related || !target) throw new Error('关系不存在')
      const fields = [
        ...new Set(['id', ...(target.titleField ? [target.titleField] : []), ...(related.args.fields as string[])]),
      ]
      return client.call<QueryResult>(
        capabilityId(app, rel.object, 'query'),
        { ...related.args, fields, limit: 20 },
        { signal },
      )
    },
  })
  const rows = useLabeledRowsFrom(picker, q.data?.items ?? [], target?.schema ?? NO_SCHEMA)
  if (!rel || !target) return null
  return (
    <List header={rel.title ?? title} mode="card">
      {q.error && <List.Item>{errorText(t, q.error)}</List.Item>}
      {q.isPending && !q.error && <List.Item>{t('common.loading')}</List.Item>}
      {q.isSuccess && rows.length === 0 && (
        <List.Item>
          <span style={{ color: 'var(--adm-color-weak)' }}>{t('runtime.detail.relatedEmpty')}</span>
        </List.Item>
      )}
      {rows.map((r) => {
        const line = relatedLine(m, rel.object, rel.field, r, fmt)
        return (
          <List.Item
            key={String(r.id)}
            description={line.description}
            onClick={() => navigate(recordPath(app, rel.object, String(r.id), env))}
          >
            {line.title}
          </List.Item>
        )
      })}
      {q.data?.hasMore && <List.Item onClick={() => navigate(objectPath(app, rel.object, env))}>…</List.Item>}
    </List>
  )
}

function HistorySection({
  app,
  object,
  id,
  m,
  title,
  picker,
}: {
  app: string
  object: string
  id: string
  m: UiManifest
  title: string
  picker: PickerSource | undefined
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const fmt = useFormat()
  const [open, setOpen] = useState<string>()
  const q = useQuery({
    queryKey: ['history', app, object, id],
    queryFn: ({ signal }) =>
      client.call<RecordHistoryOutput>(capabilityId(app, object, 'history'), { id, limit: 20 }, { signal }),
  })
  // 新建汇总为一行、隐藏系统字段、流转显示 DSL 标题、引用与人员显示名称（与桌面端共用 historyItems）
  const items = useMemo(
    () =>
      historyItems(q.data?.items ?? [], objectSchema(m, object), m.objects[object]?.stateMachine, {
        ownerTitle: t('runtime.history.owner'),
      }),
    [q.data, m, object, t],
  )
  const names = useHistoryLabels(picker, items)
  const userName = useUserNames(items.map((h) => h.actorId))
  const value = (c: HistoryChangeLine, v: unknown) => {
    if (v === null || v === undefined || v === '') return '—'
    const lv = labelHistoryValue(c, v, names)
    return (c.meta ? formatValue(c.meta, lv, fmt) : typeof lv === 'object' ? JSON.stringify(lv) : String(lv)) || '—'
  }
  return (
    <List header={title} mode="card">
      {q.error && <List.Item>{errorText(t, q.error)}</List.Item>}
      {q.data && items.length === 0 && <List.Item>{t('runtime.history.empty')}</List.Item>}
      {items.map((h) => {
        const create = h.kind === 'create'
        const expanded = open === h.id
        const lines = !create || expanded ? h.changes : []
        return (
          <List.Item
            key={h.id}
            data-history-entry={h.kind}
            {...(create && h.changes.length > 0
              ? { onClick: () => setOpen(expanded ? undefined : h.id) }
              : { arrowIcon: false })}
            description={
              <>
                {lines.map((c) => (
                  <div key={c.field}>
                    {c.title}：{create ? value(c, c.new) : `${value(c, c.old)} → ${value(c, c.new)}`}
                  </div>
                ))}
                {create && !expanded && h.changes.length > 0 && (
                  <div>{t('runtime.history.showDetails', { count: h.changes.length })}</div>
                )}
              </>
            }
          >
            {formatAt(h.at, fmt)} {h.actorId ? (names.get(h.actorId) ?? userName(h.actorId)) : ''}{' '}
            {create ? (
              t('runtime.history.created')
            ) : (
              <StatusTag tone={h.transitionTitle ? 'processing' : 'neutral'}>
                {h.transitionTitle ?? t(`runtime.history.actions.${h.action}`, { defaultValue: h.action })}
              </StatusTag>
            )}
          </List.Item>
        )
      })}
    </List>
  )
}

function ApprovalsSection({ app, id, title }: { app: string; id: string; title: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const env = useSiteEnv()
  // 后端 list_instances 不支持按记录过滤（缺口）：取我发起的与我参与的，合并后按 recordId 过滤。
  const q = useQuery({
    queryKey: ['approvals-of', app, id],
    queryFn: async ({ signal }) => {
      const list = (role: 'initiated' | 'involved') =>
        client.call<ApprovalListInstancesOutput>(
          capabilityId(app, 'approval', 'list_instances'),
          { role, limit: 200 },
          { signal },
        )
      const [a, b] = await Promise.all([list('initiated'), list('involved')])
      return recordApprovals([a.items, b.items], id)
    },
  })
  if (q.data && q.data.length === 0) return null
  return (
    <List header={title} mode="card">
      {q.error && <List.Item>{errorText(t, q.error)}</List.Item>}
      {q.data?.map((a) => (
        <List.Item
          key={a.id}
          onClick={() => navigate(approvalPath(app, a.id, env))}
          extra={<Tag>{t(`approval.status.${a.status}`, { defaultValue: a.status })}</Tag>}
        >
          {a.title ?? a.approval ?? ''}
        </List.Item>
      ))}
    </List>
  )
}
