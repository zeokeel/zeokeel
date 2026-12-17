import { describe, expect, it } from 'vitest'
import {
  type ApprovalDetail,
  approvalView,
  buildDepartmentTree,
  historyChanges,
  isMigrationTerminal,
  type MigrationStep,
  type MigrationStepProgress,
  migrationProgress,
  type OrgDepartment,
  stepBackfill,
} from './platform.ts'

const d = (id: string, parentId: string | null, depth: number, sort = 0): OrgDepartment => ({
  id,
  parentId,
  name: `部门${id}`,
  code: null,
  leaderId: null,
  sort,
  status: 'active',
  depth,
})

describe('buildDepartmentTree（platform.org.tree 返回扁平列表，按 parentId 组装）', () => {
  it('按 parentId 组装，同级按 sort 再按名称排序', () => {
    const tree = buildDepartmentTree([d('b', null, 0, 2), d('a', null, 0, 1), d('c', 'a', 1), d('e', 'c', 2)])
    expect(tree.map((n) => n.id)).toEqual(['a', 'b'])
    expect(tree[0]?.children.map((n) => n.id)).toEqual(['c'])
    expect(tree[0]?.children[0]?.children.map((n) => n.id)).toEqual(['e'])
    expect(tree[1]?.children).toEqual([])
  })

  it('父部门不在结果中（rootId 子树、归档过滤）时作为根', () => {
    const tree = buildDepartmentTree([d('x', 'missing', 1), d('y', 'x', 2)])
    expect(tree.map((n) => n.id)).toEqual(['x'])
    expect(tree[0]?.children.map((n) => n.id)).toEqual(['y'])
  })

  it('空列表', () => {
    expect(buildDepartmentTree([])).toEqual([])
  })
})

describe('迁移状态（第 6 章）', () => {
  it.each([
    ['completed', true],
    ['aborted', true],
    ['approved', false],
    ['running', false],
    ['paused', false],
    ['failed', false],
  ])('%s 是否结束 → %s', (s, want) => {
    expect(isMigrationTerminal(s)).toBe(want)
  })

  const step = (seq: number, status: MigrationStep['status'], progress?: Record<string, unknown>): MigrationStep => ({
    seq,
    phase: 'expand',
    kind: 'add_column',
    status,
    attempts: 0,
    ...(progress ? { progress: progress as unknown as MigrationStepProgress } : {}),
  })

  it('migrationProgress：done 与 skipped 计为完成', () => {
    expect(migrationProgress([step(1, 'done'), step(2, 'skipped'), step(3, 'running'), step(4, 'pending')])).toEqual({
      done: 2,
      total: 4,
      percent: 50,
    })
    expect(migrationProgress([])).toEqual({ done: 0, total: 0, percent: 100 })
  })

  it('stepBackfill：读取回填进度 {rows, done}（第 6 章 migration_step.progress）', () => {
    expect(stepBackfill(step(1, 'running', { cursor: 'x', rows: 12000, done: false }))).toEqual({
      rows: 12000,
      done: false,
    })
    expect(stepBackfill(step(1, 'running', { rows: 12, total: 40, done: false }))).toEqual({
      rows: 12,
      total: 40,
      done: false,
    })
    expect(stepBackfill(step(1, 'done'))).toBeUndefined()
    expect(stepBackfill(step(1, 'running', { rows: 'x' }))).toBeUndefined()
  })
})

