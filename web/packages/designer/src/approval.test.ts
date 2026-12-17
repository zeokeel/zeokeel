import { describe, expect, it } from 'vitest'
import {
  ASSIGNEE_KINDS,
  addBranch,
  addStep,
  approvalGraph,
  assigneeKind,
  moveStep,
  newApproval,
  newAssignee,
  onRejectOf,
  removeBranch,
  removeStep,
  setApprovalProp,
  setApproverRequired,
  setCC,
  setCCOn,
  setEditableFields,
  setJoin,
  setOnReject,
  updateBranch,
  updateStep,
} from './approval.ts'
import { editResource, listResources } from './source.ts'

const APV = `kind: Approval
metadata: {name: big_deal, title: 大额审批}
spec:
  object: opportunity
  steps:
    - name: director   # 总监
      title: 销售总监
      assignees:
        - managerOf: self.owner_id
      mode: single
    - name: vp
      title: VP
      when: "has(self.total) && self.total > 1000000.0"
      assignees: [{role: vp}]
      mode: any
  onReject: back_to_initiator
`
const v = (src = APV) => listResources(src)[0]?.value as never
const edit = (fn: Parameters<typeof editResource>[2]) => editResource(APV, 0, fn)
const stepNames = (src: string) => (v(src) as { spec: { steps: { name: string }[] } }).spec.steps.map((s) => s.name)

describe('审批流图（第 5.8 节）', () => {
  it('开始 → 各步骤 → 结束；有 when 的步骤标记为条件步骤；驳回策略显示在结束边上', () => {
    const g = approvalGraph(v())
    expect(g.nodes.map((n) => [n.id, n.conditional ?? false])).toEqual([
      ['__start', false],
      ['director', false],
      ['vp', true],
      ['__end', false],
    ])
    expect(g.edges.map((e) => [e.source, e.target])).toEqual([
      ['__start', 'director'],
      ['director', 'vp'],
      ['vp', '__end'],
    ])
    expect(g.nodes[1]?.summary).toEqual({ mode: 'single', assignees: ['managerOf'] })
  })

  it('assigneeKind 识别审批人项的类型', () => {
    expect(assigneeKind({ role: 'x' })).toBe('role')
    expect(assigneeKind({ expr: 'x' })).toBe('expr')
    expect(assigneeKind({})).toBeUndefined()
  })
})

describe('审批流编辑', () => {
  it('addStep 在指定步骤之后插入，名称不冲突', () => {
    const out = edit((d) => addStep(d, 'director'))
    expect(stepNames(out)).toEqual(['director', 'step', 'vp'])
    expect((v(out) as { spec: { steps: unknown[] } }).spec.steps[1]).toEqual({
      name: 'step',
      title: '审批',
      assignees: [{ role: '' }],
      mode: 'any',
    })
    expect(out).toContain('# 总监')
  })

  it('updateStep 修改步骤；空值删除键；改名查重', () => {
    const out = edit((d) =>
      updateStep(d, 1, { when: '', mode: 'all', assignees: [{ field: 'owner' }, { role: 'vp' }] }),
    )
    expect((v(out) as { spec: { steps: unknown[] } }).spec.steps[1]).toEqual({
      name: 'vp',
      title: 'VP',
      assignees: [{ field: 'owner' }, { role: 'vp' }],
      mode: 'all',
    })
    expect(() => edit((d) => updateStep(d, 1, { name: 'director' }))).toThrow()
  })

  it('removeStep 不能删除最后一个步骤（steps 至少一项）', () => {
    const out = edit((d) => removeStep(d, 0))
    expect(stepNames(out)).toEqual(['vp'])
    expect(() => editResource(out, 0, (d) => removeStep(d, 0))).toThrow()
  })

  it('moveStep 调整顺序', () => {
    expect(stepNames(edit((d) => moveStep(d, 1, 0)))).toEqual(['vp', 'director'])
  })

  it('setApprovalProp 设置 onReject、timeout、lockRecord', () => {
    const out = edit((d) => {
      setApprovalProp(d, 'timeout', { after: '48h', action: 'remind' })
      setApprovalProp(d, 'lockRecord', true)
      setApprovalProp(d, 'onReject', undefined)
    })
    expect((v(out) as { spec: Record<string, unknown> }).spec).toMatchObject({
      timeout: { after: '48h', action: 'remind' },
      lockRecord: true,
    })
    expect(out).not.toContain('onReject')
  })

  it('newApproval 名称不得使用 capability_ 前缀', () => {
    expect(newApproval('paas.example.com/v1', 'a', '审批', 'opportunity')).toMatchObject({
      kind: 'Approval',
      spec: { object: 'opportunity', steps: [{ name: 'step', assignees: [{ role: '' }] }] },
    })
    expect(() => newApproval('paas.example.com/v1', 'capability_x', 'x', 'o')).toThrow()
  })
})

