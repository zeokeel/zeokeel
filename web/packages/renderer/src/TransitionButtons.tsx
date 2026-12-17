import { statusColor } from '@zeokeel/ui'
import { Button, Space } from 'antd'
import type { StateMachineInfo, TransitionInfo } from './manifest.ts'

/** availableTransitions：当前状态可执行、且当前用户有对应能力的流转（when / roles 的最终判定在后端）。 */
export function availableTransitions(
  sm: StateMachineInfo,
  state: string | undefined,
  available: ReadonlySet<string>,
): TransitionInfo[] {
  if (state === undefined) return []
  return sm.transitions.filter(
    (t) => available.has(t.name) && t.to !== state && (t.from.includes(state) || t.from.includes('*')),
  )
}

export interface TransitionButtonsProps {
  stateMachine: StateMachineInfo
  state: string | undefined
  available: ReadonlySet<string>
  onRun: (t: TransitionInfo) => void
  /** 记录审批锁定中：禁用流转按钮（第 12.3.4 节）。 */
  locked?: boolean
  running?: string
  /** 按钮层级：一个主按钮（第一个非否定性流转），排在最右；其余为次要按钮。 */
  emphasize?: boolean
}

/** 否定性流转：目标是红色终态（lost / rejected / cancelled，第 12.10.1 节）。 */
const negative = (sm: StateMachineInfo, t: TransitionInfo) => statusColor(t.to, { stateMachine: sm }) === 'red'

export function TransitionButtons({
  stateMachine,
  state,
  available,
  onRun,
  locked,
  running,
  emphasize,
}: TransitionButtonsProps) {
  const list = availableTransitions(stateMachine, state, available)
  const primary = emphasize ? list.find((t) => !negative(stateMachine, t)) : undefined
  const ordered = primary ? [...list.filter((t) => t !== primary), primary] : list
  return (
    <Space wrap>
      {ordered.map((t) => (
        <Button
          key={t.name}
          type={t === primary ? 'primary' : 'default'}
          data-transition={t.name}
          autoInsertSpace={false}
          disabled={locked}
          loading={running === t.name}
          onClick={() => onRun(t)}
        >
          {t.title ?? t.name}
        </Button>
      ))}
    </Space>
  )
}
