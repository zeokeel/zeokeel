// 流程设计器（第 5.7 节，Open Workflow 1.1.0 的平台子集）：触发方式、任务图（顺序 / then / switch 分支）、任务属性。

import { ArrowDownOutlined, ArrowUpOutlined, PlusOutlined } from '@ant-design/icons'
import type { WorkflowResource } from '@zeokeel/schema-types'
import { StatusTag, type StatusTone } from '@zeokeel/ui'
import { Alert, Breadcrumb, Button, Card, Col, Popconfirm, Row, Select, Space, Tag, Typography } from 'antd'
import { useState } from 'react'
import { atPointer, pointer } from '../diagnostics.ts'
import { readLayout, withLayout, workflowGraph, writeLayout } from '../layout.ts'
import { layered } from '../relations.ts'
import {
  addSwitchCase,
  addTask,
  childLists,
  connectTasks,
  END,
  flowGraph,
  moveTask,
  PALETTE,
  removeTask,
  renameTask,
  replaceTask,
  START,
  type Support,
  setTaskProp,
  setTrigger,
  type TaskEntry,
  type TaskType,
  type Trigger,
  taskList,
  taskSupport,
  trigger,
} from '../workflow.ts'
import { getAt, type Path, setAt } from '../yamledit.ts'
import { NumberField, SelectField, SwitchField, TextField, YamlField } from './controls.tsx'
import { FlowCanvas, type Selection } from './FlowCanvas.tsx'
import { useT } from './i18n.ts'
import type { DesignerProps } from './types.ts'

const SUPPORT_TONE: Record<Support, StatusTone> = {
  mvp: 'success',
  p1: 'processing',
  p2: 'warning',
  unsupported: 'error',
}

interface Level {
  label: string
  path: Path
}

function TriggerEditor({ wf, app, edit }: { wf: WorkflowResource; app: string; edit: DesignerProps['edit'] }) {
  const t = useT()
  const tr = trigger(wf)
  const set = (next: Trigger) => edit((d) => setTrigger(d, next))
  return (
    <Card size="small" title={t('designer.wf.trigger')} style={{ marginBottom: 12 }}>
      <Space wrap align="start">
        <SelectField
          label={t('designer.wf.triggerKind')}
          value={tr.kind}
          options={['none', 'event', 'cron'].map((k) => ({ value: k, label: t(`designer.wf.triggers.${k}`) }))}
          onCommit={(k) =>
            set(
              k === 'cron'
                ? { kind: 'cron', cron: '0 9 * * *' }
                : k === 'event'
                  ? { kind: 'event', type: '', subject: `${app}/` }
                  : { kind: 'none' },
            )
          }
        />
        {tr.kind === 'cron' && (
          <TextField
            label={t('designer.wf.cron')}
            code
            value={tr.cron}
            help={t('designer.wf.cronHelp')}
            error={tr.cron.trim().split(/\s+/).length !== 5 ? t('designer.wf.cronFields') : undefined}
            onCommit={(v) => set({ kind: 'cron', cron: v })}
          />
        )}
        {tr.kind === 'event' && (
          <>
            <TextField
              label={t('designer.wf.eventType')}
              code
              value={tr.type}
              placeholder="<反转组名>.record.created"
              onCommit={(v) => set({ ...tr, type: v })}
            />
            <TextField
              label={t('designer.wf.eventSubject')}
              code
              value={tr.subject}
              placeholder={`${app}/<object>`}
              onCommit={(v) => set({ ...tr, subject: v || undefined } as Trigger)}
            />
            <YamlField
              label={t('designer.wf.eventData')}
              value={tr.data}
              onCommit={(v) => set({ ...tr, data: (v as Record<string, unknown>) ?? undefined } as Trigger)}
            />
          </>
        )}
      </Space>
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {t('designer.wf.triggerHelp')}
      </Typography.Text>
    </Card>
  )
}

