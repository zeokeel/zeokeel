import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { createAjv, missingRequired } from '@zeokeel/jsonforms-antd'
import {
  applyFormulas,
  capabilityId,
  celErrors,
  classifySubmitError,
  createArgs,
  defaultUiSchema,
  fieldTypes,
  formFor,
  formSetup,
  isPendingApproval,
  loadRecord,
  lockLines,
  objectSchema,
  overwriteArgs,
  prepareUiSchema,
  type SubmitFailure,
  type UiManifest,
  updateArgs,
  useApiClient,
  useLookups,
  useMe,
  useSiteEnv,
} from '@zeokeel/renderer'
import { errorText, PickerSourceProvider, useDateTimeFormat } from '@zeokeel/ui'
import type { ErrorObject } from 'ajv'
import { Button, Dialog, NoticeBar, SafeArea, Toast } from 'antd-mobile'
import { useMemo, useRef, useState } from 'react'
import { useNavigate, useParams, useSearchParams } from 'react-router'
import { idem } from '../client.ts'
import type { LocalBlob } from '../drafts/drafts.ts'
import { apiSubmitter, notifyQueueChanged, useFormDraft, useOnline } from '../drafts/hooks.ts'
import { enqueue, failureError, isNetworkError, type QueueItem, QueueQuotaError, replaceIds } from '../drafts/queue.ts'
import { draftKey, localStore } from '../drafts/store.ts'
import { type DeviceContextValue, DeviceProvider } from '../form/device.tsx'
import { formErrors, MobileForm } from '../form/MobileForm.tsx'
import { matchScanned } from '../form/scan.ts'
import { type CelEnv, useAppScope } from '../hooks.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { objectPath, recordPath } from '../paths.ts'

const ajv = createAjv()

/** /apps/:app/objects/:object/new 与 /:id/edit：表单，提交 create / update（第 12.3.4 节）。 */
export function RecordFormPage() {
  const { app = '', object = '', id } = useParams()
  const { t } = useTranslation()
  const scope = useAppScope(app)
  const client = useApiClient()
  const m = scope.manifest.data
  // 从 "待提交" 打开的离线条目（?queued=<幂等键>）：以条目的参数作为表单初值，提交后替换或移出队列
  const [params] = useSearchParams()
  const queuedKey = id === undefined ? (params.get('queued') ?? undefined) : undefined
  const queued = useQuery({
    queryKey: ['offline-queue', queuedKey],
    enabled: queuedKey !== undefined,
    queryFn: async () => (await localStore().get<QueueItem>('queue', queuedKey ?? '')) ?? null,
  })
  const rec = useQuery({
    queryKey: ['get', app, object, id],
    enabled: id !== undefined && !!m,
    queryFn: ({ signal }) => loadRecord(client, m as UiManifest, app, object, id ?? '', signal),
  })
  const title = id ? t('form.edit') : t('form.create')
  const error = scope.manifest.error ?? rec.error
  if (error) {
    return (
      <Page title={title}>
        <ErrorView error={error} />
      </Page>
    )
  }
  if (!m || !scope.picker || (id !== undefined && !rec.data) || (queuedKey !== undefined && queued.isPending)) {
    return (
      <Page title={title}>
        <Loading />
      </Page>
    )
  }
  return (
    <Page title={`${title} · ${m.objects[object]?.title ?? object}`}>
      <PickerSourceProvider source={scope.picker}>
        <RecordEditor
          key={String(rec.data?.row_version ?? 'new')}
          app={app}
          object={object}
          m={m}
          env={scope.env}
          record={rec.data}
          reload={() => rec.refetch()}
          {...(queued.data ? { queued: queued.data } : {})}
        />
      </PickerSourceProvider>
    </Page>
  )
}

