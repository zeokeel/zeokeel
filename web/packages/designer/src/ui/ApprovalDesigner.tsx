// 审批流设计器（第 5.8 节）：开始 → 步骤 → 结束；步骤的审批人（含逐级上级、按岗位等）、方式、条件、并行分支、抄送、
// 审批人填写字段；拒绝去向、撤回、超时、锁定（ADR-072～075）。

import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import type { ApprovalResource } from '@zeokeel/schema-types'
import { StatusTag } from '@zeokeel/ui'
import { Alert, Button, Card, Col, Divider, Popconfirm, Radio, Row, Select, Space, Tag, Typography } from 'antd'
import { useState } from 'react'
import {
  type ApprovalBranch,
  type ApprovalStep,
  ASSIGNEE_KINDS,
  type Assignee,
  type AssigneeKind,
  addBranch,
  addStep,
  approvalGraph,
  assigneeKind,
  type CCOn,
  moveStep,
  newAssignee,
  onRejectOf,
  type RejectTo,
  type Resubmit,
  removeBranch,
  removeStep,
  STRUCTURED_KINDS,
  setApprovalProp,
  setApproverRequired,
  setCC,
  setCCOn,
  setEditableFields,
  setJoin,
  setOnReject,
  updateBranch,
  updateStep,
} from '../approval.ts'
import { resourceOptions } from '../catalog.ts'
import { atPointer } from '../diagnostics.ts'
import { readLayout, withLayout, writeLayout } from '../layout.ts'
import { fieldsOf } from '../object.ts'
import { layered } from '../relations.ts'
import type { YamlDoc } from '../source.ts'
import { ListField, NumberField, type Option, SelectField, SwitchField, TextField } from './controls.tsx'
import { FlowCanvas, type Selection } from './FlowCanvas.tsx'
import { useT } from './i18n.ts'
import type { DesignerProps } from './types.ts'

type Obj = Record<string, unknown>

/** 结构化审批人（逐级上级、部门负责人、岗位、部门内角色）的参数。 */
function StructuredAssignee({
  kind,
  value,
  roles,
  onChange,
}: {
  kind: AssigneeKind
  value: Obj
  roles: readonly string[]
  onChange: (v: Obj) => void
}) {
  const t = useT()
  const set = (k: string, v: unknown) => {
    const n: Obj = { ...value }
    if (v === undefined || v === '' || v === false) delete n[k]
    else n[k] = v
    onChange(n)
  }
  const str = (k: string) => (typeof value[k] === 'string' ? (value[k] as string) : undefined)
  const dept = (
    <TextField
      label={t('designer.apv.chain.department')}
      code
      placeholder="self.department"
      value={str('department')}
      onCommit={(v) => set('department', v)}
    />
  )
  const until = (
    <TextField
      label={t('designer.apv.chain.until')}
      code
      placeholder="5"
      help={t('designer.apv.chain.untilHelp')}
      value={typeof value.untilLevel === 'number' ? String(value.untilLevel) : str('untilLevel')}
      onCommit={(v) => set('untilLevel', v !== undefined && /^\d+$/.test(v.trim()) ? Number(v) : v)}
    />
  )
  switch (kind) {
    case 'managerChain':
      return (
        <>
          <TextField
            label={t('designer.apv.chain.of')}
            code
            placeholder="self.owner_id"
            value={str('of')}
            onCommit={(v) => set('of', v)}
          />
          {until}
          <NumberField
            label={t('designer.apv.chain.maxLevels')}
            min={1}
            max={20}
            value={typeof value.maxLevels === 'number' ? value.maxLevels : undefined}
            onCommit={(v) => set('maxLevels', v)}
          />
        </>
      )
    case 'leaderChain':
      return (
        <>
          {dept}
          {until}
          <SwitchField
            label={t('designer.apv.chain.includeSupervisor')}
            value={value.includeSupervisor === true}
            onCommit={(v) => set('includeSupervisor', v)}
          />
        </>
      )
    case 'departmentLeader':
      return dept
    case 'position':
      return (
        <>
          <TextField
            label={t('designer.apv.chain.positionCode')}
            code
            placeholder="CFO"
            value={str('code')}
            onCommit={(v) => set('code', v)}
          />
          <TextField
            label={t('designer.apv.chain.positionDept')}
            code
            value={str('department')}
            onCommit={(v) => set('department', v)}
          />
          <SwitchField
            label={t('designer.apv.chain.includeChildren')}
            value={value.includeChildren === true}
            onCommit={(v) => set('includeChildren', v)}
          />
        </>
      )
    case 'roleInDepartment':
      return (
        <>
          <SelectField
            label={t('designer.apv.kinds.role')}
            value={str('role') || undefined}
            options={roles.map((r) => ({ value: r, label: r }))}
            onCommit={(v) => set('role', v)}
          />
          {dept}
        </>
      )
    default:
      return null
  }
}

