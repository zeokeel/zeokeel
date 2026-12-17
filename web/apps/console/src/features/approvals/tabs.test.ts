import { describe, expect, it } from 'vitest'
import { approvalListRequest, initiatorName, SYSTEM_USER_ID } from './tabs.ts'

describe('我的待办的列表请求（第 11.5.3 节）', () => {
  it('我的待办 → list_tasks；我发起的 / 我参与的 → list_instances(initiated / involved)', () => {
    expect(approvalListRequest('a1', 'tasks')).toEqual({
      capability: 'a1.approval.list_tasks',
      args: { status: 'pending', limit: 50 },
    })
    expect(approvalListRequest('a1', 'initiated')).toEqual({
      capability: 'a1.approval.list_instances',
      args: { role: 'initiated', limit: 50 },
    })
    expect(approvalListRequest('a1', 'participated')).toEqual({
      capability: 'a1.approval.list_instances',
      args: { role: 'involved', limit: 50 },
    })
  })
})

describe('initiatorName（流程自动发起的审批，发起人是系统用户）', () => {
  const nameOf = (id: string | null | undefined) => (id === 'u1' ? '张三' : (id ?? '').slice(0, 8))
  it('系统用户显示 "系统" 文案，其他用户按用户名', () => {
    expect(initiatorName(SYSTEM_USER_ID, nameOf, '系统（流程）')).toBe('系统（流程）')
    expect(initiatorName('u1', nameOf, '系统（流程）')).toBe('张三')
    expect(SYSTEM_USER_ID).toBe('00000000-0000-7000-8000-000000000001')
  })
})

describe('approvalTab（?tab= 选页签，未知值回到待我审批）', () => {
  it('已知页签原样返回，其他回到 tasks', async () => {
    const { approvalTab } = await import('./tabs.ts')
    expect(approvalTab('initiated')).toBe('initiated')
    expect(approvalTab('participated')).toBe('participated')
    expect(approvalTab(null)).toBe('tasks')
    expect(approvalTab('x')).toBe('tasks')
  })
})

describe('M3 页签：抄送我的、我委托的（ADR-073、ADR-075）', () => {
  it('页签顺序：待我审批、抄送我的、我发起的、我参与的、我委托的', async () => {
    const { approvalTabs } = await import('./tabs.ts')
    expect(approvalTabs).toEqual(['tasks', 'cc', 'initiated', 'participated', 'delegated'])
  })
  it('抄送我的 → list_tasks(kind=cc)；我委托的 → list_tasks(delegated)', () => {
    expect(approvalListRequest('a1', 'cc')).toEqual({
      capability: 'a1.approval.list_tasks',
      args: { kind: 'cc', limit: 50 },
    })
    expect(approvalListRequest('a1', 'delegated')).toEqual({
      capability: 'a1.approval.list_tasks',
      args: { delegated: true, limit: 50 },
    })
  })
  it('页签文案键：新页签在 approvalFlow 下', async () => {
    const { approvalTabLabel, approvalEmptyKey } = await import('./tabs.ts')
    expect(approvalTabLabel('tasks')).toBe('approval.tabs.tasks')
    expect(approvalTabLabel('cc')).toBe('approvalFlow.tabs.cc')
    expect(approvalEmptyKey('delegated')).toBe('approvalFlow.empty.delegated')
    expect(approvalEmptyKey('initiated')).toBe('approval.empty.initiated')
  })
})

describe('页面标题随入口（走查 G7：导航 "我发起的审批" 进入时标题不再是 "我的待办"）', () => {
  it('待办类页签为 "我的待办"，我发起的 / 我参与的各有标题', async () => {
    const { approvalPageTitle } = await import('./tabs.ts')
    expect(approvalPageTitle('tasks')).toBe('approval.title')
    expect(approvalPageTitle('cc')).toBe('approval.title')
    expect(approvalPageTitle('delegated')).toBe('approval.title')
    expect(approvalPageTitle('initiated')).toBe('approval.titleInitiated')
    expect(approvalPageTitle('participated')).toBe('approval.titleParticipated')
  })
})

describe('已挂起页签（应用管理员处理找不到审批人的审批，第 11.5.2 节第 9 条，ADR-110）', () => {
  it('已挂起 → list_instances(role=all, status=suspended)', () => {
    expect(approvalListRequest('a1', 'suspended')).toEqual({
      capability: 'a1.approval.list_instances',
      args: { role: 'all', status: 'suspended', limit: 50 },
    })
  })
  it('只有能指定审批人（a1.approval.reassign）时显示，排在最后', async () => {
    const { visibleApprovalTabs } = await import('./tabs.ts')
    expect(visibleApprovalTabs('a1', new Set(['a1.approval.reassign']))).toEqual([
      'tasks',
      'cc',
      'initiated',
      'participated',
      'delegated',
      'suspended',
    ])
    expect(visibleApprovalTabs('a1', new Set(['a1.approval.transfer']))).not.toContain('suspended')
    expect(visibleApprovalTabs('a1', undefined)).not.toContain('suspended')
  })
  it('地址 ?tab=suspended 可直接打开；文案键在 approvalOps 下；标题为 "我的待办"', async () => {
    const { approvalTab, approvalTabLabel, approvalEmptyKey, approvalPageTitle } = await import('./tabs.ts')
    expect(approvalTab('suspended')).toBe('suspended')
    expect(approvalTabLabel('suspended')).toBe('approvalOps.tabs.suspended')
    expect(approvalEmptyKey('suspended')).toBe('approvalOps.empty.suspended')
    expect(approvalPageTitle('suspended')).toBe('approval.title')
  })
})
