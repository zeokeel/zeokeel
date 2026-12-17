// 移动端审批链（第 12.6 节，与控制台共用 @zeokeel/api-client 的 approvalFlow 模型）：
// 每个节点一步，逐级 / 并行分支逐行列出，会签 / 或签给出进度，抄送与委托代审单独标出。
import {
  type ApprovalAssigneeSpec,
  type ApprovalFlow,
  type FlowLane,
  type FlowNode,
  type FlowPerson,
  initiatorName,
  laneProgress,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { plainParam as plain } from '@zeokeel/renderer'
import { StatusTag } from '@zeokeel/ui'
import { Steps } from 'antd-mobile'

type NameOf = (id: string | null | undefined) => string

const stepStatus = { pending: 'wait', active: 'process', done: 'finish', rejected: 'error', skipped: 'wait' } as const

function useRule(nameOf: NameOf) {
  const { t } = useTranslation()
  return (spec: ApprovalAssigneeSpec) =>
    t(`approvalFlow.rule.${spec.kind}`, {
      value: spec.kind === 'user' ? nameOf(spec.value) : spec.value,
      defaultValue: t('approvalFlow.rule.unknown'),
    })
}

function Person({ p, nameOf, cc }: { p: FlowPerson; nameOf: NameOf; cc?: boolean }) {
  const { t } = useTranslation()
  const rule = useRule(nameOf)
  const who = p.userId ? nameOf(p.userId) : p.spec ? rule(p.spec) : t('approvalFlow.rule.unknown')
  const state = cc
    ? t(`approvalFlow.ccPerson.${p.state === 'read' ? 'read' : 'pending'}`)
    : t(`approvalFlow.person.${p.state}`)
  return (
    <div className={`m-flow-person m-flow-${p.state}`} data-person-state={p.state}>
      <span className={p.mine ? 'm-unread' : undefined}>
        {who}
        {p.mine && `（${t('approvalFlow.me')}）`}
      </span>{' '}
      <span className="m-flow-state">{state}</span>
      {p.delegatedFrom && (
        <StatusTag tone="accent" className="m-app-tag" data-zk="delegated-from">
          {t('approvalFlow.delegatedFrom', { name: nameOf(p.delegatedFrom) })}
        </StatusTag>
      )}
      {p.comment && <div className="m-flow-comment">{plain(p.comment)}</div>}
    </div>
  )
}

function laneHint(t: (k: string, o?: Record<string, unknown>) => string, lane: FlowLane): string {
  if (lane.mode === 'single') return ''
  const pr = laneProgress(lane.mode, lane.people)
  const real = lane.people.some((p) => p.state !== 'waiting')
  return `${t(`approvalFlow.mode.${lane.mode}`)}${real ? ` · ${t('approvalFlow.progress', { approved: pr.approved, total: pr.total })}` : ''}`
}

function NodeBody({ n, nameOf }: { n: FlowNode; nameOf: NameOf }) {
  const { t } = useTranslation()
  const rule = useRule(nameOf)
  const tt = (k: string, o?: Record<string, unknown>) => t(k, o ?? {})
  const hints: string[] = []
  if (n.kind === 'parallel' && n.join) hints.push(t(`approvalFlow.join.${n.join}`))
  if (n.conditional) hints.push(t('approvalFlow.conditional'))
  const single = n.kind === 'step' ? n.lanes[0] : undefined
  return (
    <div data-flow-node={n.key} data-state={n.state}>
      {hints.length > 0 && <div className="m-flow-hint">{hints.join(' · ')}</div>}
      {single ? (
        <>
          {laneHint(tt, single) && <div className="m-flow-hint">{laneHint(tt, single)}</div>}
          {single.people.map((p) => (
            <Person key={p.key} p={p} nameOf={nameOf} />
          ))}
        </>
      ) : (
        n.lanes.map((l) => (
          <div key={l.key} className="m-flow-lane" data-lane={l.key} data-state={l.state}>
            <div className="m-flow-lane-title">
              {n.kind === 'chain' ? t('approvalFlow.level', { n: l.level ?? 1 }) : (l.title ?? l.key)}
              {' · '}
              {t(`approvalFlow.node.${l.state}`)}
            </div>
            {laneHint(tt, l) && <div className="m-flow-hint">{laneHint(tt, l)}</div>}
            {l.people.map((p) => (
              <Person key={p.key} p={p} nameOf={nameOf} />
            ))}
          </div>
        ))
      )}
      {(n.cc.length > 0 || n.ccRules.length > 0) && (
        <div className="m-flow-hint">
          {t('approvalFlow.cc')}
          {n.ccOn && ` · ${t(`approvalFlow.ccOn.${n.ccOn}`)}`}
          {n.cc.length > 0
            ? n.cc.map((p) => <Person key={p.key} p={p} nameOf={nameOf} cc />)
            : `：${n.ccRules.map(rule).join('、')}`}
        </div>
      )}
    </div>
  )
}

/** 审批链：提交 → 各节点 → 结果。 */
export function MobileFlow({ flow, nameOf, status }: { flow: ApprovalFlow; nameOf: NameOf; status: string }) {
  const { t } = useTranslation()
  const finished = status !== 'running' && status !== 'suspended'
  return (
    <Steps direction="vertical" data-zk="approval-flow">
      <Steps.Step
        status="finish"
        title={t('approvalFlow.submitted')}
        description={initiatorName(flow.initiator.userId, nameOf, t('approval.systemInitiator'))}
      />
      {flow.nodes.map((n) => (
        <Steps.Step
          key={n.key}
          status={stepStatus[n.state]}
          title={`${n.title} · ${t(`approvalFlow.node.${n.state}`)}`}
          description={<NodeBody n={n} nameOf={nameOf} />}
        />
      ))}
      {finished && (
        <Steps.Step
          status={status === 'approved' ? 'finish' : status === 'rejected' ? 'error' : 'wait'}
          title={t(`approval.status.${status}`, { defaultValue: status })}
        />
      )}
    </Steps>
  )
}