function AssigneesEditor({
  value,
  roles,
  userFields,
  onChange,
  title,
  addLabel,
  allowEmpty,
}: {
  value: readonly Assignee[]
  roles: readonly string[]
  userFields: readonly Option[]
  onChange: (v: Assignee[]) => void
  title?: string
  addLabel?: string
  /** 允许删到 0 项（抄送）。 */
  allowEmpty?: boolean
}) {
  const t = useT()
  const setAt = (i: number, a: Assignee) => onChange(value.map((x, j) => (j === i ? a : x)))
  return (
    <div data-testid="assignees">
      <Typography.Text strong>{title ?? t('designer.apv.assignees')}</Typography.Text>
      {value.map((a, i) => {
        const kind = assigneeKind(a) ?? 'role'
        const structured = STRUCTURED_KINDS.includes(kind)
        const val = structured ? '' : String(a[kind] ?? '')
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 审批人项没有稳定标识
          <div key={i} style={{ marginTop: 6 }}>
            <Space style={{ display: 'flex' }} align="start">
              <Select
                size="small"
                style={{ width: 150 }}
                value={kind}
                aria-label={t('designer.apv.assigneeKind')}
                options={ASSIGNEE_KINDS.map((k) => ({ value: k, label: t(`designer.apv.kinds.${k}`) }))}
                onChange={(k: AssigneeKind) => setAt(i, newAssignee(k))}
              />
              {structured ? null : kind === 'role' ? (
                <Select
                  size="small"
                  style={{ width: 200 }}
                  value={val || undefined}
                  aria-label={t('designer.apv.kinds.role')}
                  options={roles.map((r) => ({ value: r, label: r }))}
                  onChange={(r: string) => setAt(i, { role: r })}
                />
              ) : kind === 'field' ? (
                <Select
                  size="small"
                  style={{ width: 200 }}
                  value={val || undefined}
                  aria-label={t('designer.apv.kinds.field')}
                  options={userFields as Option[]}
                  onChange={(f: string) => setAt(i, { field: f })}
                />
              ) : (
                <div style={{ width: 200 }}>
                  <TextField
                    code={kind !== 'user'}
                    value={val}
                    placeholder={kind === 'user' ? t('designer.apv.userId') : 'self.owner_id'}
                    onCommit={(x) => setAt(i, { [kind]: x })}
                  />
                </div>
              )}
              <Button
                size="small"
                icon={<DeleteOutlined />}
                aria-label={t('designer.common.delete')}
                disabled={!allowEmpty && value.length <= 1}
                onClick={() => onChange(value.filter((_, j) => j !== i))}
              />
            </Space>
            {structured && (
              <div style={{ paddingLeft: 12, marginTop: 6, borderLeft: '2px solid var(--zk-color-split, #f0f0f0)' }}>
                <StructuredAssignee
                  kind={kind}
                  value={(a[kind] ?? {}) as Obj}
                  roles={roles}
                  onChange={(v) => setAt(i, { [kind]: v })}
                />
              </div>
            )}
          </div>
        )
      })}
      <Button
        size="small"
        icon={<PlusOutlined />}
        style={{ marginTop: 6 }}
        onClick={() => onChange([...value, { role: '' }])}
      >
        {addLabel ?? t('designer.apv.addAssignee')}
      </Button>
    </div>
  )
}

const MODES = ['single', 'all', 'any'] as const

export interface ApprovalStepEditorProps {
  step: ApprovalStep
  index: number
  roles: readonly string[]
  /** 记录中的人员字段（审批人 / 抄送人选 field 时）。 */
  userFields: readonly Option[]
  /** 审批对象中审批人可以填写的字段（非只读、非计算字段）。 */
  fields: readonly Option[]
  edit: (fn: (doc: YamlDoc) => void) => boolean
  onRenamed: (name: string) => void
  onRemoved: () => void
}

