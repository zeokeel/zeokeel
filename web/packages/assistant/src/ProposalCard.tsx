import type { DraftPlanOutput, DslProposal, ProposalItem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, errorText, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Collapse, Space, Typography } from 'antd'
import { type ReactNode, useEffect, useState } from 'react'
import type { ProposalView } from './accept.ts'
import { ChangeList } from './ChangeList.tsx'

export interface ProposalCardProps {
  proposal: DslProposal
  /** 由当前草稿推导的接受状态（proposalView）；省略时正在计算，只显示清单。 */
  view?: ProposalView
  /** 接受所选项（界面以 draft.save {resources, remove, ifContentHash} 保存，第 14.3.3 节）。省略时不显示操作。 */
  onAccept?: (ids: string[]) => Promise<void>
  /** 撤销接受（以 before 恢复，第 14.3.4 节）。 */
  onUndo?: (ids: string[]) => Promise<void>
  /** 发送一轮固定消息（"继续修复"、"基于最新草稿重新生成"、"让 AI 修复"）。 */
  onSend?: (text: string) => void
  /** 最近一次接受后的草稿 valid = false。 */
  invalidDraft?: boolean
  /** 迁移计划的展示（console 传入 PlanView）。 */
  renderPlan?: (plan: DraftPlanOutput) => ReactNode
}

const pendingIds = (p: DslProposal, v?: ProposalView) =>
  p.items.filter((i) => (v ? v.states[i.id] === 'pending' : true)).map((i) => i.id)

/**
 * 变更提议（v2，第 14.3.3 节）：说明 + 按组的变更清单（逐项勾选，依赖自动勾选）+ 校验 + 迁移计划；
 * "全部接受" 为主操作；已接受的项可 "撤销接受"；草稿在此期间被修改时只读并提供 "基于最新草稿重新生成"。
 */
