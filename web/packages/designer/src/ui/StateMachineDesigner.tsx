// 状态机设计器（第 5.5.7 节）：节点 = 状态，边 = 流转；连线新建流转，选中边编辑守卫、requiredFields、审批、角色。

import { PlusOutlined } from '@ant-design/icons'
import type { ObjectResource } from '@zeokeel/schema-types'
import { EmptyState, StatusTag } from '@zeokeel/ui'
import { Alert, Button, Card, Col, Input, Popconfirm, Row, Space, Tag, Typography } from 'antd'
import { useState } from 'react'
import { atPointer, type LocalDiagnostic } from '../diagnostics.ts'
import { readLayout, withLayout, writeLayout } from '../layout.ts'
import { fieldsOf } from '../object.ts'
import { layered } from '../relations.ts'
import type { ResourceEntry, YamlDoc } from '../source.ts'
import {
  addState,
  addTransition,
  enableStateMachine,
  removeState,
  removeTransition,
  setInitial,
  smGraph,
  smStates,
  type Transition,
  updateTransition,
} from '../statemachine.ts'
import { ListField, SelectField, TextField, YamlField } from './controls.tsx'
import { FlowCanvas, type Selection } from './FlowCanvas.tsx'
import { useT } from './i18n.ts'

export interface StateMachineDesignerProps {
  obj: ObjectResource
  resources: readonly ResourceEntry[]
  edit: (fn: (doc: YamlDoc) => void) => boolean
  diagnostics: readonly LocalDiagnostic[]
}

