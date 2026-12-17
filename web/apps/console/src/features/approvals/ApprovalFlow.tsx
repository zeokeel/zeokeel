// 审批链（第 12.3.7 节）：一眼看出谁审过、谁在审、谁还没审。逐级上级每级一行、并行分支每个分支一行、
// 会签 / 或签给出进度，抄送人与委托代审单独标出，被退回作废的记录收在节点末尾。

import {
  CheckCircleFilled,
  ClockCircleFilled,
  CloseCircleFilled,
  MinusCircleOutlined,
  RollbackOutlined,
} from '@ant-design/icons'
import {
  type ApprovalAssigneeSpec,
  type ApprovalFlow,
  type ApprovalReturnRecord,
  type FlowLane,
  type FlowNode,
  type FlowPerson,
  type FlowPersonState,
  initiatorName,
  laneProgress,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { StatusTag, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Tag, Typography } from 'antd'
import type { CSSProperties, ReactNode } from 'react'

type NodeState = FlowNode['state']
type NameOf = (id: string | null | undefined) => string

const C = tokens.color

const NODE_COLOR: Record<NodeState, string> = {
  done: C.success,
  active: C.primary,
  pending: C.textDisabled,
  rejected: C.error,
  skipped: C.textTertiary,
}

const PERSON_COLOR: Record<FlowPersonState, string> = {
  approved: C.success,
  rejected: C.error,
  pending: C.primary,
  waiting: C.textTertiary,
  transferred: C.textTertiary,
  returned: C.warning,
  cancelled: C.textTertiary,
  superseded: C.textTertiary,
  read: C.textTertiary,
}

function NodeIcon({ state }: { state: NodeState }) {
  const style: CSSProperties = { fontSize: tokens.font.size.md, color: NODE_COLOR[state] }
  switch (state) {
    case 'done':
      return <CheckCircleFilled style={style} />
    case 'active':
      return <ClockCircleFilled style={style} />
    case 'rejected':
      return <CloseCircleFilled style={style} />
    case 'skipped':
      return <MinusCircleOutlined style={style} />
    default:
      return (
        <span
          aria-hidden
          style={{
            display: 'inline-block',
            width: tokens.font.size.md - 2,
            height: tokens.font.size.md - 2,
            borderRadius: '50%',
            borderWidth: 2,
            borderStyle: 'solid',
            borderColor: C.textDisabled,
            background: C.bgContainer,
          }}
        />
      )
  }
}

/** 审批人规则的业务说明（还没生成待办的步骤）。 */
export function useRuleText(nameOf: NameOf): (spec: ApprovalAssigneeSpec) => string {
  const { t } = useTranslation()
  return (spec) => {
    const value = spec.kind === 'user' ? nameOf(spec.value) : spec.value
    return t(`approvalFlow.rule.${spec.kind}`, { value, defaultValue: t('approvalFlow.rule.unknown') })
  }
}

function PersonRow({
  p,
  nameOf,
  fmt,
  fieldLabel,
  cc,
}: {
  p: FlowPerson
  nameOf: NameOf
  fmt: (iso: string) => string
  fieldLabel: (f: string) => string
  cc?: boolean
}) {
  const { t } = useTranslation()
  const ruleText = useRuleText(nameOf)
  const who = p.userId ? nameOf(p.userId) : p.spec ? ruleText(p.spec) : t('approvalFlow.rule.unknown')
  const stateText = cc
    ? t(`approvalFlow.ccPerson.${p.state === 'read' ? 'read' : 'pending'}`)
    : t(`approvalFlow.person.${p.state}`)
  const struck = p.state === 'superseded' || p.state === 'cancelled'
  const filled = p.fieldValues
    ? Object.entries(p.fieldValues)
        .map(([k, v]) => `${fieldLabel(k)} ${typeof v === 'object' ? JSON.stringify(v) : String(v)}`)
        .join('，')
    : ''
  return (
    <li
      data-person-state={p.state}
      data-zk={p.mine ? 'flow-me' : undefined}
      style={{ listStyle: 'none', padding: `${tokens.space[1]}px 0` }}
    >
      <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'baseline', gap: tokens.space[2] }}>
        <span
          style={{
            fontWeight: p.mine ? tokens.font.weight.semibold : tokens.font.weight.regular,
            color: p.state === 'waiting' ? C.textSecondary : C.text,
            textDecoration: struck ? 'line-through' : undefined,
          }}
        >
          {who}
          {p.mine && `（${t('approvalFlow.me')}）`}
        </span>
        <span style={{ color: PERSON_COLOR[p.state], fontSize: tokens.font.size.xs }}>{stateText}</span>
        {p.delegatedFrom && (
          <StatusTag tone="accent" data-zk="delegated-from">
            {t('approvalFlow.delegatedFrom', { name: nameOf(p.delegatedFrom) })}
          </StatusTag>
        )}
        {p.substitutedFor && (
          <Typography.Text type="secondary" data-zk="substituted-for">
            （{t('approval.substitutedFor', { name: nameOf(p.substitutedFor) })}）
          </Typography.Text>
        )}
        {p.decidedAt && (
          <span style={{ color: C.textTertiary, fontSize: tokens.font.size.xs }}>{fmt(p.decidedAt)}</span>
        )}
      </div>
      {p.comment && (
        <div
          style={{
            marginTop: tokens.space[1],
            padding: `${tokens.space[1]}px ${tokens.space[2]}px`,
            borderInlineStartWidth: 2,
            borderInlineStartStyle: 'solid',
            borderInlineStartColor: C.border,
            color: C.textSecondary,
            whiteSpace: 'pre-wrap',
          }}
        >
          {p.comment}
        </div>
      )}
      {filled && (
        <div style={{ color: C.textSecondary, fontSize: tokens.font.size.xs }}>
          {t('approvalFlow.filled', { fields: filled })}
        </div>
      )}
    </li>
  )
}