/** 步骤编辑：名称、条件、审批人（一组或并行分支）、抄送、审批人可填写的字段。 */
export function ApprovalStepEditor({
  step,
  index,
  roles,
  userFields,
  fields,
  edit,
  onRenamed,
  onRemoved,
}: ApprovalStepEditorProps) {
  const t = useT()
  const parallel = (step.parallel?.length ?? 0) > 0
  const label = (name: string) => fields.find((f) => f.value === name)?.label ?? name
  const modeOptions = MODES.map((x) => ({ value: x, label: t(`designer.apv.modes.${x}`) }))
  return (
    <Card
      size="small"
      data-testid="step-editor"
      title={`${t('designer.apv.step')}: ${step.title}`}
      extra={
        <Space size={2}>
          <Button size="small" onClick={() => edit((d) => moveStep(d, index, index - 1))}>
            {t('designer.common.moveUp')}
          </Button>
          <Button size="small" onClick={() => edit((d) => moveStep(d, index, index + 1))}>
            {t('designer.common.moveDown')}
          </Button>
          <Popconfirm
            title={t('designer.common.confirmDelete')}
            onConfirm={() => {
              if (edit((d) => removeStep(d, index))) onRemoved()
            }}
          >
            <Button size="small" danger>
              {t('designer.common.delete')}
            </Button>
          </Popconfirm>
        </Space>
      }
    >
      <TextField
        label={t('designer.apv.stepName')}
        code
        value={step.name}
        onCommit={(v) => {
          if (edit((d) => updateStep(d, index, { name: v }))) onRenamed(v)
        }}
      />
      <TextField
        label={t('designer.apv.stepTitle')}
        value={step.title}
        onCommit={(v) => edit((d) => updateStep(d, index, { title: v }))}
      />
      <TextField
        label={t('designer.apv.when')}
        code
        value={step.when}
        help={t('designer.apv.whenHelp')}
        onCommit={(v) => edit((d) => updateStep(d, index, { when: v }))}
      />
      <div style={{ marginBottom: 12 }}>
        <Typography.Text strong>{t('designer.apv.layout')}</Typography.Text>
        <div style={{ marginTop: 6 }}>
          <Radio.Group
            size="small"
            optionType="button"
            value={parallel ? 'parallel' : 'single'}
            aria-label={t('designer.apv.layout')}
            options={(['single', 'parallel'] as const).map((x) => ({
              value: x,
              label: t(`designer.apv.layouts.${x}`),
            }))}
            onChange={(e) => {
              if (e.target.value === 'parallel' && !parallel) edit((d) => addBranch(d, index))
              else if (e.target.value === 'single' && parallel)
                edit((d) => {
                  // 只保留第一个分支：其审批人与方式回到步骤上
                  for (let i = (step.parallel?.length ?? 0) - 1; i >= 1; i--) removeBranch(d, index, i)
                })
            }}
          />
        </div>
      </div>
      {parallel ? (
        <>
          <SelectField
            label={t('designer.apv.join')}
            value={step.join ?? 'all'}
            options={(['all', 'any'] as const).map((x) => ({ value: x, label: t(`designer.apv.joins.${x}`) }))}
            onCommit={(v) => edit((d) => setJoin(d, index, (v ?? 'all') as 'all' | 'any'))}
          />
          {(step.parallel ?? []).map((b: ApprovalBranch, bi) => (
            <Card
              key={b.name}
              size="small"
              type="inner"
              data-testid="branch-editor"
              style={{ marginBottom: 8 }}
              title={`${t('designer.apv.branch')} ${bi + 1}: ${b.title ?? b.name}`}
              extra={
                <Popconfirm
                  title={t('designer.common.confirmDelete')}
                  onConfirm={() => edit((d) => removeBranch(d, index, bi))}
                >
                  <Button size="small" danger icon={<DeleteOutlined />} aria-label={t('designer.apv.removeBranch')} />
                </Popconfirm>
              }
            >
              <Space wrap align="start">
                <TextField
                  label={t('designer.apv.branchName')}
                  code
                  value={b.name}
                  onCommit={(v) => edit((d) => updateBranch(d, index, bi, { name: v }))}
                />
                <TextField
                  label={t('designer.apv.branchTitle')}
                  value={b.title}
                  onCommit={(v) => edit((d) => updateBranch(d, index, bi, { title: v }))}
                />
                <SelectField
                  label={t('designer.apv.mode')}
                  value={b.mode ?? 'single'}
                  options={modeOptions}
                  onCommit={(v) => edit((d) => updateBranch(d, index, bi, { mode: v as 'single' }))}
                />
              </Space>
              <TextField
                label={t('designer.apv.when')}
                code
                value={b.when}
                onCommit={(v) => edit((d) => updateBranch(d, index, bi, { when: v }))}
              />
              <AssigneesEditor
                value={b.assignees ?? []}
                roles={roles}
                userFields={userFields}
                onChange={(a) => edit((d) => updateBranch(d, index, bi, { assignees: a }))}
              />
            </Card>
          ))}
          <Button size="small" icon={<PlusOutlined />} onClick={() => edit((d) => addBranch(d, index))}>
            {t('designer.apv.addBranch')}
          </Button>
        </>
      ) : (
        <>
          <SelectField
            label={t('designer.apv.mode')}
            value={step.mode ?? 'single'}
            options={modeOptions}
            onCommit={(v) => edit((d) => updateStep(d, index, { mode: v as 'single' }))}
          />
          <AssigneesEditor
            value={step.assignees ?? []}
            roles={roles}
            userFields={userFields}
            onChange={(a) => edit((d) => updateStep(d, index, { assignees: a }))}
          />
        </>
      )}
      <Divider style={{ margin: '12px 0' }} />
      <AssigneesEditor
        title={t('designer.apv.cc')}
        addLabel={t('designer.apv.addCC')}
        allowEmpty
        value={step.cc ?? []}
        roles={roles}
        userFields={userFields}
        onChange={(a) => edit((d) => setCC(d, index, a))}
      />
      <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginTop: 4 }}>
        {t('designer.apv.ccHelp')}
      </Typography.Text>
      {(step.cc?.length ?? 0) > 0 && (
        <div style={{ marginTop: 8 }}>
          <SelectField
            label={t('designer.apv.ccOn')}
            value={step.ccOn ?? 'enter'}
            options={(['enter', 'approved', 'finished'] as const).map((x) => ({
              value: x,
              label: t(`designer.apv.ccOns.${x}`),
            }))}
            onCommit={(v) => edit((d) => setCCOn(d, index, v as CCOn | undefined))}
          />
        </div>
      )}
      <Divider style={{ margin: '12px 0' }} />
      <ListField
        label={t('designer.apv.editableFields')}
        help={t('designer.apv.editableHelp')}
        value={step.editableFields}
        options={fields}
        onCommit={(v) => edit((d) => setEditableFields(d, index, v))}
      />
      {(step.editableFields?.length ?? 0) > 0 && (
        <ListField
          label={t('designer.apv.approverRequired')}
          value={step.approverRequired}
          options={(step.editableFields ?? []).map((f) => ({ value: f, label: label(f) }))}
          onCommit={(v) => edit((d) => setApproverRequired(d, index, v))}
        />
      )}
    </Card>
  )
}

