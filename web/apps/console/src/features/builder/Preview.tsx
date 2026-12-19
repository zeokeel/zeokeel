// 向导第 ③ 步的可视化预览（第 14.6 节）：对象关系图、表单预览、列表预览、流程图；全部由草稿在前端生成，不连数据。

import { RobotOutlined } from '@ant-design/icons'
import {
  approvalGraph,
  FlowCanvas,
  FormPreview,
  flowGraph,
  layered,
  listResources,
  RelationGraphView,
  type ResourceEntry,
  smGraph,
} from '@zeokeel/designer'
import { useTranslation } from '@zeokeel/i18n'
import { formFor, ListPreview, manifestFromDsl, previewLists } from '@zeokeel/renderer'
import { cssVar, EmptyState, hairline, tokens } from '@zeokeel/ui'
import { Button, Segmented, Select, Tabs, Typography } from 'antd'
import { type ReactNode, useMemo, useState } from 'react'
import { type AskTarget, askTarget } from './logic.ts'

export interface DraftPreviewProps {
  app: string
  /** 草稿拼接的多文档 YAML（关系图、流程图）。 */
  source: string
  /** 草稿的规范化 content（表单、列表预览的 manifest）。 */
  content: unknown
  /** "让 AI 修改这里"：预填对话消息并带上目标资源。未配置 AI 时省略。 */
  onAskAi?: AskAiHandler
}

export type AskAiHandler = (prefill: string, target?: AskTarget) => void

function AskAi({ onAskAi, text, target }: { onAskAi?: AskAiHandler | undefined; text: string; target?: AskTarget }) {
  const { t } = useTranslation()
  if (!onAskAi) return null
  return (
    <Button size="small" icon={<RobotOutlined />} onClick={() => onAskAi(text, target)} data-action="ask-ai">
      {t('builder.preview.askAi')}
    </Button>
  )
}

function Bar({ children, extra }: { children?: ReactNode; extra?: ReactNode }) {
  return (
    <div
      style={{
        display: 'flex',
        alignItems: 'center',
        gap: tokens.space[3],
        marginBottom: tokens.space[3],
        flexWrap: 'wrap',
      }}
    >
      <div
        style={{ flex: 1, minWidth: 0, display: 'flex', gap: tokens.space[2], alignItems: 'center', flexWrap: 'wrap' }}
      >
        {children}
      </div>
      {extra}
    </div>
  )
}

type FlowChoice = { kind: 'Approval' | 'Workflow' | 'state'; name: string; title: string }

function flowChoices(rs: readonly ResourceEntry[]): FlowChoice[] {
  const title = (r: ResourceEntry) => String((r.value.metadata as { title?: string } | undefined)?.title ?? r.name)
  return [
    ...rs
      .filter((r) => r.kind === 'Object' && (r.value.spec as { stateMachine?: unknown } | undefined)?.stateMachine)
      .map((r): FlowChoice => ({ kind: 'state', name: r.name, title: title(r) })),
    ...rs
      .filter((r) => r.kind === 'Approval')
      .map((r): FlowChoice => ({ kind: 'Approval', name: r.name, title: title(r) })),
    ...rs
      .filter((r) => r.kind === 'Workflow')
      .map((r): FlowChoice => ({ kind: 'Workflow', name: r.name, title: title(r) })),
  ]
}

function FlowChart({ resources, choice }: { resources: readonly ResourceEntry[]; choice: FlowChoice }) {
  const { t } = useTranslation()
  const g = useMemo(() => {
    const kind = choice.kind === 'state' ? 'Object' : choice.kind
    const r = resources.find((x) => x.kind === kind && x.name === choice.name)
    const special = (id: string) =>
      id === '__start' ? t('builder.preview.start') : id === '__end' ? t('builder.preview.end') : id
    if (choice.kind === 'state') {
      const s = smGraph(r?.value as never)
      return {
        nodes: s.nodes.map((n) => ({
          id: n.id,
          label: n.title + (n.initial ? ` · ${t('builder.preview.initial')}` : ''),
        })),
        edges: s.edges.map((e) => ({
          id: e.id,
          source: e.source,
          target: e.target,
          label: e.label,
          dashed: e.wildcard,
        })),
      }
    }
    if (choice.kind === 'Approval') {
      const a = approvalGraph(r?.value as never)
      return {
        nodes: a.nodes.map((n) => ({ id: n.id, label: n.type === 'step' ? n.label : special(n.id) })),
        edges: a.edges.map((e) => ({ ...e })),
      }
    }
    const f = flowGraph(r?.value as never, ['spec', 'do'])
    return {
      nodes: f.nodes.map((n) => ({
        id: n.id,
        label: n.type === 'start' || n.type === 'end' ? special(n.id) : n.label,
      })),
      edges: f.edges.map((e) => ({ ...e })),
    }
  }, [resources, choice, t])
  const pos = layered(
    g.nodes.map((n) => n.id),
    g.edges.map((e) => [e.source, e.target] as const),
  )
  return (
    <FlowCanvas
      ariaLabel={choice.title}
      height={420}
      nodes={g.nodes.map((n) => ({
        id: n.id,
        label: n.label,
        position: pos[n.id] ?? { x: 0, y: 0 },
        connectable: false,
      }))}
      edges={g.edges}
    />
  )
}