function LaneHint({ lane }: { lane: FlowLane }) {
  const { t } = useTranslation()
  if (lane.mode === 'single') return null
  const pr = laneProgress(lane.mode, lane.people)
  const real = lane.people.some((p) => p.state !== 'waiting')
  return (
    <span style={{ color: C.textSecondary, fontSize: tokens.font.size.xs }}>
      {t(`approvalFlow.mode.${lane.mode}`)}
      {real && ` · ${t('approvalFlow.progress', { approved: pr.approved, total: pr.total })}`}
    </span>
  )
}

function Lane({ node, lane, children }: { node: FlowNode; lane: FlowLane; children: ReactNode }) {
  const { t } = useTranslation()
  const label = node.kind === 'chain' ? t('approvalFlow.level', { n: lane.level ?? 1 }) : (lane.title ?? lane.key)
  return (
    <div
      data-lane={lane.key}
      data-state={lane.state}
      style={{
        display: 'grid',
        gridTemplateColumns: 'minmax(5em, max-content) 1fr',
        columnGap: tokens.space[3],
        padding: `${tokens.space[1]}px 0`,
        borderTopWidth: 1,
        borderTopStyle: 'dashed',
        borderTopColor: C.split,
      }}
    >
      <div style={{ display: 'flex', alignItems: 'baseline', gap: tokens.space[1], paddingTop: tokens.space[1] }}>
        <span style={{ color: NODE_COLOR[lane.state], fontSize: tokens.font.size.xs }}>
          <NodeIcon state={lane.state} />
        </span>
        <span style={{ color: C.textSecondary }}>{label}</span>
      </div>
      <div>
        <LaneHint lane={lane} />
        {children}
      </div>
    </div>
  )
}

export interface ApprovalFlowViewProps {
  flow: ApprovalFlow
  nameOf: NameOf
  /** 实例状态：结束时在末尾显示结果。 */
  instanceStatus: string
  /** 字段名 → 显示名（审批人填写字段）。 */
  fieldLabel?: (field: string) => string
  returns?: readonly ApprovalReturnRecord[]
  /** 步骤名 → 标题（退回记录）。 */
  stepTitle?: (step: string) => string
}

