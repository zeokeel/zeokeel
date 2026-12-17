import { useQuery, useQueryClient } from '@tanstack/react-query'
import { idem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { createAjv } from '@zeokeel/jsonforms-antd'
import { errorText, PageHeader, spaClick, useZkNavigate } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import { App, Card, Skeleton } from 'antd'
import { useMemo, useState } from 'react'
import { compositionErrors, lockLines } from '../composition.ts'
import { useApiClient } from '../context.tsx'
import { capabilityId } from '../data.ts'
import { formBlockers, formSetup } from '../formSetup.ts'
import { applyFormulas } from '../formula.ts'
import type { CelEnv } from '../hooks.ts'
import { loadRecord, objectSchema } from '../loaders.ts'
import type { UiManifest } from '../manifest.ts'
import { useMe } from '../queries.ts'
import { RecordForm, usesWatermarkUser } from '../RecordForm.tsx'
import { formHeading, plainRecordTitle } from '../recordHeading.ts'
import {
  classifySubmitError,
  createArgs,
  isPendingApproval,
  overwriteArgs,
  type SubmitFailure,
  updateArgs,
} from '../submit.ts'
import { defaultUiSchema, prepareUiSchema } from '../uischema.ts'
import { useLookups } from '../useLookups.ts'
import { celErrors, fieldTypes } from '../validation.ts'
import { formFor } from '../viewmodel.ts'
import { ErrorBox, RecordErrorBox, Scoped, useAppScope } from './common.tsx'

/** /apps/:app/objects/:object/new 与 /:id/edit：JSON Forms 表单，提交 create / update（第 12.3.4 节）。 */
export function ObjectFormPage(p: {
  app: string
  object: string
  id?: string
  /** 新建时预填的字段值（详情页关联区块 "新建" 带入的关联字段）。 */
  prefill?: Record<string, unknown>
  onDone: (id: string) => void
  onCancel?: () => void
  /** 对象列表地址：页头面包屑 "对象 › 新建 / 编辑"。 */
  listHref?: string
}) {
  const scope = useAppScope(p.app)
  return (
    <Scoped scope={scope} resetKey={`${p.object}/${p.id ?? ''}`}>
      {(m) => <FormContainer {...p} m={m} env={scope.env} />}
    </Scoped>
  )
}

function FormContainer({
  app,
  object,
  id,
  prefill,
  onDone,
  onCancel,
  listHref,
  m,
  env,
}: {
  app: string
  object: string
  id?: string
  prefill?: Record<string, unknown>
  onDone: (id: string) => void
  onCancel?: () => void
  listHref?: string | undefined
  m: UiManifest
  env: CelEnv
}) {
  const client = useApiClient()
  const rec = useQuery({
    queryKey: ['get', app, object, id],
    enabled: id !== undefined,
    queryFn: ({ signal }) => loadRecord(client, m, app, object, id ?? '', signal),
  })
  if (rec.error) return <RecordErrorBox error={rec.error} onRetry={() => void rec.refetch()} listHref={listHref} />
  if (id !== undefined && !rec.data) return <Skeleton active />
  return (
    <FormEditor
      key={String(rec.data?.row_version ?? 'new')}
      app={app}
      object={object}
      m={m}
      env={env}
      record={rec.data}
      {...(prefill ? { prefill } : {})}
      onDone={onDone}
      onCancel={onCancel}
      listHref={listHref}
      reload={() => rec.refetch()}
    />
  )
}

/** 表单的 JSON Schema 校验器（与 JSON Forms 同一套 createAjv 配置）。 */
const formAjv = createAjv()

function FormEditor({
  app,
  object,
  m,
  env,
  record,
  prefill,
  onDone,
  onCancel,
  listHref,
  reload,
}: {
  app: string
  object: string
  m: UiManifest
  env: CelEnv
  record?: Record<string, unknown>
  prefill?: Record<string, unknown>
  onDone: (id: string) => void
  onCancel?: () => void
  listHref?: string | undefined
  reload: () => Promise<unknown>
}) {
  const { t } = useTranslation()
  const navigate = useZkNavigate()
  const { message } = App.useApp()
  const client = useApiClient()
  const qc = useQueryClient()
  const raw = objectSchema(m, object)
  const smField = m.objects[object]?.stateMachine?.field
  // 表单 schema（create 时有默认值的字段不必填）与初始数据（新建时预填常量默认值，第 12.3.4 节）
  const { mode, shape, schema, initial } = useMemo(() => {
    const setup = formSetup(raw, { stateMachineField: smField, record, prefill })
    // 明细可编辑条件（editableWhen）按已保存的单据求值：为假时明细只读（ADR-060）
    return record ? { ...setup, schema: lockLines(setup.schema, record, env) } : setup
  }, [raw, smField, record, prefill, env])
  const types = useMemo(() => fieldTypes(raw), [raw])
  const [uiError, uischema] = useMemo(() => {
    try {
      const src = formFor(m, object, mode) ?? defaultUiSchema(raw, shape)
      return [
        undefined,
        prepareUiSchema(src, raw, {
          cel: env.cel,
          user: env.user,
          types,
          now: () => new Date(),
          timeZone: env.timeZone,
        }),
      ] as const
    } catch (e) {
      return [e, undefined] as const
    }
  }, [m, object, mode, raw, env, types, shape])
  const [data, setData] = useState<Record<string, unknown>>(initial.data)
  // 带值（ADR-064）：选择关联记录后预填目标字段
  useLookups(app, raw, data, setData, record ? initial.data : undefined)
  const [serverErrors, setServerErrors] = useState<ErrorObject[]>([])
  const [failure, setFailure] = useState<SubmitFailure | null>(null)
  const [submitted, setSubmitted] = useState(false)
  const [busy, setBusy] = useState(false)
  const [lastArgs, setLastArgs] = useState<Record<string, unknown> | null>(null)

  // 拍照水印含用户名时读取当前用户（与平台框架共用查询工厂）
  const me = useMe({ enabled: usesWatermarkUser(raw), staleTime: Number.POSITIVE_INFINITY })
  const device = { timeZone: env.timeZone, ...(me.data?.displayName ? { user: me.data.displayName } : {}) }

  const ctx = { cel: env.cel, user: env.user, now: new Date(), timeZone: env.timeZone }
  const shown = applyFormulas(raw, data, ctx)
  const clientErrors = celErrors(raw, {
    mode: mode === 'edit' ? 'update' : 'create',
    data: shown,
    oldData: record ? initial.data : undefined,
    ...ctx,
  })
  // JSON Schema 错误（必填、pattern、长度、范围）也拦截提交；字段下方由 JSON Forms 显示，这里用于拦截与顶部汇总
  const lineErrors = compositionErrors(schema, shown, (k, o) => t(k, o ?? {}))
  const blockers = formBlockers(formAjv, schema, shown, [...clientErrors, ...lineErrors], (k, o) => t(k, o))
  const schemaErrs = blockers.slice(clientErrors.length + lineErrors.length)

  if (uiError) return <ErrorBox error={uiError} />

  // 页头（ADR-138）："新建客户" / "编辑：<记录标题>"，面包屑回到对象列表
  const objectTitle = m.objects[object]?.title ?? raw.title ?? object
  const heading = formHeading((k, o) => t(k, o ?? {}), {
    mode: mode === 'edit' ? 'edit' : 'create',
    objectTitle,
    ...(record ? { recordTitle: plainRecordTitle(m, object, record) } : {}),
  })

  const finish = (r: unknown, fallbackId: string) => {
    if (isPendingApproval(r)) {
      void message.info(t('form.approvalSubmitted'))
    } else {
      void message.success(mode === 'edit' ? t('form.saved') : t('form.created'))
    }
    const rid =
      r && typeof r === 'object' && typeof (r as { id?: unknown }).id === 'string'
        ? (r as { id: string }).id
        : fallbackId
    // 编辑页与详情页共用 ['get', …] 查询（staleTime 30 秒）：保存后让详情重新读取，否则显示保存前的值
    void qc.invalidateQueries({ queryKey: ['get', app, object, rid] })
    onDone(rid)
  }

  const send = async (args: Record<string, unknown>) => {
    setBusy(true)
    setFailure(null)
    try {
      const cap = capabilityId(app, object, mode === 'edit' ? 'update' : 'create')
      setLastArgs(args)
      const r = await client.call(cap, args, idem())
      finish(r, String(record?.id ?? ''))
    } catch (e) {
      const f = classifySubmitError(e)
      setFailure(f)
      if (f.kind === 'validation') setServerErrors(f.errors)
      if (f.kind === 'other') void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }

  const submit = () => {
    setSubmitted(true)
    if (blockers.length > 0) return
    if (mode === 'edit' && record) {
      const args = updateArgs(raw, initial.data, data, shape)
      if (Object.keys(args).length <= 2) {
        void message.info(t('form.noChanges'))
        return
      }
      void send(args)
    } else {
      void send(createArgs(raw, data, shape))
    }
  }

  const overwrite = async () => {
    if (!lastArgs || !record) return
    try {
      const latest = await loadRecord(client, m, app, object, String(record.id))
      void send(overwriteArgs(lastArgs, latest))
    } catch (e) {
      void message.error(errorText(t, e))
    }
  }

  return (
    <>
      <PageHeader
        title={heading.title}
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
          { key: 'form', title: heading.crumb },
        ]}
      />
      <Card>
        <RecordForm
          schema={schema}
          uischema={uischema ?? {}}
          data={shown}
          onChange={(d) => {
            setData(d)
            setServerErrors([])
          }}
          object={object}
          mode={mode}
          labels={initial.labels}
          device={device}
          errors={[...clientErrors, ...(submitted ? lineErrors : []), ...serverErrors]}
          schemaErrors={schemaErrs}
          showErrors={submitted}
          submitting={busy}
          conflict={failure?.kind === 'conflict'}
          locked={failure?.kind === 'locked'}
          onSubmit={submit}
          {...(onCancel ? { onCancel } : {})}
          onViewLatest={() => void reload()}
          onOverwrite={() => void overwrite()}
        />
      </Card>
    </>
  )
}
