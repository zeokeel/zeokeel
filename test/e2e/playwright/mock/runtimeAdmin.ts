// 管理端沙箱运行时页（/admin/runtime）的模拟：platform.runtime.list / get / egress（第六轮 r6sandbox，ADR-315～318）。
// 场景：同一员工两个对话先后执行任务——较早的运行时被"更近使用的沙箱"取代而回收，删掉的对话释放了运行时，
// 空闲超时的运行时被回收；只剩正在执行任务的那个仍在运行。
import { type Args, type MockBackend, notFound } from './backend.ts'

interface RuntimeEvent {
  at: string
  kind: string
  actor?: string | null
  detail?: Record<string, unknown>
}

interface MockRuntime {
  id: string
  userId: string
  sessionId: string
  state: string
  hostUid: number
  baseImage: string
  cpuMillis: number
  memoryMb: number
  diskMb: number
  pidsLimit: number
  lastActiveAt: string
  expiresAt: string
  createdAt: string
  usedMB: number
  limitMB: number
  events: RuntimeEvent[]
}

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString()
const later = (min: number) => new Date(Date.now() + min * 60_000).toISOString()

export function installRuntimeAdmin(b: MockBackend, opts: { empty?: boolean } = {}): { runtimes: MockRuntime[] } {
  const user = b.users.get('sales1')?.id ?? 'u-sales1'
  const mk = (id: string, state: string, lastMin: number, events: RuntimeEvent[]): MockRuntime => ({
    id,
    userId: user,
    sessionId: `0193a5c0-0000-7000-8000-0000000005${id.slice(-2)}`,
    state,
    hostUid: 100001,
    baseImage: 'a'.repeat(64),
    cpuMillis: 1000,
    memoryMb: 512,
    diskMb: 2048,
    pidsLimit: 256,
    lastActiveAt: ago(lastMin),
    expiresAt: later(420),
    createdAt: ago(lastMin + 5),
    usedMB: 36,
    limitMB: 2048,
    events,
  })
  const start = (min: number): RuntimeEvent[] => [
    { at: ago(min), kind: 'create', actor: user, detail: { hostUid: 100001, baseImage: 'a'.repeat(64) } },
    { at: ago(min), kind: 'start', actor: null, detail: { hostUid: 100001 } },
  ]
  const runtimes: MockRuntime[] = opts.empty
    ? []
    : [
        mk('0193a5c0-0000-7000-8000-0000000000a1', 'running', 1, start(12)),
        mk('0193a5c0-0000-7000-8000-0000000000a2', 'stopped', 20, [
          ...start(40),
          { at: ago(19), kind: 'expire', actor: null, detail: { prevState: 'running', reason: 'superseded' } },
        ]),
        mk('0193a5c0-0000-7000-8000-0000000000a3', 'stopped', 50, [
          ...start(70),
          {
            at: ago(45),
            kind: 'expire',
            actor: null,
            detail: { prevState: 'running', reason: 'conversation_deleted' },
          },
        ]),
        mk('0193a5c0-0000-7000-8000-0000000000a4', 'stopped', 90, [
          ...start(120),
          { at: ago(60), kind: 'expire', actor: null, detail: { prevState: 'running', reason: 'idle' } },
          {
            at: ago(30),
            kind: 'reset',
            actor: user,
            detail: { prevState: 'stopped', reason: 'reuse-terminal', oldHostUid: 100001, newHostUid: 100001 },
          },
        ]),
      ]
  // 回收原因（U15）：已停止的取最近一次结束事件的原因；手动停止为 stopped
  const endReason = (r: MockRuntime): string | undefined => {
    if (r.state !== 'stopped' && r.state !== 'failed') return undefined
    const ev = [...r.events].reverse().find((e) => ['stop', 'kill', 'fail', 'expire'].includes(e.kind))
    if (!ev) return undefined
    if (ev.kind === 'stop') return 'stopped'
    const d = ev.detail as { reason?: string } | undefined
    return d?.reason ?? (ev.kind === 'fail' ? 'failed' : 'ttl')
  }
  const view = (r: MockRuntime) => {
    const { events: _events, ...rest } = r
    const reason = endReason(r)
    return reason ? { ...rest, endReason: reason } : rest
  }
  b.on('platform.runtime.list', (a: Args) => ({
    items: runtimes.filter((r) => !a.state || r.state === a.state).map(view),
  }))
  b.on('platform.runtime.get', (a: Args) => {
    const r = runtimes.find((x) => x.id === a.runtimeId)
    if (!r) throw notFound('运行时不存在')
    return { ...view(r), events: r.events }
  })
  b.on('platform.runtime.egress', () => ({ items: [] }))
  return { runtimes }
}