export function StateMachineDesigner({ obj, resources, edit, diagnostics }: StateMachineDesignerProps) {
  const t = useT()
  const [sel, setSel] = useState<Selection>()
  const [newState, setNewState] = useState({ value: '', title: '' })
  const sm = obj.spec.stateMachine
  const fields = fieldsOf(obj)

  if (!sm) {
    const enums = fields.filter((f) => f.type === 'enum')
    return (
      <EmptyState
        illustration="start"
        title={t('designer.sm.none')}
        action={
          enums.length ? (
            <Space>
              {enums.map((f) => (
                <Button key={f.name} onClick={() => edit((d) => enableStateMachine(d, f.name))}>
                  {t('designer.sm.enableWith', { field: f.title })}
                </Button>
              ))}
            </Space>
          ) : (
            <Typography.Text type="secondary">{t('designer.sm.needEnum')}</Typography.Text>
          )
        }
      />
    )
  }

  const g = smGraph(obj)
  const pos = withLayout(
    layered(
      g.nodes.map((n) => n.id),
      g.edges.filter((e) => !e.wildcard).map((e) => [e.source, e.target] as const),
    ),
    readLayout(obj, 'stateMachine'),
  )
  const ids = g.nodes.map((n) => n.id)
  const states = smStates(obj)
  const transitions = sm.transitions ?? []
  const selEdge = sel?.type === 'edge' ? g.edges.find((e) => e.id === sel.id) : undefined
  const selIndex = selEdge?.transition
  const selT = selIndex === undefined ? undefined : transitions[selIndex]
  const selState = sel?.type === 'node' ? states.find((s) => s.value === sel.id) : undefined
  const approvals = resources.filter((r) => r.kind === 'Approval').map((r) => r.name)
  const roles = resources.filter((r) => r.kind === 'Role').map((r) => r.name)
  const fieldOpts = fields.map((f) => ({ value: f.name, label: f.title }))
  const stateOpts = states.map((s) => ({ value: s.value, label: s.title }))
  const smErrs = atPointer(diagnostics, 'Object', obj.metadata.name, ['spec', 'stateMachine'])
  const unreachable = g.nodes.filter((n) => n.unreachable)

  const patch = (p: Partial<Transition>) => {
    if (selIndex !== undefined) edit((d) => updateTransition(d, selIndex, p))
  }

  return (
    <Row gutter={16}>
      <Col span={15}>
        <Space style={{ marginBottom: 8 }} wrap>
          <Typography.Text>
            {t('designer.sm.field')}: <Tag>{sm.field}</Tag>
          </Typography.Text>
          <Input
            size="small"
            placeholder={t('designer.sm.stateValue')}
            aria-label={t('designer.sm.stateValue')}
            value={newState.value}
            style={{ width: 120 }}
            onChange={(e) => setNewState((s) => ({ ...s, value: e.target.value }))}
          />
          <Input
            size="small"
            placeholder={t('designer.sm.stateTitle')}
            aria-label={t('designer.sm.stateTitle')}
            value={newState.title}
            style={{ width: 120 }}
            onChange={(e) => setNewState((s) => ({ ...s, title: e.target.value }))}
          />
          <Button
            size="small"
            icon={<PlusOutlined />}
            disabled={!newState.value}
            onClick={() => {
              if (edit((d) => addState(d, newState.value, newState.title || newState.value))) {
                setNewState({ value: '', title: '' })
              }
            }}
          >
            {t('designer.sm.addState')}
          </Button>
        </Space>
        {unreachable.length > 0 && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 8 }}
            title={t('designer.sm.unreachable', { states: unreachable.map((n) => n.title).join('、') })}
          />
        )}
        {smErrs.map((d) => (
          <Alert
            key={`${d.path}:${d.message}`}
            type={d.severity === 'error' ? 'error' : 'warning'}
            title={d.message}
            style={{ marginBottom: 8 }}
          />
        ))}
        <FlowCanvas
          ariaLabel={t('designer.sm.canvas')}
          onMoved={(id, xy) => edit((d) => writeLayout(d, 'stateMachine', { [id]: xy }, ids))}
          nodes={g.nodes.map((n) => ({
            id: n.id,
            label: (
              <span>
                {n.initial && '▶ '}
                {n.title}
                <br />
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {n.id}
                </Typography.Text>
              </span>
            ),
            position: pos[n.id] ?? { x: 0, y: 0 },
            style: n.initial
              ? { borderColor: 'var(--zk-color-primary, #3358D4)', borderWidth: 2 }
              : n.unreachable
                ? { borderColor: 'var(--zk-color-warning, #A15C07)', borderStyle: 'dashed' }
                : undefined,
          }))}
          edges={g.edges.map((e) => ({
            id: e.id,
            source: e.source,
            target: e.target,
            label: e.guarded ? `${e.label} ⚑` : e.label,
            dashed: e.wildcard,
          }))}
          selection={sel}
          onSelect={setSel}
          onConnect={(from, to) => {
            let idx = -1
            if (
              edit((d) => {
                idx = addTransition(d, from, to)
              })
            ) {
              setSel({ type: 'edge', id: `t${idx}:${from}` })
            }
          }}
        />
        <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 4 }}>
          {t('designer.sm.hint')}
        </Typography.Paragraph>
      </Col>
      <Col span={9}>
        {selT && selIndex !== undefined ? (
          <Card
            size="small"
            title={`${t('designer.sm.transition')}: ${selT.title ?? selT.name}`}
            data-testid="transition-editor"
            extra={
              <Popconfirm
                title={t('designer.common.confirmDelete')}
                onConfirm={() => {
                  if (edit((d) => removeTransition(d, selIndex))) setSel(undefined)
                }}
              >
                <Button size="small" danger>
                  {t('designer.common.delete')}
                </Button>
              </Popconfirm>
            }
          >
            {atPointer(diagnostics, 'Object', obj.metadata.name, ['spec', 'stateMachine', 'transitions', selIndex]).map(
              (d) => (
                <Typography.Paragraph key={`${d.path}:${d.message}`} type="danger">
                  {d.message}
                </Typography.Paragraph>
              ),
            )}
            <TextField
              label={t('designer.sm.name')}
              code
              value={selT.name}
              help={t('designer.sm.nameHelp')}
              onCommit={(v) => patch({ name: v })}
            />
            <TextField label={t('designer.sm.title')} value={selT.title} onCommit={(v) => patch({ title: v })} />
            <ListField
              label={t('designer.sm.from')}
              value={selT.from}
              options={[{ value: '*', label: t('designer.sm.any') }, ...stateOpts]}
              onCommit={(v) => patch({ from: v as Transition['from'] })}
            />
            <SelectField
              label={t('designer.sm.to')}
              value={selT.to}
              options={stateOpts}
              onCommit={(v) => v && patch({ to: v })}
            />
            <TextField
              label={t('designer.sm.guard')}
              code
              multiline
              value={selT.guard}
              help={t('designer.sm.guardHelp')}
              onCommit={(v) => patch({ guard: v })}
            />
            <TextField
              label={t('designer.sm.guardMessage')}
              value={selT.guardMessage}
              error={selT.guard && !selT.guardMessage ? t('designer.sm.guardMessageRequired') : undefined}
              onCommit={(v) => patch({ guardMessage: v })}
            />
            <ListField
              label={t('designer.sm.requiredFields')}
              value={selT.requiredFields}
              options={fieldOpts}
              onCommit={(v) => patch({ requiredFields: v })}
            />
            <ListField
              label={t('designer.sm.roles')}
              value={selT.roles}
              options={roles.map((r) => ({ value: r, label: r }))}
              help={t('designer.sm.rolesHelp')}
              onCommit={(v) => patch({ roles: v })}
            />
            <SelectField
              label={t('designer.sm.approval')}
              value={selT.approval?.name}
              allowClear
              options={approvals.map((a) => ({ value: a, label: a }))}
              onCommit={(v) => patch({ approval: v ? { ...selT.approval, name: v } : undefined })}
            />
            {selT.approval && (
              <TextField
                label={t('designer.sm.approvalWhen')}
                code
                value={selT.approval.when}
                help={t('designer.sm.approvalWhenHelp')}
                onCommit={(v) =>
                  patch({
                    approval: v ? { name: selT.approval?.name ?? '', when: v } : { name: selT.approval?.name ?? '' },
                  })
                }
              />
            )}
            <YamlField
              label={t('designer.sm.input')}
              help={t('designer.sm.inputHelp')}
              value={selT.input}
              onCommit={(v) => patch({ input: v as Transition['input'] })}
            />
          </Card>
        ) : selState ? (
          <Card size="small" title={`${t('designer.sm.state')}: ${selState.title}`}>
            <Space orientation="vertical">
              <Typography.Text code>{selState.value}</Typography.Text>
              {sm.initial === selState.value ? (
                <StatusTag tone="processing">{t('designer.sm.initial')}</StatusTag>
              ) : (
                <Space>
                  <Button size="small" onClick={() => edit((d) => setInitial(d, selState.value))}>
                    {t('designer.sm.setInitial')}
                  </Button>
                  <Popconfirm
                    title={t('designer.sm.confirmRemoveState')}
                    onConfirm={() => {
                      if (edit((d) => removeState(d, selState.value))) setSel(undefined)
                    }}
                  >
                    <Button size="small" danger>
                      {t('designer.common.delete')}
                    </Button>
                  </Popconfirm>
                </Space>
              )}
            </Space>
          </Card>
        ) : (
          <Typography.Text type="secondary">{t('designer.sm.selectHint')}</Typography.Text>
        )}
      </Col>
    </Row>
  )
}
