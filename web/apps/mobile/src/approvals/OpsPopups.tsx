// 移动端审批的异常处理（第 11.5.2 节第 7、9 条，ADR-110）：转交、加签、为挂起的审批指定审批人。
// 选人按姓名搜索在职人员（platform.org.search，与桌面端 UserSearchSelect 相同的数据来源，任何登录用户可用）。

import { useQuery } from '@tanstack/react-query'
import { type OrgSearchOutput, signersProblem, transferProblem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { Button, CheckList, Popup, SearchBar, Selector, TextArea } from 'antd-mobile'
import { useState } from 'react'

/** 人员搜索与勾选（单选时选中即为结果）。picked 为已选人员（ID → 显示名）。 */
function PeoplePicker({
  multiple,
  picked,
  onChange,
}: {
  multiple: boolean
  picked: Readonly<Record<string, string>>
  onChange: (next: Record<string, string>) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [query, setQuery] = useState('')
  const q = useQuery({
    queryKey: ['platform.org.search', query],
    enabled: query.length > 0,
    queryFn: ({ signal }) => client.call<OrgSearchOutput>('platform.org.search', { query, limit: 20 }, { signal }),
  })
  const found = (q.data?.users ?? []).map((u) => ({ id: u.id, name: u.displayName }))
  const options = [
    ...Object.entries(picked)
      .filter(([id]) => !found.some((f) => f.id === id))
      .map(([id, name]) => ({ id, name })),
    ...found,
  ]
  const names = Object.fromEntries(options.map((o) => [o.id, o.name]))
  return (
    <div className="m-picker" data-zk="people-picker">
      <SearchBar
        placeholder={multiple ? t('approvalOps.pickMany') : t('approvalOps.pick')}
        onChange={(s) => setQuery(s.trim())}
      />
      <CheckList
        multiple={multiple}
        value={Object.keys(picked)}
        onChange={(v) => onChange(Object.fromEntries(v.map(String).map((id) => [id, names[id] ?? id])))}
      >
        {options.map((o) => (
          <CheckList.Item key={o.id} value={o.id}>
            {o.name}
          </CheckList.Item>
        ))}
      </CheckList>
      {query && q.isFetched && found.length === 0 && <div className="m-hint">{t('approvalOps.noMatch')}</div>}
    </div>
  )
}

export type OpsKind = 'transfer' | 'addSigner' | 'reassign'

export interface OpsPopupProps {
  kind: OpsKind | undefined
  busy?: boolean | undefined
  userId: string
  initiatorId?: string | null | undefined
  initiator: string
  /** 挂起的步骤标题（指定审批人时说明）。 */
  step: string
  onClose: () => void
  onTransfer?: ((to: string, name: string, comment: string) => void) | undefined
  onAddSigner?: ((ids: string[], mode: 'all' | 'any', comment: string) => void) | undefined
  onReassign?: ((ids: string[]) => void) | undefined
}

/** 底部弹层：选人、（加签）审批方式、说明，确认后回调。 */
export function OpsPopup(p: OpsPopupProps) {
  return (
    <Popup
      visible={p.kind !== undefined}
      onMaskClick={p.onClose}
      bodyStyle={{ maxHeight: '85vh', overflowY: 'auto' }}
      destroyOnClose
    >
      {p.kind && <OpsBody key={p.kind} {...p} kind={p.kind} />}
    </Popup>
  )
}

function OpsBody({
  kind,
  busy,
  userId,
  initiatorId,
  initiator,
  step,
  onClose,
  onTransfer,
  onAddSigner,
  onReassign,
}: OpsPopupProps & { kind: OpsKind }) {
  const { t } = useTranslation()
  const [picked, setPicked] = useState<Record<string, string>>({})
  const [mode, setMode] = useState<'all' | 'any'>('all')
  const [comment, setComment] = useState('')
  const ids = Object.keys(picked)
  const problem = kind === 'transfer' ? transferProblem(ids[0], initiatorId, userId) : signersProblem(ids, initiatorId)
  const problemText =
    problem === 'self' || problem === 'initiator' ? t(`approvalOps.problem.${problem}`, { name: initiator }) : ''
  const title =
    kind === 'transfer'
      ? t('approvalOps.transfer.title')
      : kind === 'addSigner'
        ? t('approvalOps.addSigner.title')
        : t('approvalOps.reassign.title')
  const hint =
    kind === 'transfer'
      ? t('approvalOps.transfer.hint')
      : kind === 'addSigner'
        ? t('approvalOps.addSigner.hint')
        : step
          ? t('approvalOps.reassign.hint', { step })
          : t('approvalOps.reassign.hintNoStep')
  const submit = () => {
    if (problem) return
    onClose()
    if (kind === 'transfer') onTransfer?.(ids[0] ?? '', picked[ids[0] ?? ''] ?? '', comment)
    else if (kind === 'addSigner') onAddSigner?.(ids, mode, comment)
    else onReassign?.(ids)
  }
  return (
    <div className="m-decide" data-zk={`ops-${kind}`}>
      <strong>{title}</strong>
      <div className="m-flow-hint">{hint}</div>
      <PeoplePicker multiple={kind !== 'transfer'} picked={picked} onChange={setPicked} />
      {ids.length > 0 && kind !== 'transfer' && (
        <div className="m-hint">
          {t('approvalOps.picked', { count: ids.length })}：{Object.values(picked).join('、')}
        </div>
      )}
      {problemText && (
        <div role="alert" className="m-field-error">
          {problemText}
        </div>
      )}
      {kind === 'addSigner' && ids.length > 1 && (
        <Selector
          aria-label={t('approvalOps.addSigner.mode')}
          value={[mode]}
          onChange={(v) => v[0] && setMode(v[0] as 'all' | 'any')}
          options={[
            { value: 'all', label: t('approvalOps.addSigner.modeAll') },
            { value: 'any', label: t('approvalOps.addSigner.modeAny') },
          ]}
        />
      )}
      {kind !== 'reassign' && (
        <div className="m-flow-hint">
          {kind === 'transfer' ? t('approvalOps.transfer.comment') : t('approvalOps.addSigner.comment')}
        </div>
      )}
      {kind !== 'reassign' && (
        <TextArea
          placeholder={
            kind === 'transfer'
              ? t('approvalOps.transfer.commentPlaceholder')
              : t('approvalOps.addSigner.commentPlaceholder')
          }
          value={comment}
          onChange={setComment}
          maxLength={2000}
          autoSize={{ minRows: 2, maxRows: 5 }}
        />
      )}
      <Button
        block
        color="primary"
        data-action={`confirm-${kind === 'addSigner' ? 'add-signer' : kind}`}
        disabled={!!problem || busy}
        onClick={submit}
      >
        {kind === 'transfer'
          ? t('approvalOps.transfer.submit')
          : kind === 'addSigner'
            ? t('approvalOps.addSigner.submit')
            : t('approvalOps.reassign.submit')}
      </Button>
    </div>
  )
}