function TaskEditor({
  task,
  listPath,
  names,
  edit,
  onRenamed,
  onRemoved,
  onOpenChild,
}: {
  task: TaskEntry
  listPath: Path
  names: readonly string[]
  edit: DesignerProps['edit']
  onRenamed: (n: string) => void
  onRemoved: () => void
  onOpenChild: (label: string, path: Path) => void
}) {
  const t = useT()
  const p = task.path
  const v = task.task
  const set = (rel: Path, value: unknown) => edit((d) => setTaskProp(d, p, rel, value === '' ? undefined : value))
  const at = (rel: Path) => getAtObj(v, rel)
  const support = taskSupport(task.type)
  const thenOpts = [
    { value: 'continue', label: 'continue' },
    { value: 'exit', label: 'exit' },
    { value: 'end', label: 'end' },
    ...names.filter((n) => n !== task.name).map((n) => ({ value: n, label: n })),
  ]
  const str = (rel: Path) => {
    const x = at(rel)
    return x === undefined ? undefined : String(x)
  }
  return (
    <Card
      size="small"
      data-testid="task-editor"
      title={
        <Space>
          {task.name}
          <Tag>{t(`designer.wf.types.${task.type}`)}</Tag>
          <StatusTag tone={SUPPORT_TONE[support]}>{t(`designer.wf.support.${support}`)}</StatusTag>
        </Space>
      }
      extra={
        <Space size={2}>
          <Button
            size="small"
            icon={<ArrowUpOutlined />}
            aria-label={t('designer.common.moveUp')}
            onClick={() => edit((d) => moveTask(d, listPath, task.index, task.index - 1))}
          />
          <Button
            size="small"
            icon={<ArrowDownOutlined />}
            aria-label={t('designer.common.moveDown')}
            onClick={() => edit((d) => moveTask(d, listPath, task.index, task.index + 1))}
          />
          <Popconfirm
            title={t('designer.common.confirmDelete')}
            onConfirm={() => {
              if (edit((d) => removeTask(d, listPath, task.index))) onRemoved()
            }}
          >
            <Button size="small" danger>
              {t('designer.common.delete')}
            </Button>
          </Popconfirm>
        </Space>
      }
    >
      {support === 'unsupported' && (
        <Alert type="error" showIcon title={t('designer.wf.unsupported')} style={{ marginBottom: 8 }} />
      )}
      <TextField
        label={t('designer.wf.taskName')}
        code
        value={task.name}
        onCommit={(n) => {
          if (edit((d) => renameTask(d, listPath, task.index, n))) onRenamed(n)
        }}
      />
      <TextField
        label={t('designer.wf.if')}
        code
        value={str(['if'])}
        help={t('designer.wf.exprHelp')}
        onCommit={(x) => set(['if'], x)}
      />
      {task.type !== 'switch' && task.type !== 'raise' && (
        <SelectField
          label={t('designer.wf.thenLabel')}
          value={str(['then'])}
          allowClear
          options={thenOpts}
          onCommit={(x) => set(['then'], x)}
        />
      )}

      {task.type === 'call_zeokeel' && (
        <>
          <TextField
            label={t('designer.wf.capability')}
            code
            value={str(['with', 'capability'])}
            placeholder="<app>.<object>.create"
            help={t('designer.wf.capabilityHelp')}
            onCommit={(x) => set(['with', 'capability'], x)}
          />
          <YamlField
            label={t('designer.wf.args')}
            value={at(['with', 'args'])}
            onCommit={(x) => set(['with', 'args'], x ?? {})}
          />
        </>
      )}
      {task.type === 'call_http' && (
        <>
          <SelectField
            label={t('designer.wf.method')}
            value={str(['with', 'method'])}
            options={['get', 'post', 'put', 'patch', 'delete'].map((m) => ({ value: m, label: m.toUpperCase() }))}
            onCommit={(x) => set(['with', 'method'], x)}
          />
          <TextField
            label={t('designer.wf.endpoint')}
            code
            value={str(['with', 'endpoint'])}
            help={t('designer.wf.endpointHelp')}
            onCommit={(x) => set(['with', 'endpoint'], x)}
          />
          <YamlField
            label={t('designer.wf.body')}
            value={at(['with', 'body'])}
            onCommit={(x) => set(['with', 'body'], x)}
          />
        </>
      )}
      {task.type === 'set' && (
        <YamlField label={t('designer.wf.set')} value={at(['set'])} onCommit={(x) => set(['set'], x ?? {})} />
      )}
      {task.type === 'switch' && (
        <>
          {((at(['switch']) as Record<string, Record<string, unknown>>[] | undefined) ?? []).map((c, i) => {
            const [cname, body] = Object.entries(c ?? {})[0] ?? ['', {}]
            return (
              <Card key={cname} size="small" type="inner" title={cname} style={{ marginBottom: 8 }}>
                <TextField
                  label={t('designer.wf.when')}
                  code
                  value={body?.when === undefined ? undefined : String(body.when)}
                  help={t('designer.wf.whenHelp')}
                  onCommit={(x) => set(['switch', i, cname, 'when'], x)}
                />
                <SelectField
                  label={t('designer.wf.thenLabel')}
                  value={body?.then === undefined ? undefined : String(body.then)}
                  allowClear
                  options={thenOpts}
                  onCommit={(x) => set(['switch', i, cname, 'then'], x)}
                />
                <Button
                  size="small"
                  danger
                  onClick={() =>
                    edit((d) => {
                      const cases = (getAt(d, [...p, 'switch']) as unknown[]) ?? []
                      setAt(
                        d,
                        [...p, 'switch'],
                        cases.filter((_, j) => j !== i),
                      )
                    })
                  }
                >
                  {t('designer.common.delete')}
                </Button>
              </Card>
            )
          })}
          <Button size="small" icon={<PlusOutlined />} onClick={() => edit((d) => addSwitchCase(d, p, 'continue'))}>
            {t('designer.wf.addCase')}
          </Button>
        </>
      )}
      {task.type === 'for' && (
        <Space wrap>
          <TextField label="each" code value={str(['for', 'each'])} onCommit={(x) => set(['for', 'each'], x)} />
          <TextField label="in" code value={str(['for', 'in'])} onCommit={(x) => set(['for', 'in'], x)} />
          <TextField label="at" code value={str(['for', 'at'])} onCommit={(x) => set(['for', 'at'], x)} />
          <TextField label="while" code value={str(['while'])} onCommit={(x) => set(['while'], x)} />
        </Space>
      )}
      {task.type === 'wait' && (
        <Space wrap>
          {(['days', 'hours', 'minutes', 'seconds'] as const).map((u) => (
            <NumberField
              key={u}
              label={t(`designer.wf.units.${u}`)}
              min={0}
              value={at(['wait', u]) as number | undefined}
              onCommit={(x) => set(['wait', u], x)}
            />
          ))}
        </Space>
      )}
      {task.type === 'raise' && (
        <>
          <TextField
            label={t('designer.wf.errorType')}
            code
            value={str(['raise', 'error', 'type'])}
            onCommit={(x) => set(['raise', 'error', 'type'], x)}
          />
          <NumberField
            label={t('designer.wf.errorStatus')}
            value={at(['raise', 'error', 'status']) as number | undefined}
            onCommit={(x) => set(['raise', 'error', 'status'], x)}
          />
          <TextField
            label={t('designer.wf.errorTitle')}
            value={str(['raise', 'error', 'title'])}
            onCommit={(x) => set(['raise', 'error', 'title'], x)}
          />
        </>
      )}
      {task.type === 'emit' && (
        <>
          <TextField
            label={t('designer.wf.eventType')}
            code
            value={str(['emit', 'event', 'with', 'type'])}
            onCommit={(x) => set(['emit', 'event', 'with', 'type'], x)}
          />
          <YamlField
            label={t('designer.wf.eventData')}
            value={at(['emit', 'event', 'with', 'data'])}
            onCommit={(x) => set(['emit', 'event', 'with', 'data'], x)}
          />
        </>
      )}
      {task.type === 'listen' && (
        <YamlField
          label={t('designer.wf.listenTo')}
          help={t('designer.wf.listenHelp')}
          value={at(['listen', 'to'])}
          onCommit={(x) => set(['listen', 'to'], x)}
        />
      )}
      {task.type === 'run_workflow' && (
        <Space wrap>
          {(['namespace', 'name', 'version'] as const).map((k) => (
            <TextField
              key={k}
              label={k}
              code
              value={str(['run', 'workflow', k])}
              onCommit={(x) => set(['run', 'workflow', k], x)}
            />
          ))}
        </Space>
      )}
      {task.type === 'try' && (
        <YamlField
          label={t('designer.wf.catch')}
          value={at(['catch', 'errors'])}
          onCommit={(x) => set(['catch', 'errors'], x)}
        />
      )}
      {task.type === 'fork' && (
        <SwitchField
          label="compete"
          value={at(['fork', 'compete']) as boolean | undefined}
          onCommit={(x) => set(['fork', 'compete'], x || undefined)}
        />
      )}

      {childLists(task).map((c) => (
        <Button
          key={c.key}
          size="small"
          style={{ marginRight: 8, marginTop: 4 }}
          onClick={() => onOpenChild(`${task.name}.${c.key}`, c.path)}
        >
          {t('designer.wf.openChild', { key: c.key })}
        </Button>
      ))}

      <YamlField
        label={t('designer.wf.raw')}
        help={t('designer.wf.rawHelp')}
        value={task.task}
        onCommit={(x) => x && typeof x === 'object' && edit((d) => replaceTask(d, p, x as Record<string, unknown>))}
      />
    </Card>
  )
}