/** 流程图节点的第二行：方式与审批人类型，或并行分支与汇合方式；抄送与可填字段数。 */
function NodeSummary({ n }: { n: ReturnType<typeof approvalGraph>['nodes'][number] }) {
  const t = useT()
  const s = n.summary
  if (!s) return null
  const kinds = (ks: readonly AssigneeKind[]) => ks.map((k) => t(`designer.apv.kinds.${k}`)).join('/')
  return (
    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
      {s.branches ? (
        <>
          {t('designer.apv.parallel')} · {t(`designer.apv.joins.${s.join ?? 'all'}`)}
          {s.branches.map((b) => (
            <span key={b.name} style={{ display: 'block' }}>
              ┊ {b.label}：{t(`designer.apv.modes.${b.mode}`)} · {kinds(b.assignees)}
            </span>
          ))}
        </>
      ) : (
        <>
          {t(`designer.apv.modes.${s.mode}`)} · {kinds(s.assignees)}
        </>
      )}
      {(s.cc || s.editableFields) && (
        <span style={{ display: 'block' }}>
          {s.cc ? <Tag style={{ fontSize: 11 }}>{t('designer.apv.ccCount', { count: s.cc })}</Tag> : null}
          {s.editableFields ? (
            <Tag style={{ fontSize: 11 }}>{t('designer.apv.fieldsCount', { count: s.editableFields })}</Tag>
          ) : null}
        </span>
      )}
    </Typography.Text>
  )
}

