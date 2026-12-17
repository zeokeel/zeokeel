import {
  type ApprovalStepDef,
  type ApprovalTaskItem,
  type ApprovalView,
  approvalFlow,
  missingApproverFields,
  type ReturnTargetView,
  returnTargetsOf,
  suspendedStepTitle,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { SchemaForm } from '@zeokeel/jsonforms-antd'
import { APPROVAL_STATUS_TONE, StatusTag } from '@zeokeel/ui'
import { Alert, Button, Descriptions, Input, Modal, Popconfirm, Radio, Space, Table, Typography } from 'antd'
import { useState } from 'react'
import { ApprovalFlowView } from './ApprovalFlow.tsx'
import { AddSignerDialog, ReassignDialog, TransferDialog } from './ApprovalOpsDialogs.tsx'
import { initiatorName } from './tabs.ts'

/**
 * "代 XXX 审批"：测试版中原审批人不是测试版成员时任务改派给发起人，substitutedFor 为原审批人（第 6.20.6 节）；
 * 没有代审批时为空串。
 */
export function substitutedForName(
  task: Pick<ApprovalTaskItem, 'substitutedFor'>,
  nameOf: (id: string | null | undefined) => string,
): string {
  return task.substitutedFor ? nameOf(task.substitutedFor) : ''
}

export function ApprovalStatusTag({ status }: { status: string }) {
  const { t } = useTranslation()
  return (
    <StatusTag tone={APPROVAL_STATUS_TONE[status] ?? 'neutral'}>
      {t(`approval.status.${status}`, { defaultValue: status })}
    </StatusTag>
  )
}

/** 字段值按纯文本显示（审批中的记录摘要由后端按审批人读权限裁剪，第 11.5.2 节第 10 条）。 */
function plain(v: unknown): string {
  if (v === null || v === undefined) return ''
  if (typeof v === 'object') return JSON.stringify(v)
  return String(v)
}

/** 关联记录摘要：字段名 → 值（id 不显示）。 */
export function recordEntries(record: Record<string, unknown> | null): Array<[string, unknown]> {
  return record ? Object.entries(record).filter(([k]) => k !== 'id') : []
}

type Rec = Record<string, unknown>
const isRec = (v: unknown): v is Rec => v !== null && typeof v === 'object' && !Array.isArray(v)

/** 审批对象的 schema（取自应用的 manifest）：只用字段显示名与枚举显示名。 */
export interface SummarySchema {
  properties?: Readonly<
    Record<
      string,
      {
        title?: string
        oneOf?: ReadonlyArray<{ const?: unknown; title?: string }>
        items?: unknown
        [k: string]: unknown
      }
    >
  >
}

export interface RecordSummary {
  fields: Array<{ key: string; label: string; value: string }>
  /** 组成明细（ADR-060）与其他对象数组：表格。 */
  tables: Array<{
    key: string
    title: string
    columns: Array<{ key: string; label: string }>
    rows: Array<{ key: string; cells: Record<string, string> }>
  }>
}

type SummaryField = NonNullable<SummarySchema['properties']>[string]

function text(s: SummaryField | undefined, v: unknown): string {
  const hit = s?.oneOf?.find((o) => o.const === v)
  return hit?.title ?? plain(v)
}

/**
 * recordSummary：审批记录摘要 → 字段与明细表格。有 schema 时用显示名（字段顺序按 schema），没有时用字段名；
 * 摘要由后端按审批人读权限裁剪（第 11.5.2 节），这里只决定怎么显示。
 */
export function recordSummary(record: Rec | null, schema?: SummarySchema): RecordSummary {
  const out: RecordSummary = { fields: [], tables: [] }
  if (!record) return out
  const props = schema?.properties ?? {}
  const keys = [
    ...Object.keys(props).filter((k) => k in record),
    ...Object.keys(record).filter((k) => !(k in props)),
  ].filter((k) => k !== 'id')
  for (const k of keys) {
    const v = record[k]
    const s = props[k]
    if (Array.isArray(v) && v.some(isRec)) {
      const items = (isRec(s?.items) ? (s.items as SummarySchema) : undefined)?.properties ?? {}
      const rows = v.filter(isRec)
      const cols = [
        ...Object.keys(items).filter((c) => rows.some((r) => c in r)),
        ...[...new Set(rows.flatMap((r) => Object.keys(r)))].filter((c) => !(c in items)),
      ].filter((c) => c !== 'id' && c !== 'row_version')
      out.tables.push({
        key: k,
        title: s?.title ?? k,
        columns: cols.map((c) => ({ key: c, label: items[c]?.title ?? c })),
        rows: rows.map((r, i) => ({
          key: typeof r.id === 'string' ? r.id : String(i),
          cells: Object.fromEntries(cols.map((c) => [c, text(items[c], r[c])])),
        })),
      })
      continue
    }
    out.fields.push({ key: k, label: s?.title ?? k, value: text(s, v) })
  }
  return out
}

export interface ApprovalDetailViewProps {
  view: ApprovalView
  /** 当前用户 ID（审批链中标出 "我"）。 */
  userId?: string
  /** 用户 ID → 显示名。 */
  nameOf: (id: string | null | undefined) => string
  busy?: boolean
  /** 审批对象的 schema（应用 manifest 中可读时提供）：字段与明细按显示名显示。 */
  schema?: SummarySchema
  /** fieldValues：审批人填写的字段（只在同意时提交）。 */
  onDecide: (decision: 'approve' | 'reject', comment: string, fieldValues?: Record<string, unknown>) => void
  onWithdraw: () => void
  /** 退回到已完成的节点或发起人（step = "initiator"，ADR-074）。 */
  onReturn?: (step: string, comment: string) => void
  /** 转交本人待办（有 <app>.approval.transfer 时给出，ADR-110）；name 为对方显示名。 */
  onTransfer?: (to: string, name: string, comment: string) => void
  /** 加签（有 <app>.approval.add_signer 时给出）。 */
  onAddSigner?: (assignees: string[], mode: 'all' | 'any', comment: string) => void
  /** 为挂起的审批指定审批人（应用管理员，有 <app>.approval.reassign 时给出）。 */
  onReassign?: (assignees: string[]) => void
}

/** 挂起提示：在哪一步找不到审批人；应用管理员另有 "指定审批人"。 */
function SuspendedAlert({ step, onReassign, busy }: { step: string; onReassign?: () => void; busy?: boolean }) {
  const { t } = useTranslation()
  return (
    <Alert
      type="warning"
      showIcon
      data-zk="approval-suspended"
      title={t('approvalOps.suspended.title')}
      description={
        <>
          {step ? t('approvalOps.suspended.desc', { step }) : t('approvalOps.suspended.descNoStep')}
          {onReassign && <div>{t('approvalOps.suspended.admin')}</div>}
        </>
      }
      action={
        onReassign && (
          <Button type="primary" data-action="reassign" loading={busy} onClick={onReassign}>
            {t('approvalOps.reassign.action')}
          </Button>
        )
      }
    />
  )
}

/** 审批视图 → 审批链（视图中由任务推出的步骤没有 mode / assignees，按单人、无规则处理）。 */
export function flowOfView(d: ApprovalView, userId: string) {
  const steps: ApprovalStepDef[] = d.steps.map((s) => ({ mode: 'single', assignees: [], ...s }))
  return approvalFlow({ instance: d, steps, tasks: d.tasks }, userId)
}

/** 退回对话框：列出可退回的节点（发起人单列），选择后填写原因。 */
export function ReturnDialog({
  open,
  targets,
  initiator,
  busy,
  onOk,
  onCancel,
}: {
  open: boolean
  targets: readonly ReturnTargetView[]
  initiator: string
  busy?: boolean
  onOk: (step: string, comment: string) => void
  onCancel: () => void
}) {
  const { t } = useTranslation()
  const [step, setStep] = useState<string>()
  const [comment, setComment] = useState('')
  const label = (r: ReturnTargetView) =>
    r.initiator
      ? t('approvalFlow.returnTo.initiator', { name: initiator })
      : r.level !== undefined
        ? t('approvalFlow.returnTo.stepLevel', { title: r.title, n: r.level })
        : t('approvalFlow.returnTo.step', { title: r.title })
  return (
    <Modal
      open={open}
      title={t('approvalFlow.returnTo.title')}
      okText={t('approvalFlow.returnTo.submit')}
      cancelText={t('common.cancel')}
      okButtonProps={{ disabled: !step, loading: busy, danger: true, 'data-action': 'confirm-return' } as never}
      onOk={() => step && onOk(step, comment)}
      onCancel={onCancel}
      destroyOnHidden
    >
      <Space orientation="vertical" style={{ width: '100%' }}>
        <Typography.Text type="secondary">{t('approvalFlow.returnTo.hint')}</Typography.Text>
        <Radio.Group
          aria-label={t('approvalFlow.returnTo.title')}
          value={step}
          onChange={(e) => setStep(e.target.value as string)}
          style={{ display: 'flex', flexDirection: 'column' }}
          options={targets.map((r) => ({ value: r.step, label: label(r) }))}
        />
        <Input.TextArea
          aria-label={t('approvalFlow.returnTo.comment')}
          placeholder={t('approvalFlow.returnTo.commentPlaceholder')}
          maxLength={2000}
          value={comment}
          onChange={(e) => setComment(e.target.value)}
        />
      </Space>
    </Modal>
  )
}

/** 字段显示名：优先审批填写 schema，其次对象 schema。 */
function labelFrom(...schemas: Array<{ properties?: Record<string, unknown> } | undefined>) {
  return (f: string) => {
    for (const s of schemas) {
      const p = s?.properties?.[f] as { title?: unknown } | undefined
      if (typeof p?.title === 'string') return p.title
    }
    return f
  }
}

/** 审批详情：审批链（谁审过、谁在审、谁还没审）、关联记录摘要；本人有待办时可同意 / 拒绝 / 退回并填写字段，发起人可撤回。 */
export function ApprovalDetailView({
  view: d,
  userId = '',
  nameOf,
  busy,
  schema,
  onDecide,
  onWithdraw,
  onReturn,
  onTransfer,
  onAddSigner,
  onReassign,
}: ApprovalDetailViewProps) {
  const { t } = useTranslation()
  const [comment, setComment] = useState('')
  const [fields, setFields] = useState<Record<string, unknown>>({})
  const [missing, setMissing] = useState<string[]>([])
  const [returning, setReturning] = useState(false)
  const [dialog, setDialog] = useState<'transfer' | 'addSigner' | 'reassign'>()
  const running = d.status === 'running'
  const canDecide = running && !!d.myTaskId
  const canWithdraw = running && d.canWithdraw
  const summary = recordSummary(d.record, schema)
  const flow = flowOfView(d, userId)
  const fieldSchema = canDecide ? d.fieldSchema : undefined
  const fieldLabel = labelFrom(fieldSchema as { properties?: Record<string, unknown> } | undefined, schema)
  const targets =
    canDecide && onReturn
      ? returnTargetsOf({ returnTargets: d.returnTargets ?? [], steps: d.steps as ApprovalStepDef[] })
      : []
  const initiator = initiatorName(d.initiatorId, nameOf, t('approval.systemInitiator'))
  const stepTitle = (name: string) => d.steps.find((s) => s.name === name)?.title ?? name
  const approve = () => {
    const miss = missingApproverFields(fieldSchema, fields)
    setMissing(miss)
    if (miss.length > 0) return
    onDecide('approve', comment, fieldSchema ? fields : undefined)
  }
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      <Descriptions
        bordered
        size="small"
        column={2}
        items={[
          { key: 'approval', label: t('approval.approval'), children: d.title ?? d.approval ?? '' },
          {
            key: 'status',
            label: t('migration.status'),
            children: <ApprovalStatusTag status={d.status} />,
          },
          {
            key: 'initiator',
            label: t('approval.initiator'),
            children: initiatorName(d.initiatorId, nameOf, t('approval.systemInitiator')),
          },
          { key: 'createdAt', label: t('approval.createdAt'), children: d.createdAt ?? '' },
        ]}
      />
      {summary.fields.length > 0 && (
        <Descriptions
          title={t('approval.record')}
          size="small"
          column={2}
          items={summary.fields.map((f) => ({ key: f.key, label: f.label, children: f.value }))}
        />
      )}
      {summary.tables.map((tb) => (
        <div key={tb.key} data-approval-lines={tb.key}>
          <Typography.Title level={5}>
            {t('lines.approvalLines', { title: tb.title, count: tb.rows.length })}
          </Typography.Title>
          <Table<{ key: string; cells: Record<string, string> }>
            size="small"
            rowKey="key"
            pagination={tb.rows.length > 20 ? { pageSize: 20, showSizeChanger: false } : false}
            scroll={{ x: 'max-content' }}
            dataSource={tb.rows}
            columns={[
              { key: '__no', title: t('lines.no'), width: 56, render: (_, __, i) => i + 1 },
              ...tb.columns.map((c) => ({
                key: c.key,
                title: c.label,
                render: (_: unknown, r: { cells: Record<string, string> }) => r.cells[c.key],
              })),
            ]}
          />
        </div>
      ))}
      {d.status === 'suspended' && (
        <SuspendedAlert
          step={suspendedStepTitle(d)}
          {...(onReassign ? { onReassign: () => setDialog('reassign') } : {})}
          {...(busy !== undefined ? { busy } : {})}
        />
      )}
      <Typography.Title level={5}>{t('approvalFlow.chain')}</Typography.Title>
      <ApprovalFlowView
        flow={flow}
        nameOf={nameOf}
        instanceStatus={d.status}
        fieldLabel={fieldLabel}
        returns={d.returns ?? []}
        stepTitle={stepTitle}
      />
      {canDecide && d.myDelegatedFrom && (
        <Alert
          type="info"
          showIcon
          data-zk="my-delegated"
          title={t('approvalFlow.myDelegated', { name: nameOf(d.myDelegatedFrom) })}
        />
      )}
      {fieldSchema && (
        <div data-zk="approver-fields">
          <Typography.Title level={5}>{t('approvalFlow.fields.title')}</Typography.Title>
          <Typography.Paragraph type="secondary">{t('approvalFlow.fields.hint')}</Typography.Paragraph>
          <SchemaForm
            schema={fieldSchema}
            data={fields}
            config={{ object: '', mode: 'edit' }}
            validationMode="ValidateAndHide"
            onChange={(v) => {
              setFields(v)
              if (missing.length > 0) setMissing(missingApproverFields(fieldSchema, v))
            }}
          />
          {missing.length > 0 && (
            <Alert
              type="error"
              showIcon
              role="alert"
              title={t('approvalFlow.fields.missing', { fields: missing.map(fieldLabel).join('、') })}
            />
          )}
        </div>
      )}
      {canDecide && (
        <Space orientation="vertical" style={{ width: '100%' }}>
          <Input.TextArea
            aria-label={t('approval.comment')}
            placeholder={t('approval.commentPlaceholder')}
            maxLength={2000}
            value={comment}
            onChange={(e) => setComment(e.target.value)}
          />
          <Space>
            <Button type="primary" data-action="approve" loading={busy} onClick={approve}>
              {t('approval.approve')}
            </Button>
            <Button danger data-action="reject" loading={busy} onClick={() => onDecide('reject', comment)}>
              {t('approval.reject')}
            </Button>
            {targets.length > 0 && (
              <Button data-action="return" disabled={busy} onClick={() => setReturning(true)}>
                {t('approvalFlow.returnTo.action')}
              </Button>
            )}
            {onTransfer && (
              <Button data-action="transfer" disabled={busy} onClick={() => setDialog('transfer')}>
                {t('approvalOps.transfer.action')}
              </Button>
            )}
            {onAddSigner && (
              <Button data-action="add-signer" disabled={busy} onClick={() => setDialog('addSigner')}>
                {t('approvalOps.addSigner.action')}
              </Button>
            )}
          </Space>
        </Space>
      )}
      {targets.length > 0 && onReturn && (
        <ReturnDialog
          open={returning}
          targets={targets}
          initiator={initiator}
          {...(busy !== undefined ? { busy } : {})}
          onCancel={() => setReturning(false)}
          onOk={(step, c) => {
            setReturning(false)
            onReturn(step, c)
          }}
        />
      )}
      {canDecide && onTransfer && (
        <TransferDialog
          open={dialog === 'transfer'}
          busy={busy}
          initiatorId={d.initiatorId}
          initiator={initiator}
          userId={userId}
          onCancel={() => setDialog(undefined)}
          onOk={(to, name, c) => {
            setDialog(undefined)
            onTransfer(to, name, c)
          }}
        />
      )}
      {canDecide && onAddSigner && (
        <AddSignerDialog
          open={dialog === 'addSigner'}
          busy={busy}
          initiatorId={d.initiatorId}
          initiator={initiator}
          onCancel={() => setDialog(undefined)}
          onOk={(ids, mode, c) => {
            setDialog(undefined)
            onAddSigner(ids, mode, c)
          }}
        />
      )}
      {d.status === 'suspended' && onReassign && (
        <ReassignDialog
          open={dialog === 'reassign'}
          busy={busy}
          initiatorId={d.initiatorId}
          initiator={initiator}
          step={suspendedStepTitle(d)}
          onCancel={() => setDialog(undefined)}
          onOk={(ids) => {
            setDialog(undefined)
            onReassign(ids)
          }}
        />
      )}
      {canWithdraw && (
        <Popconfirm title={t('approval.withdrawConfirm')} onConfirm={onWithdraw}>
          <Button data-action="withdraw" loading={busy}>
            {t('approval.withdraw')}
          </Button>
        </Popconfirm>
      )}
    </Space>
  )
}
