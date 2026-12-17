// 浏览器插件连接（ADR-191～194）用例的模拟能力：设备列表/连接码/移除、管理员概况与总开关、
// 以及个人助理对话中「需要连接浏览器」的任务事件。结构按后端 outputSchema（internal/platform/browser_device.go）。
import type { Args, MockBackend, MockUser } from './backend.ts'

export interface MockDevice {
  id: string
  userId: string
  name: string
  browser: 'chrome' | 'edge'
  online: boolean
  createdAt: string
  lastSeenAt?: string
  connectedAt?: string
}

export function installBrowser(b: MockBackend, users: MockUser[]) {
  const state = {
    enabled: true,
    devices: [] as MockDevice[],
    pairs: 0,
    /** 下一次 device.list 时模拟插件确认配对成功（员工在插件弹窗点了「连接」）。 */
    pairOnNextList: false,
  }
  const view = (d: MockDevice) => ({
    id: d.id,
    name: d.name,
    browser: d.browser,
    online: d.online,
    createdAt: d.createdAt,
    ...(d.lastSeenAt ? { lastSeenAt: d.lastSeenAt } : {}),
    ...(d.connectedAt ? { connectedAt: d.connectedAt } : {}),
  })
  b.on('platform.browser.device.list', (_a, ctx) => {
    if (state.pairOnNextList && state.pairs > 0) {
      state.pairOnNextList = false
      const now = new Date().toISOString()
      state.devices.push({
        id: `dev-${state.devices.length + 1}`,
        userId: ctx.user.id,
        name: 'Windows',
        browser: 'chrome',
        online: true,
        createdAt: now,
        connectedAt: now,
        lastSeenAt: now,
      })
    }
    return {
      enabled: state.enabled,
      available: true,
      devices: state.devices.filter((d) => d.userId === ctx.user.id).map(view),
      extension: { version: '0.2.0', downloadUrl: '/browser/extension.zip' },
    }
  })
  b.on('platform.browser.pair.start', () => {
    if (!state.enabled) throw Object.assign(new Error('管理员已关闭浏览器连接功能'), { code: 'unavailable' })
    state.pairs++
    return {
      code: 'ABCD-EFGH',
      expiresAt: new Date(Date.now() + 10 * 60_000).toISOString(),
      bridgeUrl: 'wss://paas.example.com/browser/bridge',
    }
  })
  b.on('platform.browser.device.revoke', (a: Args) => {
    state.devices = state.devices.filter((d) => d.id !== a.deviceId)
    return { revoked: true }
  })
  b.on('platform.browser.confirmation.list', () => ({ items: [] }))
  b.on('platform.browser.activity', () => ({ items: [] }))
  b.on('platform.browser.policy.get', () => ({
    siteBlocklist: ['*.icbc.com.cn'],
    hardForbidden: ['chrome://', 'file://'],
    isDefault: true,
    defaultSiteBlocklist: ['*.icbc.com.cn'],
    enabled: state.enabled,
  }))
  b.on('platform.browser.policy.set', (a: Args) => {
    if (typeof a.enabled === 'boolean') {
      state.enabled = a.enabled
      if (!a.enabled) for (const d of state.devices) d.online = false
    }
    return {
      siteBlocklist: ['*.icbc.com.cn'],
      hardForbidden: ['chrome://', 'file://'],
      isDefault: true,
      defaultSiteBlocklist: ['*.icbc.com.cn'],
      enabled: state.enabled,
    }
  })
  b.on('platform.browser.admin.overview', () => {
    const name = (id: string) => users.find((u) => u.id === id)?.displayName ?? '员工'
    return {
      enabled: state.enabled,
      available: true,
      summary: {
        users: new Set(state.devices.map((d) => d.userId)).size,
        devices: state.devices.length,
        online: state.devices.filter((d) => d.online).length,
      },
      items: state.devices.map((d) => ({
        deviceId: d.id,
        userId: d.userId,
        userName: name(d.userId),
        name: d.name,
        browser: d.browser,
        online: d.online,
        createdAt: d.createdAt,
        ...(d.lastSeenAt ? { lastSeenAt: d.lastSeenAt } : {}),
      })),
    }
  })
  return state
}

/** 个人助理：一个已结束的对话，助理需要浏览器但插件不在线（browser_connect）。 */
export function installAssistantBrowserOffline(b: MockBackend) {
  const at = '2026-12-15T09:00:00Z'
  const conversationId = '01930000-0000-7000-8000-00000000b001'
  const taskId = '01930000-0000-7000-8000-00000000b002'
  // 供应商门户是平台之外的系统（平台内应用走能力工具，不会要求连接浏览器）。
  const REPLY = '供应商门户在平台之外，需要用你浏览器里的登录状态打开查看。连接浏览器后我会继续。'
  const task = {
    id: taskId,
    conversationId,
    goal: '帮我在供应商门户查一下订单状态',
    state: 'done',
    origin: 'user_directive',
    createdAt: at,
    updatedAt: at,
  }
  b.on('platform.assistant.status', () => ({ enabled: true, configured: true, personal: { available: true } }))
  b.on('platform.assistant.conversation.list', () => ({
    items: [{ id: conversationId, title: '供应商门户订单状态', createdAt: at, updatedAt: at }],
  }))
  b.on('platform.assistant.conversation.get', () => ({
    id: conversationId,
    title: '供应商门户订单状态',
    createdAt: at,
    updatedAt: at,
    messages: [
      { seq: 1, role: 'user', text: task.goal, taskId: task.id, createdAt: at },
      { seq: 2, role: 'assistant', text: REPLY, taskId: task.id, createdAt: at },
    ],
    tasks: [task],
  }))
  b.on('platform.agent.task.events', () => ({
    taskId: task.id,
    state: 'done',
    lastSeq: 5,
    events: [
      { taskId: task.id, seq: 1, at, type: 'state_change', payload: { to: 'running' } },
      {
        taskId: task.id,
        seq: 2,
        at,
        type: 'tool_started',
        payload: { callId: 'c1', capabilityId: 'browser_connect', title: '需要连接浏览器' },
      },
      {
        taskId: task.id,
        seq: 3,
        at,
        type: 'tool_result',
        payload: {
          callId: 'c1',
          capabilityId: 'browser_connect',
          ok: true,
          browserConnect: true,
          reason: '需要打开供应商门户查看订单状态',
        },
      },
      { taskId: task.id, seq: 4, at, type: 'assistant_message', payload: { seq: 2, text: REPLY } },
      { taskId: task.id, seq: 5, at, type: 'state_change', payload: { to: 'done', result: { summary: REPLY } } },
    ],
  }))
  b.on('platform.agent.task.list', () => ({ items: [task] }))
  b.on('platform.assistant.file.list', () => ({ items: [], workspace: { available: false } }))
}
