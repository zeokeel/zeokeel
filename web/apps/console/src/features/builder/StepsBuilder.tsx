// 分步构建（第 14.7 节）：对象 → 字段 → 角色权限 → 流程 → 页面；每个子步骤嵌入建模工作台，保存即写草稿并触发测试版同步。

import { AppstoreAddOutlined, RobotOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { DslSchemaOutput, TemplateDetail } from '@zeokeel/api-client'
import {
  addResource,
  type LocalDiagnostic,
  listResources,
  localizeDiagnostics,
  ModelingWorkbench,
} from '@zeokeel/designer'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ErrorState, tokens } from '@zeokeel/ui'
import { Alert, Button, Dropdown, Segmented, Skeleton, Space, Typography } from 'antd'
import { useEffect, useState } from 'react'
import { useAction } from '../../shared/useAction.ts'
import { useTemplates } from '../../shell/useConsole.ts'
import { kindSchemasOf, loadSource, saveSource } from '../modeling/session.ts'
import { focusSelection, STEPS_SUBSTEPS, type StepsSubstep, stepsSubstepDone } from './logic.ts'
import { objectSnippets } from './snippets.ts'

function selectionFor(step: StepsSubstep, source: string): string {
  const rs = listResources(source)
  const first = (k: string) => rs.find((r) => r.kind === k)
  if (step === 'fields') {
    const o = first('Object')
    return o ? `Object/${o.name}` : 'relations'
  }
  if (step === 'roles') {
    const r = rs.find((x) => x.kind === 'Role' && x.name !== 'admin') ?? first('Role')
    return r ? `Role/${r.name}` : 'relations'
  }
  if (step === 'flows' || step === 'pages') return focusSelection(rs, step) ?? 'relations'
  return 'relations'
}

/** "常用对象"：按需读取若干模板的对象定义，点击插入（去掉依赖其他对象的字段）。 */
function Snippets({ source, onInsert }: { source: string; onInsert: (value: Record<string, unknown>) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const templates = useTemplates()
  const [open, setOpen] = useState(false)
  const names = (templates.data ?? []).slice(0, 12).map((x) => x.name)
  const q = useQuery({
    queryKey: ['builder.snippets', names],
    enabled: open && names.length > 0,
    staleTime: 10 * 60_000,
    queryFn: async () =>
      (
        await Promise.all(
          names.map((name) =>
            client.call<TemplateDetail>('platform.template.get', { name }).then(
              (d) => d.sources,
              () => '',
            ),
          ),
        )
      ).filter(Boolean),
  })
  const existing = listResources(source)
    .filter((r) => r.kind === 'Object')
    .map((r) => r.name)
  const items = q.data ? objectSnippets(q.data, existing) : []
  return (
    <Dropdown
      open={open}
      onOpenChange={setOpen}
      trigger={['click']}
      menu={{
        style: { maxHeight: 360, overflowY: 'auto' },
        items:
          q.isPending && open
            ? [{ key: '_', label: t('common.loading'), disabled: true }]
            : items.length === 0
              ? [{ key: '_', label: t('builder.steps.noSnippets'), disabled: true }]
              : items.map((s) => ({ key: s.name, label: `${s.title}（${s.name}）` })),
        onClick: ({ key }) => {
          const s = items.find((x) => x.name === key)
          if (s) onInsert(s.value)
          setOpen(false)
        },
      }}
    >
      <Button icon={<AppstoreAddOutlined />} data-action="snippets">
        {t('builder.steps.snippets')}
      </Button>
    </Dropdown>
  )
}

export interface StepsBuilderProps {
  app: string
  /** 子步骤（受控）。 */
  step: StepsSubstep
  onStep: (s: StepsSubstep) => void
  /** "让 AI 帮我完成这一步"（配置 AI 时）。 */
  onAskAi?: (prefill: string) => void
  /** 当前子步骤是否满足最少要求（"下一步" 可用）。 */
  onDone?: (done: boolean) => void
}

/** 分步构建的编辑区：子步骤切换 + 建模工作台；保存写草稿。 */
export function StepsBuilder({ app, step, onStep, onAskAi, onDone }: StepsBuilderProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const schema = useQuery({
    queryKey: ['modeling.schema', app],
    queryFn: async () => kindSchemasOf(await client.call<DslSchemaOutput>(`${app}.dsl.schema`)),
  })
  const loaded = useQuery({ queryKey: ['modeling.source', app], queryFn: () => loadSource(client, app) })
  const [source, setSource] = useState<string>()
  const [dirty, setDirty] = useState(false)
  const [diagnostics, setDiagnostics] = useState<LocalDiagnostic[]>([])
  const text = source ?? loaded.data?.source ?? ''
  const resources = listResources(text)
  const done = stepsSubstepDone(step, resources)
  const ok = done && !dirty
  useEffect(() => onDone?.(ok), [ok, onDone])

  if (schema.error || loaded.error)
    return (
      <ErrorState
        error={schema.error ?? loaded.error}
        onRetry={() => void Promise.all([schema.refetch(), loaded.refetch()])}
      />
    )
  if (!schema.data || !loaded.data) return <Skeleton active />

  const edit = (s: string) => {
    setSource(s)
    setDirty(true)
  }
  const save = () =>
    run(async () => {
      const r = await saveSource(client, app, text)
      setDiagnostics(localizeDiagnostics(text, r.diagnostics))
      setSource(r.source)
      setDirty(false)
      await qc.invalidateQueries({ predicate: (q) => String(q.queryKey[0]).startsWith('builder.') })
      void (r.valid ? message.success(t('builder.steps.saved')) : message.warning(t('builder.steps.savedInvalid')))
    })

  return (
    <div data-zk="steps-builder" data-substep={step} style={{ display: 'grid', gap: tokens.space[3] }}>
      <Segmented
        block
        value={step}
        onChange={(v) => onStep(v as StepsSubstep)}
        options={STEPS_SUBSTEPS.map((s, i) => ({ value: s, label: `${i + 1} ${t(`builder.steps.${s}`)}` }))}
      />
      <Alert type="info" showIcon title={t(`builder.steps.${step}Hint`)} />
      <ModelingWorkbench
        key={step}
        app={app}
        source={text}
        onChange={edit}
        kindSchemas={schema.data}
        diagnostics={diagnostics}
        initialSelection={selectionFor(step, text)}
        toolbar={
          <Space wrap>
            {step === 'objects' && <Snippets source={text} onInsert={(v) => edit(addResource(text, v))} />}
            {onAskAi && (
              <Button
                icon={<RobotOutlined />}
                onClick={() => onAskAi(t(`builder.steps.ask.${step}`))}
                data-action="ask-ai"
              >
                {t('builder.steps.askAi')}
              </Button>
            )}
            <Button type="primary" loading={busy} disabled={!dirty} onClick={() => void save()} data-action="save">
              {t('common.save')}
            </Button>
          </Space>
        }
      />
      {!done && <Typography.Text type="secondary">{t(`builder.steps.${step}Need`)}</Typography.Text>}
    </div>
  )
}