export function ApprovalDesigner({ resource, resources, edit, diagnostics }: DesignerProps<ApprovalResource>) {
  const t = useT()
  const apv = resource.value
  const [sel, setSel] = useState<Selection>()
  const g = approvalGraph(apv)
  const pos = withLayout(
    layered(
      g.nodes.map((n) => n.id),
      g.edges.map((e) => [e.source, e.target] as const),
      { x: 200, y: 90 },
    ),
    readLayout(resource.value, 'approval'),
  )
  const ids = g.nodes.map((n) => n.id)
  const spec = (apv.spec ?? {}) as {
    dedupe?: string
    selfApprove?: string
    allowDelegate?: boolean
    onReject?: unknown
  }
  const reject = onRejectOf(spec.onReject)
  const steps = (apv.spec?.steps ?? []) as ApprovalStep[]
  const selIndex = sel?.type === 'node' ? steps.findIndex((s) => s.name === sel.id) : -1
  const step = selIndex >= 0 ? steps[selIndex] : undefined
  const objects = resources.filter((r) => r.kind === 'Object')
  const roles = resources.filter((r) => r.kind === 'Role').map((r) => r.name)
  const obj = objects.find((o) => o.name === apv.spec?.object)?.value
  const userFields = fieldsOf(obj as never)
    .filter((f) => f.type === 'user' || f.type === 'multiuser')
    .map((f) => ({ value: f.name, label: f.title }))
  const fillable = fieldsOf(obj as never)
    .filter((f) => !f.readOnly && !f.computed)
    .map((f) => ({ value: f.name, label: f.title }))
  const isCapability = apv.metadata.name.startsWith('capability_')
  const errs = atPointer(diagnostics, 'Approval', apv.metadata.name, ['spec'])
  const timeout = apv.spec?.timeout

  return (
    <div data-testid="approval-designer">
      {errs.map((d) => (
        <Alert
          key={`${d.path}:${d.message}`}
          type={d.severity === 'error' ? 'error' : 'warning'}
          title={`${d.path} ${d.message}`}
          style={{ marginBottom: 8 }}
        />
      ))}
      <Card size="small" title={t('designer.apv.settings')} style={{ marginBottom: 12 }}>
        <Space wrap align="start">
          <SelectField
            label={t('designer.apv.object')}
            value={apv.spec?.object}
            allowClear={isCapability}
            help={isCapability ? t('designer.apv.capabilityHelp') : undefined}
            options={resourceOptions(objects, 'Object')}
            onCommit={(v) => edit((d) => setApprovalProp(d, 'object', v))}
          />
          <SelectField
            label={t('designer.apv.rejectTo')}
            value={reject.to}
            options={[
              ...(['initiator', 'previous', 'any_previous', 'terminate'] as const).map((x) => ({
                value: x,
                label: t(`designer.apv.rejectTos.${x}`),
              })),
              ...steps.map((s) => ({
                value: s.name,
                label: t('designer.apv.rejectTos.step', { name: s.title ?? s.name }),
              })),
            ]}
            onCommit={(v) =>
              edit((d) =>
                setOnReject(
                  d,
                  v
                    ? {
                        to: v as RejectTo,
                        ...(reject.resubmit && v !== 'terminate' ? { resubmit: reject.resubmit } : {}),
                      }
                    : undefined,
                ),
              )
            }
          />
          {reject.to !== 'terminate' && (
            <SelectField
              label={t('designer.apv.resubmit')}
              value={reject.resubmit ?? 'from_start'}
              options={(['from_start', 'to_returner'] as const).map((x) => ({
                value: x,
                label: t(`designer.apv.resubmits.${x}`),
              }))}
              onCommit={(v) =>
                edit((d) =>
                  setOnReject(d, v === 'to_returner' ? { to: reject.to, resubmit: v as Resubmit } : { to: reject.to }),
                )
              }
            />
          )}
          <SelectField
            label={t('designer.apv.dedupe')}
            value={spec.dedupe ?? 'none'}
            options={(['none', 'adjacent', 'all'] as const).map((x) => ({
              value: x,
              label: t(`designer.apv.dedupes.${x}`),
            }))}
            onCommit={(v) => edit((d) => setApprovalProp(d, 'dedupe', v === 'none' ? undefined : v))}
          />
          <SelectField
            label={t('designer.apv.selfApprove')}
            value={spec.selfApprove ?? 'exclude'}
            options={(['exclude', 'skip', 'keep'] as const).map((x) => ({
              value: x,
              label: t(`designer.apv.selfApproves.${x}`),
            }))}
            onCommit={(v) => edit((d) => setApprovalProp(d, 'selfApprove', v === 'exclude' ? undefined : v))}
          />
          <SwitchField
            label={t('designer.apv.allowDelegate')}
            value={spec.allowDelegate !== false}
            onCommit={(v) => edit((d) => setApprovalProp(d, 'allowDelegate', v ? undefined : false))}
          />
          <SwitchField
            label={t('designer.apv.allowWithdraw')}
            value={apv.spec?.allowWithdraw}
            onCommit={(v) => edit((d) => setApprovalProp(d, 'allowWithdraw', v))}
          />
          <SwitchField
            label={t('designer.apv.lockRecord')}
            value={apv.spec?.lockRecord}
            onCommit={(v) => edit((d) => setApprovalProp(d, 'lockRecord', v))}
          />
          <TextField
            label={t('designer.apv.timeoutAfter')}
            code
            placeholder="48h"
            value={timeout?.after}
            help={t('designer.apv.durationHelp')}
            onCommit={(v) =>
              edit((d) => setApprovalProp(d, 'timeout', v ? { action: 'remind', ...timeout, after: v } : undefined))
            }
          />
          {timeout && (
            <SelectField
              label={t('designer.apv.timeoutAction')}
              value={timeout.action}
              options={['remind', 'auto_approve', 'auto_reject', 'escalate'].map((x) => ({
                value: x,
                label: t(`designer.apv.timeouts.${x}`),
              }))}
              onCommit={(v) => edit((d) => setApprovalProp(d, 'timeout', { ...timeout, action: v }))}
            />
          )}
        </Space>
      </Card>
      <Row gutter={16}>
        <Col span={13}>
          <Button
            size="small"
            type="primary"
            icon={<PlusOutlined />}
            style={{ marginBottom: 8 }}
            onClick={() => {
              let name = ''
              if (
                edit((d) => {
                  name = addStep(d, step?.name)
                })
              )
                setSel({ type: 'node', id: name })
            }}
          >
            {t('designer.apv.addStep')}
          </Button>
          <FlowCanvas
            onMoved={(id, xy) => edit((d) => writeLayout(d, 'approval', { [id]: xy }, ids))}
            ariaLabel={t('designer.apv.canvas')}
            nodes={g.nodes.map((n) => ({
              id: n.id,
              label:
                n.type === 'start' ? (
                  t('designer.apv.start')
                ) : n.type === 'end' ? (
                  t('designer.apv.end')
                ) : (
                  <span>
                    {n.conditional && '? '}
                    {n.label}
                    {n.summary?.chain && (
                      <StatusTag tone="processing" style={{ marginLeft: 4 }}>
                        {t('designer.apv.chainTag')}
                      </StatusTag>
                    )}
                    <br />
                    <NodeSummary n={n} />
                  </span>
                ),
              position: pos[n.id] ?? { x: 0, y: 0 },
              connectable: false,
              style:
                n.type === 'step'
                  ? undefined
                  : {
                      borderRadius: 20,
                      minWidth: 60,
                      textAlign: 'center' as const,
                      background: 'var(--zk-color-fill-hover, #f5f5f5)',
                    },
            }))}
            edges={g.edges}
            selection={sel}
            onSelect={setSel}
          />
        </Col>
        <Col span={11}>
          {step ? (
            <ApprovalStepEditor
              key={step.name}
              step={step}
              index={selIndex}
              roles={roles}
              userFields={userFields}
              fields={fillable}
              edit={edit}
              onRenamed={(v) => setSel({ type: 'node', id: v })}
              onRemoved={() => setSel(undefined)}
            />
          ) : (
            <Typography.Text type="secondary">{t('designer.apv.selectHint')}</Typography.Text>
          )}
        </Col>
      </Row>
    </div>
  )
}