describe('approvalView（<app>.approval.get 的输出 → 详情页视图）', () => {
  const inst = {
    id: 'i1',
    approval: 'discount',
    title: '大额折扣',
    status: 'running',
    currentStep: 'finance',
    initiatorId: 'u0',
    objectId: 'obj_deal',
    recordId: 'r1',
    createdAt: '2026-01-01T00:00:00Z',
    finishedAt: null,
  }
  const task = (taskId: string, step: string, assigneeId: string, status: string) => ({
    taskId,
    instanceId: 'i1',
    step,
    assigneeId,
    status,
    createdAt: '2026-01-01T00:00:00Z',
  })
  const d: ApprovalDetail = {
    instance: inst,
    tasks: [
      task('t1', 'manager', 'u1', 'approved'),
      task('t2', 'finance', 'u2', 'pending'),
      task('t3', 'finance', 'u3', 'pending'),
    ],
    record: { id: 'r1', name: '合同 A' },
  }

  it('步骤按任务出现顺序；当前步骤为 active，已全部通过的为 done', () => {
    const v = approvalView(d, 'u2')
    expect(v.steps).toEqual([
      { name: 'manager', status: 'done' },
      { name: 'finance', status: 'active' },
    ])
    expect(v.myTaskId).toBe('t2')
    expect(v.canWithdraw).toBe(false)
    expect(v.record).toEqual({ id: 'r1', name: '合同 A' })
  })

  it('发起人在任何审批人决定之前可撤回', () => {
    expect(approvalView(d, 'u0').canWithdraw).toBe(false)
    const fresh = { ...d, tasks: [task('t1', 'manager', 'u1', 'pending')] }
    expect(approvalView(fresh, 'u0').canWithdraw).toBe(true)
    expect(approvalView({ ...fresh, instance: { ...inst, status: 'approved' } }, 'u0').canWithdraw).toBe(false)
    expect(approvalView(fresh, 'u0').myTaskId).toBeUndefined()
  })

  it('有拒绝的步骤为 rejected；实例结束后没有待办', () => {
    const v = approvalView(
      {
        instance: { ...inst, status: 'rejected', currentStep: null },
        tasks: [task('t1', 'manager', 'u1', 'rejected')],
      },
      'u1',
    )
    expect(v.steps).toEqual([{ name: 'manager', status: 'rejected' }])
    expect(v.myTaskId).toBeUndefined()
    expect(v.record).toBeNull()
  })
})

describe('approvalView 使用后端返回的步骤定义（approval.get 的 steps）', () => {
  const inst = {
    id: 'i1',
    status: 'running',
    currentStep: 'finance',
    initiatorId: 'u0',
  }
  it('按 steps 的顺序与状态（含尚未开始与跳过的步骤），并带标题、方式与审批人描述', () => {
    const d: ApprovalDetail = {
      instance: inst,
      steps: [
        {
          name: 'manager',
          title: '经理',
          mode: 'single',
          conditional: false,
          inserted: false,
          assignees: [{ kind: 'managerOf', value: 'self.owner_id' }],
          status: 'done',
        },
        {
          name: 'vp',
          title: 'VP',
          mode: 'single',
          conditional: true,
          inserted: false,
          assignees: [{ kind: 'role', value: 'vp' }],
          status: 'skipped',
        },
        {
          name: 'finance',
          title: '财务',
          mode: 'any',
          conditional: false,
          inserted: false,
          assignees: [{ kind: 'role', value: 'finance' }],
          status: 'active',
        },
        {
          name: 'ceo',
          title: 'CEO',
          mode: 'single',
          conditional: false,
          inserted: false,
          assignees: [{ kind: 'user', value: 'u9' }],
          status: 'pending',
        },
      ],
      tasks: [
        {
          taskId: 't1',
          instanceId: 'i1',
          step: 'manager',
          assigneeId: 'u1',
          status: 'approved',
          decidedAt: '2026-01-02T00:00:00Z',
        },
        { taskId: 't2', instanceId: 'i1', step: 'finance', assigneeId: 'u2', status: 'pending', decidedAt: null },
      ],
    }
    const v = approvalView(d, 'u2')
    expect(v.steps.map((s) => [s.name, s.status])).toEqual([
      ['manager', 'done'],
      ['vp', 'skipped'],
      ['finance', 'active'],
      ['ceo', 'pending'],
    ])
    expect(v.steps[2]).toMatchObject({ title: '财务', mode: 'any', assignees: [{ kind: 'role', value: 'finance' }] })
    expect(v.myTaskId).toBe('t2')
  })
})

describe('historyChanges（<obj>.history 的 changes 为 {字段名: [旧, 新]}）', () => {
  it('转为按字段的列表', () => {
    expect(
      historyChanges({
        id: 'h',
        at: 't',
        actor_id: 'u',
        action: 'update',
        changes: { amount: ['1', '2'], stage: [null, 'won'] },
      }),
    ).toEqual([
      { field: 'amount', old: '1', new: '2' },
      { field: 'stage', old: null, new: 'won' },
    ])
    expect(historyChanges({ id: 'h', at: 't', actor_id: 'u', action: 'create', changes: {} })).toEqual([])
  })
})
