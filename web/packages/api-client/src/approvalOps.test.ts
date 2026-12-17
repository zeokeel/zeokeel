import { describe, expect, it } from 'vitest'
import {
  addSignerArgs,
  approvalOps,
  reassignArgs,
  signersProblem,
  suspendedStepTitle,
  transferArgs,
  transferProblem,
} from './approvalOps.ts'

const caps = (...ids: string[]) => new Set(ids.map((x) => `crm.approval.${x}`))
const running = { status: 'running', myTaskId: 't1' }

describe('approvalOps（转交、加签、指定审批人按能力与状态显示，第 11.5.2 节第 7、9 条）', () => {
  it('本人有待办且实例在审批中：有能力才显示转交 / 加签', () => {
    expect(approvalOps(running, 'crm', caps('transfer', 'add_signer'))).toEqual({
      transfer: true,
      addSigner: true,
      reassign: false,
    })
    expect(approvalOps(running, 'crm', caps('transfer'))).toEqual({ transfer: true, addSigner: false, reassign: false })
    expect(approvalOps(running, 'crm', undefined)).toEqual({ transfer: false, addSigner: false, reassign: false })
  })
  it('没有本人待办或实例不在审批中时不显示转交 / 加签', () => {
    const all = caps('transfer', 'add_signer', 'reassign')
    expect(approvalOps({ status: 'running' }, 'crm', all).transfer).toBe(false)
    expect(approvalOps({ status: 'approved', myTaskId: 't1' }, 'crm', all).addSigner).toBe(false)
  })
  it('挂起的实例：有 reassign 能力（应用管理员）才能指定审批人', () => {
    expect(approvalOps({ status: 'suspended' }, 'crm', caps('reassign')).reassign).toBe(true)
    expect(approvalOps({ status: 'suspended' }, 'crm', caps('transfer')).reassign).toBe(false)
    expect(approvalOps({ status: 'running' }, 'crm', caps('reassign')).reassign).toBe(false)
  })
})

describe('选人检查', () => {
  it('转交：未选、选自己、选发起人时不能提交', () => {
    expect(transferProblem(undefined, 'u0', 'u1')).toBe('empty')
    expect(transferProblem('u1', 'u0', 'u1')).toBe('self')
    expect(transferProblem('u0', 'u0', 'u1')).toBe('initiator')
    expect(transferProblem('u2', 'u0', 'u1')).toBeUndefined()
  })
  it('加签与指定审批人：至少一人，不能包含发起人', () => {
    expect(signersProblem([], 'u0')).toBe('empty')
    expect(signersProblem(['u2', 'u0'], 'u0')).toBe('initiator')
    expect(signersProblem(['u2', 'u3'], 'u0')).toBeUndefined()
  })
})

describe('调用参数', () => {
  it('转交：意见去空白，为空时不传', () => {
    expect(transferArgs('t1', 'u2', '  出差一周 ')).toEqual({ taskId: 't1', to: 'u2', comment: '出差一周' })
    expect(transferArgs('t1', 'u2', ' ')).toEqual({ taskId: 't1', to: 'u2' })
  })
  it('加签：去重，带审批方式与说明', () => {
    expect(addSignerArgs('t1', ['u2', 'u3', 'u2'], 'any', '请法务把关')).toEqual({
      taskId: 't1',
      assignees: ['u2', 'u3'],
      mode: 'any',
      comment: '请法务把关',
    })
    expect(addSignerArgs('t1', ['u2'], 'all', '')).toEqual({ taskId: 't1', assignees: ['u2'], mode: 'all' })
  })
  it('指定审批人：去重', () => {
    expect(reassignArgs('i1', ['u2', 'u2', 'u3'])).toEqual({ id: 'i1', assignees: ['u2', 'u3'] })
  })
})

describe('suspendedStepTitle（挂起在哪一步，显示步骤标题）', () => {
  it('取当前步骤的标题；没有标题时为空串（不显示内部名）', () => {
    const steps = [
      { name: 'mgr', title: '直属上级' },
      { name: 'fin', status: 'pending' },
    ]
    expect(suspendedStepTitle({ currentStep: 'mgr', steps })).toBe('直属上级')
    expect(suspendedStepTitle({ currentStep: 'fin', steps })).toBe('')
    expect(suspendedStepTitle({ currentStep: null, steps })).toBe('')
  })
})
