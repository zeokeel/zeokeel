import type { AgentTaskItem } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import {
  activeTaskCount,
  DESKTOP_NOTIFY_KEY,
  desktopNotifyMode,
  groupTasks,
  notifyDelivery,
  taskNoticeStyle,
  taskPath,
  taskStateLabelKey,
  taskTransitions,
} from './taskCenter.ts'

const T0 = Date.parse('2026-12-16T10:00:00Z')
const task = (id: string, state: string, minutesAgo = 1, conv = `c-${id}`): AgentTaskItem => ({
  id,
  conversationId: conv,
  goal: `目标 ${id}`,
  state,
  origin: 'user_directive',
  createdAt: new Date(T0 - minutesAgo * 60_000).toISOString(),
  updatedAt: new Date(T0 - minutesAgo * 60_000).toISOString(),
})

describe('任务中心分组（ADR-353）', () => {
  it('进行中（排队、运行）、等你处理（追问、确认、暂停）、最近结束（24 小时内最多 5 条）', () => {
    const items = [
      task('a', 'running'),
      task('b', 'waiting_approval'),
      task('c', 'done', 5),
      task('d', 'queued'),
      task('e', 'failed', 60 * 30), // 30 小时前：不算最近
      task('f', 'blocked'),
      task('g', 'waiting_user'),
      ...['h1', 'h2', 'h3', 'h4', 'h5', 'h6'].map((id, i) => task(id, 'done', 10 + i)),
    ]
    const g = groupTasks(items, T0)
    expect(g.running.map((t) => t.id)).toEqual(['a', 'd'])
    expect(g.waiting.map((t) => t.id)).toEqual(['b', 'f', 'g'])
    expect(g.recent.map((t) => t.id)).toEqual(['c', 'h1', 'h2', 'h3', 'h4'])
  })

  it('顶栏数量 = 进行中 + 等你处理（未结束的任务）', () => {
    expect(activeTaskCount([task('a', 'running'), task('b', 'waiting_user'), task('c', 'done')])).toBe(2)
    expect(activeTaskCount(undefined)).toBe(0)
  })

  it('回到对话：有会话时定位到任务卡片，否则到任务详情', () => {
    expect(taskPath(task('a', 'done'))).toBe('/assistant/c/c-a?task=a')
    expect(taskPath({ ...task('a', 'done'), conversationId: '' })).toBe('/assistant/tasks/a')
  })
})

describe('任务状态变化 → 通知（ADR-353）', () => {
  it('从未结束变为完成、失败、等你确认、暂停时各通知一次；取消（本人操作）不通知', () => {
    const prev = new Map([
      ['a', 'running'],
      ['b', 'running'],
      ['c', 'running'],
      ['d', 'running'],
      ['e', 'running'],
      ['f', 'waiting_user'],
    ])
    const out = taskTransitions(
      prev,
      [
        task('a', 'done'),
        task('b', 'failed'),
        task('c', 'waiting_approval'),
        task('d', 'blocked'),
        task('e', 'cancelled'),
        task('f', 'waiting_user'), // 没变
      ],
      T0 - 3600_000,
    )
    expect(out.map((x) => [x.task.id, x.kind])).toEqual([
      ['a', 'done'],
      ['b', 'failed'],
      ['c', 'waiting'],
      ['d', 'blocked'],
    ])
  })

  it('第一次看到的任务：只有本页打开之后创建、且已在等你或失败的才通知（打开页面时的旧任务不补发）', () => {
    const mountedAt = T0 - 2 * 60_000
    const out = taskTransitions(
      new Map(),
      [task('new-wait', 'waiting_user', 1), task('old-wait', 'waiting_user', 10), task('new-run', 'running', 1)],
      mountedAt,
    )
    expect(out.map((x) => x.task.id)).toEqual(['new-wait'])
  })

  it('等待中换了一个问题（等你 → 运行 → 等你）也会再次通知', () => {
    const out = taskTransitions(new Map([['a', 'running']]), [task('a', 'waiting_user')], 0)
    expect(out.map((x) => x.kind)).toEqual(['waiting'])
  })
})

describe('桌面通知开关与投递方式', () => {
  it('开关存在浏览器本地；未开启、浏览器不支持、被拒绝分别给出状态', () => {
    expect(DESKTOP_NOTIFY_KEY).toBe('zeokeel.desktopNotify')
    expect(desktopNotifyMode({ supported: false, permission: 'default', enabled: true })).toBe('unsupported')
    expect(desktopNotifyMode({ supported: true, permission: 'denied', enabled: true })).toBe('denied')
    expect(desktopNotifyMode({ supported: true, permission: 'granted', enabled: false })).toBe('off')
    expect(desktopNotifyMode({ supported: true, permission: 'default', enabled: true })).toBe('off')
    expect(desktopNotifyMode({ supported: true, permission: 'granted', enabled: true })).toBe('on')
  })

  it('页面在后台时发浏览器通知；在前台且不在该对话时站内提示；正在看该对话时不打扰', () => {
    const t = task('a', 'done')
    expect(notifyDelivery({ visible: false, pathname: '/apps', desktop: 'on' }, t)).toBe('desktop')
    expect(notifyDelivery({ visible: false, pathname: '/apps', desktop: 'off' }, t)).toBe('none')
    expect(notifyDelivery({ visible: true, pathname: '/apps', desktop: 'on' }, t)).toBe('toast')
    expect(notifyDelivery({ visible: true, pathname: '/assistant/c/c-a', desktop: 'on' }, t)).toBe('none')
  })
  it('站内任务通知上移，避开底部输入区与发送键', () => {
    const style = taskNoticeStyle()
    expect(String(style.bottom)).toMatch(/var\(--notification-y\)/)
    const px = Number(/\+\s*(\d+)px/.exec(String(style.bottom))?.[1])
    expect(px).toBeGreaterThanOrEqual(100)
  })
})

describe('U12：任务中心区分等待类型', () => {
  it('等你允许命令不再标成等你回答', () => {
    expect(taskStateLabelKey({ ...task('a', 'waiting_user'), waitKind: 'command' })).toBe('chrome.tasks.wait.command')
    expect(taskStateLabelKey({ ...task('a', 'waiting_user'), waitKind: 'browser' })).toBe('chrome.tasks.wait.browser')
    expect(taskStateLabelKey({ ...task('a', 'waiting_user'), waitKind: 'form' })).toBe('chrome.tasks.wait.form')
    expect(taskStateLabelKey({ ...task('a', 'waiting_user'), waitKind: 'question' })).toBe('chrome.tasks.wait.question')
    expect(taskStateLabelKey({ ...task('a', 'waiting_approval'), waitKind: 'confirm' })).toBe(
      'chrome.tasks.wait.confirm',
    )
  })
  it('没有等待类型（旧后端）或非等待状态按状态显示；未知等待类型按状态显示', () => {
    expect(taskStateLabelKey(task('a', 'waiting_user'))).toBe('chrome.tasks.state.waiting_user')
    expect(taskStateLabelKey({ ...task('a', 'waiting_user'), waitKind: 'weird' })).toBe(
      'chrome.tasks.state.waiting_user',
    )
    expect(taskStateLabelKey({ ...task('a', 'running'), waitKind: 'command' })).toBe('chrome.tasks.state.running')
    expect(taskStateLabelKey(task('a', 'mystery'))).toBe('chrome.tasks.state.other')
  })
})
