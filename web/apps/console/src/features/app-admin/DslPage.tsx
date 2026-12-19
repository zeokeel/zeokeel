import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { DraftPlanOutput, DslDiagnostic, DslSchemaOutput } from '@zeokeel/api-client'
import { DslEditor, type DslError } from '@zeokeel/dsl-editor'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, PageHeader } from '@zeokeel/ui'
import { Alert, Button, Modal, Skeleton, Space } from 'antd'
import { useState } from 'react'
import { useNavigate, useParams } from 'react-router'
import { useAction } from '../../shared/useAction.ts'
import { kindSchemasOf, loadSource, planDraft, publishDraft, saveSource, validateDraft } from '../modeling/session.ts'
import { migrationPath } from './migration/MigrationPage.tsx'
import { PlanView } from './migration/MigrationViews.tsx'

// 输入输出结构见 @zeokeel/api-client 的 dsl-draft.ts（取自后端 internal/schema/draft.go）：
// 草稿是一份多文档 YAML（source），诊断行号对应该文本。

/** 计划可以发布：可执行且没有阻止项。 */
export function canPublish(plan: DraftPlanOutput): boolean {
  return plan.executable && (plan.plan?.blocked ?? []).length === 0
}

/** editorErrors 把诊断转换为编辑器标记；没有行号的诊断在消息前加上资源。 */
export function editorErrors(ds: readonly DslDiagnostic[]): DslError[] {
  return ds.map((d) => {
    const e: DslError = { message: d.message }
    if (d.line) e.line = d.line
    if (d.column) e.column = d.column
    if (!d.line && d.kind && d.name) e.message = `${d.kind}/${d.name}: ${d.message}`
    return e
  })
}

/** /apps/:app/admin/dsl：DSL 编辑器（整份草稿）；"发布" 先保存并 draft.plan 展示迁移计划，确认后 dsl.publish 并打开迁移进度页（第 12.5 节）。 */
export function DslPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { busy, run, message } = useAction()
  const schema = useQuery({
    queryKey: ['dsl.schema', app],
    queryFn: () => client.call<DslSchemaOutput>(`${app}.dsl.schema`),
  })
  const loaded = useQuery({ queryKey: ['dsl.source', app], queryFn: () => loadSource(client, app) })
  const [source, setSource] = useState<string>()
  const [errors, setErrors] = useState<DslError[]>([])
  const [plan, setPlan] = useState<DraftPlanOutput>()
  const text = source ?? loaded.data?.source

  const persist = async () => {
    const r = await saveSource(client, app, text ?? '')
    setErrors(editorErrors(r.diagnostics))
    setSource(r.source)
    qc.setQueryData(['dsl.source', app], { source: r.source, fromDraft: true })
  }
  const save = () =>
    run(async () => {
      await persist()
      void message.success(t('dsl.saved'))
    })
  const validate = () =>
    run(async () => {
      await persist()
      const r = await validateDraft(client, app)
      setErrors(editorErrors(r.diagnostics))
      if (r.valid) void message.success(t('dsl.valid'))
    })
  // 发布前先保存当前编辑内容，计划针对已保存的草稿生成
  const openPlan = () =>
    run(async () => {
      await persist()
      setPlan(await planDraft(client, app))
    })
  const publish = () =>
    run(async () => {
      if (!plan) return
      const r = await publishDraft(client, app, plan.contentHash)
      setPlan(undefined)
      void message.success(t('publish.published'))
      void qc.invalidateQueries({ queryKey: ['dsl.source', app] })
      navigate(migrationPath(app, r.migrationId))
    })

  const err = schema.error ?? loaded.error
  if (err) return <Alert type="error" showIcon title={errorText(t, err)} />
  if (!schema.data || text === undefined) return <Skeleton active />

  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      {/* 页头统一用 PageHeader（ADR-472）：标题在左，操作在右，主操作 "发布" 在最右 */}
      <PageHeader
        title={t('dsl.title')}
        actions={
          <>
            <Button data-action="validate" onClick={() => void validate()} loading={busy}>
              {t('dsl.validate')}
            </Button>
            <Button data-action="save" onClick={() => void save()} loading={busy}>
              {t('dsl.save')}
            </Button>
            <Button type="primary" data-action="publish" onClick={() => void openPlan()} loading={busy}>
              {t('publish.publish')}
            </Button>
          </>
        }
      />
      <Modal
        open={plan !== undefined}
        title={t('publish.planTitle')}
        width={800}
        onCancel={() => setPlan(undefined)}
        okText={t('publish.confirmPublish')}
        cancelText={t('common.cancel')}
        okButtonProps={{ disabled: !plan || !canPublish(plan), loading: busy }}
        onOk={() => void publish()}
      >
        {plan && <PlanView plan={plan} />}
      </Modal>
      <DslEditor
        path={`${app}/app.yaml`}
        value={text}
        onChange={setSource}
        kindSchemas={kindSchemasOf(schema.data)}
        errors={errors}
        height="70vh"
      />
    </Space>
  )
}
