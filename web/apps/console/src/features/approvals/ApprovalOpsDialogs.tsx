// 审批的异常处理对话框（第 11.5.2 节第 7、9 条，ADR-110）：转交、加签、为挂起的审批指定审批人。
import { signersProblem, transferProblem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { Form, Input, Modal, Radio, Typography } from 'antd'
import { useState } from 'react'
import { UserSearchSelect, UsersSearchSelect } from '../../shared/pickers.tsx'

interface Common {
  open: boolean
  busy?: boolean | undefined
  /** 发起人 ID 与显示名：不能选发起人。 */
  initiatorId?: string | null | undefined
  initiator: string
  onCancel: () => void
}

/** problem 的提示文案（未选人时不提示，只禁用确定）。 */
function useProblemText(initiator: string) {
  const { t } = useTranslation()
  return (p: string | undefined) =>
    p === 'self' || p === 'initiator' ? t(`approvalOps.problem.${p}`, { name: initiator }) : undefined
}

/** 转交：选一个人（不能是自己或发起人），可写说明。 */
export function TransferDialog({
  open,
  busy,
  initiatorId,
  initiator,
  userId,
  onCancel,
  onOk,
}: Common & { userId: string; onOk: (to: string, name: string, comment: string) => void }) {
  const { t } = useTranslation()
  const [to, setTo] = useState<string>()
  const [name, setName] = useState('')
  const [comment, setComment] = useState('')
  const problem = transferProblem(to, initiatorId, userId)
  const text = useProblemText(initiator)(problem)
  return (
    <Modal
      open={open}
      title={t('approvalOps.transfer.title')}
      okText={t('approvalOps.transfer.submit')}
      cancelText={t('common.cancel')}
      okButtonProps={{ disabled: !!problem, loading: busy, 'data-action': 'confirm-transfer' } as never}
      onOk={() => to && !problem && onOk(to, name, comment)}
      onCancel={onCancel}
      destroyOnHidden
    >
      <Typography.Paragraph type="secondary">{t('approvalOps.transfer.hint')}</Typography.Paragraph>
      <Form layout="vertical" component="div">
        <Form.Item
          label={t('approvalOps.transfer.to')}
          htmlFor="approval-transfer-to"
          required
          {...(text ? { validateStatus: 'error' as const, help: text } : {})}
        >
          <UserSearchSelect
            id="approval-transfer-to"
            aria-label={t('approvalOps.transfer.to')}
            placeholder={t('approvalOps.pick')}
            value={to ?? null}
            onChange={(v, label) => {
              setTo(v)
              setName(label ?? '')
            }}
          />
        </Form.Item>
        <Form.Item label={t('approvalOps.transfer.comment')} htmlFor="approval-transfer-comment">
          <Input.TextArea
            id="approval-transfer-comment"
            placeholder={t('approvalOps.transfer.commentPlaceholder')}
            maxLength={2000}
            value={comment}
            onChange={(e) => setComment(e.target.value)}
          />
        </Form.Item>
      </Form>
    </Modal>
  )
}

/** 加签：选一到多人（不能有发起人），选审批方式（全部同意 / 任一人同意），可写说明。 */
export function AddSignerDialog({
  open,
  busy,
  initiatorId,
  initiator,
  onCancel,
  onOk,
}: Common & { onOk: (assignees: string[], mode: 'all' | 'any', comment: string) => void }) {
  const { t } = useTranslation()
  const [ids, setIds] = useState<string[]>([])
  const [mode, setMode] = useState<'all' | 'any'>('all')
  const [comment, setComment] = useState('')
  const problem = signersProblem(ids, initiatorId)
  const text = useProblemText(initiator)(problem)
  return (
    <Modal
      open={open}
      title={t('approvalOps.addSigner.title')}
      okText={t('approvalOps.addSigner.submit')}
      cancelText={t('common.cancel')}
      okButtonProps={{ disabled: !!problem, loading: busy, 'data-action': 'confirm-add-signer' } as never}
      onOk={() => !problem && onOk(ids, mode, comment)}
      onCancel={onCancel}
      destroyOnHidden
    >
      <Typography.Paragraph type="secondary">{t('approvalOps.addSigner.hint')}</Typography.Paragraph>
      <Form layout="vertical" component="div">
        <Form.Item
          label={t('approvalOps.addSigner.who')}
          htmlFor="approval-signers"
          required
          {...(text ? { validateStatus: 'error' as const, help: text } : {})}
        >
          <UsersSearchSelect
            id="approval-signers"
            aria-label={t('approvalOps.addSigner.who')}
            placeholder={t('approvalOps.pickMany')}
            value={ids}
            onChange={(v) => setIds(v)}
          />
        </Form.Item>
        {ids.length > 1 && (
          <Form.Item label={t('approvalOps.addSigner.mode')}>
            <Radio.Group
              aria-label={t('approvalOps.addSigner.mode')}
              value={mode}
              onChange={(e) => setMode(e.target.value as 'all' | 'any')}
              options={[
                { value: 'all', label: t('approvalOps.addSigner.modeAll') },
                { value: 'any', label: t('approvalOps.addSigner.modeAny') },
              ]}
            />
          </Form.Item>
        )}
        <Form.Item label={t('approvalOps.addSigner.comment')} htmlFor="approval-signer-comment">
          <Input.TextArea
            id="approval-signer-comment"
            placeholder={t('approvalOps.addSigner.commentPlaceholder')}
            maxLength={2000}
            value={comment}
            onChange={(e) => setComment(e.target.value)}
          />
        </Form.Item>
      </Form>
    </Modal>
  )
}

/** 指定审批人（应用管理员，挂起的审批）：选一到多人（不能有发起人）。 */
export function ReassignDialog({
  open,
  busy,
  initiatorId,
  initiator,
  step,
  onCancel,
  onOk,
}: Common & { step: string; onOk: (assignees: string[]) => void }) {
  const { t } = useTranslation()
  const [ids, setIds] = useState<string[]>([])
  const problem = signersProblem(ids, initiatorId)
  const text = useProblemText(initiator)(problem)
  return (
    <Modal
      open={open}
      title={t('approvalOps.reassign.title')}
      okText={t('approvalOps.reassign.submit')}
      cancelText={t('common.cancel')}
      okButtonProps={{ disabled: !!problem, loading: busy, 'data-action': 'confirm-reassign' } as never}
      onOk={() => !problem && onOk(ids)}
      onCancel={onCancel}
      destroyOnHidden
    >
      <Typography.Paragraph type="secondary">
        {step ? t('approvalOps.reassign.hint', { step }) : t('approvalOps.reassign.hintNoStep')}
      </Typography.Paragraph>
      <Form layout="vertical" component="div">
        <Form.Item
          label={t('approvalOps.reassign.who')}
          htmlFor="approval-reassign"
          required
          {...(text ? { validateStatus: 'error' as const, help: text } : {})}
        >
          <UsersSearchSelect
            id="approval-reassign"
            aria-label={t('approvalOps.reassign.who')}
            placeholder={t('approvalOps.pickMany')}
            value={ids}
            onChange={(v) => setIds(v)}
          />
        </Form.Item>
      </Form>
    </Modal>
  )
}