// ---------- M3：链式审批人、并行分支、抄送、审批人填写字段、退回任意已完成节点（design-m3 3.1、ADR-072～074） ----------

const CLAIM = `apiVersion: paas.example.com/v1
kind: Approval
metadata: {name: claim_approval, title: 报销审批}
spec:
  object: expense_claim
  onReject: {to: any_previous, resubmit: to_returner}
  dedupe: adjacent
  selfApprove: skip
  steps:
    - name: line_managers
      title: 直属上级逐级审批
      assignees:
        - managerChain:
            of: "self.owner_id"
            untilLevel: "self.payable > 20000.0 ? 7 : 5"   # 金额越大审到越高职级
            maxLevels: 6
      mode: single
    - name: dept_and_finance
      title: 部门与财务会审
      join: all
      parallel:
        - name: dept
          assignees: [{departmentLeader: {department: "self.cost_department"}}]
        - name: finance
          assignees: [{roleInDepartment: {role: finance_bp, department: "self.cost_department"}}]
          mode: any            # 或签
      cc:
        - {field: owner_id}
      ccOn: finished
    - name: cfo
      when: "self.payable > 50000.0"
      assignees: [{position: {code: CFO}}]
      editableFields: [pay_method, pay_date]
      approverRequired: [pay_date]
  timeout: {after: 48h, action: remind}
`
const cv = (src = CLAIM) => listResources(src)[0]?.value as never
const cedit = (fn: Parameters<typeof editResource>[2], src = CLAIM) => editResource(src, 0, fn)
const cstep = (src: string, i: number) => (cv(src) as { spec: { steps: Record<string, unknown>[] } }).spec.steps[i]

describe('M3 审批人类型与流程图', () => {
  it('assigneeKind 识别 5 种新审批人类型', () => {
    expect(ASSIGNEE_KINDS).toEqual(
      expect.arrayContaining(['managerChain', 'leaderChain', 'departmentLeader', 'position', 'roleInDepartment']),
    )
    expect(assigneeKind({ managerChain: { of: 'self.owner_id' } })).toBe('managerChain')
    expect(assigneeKind({ position: { code: 'CFO' } })).toBe('position')
  })

  it('newAssignee 给出各类型的默认值', () => {
    expect(newAssignee('managerChain')).toEqual({ managerChain: { of: 'self.owner_id', maxLevels: 5 } })
    expect(newAssignee('leaderChain')).toEqual({ leaderChain: {} })
    expect(newAssignee('departmentLeader')).toEqual({ departmentLeader: {} })
    expect(newAssignee('position')).toEqual({ position: { code: '' } })
    expect(newAssignee('roleInDepartment')).toEqual({ roleInDepartment: { role: '' } })
    expect(newAssignee('role')).toEqual({ role: '' })
  })

  it('approvalGraph：并行分支、join、链式、抄送与可填字段摘要', () => {
    const g = approvalGraph(cv())
    const [, chain, par, cfo] = g.nodes
    expect(chain?.summary).toMatchObject({ mode: 'single', assignees: ['managerChain'], chain: true })
    expect(par?.summary).toMatchObject({
      join: 'all',
      branches: [
        { name: 'dept', mode: 'single', assignees: ['departmentLeader'] },
        { name: 'finance', mode: 'any', assignees: ['roleInDepartment'] },
      ],
      cc: 1,
      ccOn: 'finished',
    })
    expect(par?.summary?.assignees).toEqual([])
    expect(cfo?.conditional).toBe(true)
    expect(cfo?.summary).toMatchObject({ assignees: ['position'], editableFields: 2 })
  })

  it('3.1 的 DSL 读入后原样写回（往返不丢键、不丢注释）', () => {
    const out = cedit((d) => updateStep(d, 2, { title: '财务总监' }))
    expect(out).toContain('# 金额越大审到越高职级')
    expect(out).toContain('# 或签')
    const a = cv() as { spec: { steps: Record<string, unknown>[] } }
    const b = cv(out) as { spec: { steps: Record<string, unknown>[] } }
    expect(b.spec.steps[2]).toEqual({ ...a.spec.steps[2], title: '财务总监' })
    expect(b.spec.steps.slice(0, 2)).toEqual(a.spec.steps.slice(0, 2))
  })
})