function RecordEditor({
  app,
  object,
  m,
  env,
  record,
  reload,
  queued,
}: {
  app: string
  object: string
  m: UiManifest
  env: CelEnv
  record?: Record<string, unknown>
  reload: () => Promise<unknown>
  /** 从 "待提交" 打开的离线条目。 */
  queued?: QueueItem
}) {
  const { t } = useTranslation()
  const df = useDateTimeFormat()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const siteEnv = useSiteEnv()
  const raw = objectSchema(m, object)
  const smField = m.objects[object]?.stateMachine?.field
  // 表单 schema（create 时有默认值的字段不必填）与初始数据（新建时预填常量默认值，第 12.3.4 节），与桌面端共用
  // 明细可编辑条件（editableWhen）按已保存的单据求值，为假时明细只读（ADR-060），与桌面端一致
  const { mode, shape, schema, initial } = useMemo(() => {
    const setup = formSetup(raw, { stateMachineField: smField, record })
    return record ? { ...setup, schema: lockLines(setup.schema, record, env) } : setup
  }, [raw, smField, record, env])
  const types = useMemo(() => fieldTypes(raw), [raw])
  const [uiError, uischema] = useMemo(() => {
    try {
      const src = formFor(m, object, mode) ?? defaultUiSchema(raw, shape)
      const ctx = { cel: env.cel, user: env.user, types, now: () => new Date(), timeZone: env.timeZone }
      return [undefined, prepareUiSchema(src, raw, ctx)] as const
    } catch (e) {
      return [e, undefined] as const
    }
  }, [m, object, mode, raw, env, types, shape])
  const [data, setData] = useState<Record<string, unknown>>(() =>
    queued ? { ...initial.data, ...queued.args } : initial.data,
  )
  // 离线拍的照片（尚未上传）：字段值中以占位 ID 引用（ADR-098）
  const [blobs, setBlobs] = useState<LocalBlob[]>(() => queued?.blobs ?? [])
  const online = useOnline()
  const user = env.user.id
  const draft = useFormDraft({
    key: draftKey({ user, env: siteEnv, app, object, ...(record ? { recordId: String(record.id) } : {}) }),
    user,
    data,
    initial: initial.data,
    blobs,
    enabled: user !== '' && !queued,
  })
  const me = useMe({ staleTime: Number.POSITIVE_INFINITY })
  const blobsRef = useRef(blobs)
  blobsRef.current = blobs
  const device: DeviceContextValue = {
    ...(me.data?.displayName ? { user: me.data.displayName } : {}),
    timeZone: env.timeZone,
    keepLocal: (field, name, blob) => {
      const bid = crypto.randomUUID()
      const next = [...blobsRef.current, { id: bid, field, name, blob }]
      blobsRef.current = next
      setBlobs(next)
      return bid
    },
    isLocal: (bid) => blobs.some((b) => b.id === bid),
    matchRecord: (target, code) => matchScanned(client, app, m, target, code),
  }
  // 带值（ADR-064）：选择关联记录后预填目标字段，与桌面端一致
  useLookups(app, raw, data, setData, record ? initial.data : undefined)
  const [serverErrors, setServerErrors] = useState<ErrorObject[]>([])
  const [failure, setFailure] = useState<SubmitFailure | null>(null)
  const [submitted, setSubmitted] = useState(false)
  const [busy, setBusy] = useState(false)
  const [lastArgs, setLastArgs] = useState<Record<string, unknown> | null>(null)
  // 提交失败（前端或后端校验）时递增，MobileForm 据此滚动并聚焦第一个错误字段
  const [focusRequest, setFocusRequest] = useState(0)

  const ctx = { cel: env.cel, user: env.user, now: new Date(), timeZone: env.timeZone }
  const shown = applyFormulas(raw, data, ctx)
  const ruleErrors = celErrors(raw, {
    mode: mode === 'edit' ? 'update' : 'create',
    data: shown,
    oldData: record ? initial.data : undefined,
    ...ctx,
  })

  const missing = missingRequired(schema, shown).length

  if (uiError) {
    return <ErrorView error={uiError} />
  }

  /** 参数中引用的本机暂存照片。 */
  const referenced = (args: Record<string, unknown>) => {
    const used = new Set(Object.values(args).flatMap((v) => (Array.isArray(v) ? v : [v])))
    return blobs.filter((b) => used.has(b.id))
  }

  /** 离线新建：进入本机队列，联网后自动提交（ADR-098）。 */
  const keepOffline = async (args: Record<string, unknown>) => {
    const titleField = m.objects[object]?.titleField
    const label = titleField && typeof shown[titleField] === 'string' ? (shown[titleField] as string) : ''
    const objTitle = m.objects[object]?.title ?? object
    try {
      await enqueue(
        localStore(),
        {
          ...(queued ? { key: queued.key } : {}),
          user,
          env: siteEnv,
          app,
          object,
          title: label ? `${objTitle} · ${label}` : objTitle,
          args,
          blobs: referenced(args),
        },
        new Date(),
      )
    } catch (e) {
      if (e instanceof QueueQuotaError) {
        Toast.show({ icon: 'fail', content: t('offline.quotaExceeded') })
        return
      }
      throw e
    }
    notifyQueueChanged()
    await draft.clear()
    Toast.show({ icon: 'success', content: t('offline.queued') })
    navigate(objectPath(app, object, siteEnv), { replace: true })
  }

  const send = async (args0: Record<string, unknown>) => {
    if (mode !== 'edit' && !navigator.onLine) {
      await keepOffline(args0)
      return
    }
    setBusy(true)
    setFailure(null)
    let args = args0
    try {
      // 联网后提交：先上传离线时暂存的照片，再以服务端文件 ID 替换占位值
      const local = referenced(args)
      if (local.length > 0) {
        const sub = apiSubmitter(client)
        const ids = new Map<string, string>()
        for (const b of local) {
          ids.set(
            b.id,
            await sub.upload(app, siteEnv, object, b.field, new File([b.blob], b.name, { type: b.blob.type })),
          )
        }
        args = replaceIds(args, ids)
      }
      setLastArgs(args)
      const r = await client.call(
        capabilityId(app, object, mode === 'edit' ? 'update' : 'create'),
        args,
        queued ? { idempotencyKey: queued.key } : idem(),
      )
      await draft.clear()
      if (queued) {
        await localStore().delete('queue', queued.key)
        notifyQueueChanged()
      }
      Toast.show({
        icon: 'success',
        content: isPendingApproval(r)
          ? t('form.approvalSubmitted')
          : mode === 'edit'
            ? t('form.saved')
            : t('form.created'),
      })
      await qc.invalidateQueries({ queryKey: ['query', app, object] })
      const rid =
        r && typeof r === 'object' && typeof (r as { id?: unknown }).id === 'string'
          ? (r as { id: string }).id
          : String(record?.id ?? '')
      if (mode === 'edit') await qc.invalidateQueries({ queryKey: ['get', app, object, rid] })
      if (rid) navigate(recordPath(app, object, rid, siteEnv), { replace: true })
      else navigate(-1)
    } catch (e) {
      if (isNetworkError(e)) {
        if (mode === 'edit') {
          // 编辑已有记录不进离线队列（避免与他人修改冲突），只保存草稿
          await draft.saveNow()
          Toast.show({ content: t('offline.editOffline') })
        } else {
          await keepOffline(args0)
        }
        return
      }
      const f = classifySubmitError(e)
      setFailure(f)
      if (f.kind === 'validation') {
        setServerErrors(f.errors)
        setFocusRequest((n) => n + 1)
      }
      if (f.kind === 'other') Toast.show({ icon: 'fail', content: errorText(t, e) })
    } finally {
      setBusy(false)
    }
  }

  const submit = () => {
    setSubmitted(true)
    if (formErrors(ajv, schema, shown, ruleErrors).length > 0) {
      setFocusRequest((n) => n + 1)
      return
    }
    if (mode === 'edit' && record) {
      const args = updateArgs(raw, initial.data, data, shape)
      if (Object.keys(args).length <= 2) {
        Toast.show({ content: t('form.noChanges') })
        return
      }
      void send(args)
    } else {
      void send(createArgs(raw, data, shape))
    }
  }

  const overwrite = async () => {
    if (!lastArgs || !record) return
    const ok = await Dialog.confirm({ content: t('form.conflictBody'), confirmText: t('form.overwrite') })
    if (!ok) return
    try {
      const latest = await loadRecord(client, m, app, object, String(record.id))
      void send(overwriteArgs(lastArgs, latest))
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    }
  }

  return (
    <div className="m-editor">
      {failure?.kind === 'conflict' && (
        <div className="m-conflict" data-role="conflict">
          <NoticeBar color="alert" content={t('form.conflictTitle')} wrap />
          <div className="m-row">
            <Button size="small" data-action="view-latest" onClick={() => void reload()}>
              {t('form.viewLatest')}
            </Button>
            <Button size="small" color="danger" data-action="overwrite" onClick={() => void overwrite()}>
              {t('form.overwrite')}
            </Button>
          </div>
        </div>
      )}
      {failure?.kind === 'locked' && <NoticeBar color="info" content={t('form.locked')} wrap />}
      {!online && (
        <NoticeBar
          color="info"
          data-role="offline-banner"
          content={mode === 'edit' ? t('offline.editOffline') : t('offline.offlineBanner')}
          wrap
        />
      )}
      {(queued?.error || queued?.failure) && (
        <NoticeBar
          color="alert"
          data-role="queued-error"
          content={queued.error ?? errorText(t, failureError(queued))}
          wrap
        />
      )}
      {draft.pending && (
        <div className="m-conflict" data-role="draft-restore">
          <NoticeBar
            color="info"
            content={`${t('offline.restoreTitle')} ${t('offline.restoreBody', {
              time: df.dateTime(draft.pending.savedAt),
            })}`}
            wrap
          />
          <div className="m-row">
            <Button
              size="small"
              color="primary"
              data-action="restore-draft"
              onClick={() => {
                const d = draft.accept()
                if (!d) return
                setData(d.data)
                setBlobs(d.blobs)
              }}
            >
              {t('offline.restore')}
            </Button>
            <Button size="small" data-action="discard-draft" onClick={() => draft.dismiss()}>
              {t('offline.discard')}
            </Button>
          </div>
        </div>
      )}
      <DeviceProvider value={device}>
        <MobileForm
          schema={schema}
          uischema={uischema}
          data={shown}
          onChange={(d) => {
            setData(d)
            setServerErrors([])
          }}
          ajv={ajv}
          object={object}
          labels={initial.labels}
          errors={[...ruleErrors, ...serverErrors]}
          showErrors={submitted}
          focusRequest={focusRequest}
        />
      </DeviceProvider>
      <div className="m-footer">
        {missing > 0 && (
          <span className="m-required-left" data-role="required-left" aria-live="polite">
            {t('form.requiredLeft', { count: missing })}
          </span>
        )}
        <Button block color="primary" size="large" loading={busy} data-action="submit" onClick={submit}>
          {t('form.submit')}
        </Button>
        <SafeArea position="bottom" />
      </div>
    </div>
  )
}