/** 四个标签的只读预览；每个预览旁有 "让 AI 修改这里"。 */
export function DraftPreview({ app, source, content, onAskAi }: DraftPreviewProps) {
  const { t } = useTranslation()
  const resources = useMemo(() => listResources(source), [source])
  const manifest = useMemo(() => manifestFromDsl(app, content), [app, content])
  const lists = useMemo(() => previewLists(manifest), [manifest])
  const objects = Object.keys(manifest.objects)
  const [object, setObject] = useState<string>()
  const obj = object && manifest.objects[object] ? object : objects[0]
  const [purpose, setPurpose] = useState<'create' | 'edit'>('create')
  const flows = useMemo(() => flowChoices(resources), [resources])
  const [flowKey, setFlowKey] = useState<string>()
  const [tab, setTab] = useState('relations')
  const flow = flows.find((f) => `${f.kind}/${f.name}` === flowKey) ?? flows[0]
  const objectTitle = (n: string) => manifest.objects[n]?.title ?? n
  const objectSelect = (
    <Select
      aria-label={t('builder.preview.object')}
      value={obj}
      onChange={setObject}
      style={{ minWidth: 200 }}
      options={objects.map((n) => ({ value: n, label: objectTitle(n) }))}
    />
  )
  const noObjects = (
    <EmptyState
      size="compact"
      illustration="list"
      title={t('builder.preview.noObjects')}
      description={t('builder.preview.noObjectsHint')}
    />
  )

  const items = [
    {
      key: 'relations',
      label: t('builder.preview.relations'),
      children:
        objects.length === 0 ? (
          noObjects
        ) : (
          <>
            <Bar extra={<AskAi onAskAi={onAskAi} text={t('builder.preview.askRelations')} />}>
              <Typography.Text type="secondary">{t('builder.preview.relationsHint')}</Typography.Text>
            </Bar>
            <RelationGraphView
              resources={resources}
              onOpen={(_k, n) => {
                // "点对象查看字段"：转到表单预览并选中该对象
                setObject(n)
                setTab('form')
              }}
            />
          </>
        ),
    },
    {
      key: 'form',
      label: t('builder.preview.form'),
      children: !obj ? (
        noObjects
      ) : (
        <>
          <Bar
            extra={
              <AskAi
                onAskAi={onAskAi}
                target={askTarget(resources, 'form', obj)}
                text={t('builder.preview.askForm', { object: objectTitle(obj) })}
              />
            }
          >
            {objectSelect}
            <Segmented
              value={purpose}
              onChange={(v) => setPurpose(v as 'create' | 'edit')}
              options={[
                { value: 'create', label: t('builder.preview.create') },
                { value: 'edit', label: t('builder.preview.edit') },
              ]}
            />
          </Bar>
          <div style={{ maxWidth: tokens.layout.formMaxWidth }}>
            <FormPreview
              key={`${obj}/${purpose}`}
              object={obj}
              schema={manifest.objects[obj]?.schema as unknown as Record<string, unknown>}
              uischema={formFor(manifest, obj, purpose)}
              purpose={purpose}
              timeZone={manifest.timeZone}
            />
          </div>
        </>
      ),
    },
    {
      key: 'list',
      label: t('builder.preview.list'),
      children: !obj ? (
        noObjects
      ) : (
        <>
          <Bar
            extra={
              <AskAi
                onAskAi={onAskAi}
                target={askTarget(resources, 'list', obj)}
                text={t('builder.preview.askList', { object: objectTitle(obj) })}
              />
            }
          >
            {objectSelect}
            <Typography.Text type="secondary">{t('builder.preview.listHint')}</Typography.Text>
          </Bar>
          {(() => {
            const l = lists.find((x) => x.object === obj)
            const s = manifest.objects[obj]?.schema
            return l && s ? <ListPreview key={obj} schema={s} list={l} /> : null
          })()}
        </>
      ),
    },
    {
      key: 'flow',
      label: t('builder.preview.flow'),
      children: !flow ? (
        <EmptyState
          size="compact"
          illustration="start"
          title={t('builder.preview.noFlows')}
          description={t('builder.preview.noFlowsHint')}
          action={<AskAi onAskAi={onAskAi} text={t('builder.preview.askAddFlow')} />}
        />
      ) : (
        <>
          <Bar
            extra={
              <AskAi
                onAskAi={onAskAi}
                target={askTarget(resources, 'flow', flow.name, flow.kind)}
                text={t('builder.preview.askFlow', { flow: flow.title })}
              />
            }
          >
            <Select
              aria-label={t('builder.preview.flow')}
              value={`${flow.kind}/${flow.name}`}
              onChange={setFlowKey}
              style={{ minWidth: 240 }}
              options={flows.map((f) => ({
                value: `${f.kind}/${f.name}`,
                label: `${t(`builder.preview.flowKind.${f.kind}`)} · ${f.title}`,
              }))}
            />
          </Bar>
          <div style={{ border: hairline(cssVar('color.border')), borderRadius: tokens.radius.card }}>
            <FlowChart resources={resources} choice={flow} />
          </div>
        </>
      ),
    },
  ]
  return <Tabs data-zk="draft-preview" items={items} activeKey={tab} onChange={setTab} destroyOnHidden />
}