describe('M3 并行分支', () => {
  it('addBranch：单审批人步骤转为并行时，原审批人移到第一个分支，assignees 与 mode 删除', () => {
    const out = cedit((d) => addBranch(d, 2))
    const s = cstep(out, 2)
    expect(s?.assignees).toBeUndefined()
    expect(s?.join).toBe('all')
    expect(s?.parallel).toEqual([
      { name: 'branch', title: '分支 1', assignees: [{ position: { code: 'CFO' } }], mode: 'single' },
      { name: 'branch_2', title: '分支 2', assignees: [{ role: '' }], mode: 'any' },
    ])
  })

  it('addBranch 在已有并行步骤上追加分支', () => {
    const out = cedit((d) => addBranch(d, 1))
    expect(((cstep(out, 1)?.parallel ?? []) as { name: string }[]).map((b) => b.name)).toEqual([
      'dept',
      'finance',
      'branch',
    ])
  })

  it('updateBranch 修改分支；改名查重；空值删除键', () => {
    const out = cedit((d) => updateBranch(d, 1, 1, { mode: 'all', when: '' }))
    expect(((cstep(out, 1)?.parallel ?? []) as Record<string, unknown>[])[1]).toEqual({
      name: 'finance',
      assignees: [{ roleInDepartment: { role: 'finance_bp', department: 'self.cost_department' } }],
      mode: 'all',
    })
    expect(() => cedit((d) => updateBranch(d, 1, 1, { name: 'dept' }))).toThrow()
  })

  it('removeBranch：只剩一个分支时转回普通步骤，分支审批人与方式回到步骤上', () => {
    const out = cedit((d) => removeBranch(d, 1, 0))
    const s = cstep(out, 1)
    expect(s?.parallel).toBeUndefined()
    expect(s?.join).toBeUndefined()
    expect(s?.assignees).toEqual([{ roleInDepartment: { role: 'finance_bp', department: 'self.cost_department' } }])
    expect(s?.mode).toBe('any')
    expect(s?.cc).toEqual([{ field: 'owner_id' }])
  })

  it('setJoin 设置全部 / 任一分支通过', () => {
    expect(
      cstep(
        cedit((d) => setJoin(d, 1, 'any')),
        1,
      )?.join,
    ).toBe('any')
  })
})

describe('M3 抄送、可填字段、退回', () => {
  it('setCC / setCCOn：清空抄送时一并删除 ccOn', () => {
    const out = cedit((d) => {
      setCC(d, 2, [{ role: 'auditor' }])
      setCCOn(d, 2, 'enter')
    })
    expect(cstep(out, 2)).toMatchObject({ cc: [{ role: 'auditor' }], ccOn: 'enter' })
    const cleared = cedit((d) => setCC(d, 1, []))
    expect(cstep(cleared, 1)?.cc).toBeUndefined()
    expect(cstep(cleared, 1)?.ccOn).toBeUndefined()
  })

  it('setEditableFields：删掉的字段同步移出必填；setApproverRequired 只接受可填字段', () => {
    const out = cedit((d) => setEditableFields(d, 2, ['pay_method']))
    expect(cstep(out, 2)?.editableFields).toEqual(['pay_method'])
    expect(cstep(out, 2)?.approverRequired).toBeUndefined()
    const req = cedit((d) => setApproverRequired(d, 2, ['pay_method', 'nope']))
    expect(cstep(req, 2)?.approverRequired).toEqual(['pay_method'])
    const none = cedit((d) => setEditableFields(d, 2, []))
    expect(cstep(none, 2)?.editableFields).toBeUndefined()
  })

  it('onRejectOf 兼容字符串与对象写法', () => {
    expect(onRejectOf('back_to_initiator')).toEqual({ to: 'initiator' })
    expect(onRejectOf('back_to_previous')).toEqual({ to: 'previous' })
    expect(onRejectOf('terminate')).toEqual({ to: 'terminate' })
    expect(onRejectOf({ to: 'any_previous', resubmit: 'to_returner' })).toEqual({
      to: 'any_previous',
      resubmit: 'to_returner',
    })
    expect(onRejectOf(undefined)).toEqual({ to: 'initiator' })
  })

  it('setOnReject：能用旧写法表达的写成字符串，其余写成对象', () => {
    const spec = (src: string) => (cv(src) as { spec: Record<string, unknown> }).spec
    expect(spec(cedit((d) => setOnReject(d, { to: 'initiator' }))).onReject).toBe('back_to_initiator')
    expect(spec(cedit((d) => setOnReject(d, { to: 'previous' }))).onReject).toBe('back_to_previous')
    expect(spec(cedit((d) => setOnReject(d, { to: 'terminate' }))).onReject).toBe('terminate')
    expect(spec(cedit((d) => setOnReject(d, { to: 'cfo', resubmit: 'from_start' }))).onReject).toEqual({
      to: 'cfo',
      resubmit: 'from_start',
    })
    expect(spec(cedit((d) => setOnReject(d, { to: 'any_previous' }))).onReject).toEqual({ to: 'any_previous' })
  })

  it('setApprovalProp 支持 dedupe / selfApprove / allowDelegate', () => {
    const out = cedit((d) => {
      setApprovalProp(d, 'dedupe', 'none')
      setApprovalProp(d, 'selfApprove', 'keep')
      setApprovalProp(d, 'allowDelegate', false)
    })
    expect((cv(out) as { spec: Record<string, unknown> }).spec).toMatchObject({
      dedupe: 'none',
      selfApprove: 'keep',
      allowDelegate: false,
    })
  })
})