/** 审批链：发起 → 各节点（逐级 / 并行 / 普通）→ 结果。 */
export function ApprovalFlowView({
  flow,
  nameOf,
  instanceStatus,
  fieldLabel = (f) => f,
  returns = [],
  stepTitle = (s) => s,
}: ApprovalFlowViewProps) {
  const { t } = useTranslation()
  const ruleText = useRuleText(nameOf)
  const df = useDateTimeFormat()
  const fmt = (iso: string) => df.dateTime(iso)
  const people = (list: readonly FlowPerson[], cc?: boolean) => (
    <ul style={{ margin: 0, padding: 0 }}>
      {list.map((p) => (
        <PersonRow key={p.key} p={p} nameOf={nameOf} fmt={fmt} fieldLabel={fieldLabel} {...(cc ? { cc } : {})} />
      ))}
    </ul>
  )
  const finished = instanceStatus !== 'running' && instanceStatus !== 'suspended'
  return (
    <ol aria-label={t('approvalFlow.chain')} data-zk="approval-flow" style={{ margin: 0, padding: 0 }}>
      <Item state="done" last={flow.nodes.length === 0 && !finished}>
        <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'baseline', flexWrap: 'wrap' }}>
          <strong>{t('approvalFlow.submitted')}</strong>
          <span>{initiatorName(flow.initiator.userId, nameOf, t('approval.systemInitiator'))}</span>
          {flow.initiator.at && (
            <span style={{ color: C.textTertiary, fontSize: tokens.font.size.xs }}>{fmt(flow.initiator.at)}</span>
          )}
        </div>
      </Item>
      {flow.nodes.map((n, i) => {
        const hints: string[] = []
        if (n.kind === 'parallel' && n.join) hints.push(t(`approvalFlow.join.${n.join}`))
        if (n.kind === 'chain') hints.push(t('approvalFlow.chainHint', { count: n.lanes.length }))
        if (n.conditional) hints.push(t('approvalFlow.conditional'))
        if (n.editableFields?.length) {
          hints.push(t('approvalFlow.editable', { fields: n.editableFields.map(fieldLabel).join('、') }))
        }
        const single = n.kind === 'step' ? n.lanes[0] : undefined
        return (
          <Item key={n.key} state={n.state} last={i === flow.nodes.length - 1 && !finished}>
            <div data-flow-node={n.key} data-state={n.state}>
              <div style={{ display: 'flex', gap: tokens.space[2], alignItems: 'baseline', flexWrap: 'wrap' }}>
                <strong>{n.title}</strong>
                <span style={{ color: NODE_COLOR[n.state], fontSize: tokens.font.size.xs }}>
                  {t(`approvalFlow.node.${n.state}`)}
                </span>
                {n.inserted && <Tag style={{ marginInlineEnd: 0 }}>{t('approvalFlow.inserted')}</Tag>}
                {single && <LaneHint lane={single} />}
              </div>
              {hints.length > 0 && (
                <div style={{ color: C.textSecondary, fontSize: tokens.font.size.xs }}>{hints.join(' · ')}</div>
              )}
              {single
                ? people(single.people)
                : n.lanes.map((l) => (
                    <Lane key={l.key} node={n} lane={l}>
                      {people(l.people)}
                    </Lane>
                  ))}
              {(n.cc.length > 0 || n.ccRules.length > 0) && (
                <div
                  data-zk="flow-cc"
                  style={{ marginTop: tokens.space[1], color: C.textSecondary, fontSize: tokens.font.size.xs }}
                >
                  <span>{t('approvalFlow.cc')}</span>
                  {n.ccOn && <span> · {t(`approvalFlow.ccOn.${n.ccOn}`)}</span>}
                  {n.cc.length > 0 ? people(n.cc, true) : `：${n.ccRules.map((r) => ruleText(r)).join('、')}`}
                </div>
              )}
              {n.voided.length > 0 && (
                <details style={{ marginTop: tokens.space[1], color: C.textTertiary }}>
                  <summary style={{ cursor: 'pointer', fontSize: tokens.font.size.xs }}>
                    {t('approvalFlow.voided')}
                  </summary>
                  {people(n.voided)}
                </details>
              )}
            </div>
          </Item>
        )
      })}
      {finished && (
        <Item
          state={instanceStatus === 'approved' ? 'done' : instanceStatus === 'rejected' ? 'rejected' : 'skipped'}
          last
        >
          <strong>{t(`approval.status.${instanceStatus}`, { defaultValue: instanceStatus })}</strong>
        </Item>
      )}
      {returns.length > 0 && (
        <li style={{ listStyle: 'none', marginTop: tokens.space[3] }} data-zk="flow-returns">
          <Typography.Text type="secondary">
            <RollbackOutlined /> {t('approvalFlow.returnsTitle')}
          </Typography.Text>
          <ul style={{ margin: 0, paddingInlineStart: tokens.space[5] }}>
            {returns.map((r) => (
              <li key={`${r.at}/${r.by}`} style={{ color: C.textSecondary }}>
                {t('approvalFlow.returnRecord', {
                  by: nameOf(r.by),
                  from: stepTitle(r.fromStep),
                  to: r.toStep === 'initiator' ? t('approvalFlow.initiatorNode') : stepTitle(r.toStep),
                })}
                {r.comment ? `：${r.comment}` : ''}
                <span style={{ color: C.textTertiary, fontSize: tokens.font.size.xs }}> {fmt(r.at)}</span>
              </li>
            ))}
          </ul>
        </li>
      )}
    </ol>
  )
}

/** 链上的一项：左侧状态图标与竖线，右侧内容。 */
function Item({ state, last, children }: { state: NodeState; last?: boolean; children: ReactNode }) {
  return (
    <li style={{ listStyle: 'none', display: 'grid', gridTemplateColumns: `${tokens.space[6]}px 1fr` }}>
      <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center' }}>
        <span style={{ lineHeight: `${tokens.font.lineHeight.base}px` }}>
          <NodeIcon state={state} />
        </span>
        {!last && (
          <span
            aria-hidden
            style={{
              flex: 1,
              width: 2,
              minHeight: tokens.space[4],
              background: state === 'done' ? C.success : C.border,
              opacity: state === 'done' ? 0.5 : 1,
            }}
          />
        )}
      </div>
      <div style={{ paddingBottom: last ? 0 : tokens.space[4], minWidth: 0 }}>{children}</div>
    </li>
  )
}