export function WorkflowDesigner({ resource, resources, edit, diagnostics }: DesignerProps<WorkflowResource>) {
  const t = useT()
  const wf = resource.value
  const app = resources.find((r) => r.kind === 'Application')?.name ?? wf.spec?.document?.namespace ?? ''
  const [levels, setLevels] = useState<Level[]>([{ label: 'do', path: ['spec', 'do'] }])
  const [sel, setSel] = useState<Selection>()
  const [newType, setNewType] = useState<TaskType>('call_zeokeel')
  // 嵌套层级被删除或移动后，回到仍然存在的最深一级
  const live = levels.filter((l, i) => i === 0 || Array.isArray(getAtObj(wf, l.path)))
  const level = live.at(-1) as Level
  const tasks = taskList(wf, level.path)
  const g = flowGraph(wf, level.path)
  const graph = workflowGraph(level.path)
  const pos = withLayout(
    layered(
      g.nodes.map((n) => n.id),
      g.edges.map((e) => [e.source, e.target] as const),
      { x: 220, y: 90 },
    ),
    readLayout(wf, graph),
  )
  const ids = g.nodes.map((n) => n.id)
  const selTask = sel?.type === 'node' ? tasks.find((x) => x.name === sel.id) : undefined
  const errs = atPointer(diagnostics, 'Workflow', wf.metadata.name, ['spec'])

  return (
    <div data-testid="workflow-designer">
      <TriggerEditor wf={wf} app={app} edit={edit} />
      {errs.map((d) => (
        <Alert
          key={`${d.path}:${d.message}`}
          type={d.severity === 'error' ? 'error' : 'warning'}
          title={`${d.path || pointer([])} ${d.message}`}
          style={{ marginBottom: 8 }}
        />
      ))}
      <Row gutter={16}>
        <Col span={14}>
          <Space style={{ marginBottom: 8 }} wrap>
            <Breadcrumb
              items={live.map((l, i) => ({
                title:
                  i === live.length - 1 ? (
                    l.label
                  ) : (
                    <Button type="link" size="small" onClick={() => setLevels(live.slice(0, i + 1))}>
                      {l.label}
                    </Button>
                  ),
              }))}
            />
            <Select
              size="small"
              style={{ width: 180 }}
              value={newType}
              aria-label={t('designer.wf.taskType')}
              onChange={setNewType}
              options={PALETTE.map((x) => ({
                value: x,
                label: `${t(`designer.wf.types.${x}`)}${taskSupport(x) === 'mvp' ? '' : ` (${taskSupport(x).toUpperCase()})`}`,
              }))}
            />
            <Button
              size="small"
              type="primary"
              icon={<PlusOutlined />}
              onClick={() => {
                let name = ''
                if (
                  edit((d) => {
                    name = addTask(d, level.path, newType, selTask?.name)
                  })
                )
                  setSel({ type: 'node', id: name })
              }}
            >
              {t('designer.wf.addTask')}
            </Button>
          </Space>
          <FlowCanvas
            onMoved={(id, xy) => edit((d) => writeLayout(d, graph, { [id]: xy }, ids))}
            ariaLabel={t('designer.wf.canvas')}
            nodes={g.nodes.map((n) => ({
              id: n.id,
              label:
                n.type === 'start' ? (
                  t('designer.wf.start')
                ) : n.type === 'end' ? (
                  t('designer.wf.end')
                ) : (
                  <span>
                    {n.conditional && '? '}
                    {n.label}
                    <br />
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      {t(`designer.wf.types.${n.type}`)}
                      {n.children !== undefined && ` · ${n.children}`}
                    </Typography.Text>
                  </span>
                ),
              position: pos[n.id] ?? { x: 0, y: 0 },
              style:
                n.type === 'start' || n.type === 'end'
                  ? {
                      borderRadius: 20,
                      minWidth: 60,
                      textAlign: 'center' as const,
                      background: 'var(--zk-color-fill-hover, #f5f5f5)',
                    }
                  : n.support === 'unsupported'
                    ? { borderColor: 'var(--zk-color-error, #C8322F)' }
                    : undefined,
            }))}
            edges={g.edges.map((e) => ({
              id: e.id,
              source: e.source,
              target: e.target,
              ...(e.label ? { label: e.label } : {}),
            }))}
            selection={sel}
            onSelect={setSel}
            onConnect={(s, tg) => {
              if (s === START || s === END) return
              edit((d) => connectTasks(d, level.path, s, tg))
            }}
          />
          <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 4 }}>
            {t('designer.wf.hint')}
          </Typography.Paragraph>
        </Col>
        <Col span={10}>
          {selTask ? (
            <TaskEditor
              key={`${level.path.join('.')}:${selTask.name}`}
              task={selTask}
              listPath={level.path}
              names={tasks.map((x) => x.name)}
              edit={edit}
              onRenamed={(n) => setSel({ type: 'node', id: n })}
              onRemoved={() => setSel(undefined)}
              onOpenChild={(label, path) => {
                setLevels([...live, { label, path }])
                setSel(undefined)
              }}
            />
          ) : (
            <Typography.Text type="secondary">{t('designer.wf.selectHint')}</Typography.Text>
          )}
        </Col>
      </Row>
    </div>
  )
}

function getAtObj(obj: unknown, path: Path): unknown {
  let cur = obj
  for (const k of path) {
    if (cur === null || typeof cur !== 'object') return undefined
    cur = (cur as Record<string | number, unknown>)[k]
  }
  return cur
}