export function ProposalCard({
  proposal: p,
  view,
  onAccept,
  onUndo,
  onSend,
  invalidDraft,
  renderPlan,
}: ProposalCardProps) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState<Set<string>>(() => new Set(pendingIds(p, view)))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const viewKey = view ? JSON.stringify(view.states) : ''
  // biome-ignore lint/correctness/useExhaustiveDependencies: 接受状态变化（接受、撤销、刷新）后重置为全部待接受项
  useEffect(() => setSelected(new Set(pendingIds(p, view))), [viewKey, p.id])

  const errors = p.validation.errors
  const warnings = p.validation.warnings
  const operable = !!view?.operable && !!onAccept
  const pendingSel = [...selected].filter((id) => view?.states[id] === 'pending')
  const accepted = p.items.filter((i) => view?.states[i.id] === 'accepted').map((i) => i.id)
  const allPending = pendingIds(p, view)
  const all = pendingSel.length === allPending.length

  const act = async (fn: () => Promise<void>) => {
    setBusy(true)
    setError(undefined)
    try {
      await fn()
    } catch (e) {
      setError(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }

  const status = (i: ProposalItem) => {
    const s = view?.states[i.id]
    if (s === 'accepted')
      return <StatusTag value="accepted" color="green" label={t('assistant.proposal.accepted')} dot />
    if (s === 'diverged') return <StatusTag value="diverged" color="orange" label={t('assistant.proposal.diverged')} />
    return null
  }

  const acceptLabel =
    errors.length > 0
      ? t('assistant.proposal.acceptAnyway')
      : all
        ? t('assistant.proposal.acceptAll')
        : t('assistant.proposal.accept', { count: pendingSel.length })

  return (
    <section
      data-part="proposal"
      data-proposal={p.id}
      aria-label={t('assistant.proposal.title')}
      style={{
        border: `1px solid ${cssVar('color.border')}`,
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
        padding: tokens.space[4],
        display: 'grid',
        gap: tokens.space[3],
      }}
    >
      <div style={{ display: 'flex', alignItems: 'baseline', gap: tokens.space[2], flexWrap: 'wrap' }}>
        <Typography.Text strong>{t('assistant.proposal.title')}</Typography.Text>
        {p.fixRounds > 0 && (
          <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
            {t('assistant.proposal.fixedRounds', { count: p.fixRounds })}
          </Typography.Text>
        )}
      </div>
      {p.summary && (
        <Typography.Paragraph style={{ margin: 0, whiteSpace: 'pre-wrap' }}>{p.summary}</Typography.Paragraph>
      )}

      {p.interrupted && (
        <Alert
          data-zk="proposal-interrupted"
          type="warning"
          showIcon
          title={t('assistant.proposal.interrupted')}
          description={
            <>
              <div>{p.interrupted.message}</div>
              {(p.incomplete ?? []).length > 0 && (
                <div>{t('assistant.proposal.incomplete', { items: (p.incomplete ?? []).join('；') })}</div>
              )}
              <div style={{ marginTop: tokens.space[1] }}>{t('assistant.proposal.interruptedHint')}</div>
            </>
          }
          action={
            onSend && view?.operable ? (
              <Button size="small" onClick={() => onSend(t('assistant.proposal.continueGenerateMessage'))}>
                {t('assistant.proposal.continueGenerate')}
              </Button>
            ) : undefined
          }
        />
      )}
      {errors.length > 0 && (
        <Alert
          type="error"
          showIcon
          title={t('assistant.proposal.unfixed', { count: errors.length })}
          description={
            <>
              <ul style={{ margin: 0, paddingInlineStart: tokens.space[5] }}>
                {errors.map((e, i) => (
                  // biome-ignore lint/suspicious/noArrayIndexKey: 校验错误没有 ID
                  <li key={i}>
                    {e.resource && <Typography.Text code>{e.resource}</Typography.Text>} {e.message}
                  </li>
                ))}
              </ul>
              <div style={{ marginTop: tokens.space[1] }}>{t('assistant.proposal.unfixedHint')}</div>
            </>
          }
          action={
            onSend && view?.operable ? (
              <Button size="small" onClick={() => onSend(t('assistant.proposal.continueFixMessage'))}>
                {t('assistant.proposal.continueFix')}
              </Button>
            ) : undefined
          }
        />
      )}
      {view?.stale && (
        <Alert
          type="warning"
          showIcon
          title={t('assistant.proposal.stale')}
          description={t('assistant.proposal.staleHint')}
          action={
            onSend ? (
              <Button size="small" onClick={() => onSend(t('assistant.proposal.regenerateMessage'))}>
                {t('assistant.proposal.regenerate')}
              </Button>
            ) : undefined
          }
        />
      )}
      {invalidDraft && (
        <Alert
          type="warning"
          showIcon
          title={t('assistant.proposal.invalidDraft')}
          action={
            onSend ? (
              <Button size="small" onClick={() => onSend(t('assistant.proposal.aiFixMessage'))}>
                {t('assistant.proposal.aiFix')}
              </Button>
            ) : undefined
          }
        />
      )}

      <ChangeList
        items={p.items.map((i) => ({ ...i, title: i.title || i.name }))}
        selected={selected}
        onSelectedChange={(next) =>
          // 已接受 / 已被修改的项不参与勾选
          setSelected(new Set([...next].filter((id) => !view || view.states[id] === 'pending')))
        }
        disabled={!operable || busy}
        renderStatus={status}
      />

      {warnings.length > 0 && (
        <Collapse
          size="small"
          ghost
          items={[
            {
              key: 'w',
              label: t('assistant.proposal.warnings', { count: warnings.length }),
              children: (
                <ul style={{ margin: 0, paddingInlineStart: tokens.space[5] }}>
                  {warnings.map((w, i) => (
                    // biome-ignore lint/suspicious/noArrayIndexKey: 警告没有 ID
                    <li key={i}>
                      {w.resource && <Typography.Text code>{w.resource}</Typography.Text>} {w.message}
                    </li>
                  ))}
                </ul>
              ),
            },
          ]}
        />
      )}
      {p.plan?.summary && (
        <Typography.Paragraph strong data-zk="proposal-plan-summary" style={{ marginBottom: 0 }}>
          {p.plan.summary}
        </Typography.Paragraph>
      )}
      {p.plan && (
        <Collapse
          size="small"
          ghost
          items={[
            {
              key: 'plan',
              label: t('assistant.proposal.planTitle'),
              children: renderPlan ? (
                renderPlan(p.plan)
              ) : (
                <Typography.Paragraph style={{ whiteSpace: 'pre-wrap', marginBottom: 0 }}>
                  {p.plan.text}
                </Typography.Paragraph>
              ),
            },
          ]}
        />
      )}

      {error && <Alert type="error" showIcon title={error} />}
      {onAccept && view && (
        <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
          <Typography.Text type="secondary" style={{ flex: 1, fontSize: tokens.font.size.xs }}>
            {view.allAccepted
              ? t('assistant.proposal.allAccepted')
              : !view.operable && !view.stale
                ? t('assistant.proposal.readonly')
                : null}
          </Typography.Text>
          <Space wrap>
            {onUndo && view.anyAccepted && view.operable && (
              <Button data-action="undo" disabled={busy} onClick={() => void act(() => onUndo(accepted))}>
                {t('assistant.proposal.undo')}
              </Button>
            )}
            {!view.allAccepted && (
              <Button
                type="primary"
                data-action="accept"
                danger={errors.length > 0}
                disabled={!operable || pendingSel.length === 0}
                loading={busy}
                onClick={() => void act(() => onAccept(pendingSel))}
              >
                {acceptLabel}
              </Button>
            )}
          </Space>
        </div>
      )}
    </section>
  )
}
