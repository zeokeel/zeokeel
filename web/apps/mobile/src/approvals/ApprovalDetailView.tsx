import {
  type ApprovalStepDef,
  type ApprovalView,
  approvalFlow,
  initiatorName,
  missingApproverFields,
  returnTargetsOf,
  suspendedStepTitle,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { createAjv } from '@zeokeel/jsonforms-antd'
import { type ObjectSchema, plainParam as plain } from '@zeokeel/renderer'
import { APPROVAL_STATUS_TONE, StatusTag, useDateTimeFormat } from '@zeokeel/ui'
import { Button, List, NoticeBar, Popup, Radio, Space, TextArea } from 'antd-mobile'
import { useMemo, useState } from 'react'
import { MobileForm } from '../form/MobileForm.tsx'
import { MobileFlow } from './MobileFlow.tsx'
import { canDecide } from './model.ts'
import { type OpsKind, OpsPopup } from './OpsPopups.tsx'

/** 填写字段的 UI Schema：按 schema 中的字段顺序逐个控件。 */
function fieldsUi(schema: Record<string, unknown>) {
  const props = (schema.properties ?? {}) as Record<string, unknown>
  return {
    type: 'VerticalLayout',
    elements: Object.keys(props).map((k) => ({ type: 'Control', scope: `#/properties/${k}` })),
  }
}

export interface ApprovalDetailViewProps {
  view: ApprovalView
  /** 当前用户 ID（审批链中标出 "我"）。 */
  userId?: string
  /** 用户 ID → 显示名。 */
  nameOf: (id: string | null | undefined) => string
  busy?: boolean
  /** fieldValues：审批人填写的字段（只在同意时提交）。 */
  onDecide: (decision: 'approve' | 'reject', comment: string, fieldValues?: Record<string, unknown>) => void
  onWithdraw: () => void
  /** 退回到已完成的节点或发起人（step = "initiator"）。 */
  onReturn?: (step: string, comment: string) => void
  /** 打开关联记录（后端只给出对象稳定 ID 与记录 ID）。 */
  onOpenRecord?: (objectId: string, id: string) => void
  /** 转交本人待办（有 <app>.approval.transfer 时给出，ADR-110）；name 为对方显示名。 */
  onTransfer?: (to: string, name: string, comment: string) => void
  /** 加签（有 <app>.approval.add_signer 时给出）。 */
  onAddSigner?: (assignees: string[], mode: 'all' | 'any', comment: string) => void
  /** 为挂起的审批指定审批人（应用管理员）。 */
  onReassign?: (assignees: string[]) => void
}

/** 审批详情与处理（第 11.5 节）：步骤、审批记录、关联记录摘要；本人待办时可同意 / 拒绝。 */
export function ApprovalDetailView({
  view: d,
  userId = '',
  nameOf,
  busy,
  onDecide,
  onWithdraw,
  onReturn,
  onOpenRecord,
  onTransfer,
  onAddSigner,
  onReassign,
}: ApprovalDetailViewProps) {
  const { t } = useTranslation()
  const [comment, setComment] = useState('')
  const [fieldValues, setFieldValues] = useState<Record<string, unknown>>({})
  const [missing, setMissing] = useState<string[]>([])
  const [returning, setReturning] = useState(false)
  const [target, setTarget] = useState<string>()
  const [ops, setOps] = useState<OpsKind>()
  const ajv = useMemo(() => createAjv(), [])
  const steps: ApprovalStepDef[] = d.steps.map((s) => ({ mode: 'single', assignees: [], ...s }))
  const flow = approvalFlow({ instance: d, steps, tasks: d.tasks }, userId)
  const decidable = canDecide(d)
  const fieldSchema = decidable ? d.fieldSchema : undefined
  const label = (f: string) => {
    const p = (fieldSchema?.properties as Record<string, { title?: string }> | undefined)?.[f]
    return p?.title ?? f
  }
  const targets = decidable && onReturn ? returnTargetsOf({ returnTargets: d.returnTargets ?? [], steps }) : []
  const initiator = initiatorName(d.initiatorId, nameOf, t('approval.systemInitiator'))
  const approve = () => {
    const miss = missingApproverFields(fieldSchema, fieldValues)
    setMissing(miss)
    if (miss.length === 0) onDecide('approve', comment, fieldSchema ? fieldValues : undefined)
  }
  const df = useDateTimeFormat()
  const fields = d.record ? Object.entries(d.record).filter(([k]) => k !== 'id') : []
  const { objectId, recordId } = d
  return (
    <div className="m-approval">
      <List mode="card">
        <List.Item
          extra={
            <StatusTag tone={APPROVAL_STATUS_TONE[d.status] ?? 'neutral'}>
              {t(`approval.status.${d.status}`, { defaultValue: d.status })}
            </StatusTag>
          }
        >
          {d.title ?? d.approval ?? ''}
        </List.Item>
        <List.Item extra={initiatorName(d.initiatorId, nameOf, t('approval.systemInitiator'))}>
          {t('approval.initiator')}
        </List.Item>
        {d.createdAt && <List.Item extra={df.dateTime(d.createdAt)}>{t('approval.createdAt')}</List.Item>}
      </List>
      {(fields.length > 0 || recordId) && (
        <List mode="card" header={t('approval.record')}>
          {objectId && recordId && onOpenRecord && (
            <List.Item onClick={() => onOpenRecord(objectId, recordId)}>{recordId}</List.Item>
          )}
          {fields.map(([k, v]) => (
            <List.Item key={k} extra={plain(v)}>
              {k}
            </List.Item>
          ))}
        </List>
      )}
      {d.status === 'suspended' && (
        <div data-zk="approval-suspended">
          <NoticeBar
            wrap
            color="alert"
            content={
              <>
                <strong>{t('approvalOps.suspended.title')}</strong>
                <div>
                  {suspendedStepTitle(d)
                    ? t('approvalOps.suspended.desc', { step: suspendedStepTitle(d) })
                    : t('approvalOps.suspended.descNoStep')}
                </div>
                {onReassign && <div>{t('approvalOps.suspended.admin')}</div>}
              </>
            }
          />
          {onReassign && (
            <div className="m-pad">
              <Button block color="primary" data-action="reassign" disabled={busy} onClick={() => setOps('reassign')}>
                {t('approvalOps.reassign.action')}
              </Button>
            </div>
          )}
        </div>
      )}
      <List mode="card" header={t('approvalFlow.chain')}>
        <List.Item>
          <MobileFlow flow={flow} nameOf={nameOf} status={d.status} />
        </List.Item>
      </List>
      {decidable && d.myDelegatedFrom && (
        <NoticeBar wrap color="info" content={t('approvalFlow.myDelegated', { name: nameOf(d.myDelegatedFrom) })} />
      )}
      {fieldSchema && (
        <List mode="card" header={t('approvalFlow.fields.title')} data-zk="approver-fields">
          <List.Item description={t('approvalFlow.fields.hint')}>
            <MobileForm
              schema={fieldSchema as ObjectSchema}
              uischema={fieldsUi(fieldSchema)}
              data={fieldValues}
              onChange={(v) => {
                setFieldValues(v)
                if (missing.length > 0) setMissing(missingApproverFields(fieldSchema, v))
              }}
              ajv={ajv}
              object=""
              showErrors={missing.length > 0}
            />
            {missing.length > 0 && (
              <div role="alert" className="m-field-error">
                {t('approvalFlow.fields.missing', { fields: missing.map(label).join('、') })}
              </div>
            )}
          </List.Item>
        </List>
      )}
      {decidable && (
        <div className="m-decide">
          <TextArea
            placeholder={t('approval.commentPlaceholder')}
            value={comment}
            onChange={setComment}
            maxLength={2000}
            autoSize={{ minRows: 2, maxRows: 5 }}
          />
          <div className="m-row">
            <Button
              block
              color="danger"
              fill="outline"
              data-action="reject"
              disabled={busy}
              onClick={() => onDecide('reject', comment)}
            >
              {t('approval.reject')}
            </Button>
            <Button block color="primary" data-action="approve" loading={busy} onClick={approve}>
              {t('approval.approve')}
            </Button>
          </div>
          {targets.length > 0 && (
            <Button block fill="none" data-action="return" disabled={busy} onClick={() => setReturning(true)}>
              {t('approvalFlow.returnTo.action')}
            </Button>
          )}
          {(onTransfer || onAddSigner) && (
            <div className="m-row">
              {onTransfer && (
                <Button block fill="none" data-action="transfer" disabled={busy} onClick={() => setOps('transfer')}>
                  {t('approvalOps.transfer.action')}
                </Button>
              )}
              {onAddSigner && (
                <Button block fill="none" data-action="add-signer" disabled={busy} onClick={() => setOps('addSigner')}>
                  {t('approvalOps.addSigner.action')}
                </Button>
              )}
            </div>
          )}
        </div>
      )}
      {(onTransfer || onAddSigner || onReassign) && (
        <OpsPopup
          kind={ops}
          busy={busy}
          userId={userId}
          initiatorId={d.initiatorId}
          initiator={initiator}
          step={suspendedStepTitle(d)}
          onClose={() => setOps(undefined)}
          onTransfer={onTransfer}
          onAddSigner={onAddSigner}
          onReassign={onReassign}
        />
      )}
      {targets.length > 0 && onReturn && (
        <Popup
          visible={returning}
          onMaskClick={() => setReturning(false)}
          bodyStyle={{ maxHeight: '85vh', overflowY: 'auto' }}
        >
          <div className="m-decide">
            <strong>{t('approvalFlow.returnTo.title')}</strong>
            <div className="m-flow-hint">{t('approvalFlow.returnTo.hint')}</div>
            <Radio.Group value={target ?? null} onChange={(v) => setTarget(String(v))}>
              <Space direction="vertical">
                {targets.map((r) => (
                  <Radio key={r.step} value={r.step}>
                    {r.initiator
                      ? t('approvalFlow.returnTo.initiator', { name: initiator })
                      : r.level !== undefined
                        ? t('approvalFlow.returnTo.stepLevel', { title: r.title, n: r.level })
                        : t('approvalFlow.returnTo.step', { title: r.title })}
                  </Radio>
                ))}
              </Space>
            </Radio.Group>
            <TextArea
              placeholder={t('approvalFlow.returnTo.commentPlaceholder')}
              value={comment}
              onChange={setComment}
              maxLength={2000}
              autoSize={{ minRows: 2, maxRows: 5 }}
            />
            <Button
              block
              color="danger"
              data-action="confirm-return"
              disabled={!target || busy}
              onClick={() => {
                if (!target) return
                setReturning(false)
                onReturn(target, comment)
              }}
            >
              {t('approvalFlow.returnTo.submit')}
            </Button>
          </div>
        </Popup>
      )}
      {d.status === 'running' && d.canWithdraw && (
        <div className="m-pad">
          <Button block data-action="withdraw" disabled={busy} onClick={onWithdraw}>
            {t('approval.withdraw')}
          </Button>
        </div>
      )}
    </div>
  )
}
