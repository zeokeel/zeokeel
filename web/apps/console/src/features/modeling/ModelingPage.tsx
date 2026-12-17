import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { DslSchemaOutput } from '@zeokeel/api-client'
import { type LocalDiagnostic, listResources, localizeDiagnostics, ModelingWorkbench } from '@zeokeel/designer'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, StatusTag } from '@zeokeel/ui'
import { Alert, Button, Skeleton, Space, Typography } from 'antd'
import { type ReactNode, useEffect, useState } from 'react'
import { useLocation, useNavigate, useParams } from 'react-router'
import { useAction } from '../../shared/useAction.ts'
import { FOCUS_KINDS, focusPath, focusSelection, type StudioFocus } from '../builder/logic.ts'
import { kindSchemasOf, loadSource, saveSource, validateDraft } from './session.ts'

/**
 * 构建工作室的设计器页（第 12.2、12.11.3 节）：数据模型 /model[/:object]、流程与审批 /flows[/:name]、页面与导航 /pages。
 * 整份 DSL 源文本是唯一状态；保存 → draft.save（随即同步测试版），校验 → draft.validate。
 * 发布统一在 "发布到正式版" 页（第 12.5 节），入口是工作室顶部条的主按钮，本页不另设发布。
 */
export function ModelingPage({ focus = 'model', extra }: { focus?: StudioFocus; extra?: ReactNode } = {}) {
  const { app = '', object, name } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { pathname } = useLocation()
  const { busy, run, message } = useAction()
  const schema = useQuery({
    queryKey: ['modeling.schema', app],
    queryFn: async () => kindSchemasOf(await client.call<DslSchemaOutput>(`${app}.dsl.schema`)),
  })
  const loaded = useQuery({ queryKey: ['modeling.source', app], queryFn: () => loadSource(client, app) })
  const [source, setSource] = useState<string>()
  const [dirty, setDirty] = useState(false)
  const [diagnostics, setDiagnostics] = useState<LocalDiagnostic[]>([])
  // 交给设计器的选中项：地址给出名称时取它；地址回到入口（例如在数据模型中点 "对象关系图"）时保持上一次的值，不改变选中
  const [held, setHeld] = useState<string>()
  const text = source ?? loaded.data?.source
  const param = focus === 'model' ? object : focus === 'flows' ? name : undefined

  useEffect(() => {
    if (!dirty) return
    const h = (e: BeforeUnloadEvent) => e.preventDefault()
    window.addEventListener('beforeunload', h)
    return () => window.removeEventListener('beforeunload', h)
  }, [dirty])

  // 保存当前文本；诊断按提交的文本定位，再换成平台读回的文本（含分配的稳定 ID）
  const persist = async (current: string) => {
    const r = await saveSource(client, app, current)
    // 保存即触发测试版同步：刷新构建工作室的草稿、同步状态与变更数（features/builder）
    void qc.invalidateQueries({ predicate: (q) => String(q.queryKey[0]).startsWith('builder.') })
    setDiagnostics(localizeDiagnostics(current, r.diagnostics))
    setSource(r.source)
    setDirty(false)
    qc.setQueryData(['modeling.source', app], { source: r.source, fromDraft: true })
    return r
  }
  const save = () =>
    run(async () => {
      if (text === undefined) return
      const r = await persist(text)
      const n = r.diagnostics.filter((d) => d.severity === 'error').length
      if (n) void message.warning(t('modeling.savedInvalid', { count: n }))
      else void message.success(t('modeling.saved'))
    })
  const validate = () =>
    run(async () => {
      let current = text ?? ''
      if (dirty) current = (await persist(current)).source
      const r = await validateDraft(client, app)
      setDiagnostics(localizeDiagnostics(current, r.diagnostics))
      if (r.valid) void message.success(t('modeling.valid'))
      else void message.error(t('modeling.invalid', { count: r.diagnostics.length }))
    })

  const selection =
    text === undefined
      ? undefined
      : param
        ? focusSelection(listResources(text), focus, param)
        : (held ?? focusSelection(listResources(text), focus))
  if (selection !== held) setHeld(selection)

  const err = schema.error ?? loaded.error
  if (err) return <Alert type="error" showIcon title={errorText(t, err)} />
  if (!schema.data || text === undefined) return <Skeleton active />

  const errors = diagnostics.filter((d) => d.severity === 'error').length
  const toolbar = (
    <Space wrap>
      <Typography.Title level={4} style={{ margin: 0 }}>
        {t(`modeling.focus.${focus}`)}
      </Typography.Title>
      {dirty && <StatusTag tone="warning">{t('modeling.unsaved')}</StatusTag>}
      {errors > 0 && <StatusTag tone="error">{t('modeling.invalid', { count: errors })}</StatusTag>}
      <Button type="primary" data-action="save" onClick={() => void save()} loading={busy} disabled={!dirty}>
        {t('modeling.save')}
      </Button>
      <Button data-action="validate" onClick={() => void validate()} loading={busy}>
        {t('modeling.validate')}
      </Button>
      {extra}
    </Space>
  )

  return (
    <div data-page={`studio-${focus}`}>
      {!loaded.data?.fromDraft && !dirty && (
        <Alert type="info" showIcon title={t('modeling.fromPublished')} style={{ marginBottom: 12 }} />
      )}
      <ModelingWorkbench
        app={app}
        source={text}
        onChange={(s) => {
          setSource(s)
          setDirty(true)
        }}
        kindSchemas={schema.data}
        diagnostics={diagnostics}
        toolbar={toolbar}
        kinds={FOCUS_KINDS[focus]}
        {...(selection ? { initialSelection: selection } : {})}
        onSelectionChange={(sel) => {
          // 选中项写回地址（深链接）；同一路由的可选段，页面不重新挂载
          const to = focusPath(app, focus, sel)
          if (to && to !== pathname) navigate(to, { replace: true })
        }}
      />
    </div>
  )
}
